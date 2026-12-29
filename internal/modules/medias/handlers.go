// Package medias handles downloading and sending media from supported platforms.
package medias

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"mime/multipart"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	callbackquery "github.com/PaulSonOfLars/gotgbot/v2/ext/handlers/filters/callbackquery"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/bluesky"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/facebook"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/instagram"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/pinterest"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/reddit"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/substack"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/threads"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/tiktok"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/twitter"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/xiaohongshu"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader/youtube"
	"github.com/ruizlenato/smudgelord/internal/modules/referral"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	regexMedia            = `https?://(?:[a-z]{2}\.)?(?:m|vm|vt|www|mobile)?(?:\.)?(?:(?:instagram|twitter|x|tiktok|reddit|bsky|threads|xiaohongshu|xhslink|rednote|substack|pinterest|facebook)\.(?:com|net|app)|youtube\.com/shorts|fb\.watch)/(?:\S*)`
	maxSizeCaption        = 1024
	chatActionUploadDoc   = "upload_document"
	chatActionUploadVoice = "upload_voice"
	chatActionUploadVideo = "upload_video"
	mediaSendInterval     = 200 * time.Millisecond
	globalSendInterval    = 50 * time.Millisecond
	groupTokenCapacity    = 6.0
	groupTokenRefill      = 3 * time.Second
	chatLimiterTTL        = 15 * time.Minute
	chatLimiterSweepEvery = 5 * time.Minute
	chatMembershipTTL     = 10 * time.Minute
)

type globalRateLimiter struct {
	mu          sync.Mutex
	nextAllowed time.Time
}

var (
	globalLimiter       = &globalRateLimiter{}
	floodWaitRetryRegex = regexp.MustCompile(`retry after (\d+)`)
	sleepFunc           = time.Sleep
)

func waitForGlobalSlot() {
	globalLimiter.mu.Lock()
	now := time.Now()
	sendAt := now
	if globalLimiter.nextAllowed.After(sendAt) {
		sendAt = globalLimiter.nextAllowed
	}
	globalLimiter.nextAllowed = sendAt.Add(globalSendInterval)
	globalLimiter.mu.Unlock()

	if wait := sendAt.Sub(now); wait > 0 {
		time.Sleep(wait)
	}
}

func parseFloodWaitError(err error) (int, bool) {
	if err == nil {
		return 0, false
	}
	errMsg := err.Error()
	if !strings.Contains(strings.ToLower(errMsg), "too many requests") {
		return 0, false
	}
	matches := floodWaitRetryRegex.FindStringSubmatch(errMsg)
	if len(matches) < 2 {
		return 0, false
	}
	retryAfter, parseErr := strconv.Atoi(matches[1])
	if parseErr != nil {
		return 0, false
	}
	return retryAfter, true
}

type chatSendState struct {
	nextAllowed    time.Time
	floodWaitUntil time.Time
	tokens         float64
	lastRefill     time.Time
	lastActive     time.Time
}

var mediaRegex = regexp.MustCompile(regexMedia)

var mediaSendLimiter = struct {
	mu    sync.Mutex
	chats map[int64]*chatSendState
}{
	chats: make(map[int64]*chatSendState),
}

var unavailableChats = struct {
	mu    sync.Mutex
	until map[int64]time.Time
}{
	until: make(map[int64]time.Time),
}

var mediaSendLimiterJanitorOnce sync.Once

func getOrCreateChatSendStateLocked(chatID int64, now time.Time) *chatSendState {
	state, exists := mediaSendLimiter.chats[chatID]
	if !exists {
		state = &chatSendState{
			tokens:     groupTokenCapacity,
			lastRefill: now,
			lastActive: now,
		}
		mediaSendLimiter.chats[chatID] = state
	}
	return state
}

func handleFloodWait(chatID int64, retryAfter int) {
	now := time.Now()
	until := now.Add(time.Duration(retryAfter)*time.Second + 2*time.Second)

	mediaSendLimiter.mu.Lock()
	state := getOrCreateChatSendStateLocked(chatID, now)
	if until.After(state.floodWaitUntil) {
		state.floodWaitUntil = until
	}
	state.tokens = 1
	state.lastRefill = state.floodWaitUntil
	state.lastActive = now
	waitUntil := state.floodWaitUntil
	mediaSendLimiter.mu.Unlock()

	slog.Warn("Flood wait received, pausing chat limiter",
		"ChatID", chatID,
		"retry_after", retryAfter,
		"will_wait_until", waitUntil.Round(time.Second))
}

func reserveChatSendSlot(chatID int64, isGroup bool, cost int, now time.Time) (wait, floodWait time.Duration) {
	if cost < 1 {
		cost = 1
	}

	mediaSendLimiter.mu.Lock()
	defer mediaSendLimiter.mu.Unlock()

	state := getOrCreateChatSendStateLocked(chatID, now)
	state.lastActive = now

	sendAt := now
	if state.floodWaitUntil.After(now) {
		floodWait = state.floodWaitUntil.Sub(now)
		sendAt = state.floodWaitUntil
	}
	if state.nextAllowed.After(sendAt) {
		sendAt = state.nextAllowed
	}

	if isGroup {
		if sendAt.After(state.lastRefill) {
			elapsed := sendAt.Sub(state.lastRefill).Seconds()
			state.tokens = min(groupTokenCapacity, state.tokens+elapsed/groupTokenRefill.Seconds())
			state.lastRefill = sendAt
		}
		if state.tokens < 1.0 {
			deficit := 1.0 - state.tokens
			tokenWait := time.Duration(deficit * float64(groupTokenRefill))
			sendAt = sendAt.Add(tokenWait)
			state.tokens = 1.0
			state.lastRefill = sendAt
		}
		state.tokens -= float64(cost)
	}

	state.nextAllowed = sendAt.Add(mediaSendInterval)
	return sendAt.Sub(now), floodWait
}

func waitForMediaSendSlot(chatID int64, isGroup bool, cost int) {
	mediaSendLimiterJanitorOnce.Do(startMediaSendLimiterJanitor)

	wait, floodWait := reserveChatSendSlot(chatID, isGroup, cost, time.Now())
	if floodWait > 0 {
		slog.Info("Chat flood wait active, waiting", "ChatID", chatID, "duration", floodWait.Round(time.Second))
	}
	if wait > 0 {
		time.Sleep(wait)
	}
}

func startMediaSendLimiterJanitor() {
	go func() {
		ticker := time.NewTicker(chatLimiterSweepEvery)
		defer ticker.Stop()

		for range ticker.C {
			now := time.Now()
			cutoff := now.Add(-chatLimiterTTL)

			mediaSendLimiter.mu.Lock()
			for chatID, state := range mediaSendLimiter.chats {
				if state.lastActive.Before(cutoff) && !state.floodWaitUntil.After(now) {
					delete(mediaSendLimiter.chats, chatID)
				}
			}
			mediaSendLimiter.mu.Unlock()

			unavailableChats.mu.Lock()
			for chatID, until := range unavailableChats.until {
				if until.Before(now) {
					delete(unavailableChats.until, chatID)
				}
			}
			unavailableChats.mu.Unlock()

			chatMembership.mu.Lock()
			for chatID, verifiedAt := range chatMembership.verifiedAt {
				if verifiedAt.Before(now.Add(-chatMembershipTTL)) {
					delete(chatMembership.verifiedAt, chatID)
				}
			}
			chatMembership.mu.Unlock()
		}
	}()
}

func markChatUnavailable(chatID int64) {
	unavailableChats.mu.Lock()
	unavailableChats.until[chatID] = time.Now().Add(chatLimiterTTL)
	unavailableChats.mu.Unlock()

	chatMembership.mu.Lock()
	delete(chatMembership.verifiedAt, chatID)
	chatMembership.mu.Unlock()
}

func isChatUnavailable(chatID int64) bool {
	unavailableChats.mu.Lock()
	defer unavailableChats.mu.Unlock()

	until, exists := unavailableChats.until[chatID]
	if !exists {
		return false
	}
	if time.Now().After(until) {
		delete(unavailableChats.until, chatID)
		return false
	}
	return true
}

var chatMembership = struct {
	mu         sync.Mutex
	verifiedAt map[int64]time.Time
}{
	verifiedAt: make(map[int64]time.Time),
}

func chatMembershipVerified(chatID int64) bool {
	chatMembership.mu.Lock()
	defer chatMembership.mu.Unlock()

	verifiedAt, exists := chatMembership.verifiedAt[chatID]
	if !exists || time.Now().After(verifiedAt.Add(chatMembershipTTL)) {
		delete(chatMembership.verifiedAt, chatID)
		return false
	}
	return true
}

func canPostInChat(b *gotgbot.Bot, chat *gotgbot.Chat) bool {
	if b == nil || b.User.Id == 0 || chat == nil || !utils.IsGroupLikeChat(chat.Type) {
		return true
	}
	if isChatUnavailable(chat.Id) {
		return false
	}
	if chatMembershipVerified(chat.Id) {
		return true
	}

	member, err := b.GetChatMember(chat.Id, b.User.Id, nil)
	if err != nil {
		if isChatUnavailableError(err) {
			blockChat(chat.Id, err.Error())
			return false
		}
		return true
	}

	switch status := member.GetStatus(); status {
	case gotgbot.ChatMemberStatusKicked, gotgbot.ChatMemberStatusLeft:
		blockChat(chat.Id, "bot status is "+status)
		return false
	}

	chatMembership.mu.Lock()
	chatMembership.verifiedAt[chat.Id] = time.Now()
	chatMembership.mu.Unlock()
	return true
}

func answerChatUnavailable(b *gotgbot.Bot, ctx *ext.Context, i18n func(string, ...map[string]any) string) {
	if ctx.CallbackQuery == nil {
		return
	}
	_, err := b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
		Text:      i18n("chat-unavailable-alert"),
		ShowAlert: true,
	})
	if err != nil {
		slog.Info("Couldn't answer callback in unavailable chat", "error", err)
	}
}

func blockChat(chatID int64, reason string) {
	markChatUnavailable(chatID)
	slog.Info("Bot can't post in this chat, skipping media processing", "ChatID", chatID, "reason", reason)
}

func clearChatBlock(chatID int64) {
	unavailableChats.mu.Lock()
	delete(unavailableChats.until, chatID)
	unavailableChats.mu.Unlock()

	chatMembership.mu.Lock()
	chatMembership.verifiedAt[chatID] = time.Now()
	chatMembership.mu.Unlock()
}

func myChatMemberHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	update := ctx.MyChatMember
	if update == nil || b.User.Id == 0 {
		return nil
	}
	if update.NewChatMember.GetUser().Id != b.User.Id {
		return nil
	}

	switch status := update.NewChatMember.GetStatus(); status {
	case gotgbot.ChatMemberStatusKicked, gotgbot.ChatMemberStatusLeft:
		blockChat(update.Chat.Id, "bot membership changed to "+status)
	default:
		clearChatBlock(update.Chat.Id)
	}
	return nil
}

type MediaHandler struct {
	Name    string
	Pattern *regexp.Regexp
	Handler func(string, downloader.Options) downloader.PostInfo
}

var mediaHandlers = []MediaHandler{
	{Name: "BlueSky", Pattern: regexp.MustCompile(`bsky.app/`), Handler: bluesky.Handle},
	{Name: "Facebook", Pattern: regexp.MustCompile(`(facebook.com|fb.watch)/`), Handler: facebook.Handle},
	{Name: "Instagram", Pattern: regexp.MustCompile(`instagram.com/`), Handler: instagram.Handle},
	{Name: "Pinterest", Pattern: regexp.MustCompile(`pinterest.com/`), Handler: pinterest.Handle},
	{Name: "Reddit", Pattern: regexp.MustCompile(`reddit.com/`), Handler: reddit.Handle},
	{Name: "Substack", Pattern: regexp.MustCompile(`substack.com/`), Handler: substack.Handle},
	{Name: "Threads", Pattern: regexp.MustCompile(`threads.com/`), Handler: threads.Handle},
	{Name: "TikTok", Pattern: regexp.MustCompile(`tiktok.com/`), Handler: tiktok.Handle},
	{Name: "Twitter/X", Pattern: regexp.MustCompile(`(twitter|x).com/`), Handler: twitter.Handle},
	{Name: "XiaoHongShu", Pattern: regexp.MustCompile(`(xiaohongshu|xhslink|rednote)\.com/`), Handler: xiaohongshu.Handle},
	{Name: "YouTube", Pattern: regexp.MustCompile(`youtube.com/`), Handler: youtube.Handle},
}

func extractURL(text string) (string, bool) {
	match := mediaRegex.FindStringSubmatch(text)
	if len(match) < 1 {
		return "", false
	}
	return match[0], true
}

func processMedia(text string, opts downloader.Options) downloader.PostInfo {
	var postInfo downloader.PostInfo
	for _, handler := range mediaHandlers {
		if handler.Pattern.MatchString(text) {
			postInfo = handler.Handler(text, opts)
			postInfo.Service = handler.Name
			break
		}
	}
	return postInfo
}

func shouldProcessMedia(message *gotgbot.Message) bool {
	if message == nil {
		return false
	}

	if strings.HasPrefix(message.Text, "/dl") || message.Chat.Type == gotgbot.ChatTypePrivate {
		return true
	}

	return getMediasAuto(message.Chat.Id)
}

func isIgnorableMediaSendError(err error) bool {
	if err == nil {
		return false
	}
	errMsg := strings.ToLower(err.Error())
	ignorableErrors := []string{
		"not enough rights to send videos to the chat",
		"not enough rights to send photos to the chat",
		"message to be replied not found",
		"topic_closed",
		"topic_deleted",
	}

	for _, expected := range ignorableErrors {
		if strings.Contains(errMsg, expected) {
			return true
		}
	}

	return false
}

func isChatUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	errMsg := strings.ToLower(err.Error())
	unavailableErrors := []string{
		"bot was kicked",
		"bot is not a member",
		"bot was blocked by the user",
		"chat not found",
		"group chat was deleted",
		"chat_write_forbidden",
		"have no rights to send",
		"user is deactivated",
	}

	for _, expected := range unavailableErrors {
		if strings.Contains(errMsg, expected) {
			return true
		}
	}

	return false
}

func isTransientNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	errMsg := strings.ToLower(err.Error())
	transientPatterns := []string{
		"eof",
		"connection reset",
		"broken pipe",
		"timeout",
		"deadline exceeded",
		"connection refused",
		"unexpected eof",
		"use of closed network connection",
		"bad gateway",
		"service unavailable",
		"gateway timeout",
	}
	for _, pattern := range transientPatterns {
		if strings.Contains(errMsg, pattern) {
			return true
		}
	}
	return false
}

func rewindInputFile(file gotgbot.InputFileOrString) bool {
	if file == nil {
		return true
	}
	fr, ok := file.(*gotgbot.FileReader)
	if !ok || fr == nil || fr.Data == nil {
		return true
	}
	seeker, ok := fr.Data.(io.Seeker)
	if !ok {
		return false
	}
	_, err := seeker.Seek(0, io.SeekStart)
	return err == nil
}

func rewindMedia(media gotgbot.InputMedia) bool {
	switch v := media.(type) {
	case *gotgbot.InputMediaPhoto:
		if v == nil {
			return true
		}
		return rewindInputFile(v.Media)
	case *gotgbot.InputMediaVideo:
		if v == nil {
			return true
		}
		mediaOK := rewindInputFile(v.Media)
		thumbOK := rewindInputFile(v.Thumbnail)
		return mediaOK && thumbOK
	case *gotgbot.InputMediaAnimation:
		if v == nil {
			return true
		}
		mediaOK := rewindInputFile(v.Media)
		thumbOK := rewindInputFile(v.Thumbnail)
		return mediaOK && thumbOK
	case *gotgbot.InputMediaDocument:
		if v == nil {
			return true
		}
		mediaOK := rewindInputFile(v.Media)
		thumbOK := rewindInputFile(v.Thumbnail)
		return mediaOK && thumbOK
	case *gotgbot.InputMediaAudio:
		if v == nil {
			return true
		}
		mediaOK := rewindInputFile(v.Media)
		thumbOK := rewindInputFile(v.Thumbnail)
		return mediaOK && thumbOK
	default:
		return true
	}
}

func rewindMediaBatch(medias []gotgbot.InputMedia) bool {
	ok := true
	for _, m := range medias {
		if !rewindMedia(m) {
			ok = false
		}
	}
	return ok
}

var failedAlbumItem = regexp.MustCompile(`failed to send message #(\d+)`)

func normalizeMediaPhoto(media gotgbot.InputMedia, force bool) bool {
	photo, ok := media.(*gotgbot.InputMediaPhoto)
	if !ok || photo == nil {
		return false
	}

	fileReader, ok := photo.Media.(*gotgbot.FileReader)
	if !ok || fileReader == nil {
		return false
	}
	reader, ok := fileReader.Data.(io.ReadSeeker)
	if !ok {
		return false
	}

	data, err := utils.NormalizeTelegramPhoto(reader, force)
	if err != nil {
		slog.Info("Couldn't normalize photo for Telegram", "error", err)
		return false
	}
	if len(data) == 0 {
		return false
	}
	photo.Media = downloader.InputFileFromBytes("photo.jpg", data)
	return true
}

func repairRejectedPhotos(medias []gotgbot.InputMedia, err error) bool {
	message := strings.ToLower(err.Error())
	if !strings.Contains(message, "image_process_failed") && !strings.Contains(message, "photo_invalid_dimensions") &&
		!strings.Contains(message, "too big for a photo") && !strings.Contains(message, "photo_too_big") {
		return false
	}
	if match := failedAlbumItem.FindStringSubmatch(message); match != nil {
		index, _ := strconv.Atoi(match[1])
		if index > 0 && index <= len(medias) {
			return normalizeMediaPhoto(medias[index-1], true)
		}
	}
	changed := false
	for _, media := range medias {
		if normalizeMediaPhoto(media, true) {
			changed = true
		}
	}
	return changed
}

func prepareCaption(postInfo *downloader.PostInfo, url string, i18n func(string, ...map[string]any) string) bool {
	if len(postInfo.Medias) == 0 {
		return false
	}

	postInfo.Caption = utils.SanitizeTelegramHTML(postInfo.Caption)
	postInfo.Caption = downloader.TruncateUTF8Caption(postInfo.Caption,
		url, i18n("open-link", map[string]any{"service": postInfo.Service}), len(postInfo.Medias),
	)
	return true
}

func noMediaMessage(ctx *ext.Context, postInfo downloader.PostInfo) string {
	i18n := localization.Get(ctx)
	if postInfo.Unavailable {
		switch strings.ToLower(strings.TrimSpace(postInfo.UnavailableReason)) {
		case "geoblocked":
			return i18n("media-unavailable-geoblocked")
		case "disk-space":
			return i18n("media-storage-full")
		case "age-restricted":
			return i18n("media-unavailable-age-restricted")
		}
		return i18n("media-unavailable")
	}
	return i18n("no-media-found")
}

func noMediaSupportKeyboard(i18n func(string, ...map[string]any) string) gotgbot.InlineKeyboardMarkup {
	return gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{
		Text: i18n("problem-report-button"),
		Url:  utils.SupportGroupURL,
	}}}}
}

func setMediaCaption(media gotgbot.InputMedia, caption string) {
	switch v := media.(type) {
	case *gotgbot.InputMediaPhoto:
		v.Caption = caption
		v.ParseMode = gotgbot.ParseModeHTML
	case *gotgbot.InputMediaVideo:
		v.Caption = caption
		v.ParseMode = gotgbot.ParseModeHTML
	}
}

func openLinkKeyboard(text, url string) gotgbot.InlineKeyboardMarkup {
	return gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{Text: text, Url: url}}}}
}
func sendSingleMedia(
	b *gotgbot.Bot,
	ctx *ext.Context,
	media gotgbot.InputMedia,
	url string,
	buttonText string,
) (*gotgbot.Message, error) {
	if ctx.EffectiveMessage == nil {
		return nil, fmt.Errorf("missing effective message")
	}
	keyboard := openLinkKeyboard(buttonText, url)
	replyParams := &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}
	switch v := media.(type) {
	case *gotgbot.InputMediaPhoto:
		return b.SendPhotoWithContext(context.Background(), ctx.EffectiveMessage.Chat.Id, v.Media, &gotgbot.SendPhotoOpts{
			Caption:               v.Caption,
			ParseMode:             v.ParseMode,
			ShowCaptionAboveMedia: v.ShowCaptionAboveMedia,
			ReplyParameters:       replyParams,
			ReplyMarkup:           &keyboard,
		})
	case *gotgbot.InputMediaVideo:
		return b.SendVideoWithContext(context.Background(), ctx.EffectiveMessage.Chat.Id, v.Media, &gotgbot.SendVideoOpts{
			Caption:               v.Caption,
			ParseMode:             v.ParseMode,
			ShowCaptionAboveMedia: v.ShowCaptionAboveMedia,
			Width:                 v.Width,
			Height:                v.Height,
			Duration:              v.Duration,
			SupportsStreaming:     v.SupportsStreaming,
			Thumbnail:             v.Thumbnail,
			ReplyParameters:       replyParams,
			ReplyMarkup:           &keyboard,
		})
	default:
		return nil, fmt.Errorf("unsupported media type: %T", media)
	}
}

func isCachedInputFile(file gotgbot.InputFileOrString) bool {
	if file == nil {
		return false
	}
	if fr, ok := file.(*gotgbot.FileReader); ok {
		return fr.Data == nil
	}
	return true
}

func isCachedMediaBatch(medias []gotgbot.InputMedia) bool {
	if len(medias) == 0 {
		return false
	}
	for _, m := range medias {
		switch v := m.(type) {
		case *gotgbot.InputMediaPhoto:
			if !isCachedInputFile(v.Media) {
				return false
			}
		case *gotgbot.InputMediaVideo:
			if !isCachedInputFile(v.Media) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func isCachedRichMedia(medias []gotgbot.InputRichMessageMedia) bool {
	if len(medias) == 0 {
		return true
	}
	for _, item := range medias {
		switch v := item.Media.(type) {
		case *gotgbot.InputMediaPhoto:
			if !isCachedInputFile(v.Media) {
				return false
			}
		case *gotgbot.InputMediaVideo:
			if !isCachedInputFile(v.Media) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func sendMediaBatch(
	b *gotgbot.Bot,
	ctx *ext.Context,
	postInfo downloader.PostInfo,
	url string,
	i18n func(string, ...map[string]any) string,
	showChatAction bool,
) ([]gotgbot.Message, error) {
	if ctx.EffectiveMessage == nil {
		return nil, fmt.Errorf("missing effective message")
	}
	waitForMediaSendSlot(ctx.EffectiveMessage.Chat.Id, utils.IsGroupLikeChat(ctx.EffectiveMessage.Chat.Type), len(postInfo.Medias))
	waitForGlobalSlot()
	if showChatAction {
		if _, err := b.SendChatActionWithContext(context.Background(), ctx.EffectiveMessage.Chat.Id, chatActionUploadDoc, nil); err != nil {
			slog.Debug("failed to send chat action", "error", err)
		}
	}
	setMediaCaption(postInfo.Medias[0], postInfo.Caption)
	if len(postInfo.Medias) == 1 {
		buttonText := i18n("open-link", map[string]any{"service": postInfo.Service})
		wrote, err := sendSingleMedia(b, ctx, postInfo.Medias[0], url, buttonText)
		if err != nil {
			return nil, err
		}
		if wrote == nil {
			return nil, errors.New("missing sent media message")
		}
		return []gotgbot.Message{*wrote}, nil
	}
	normalizeShowCaptionAboveMedia(postInfo.Medias)
	return b.SendMediaGroupWithContext(context.Background(), ctx.EffectiveMessage.Chat.Id, postInfo.Medias, &gotgbot.SendMediaGroupOpts{
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
	})
}

type richMessageWithAttach struct {
	gotgbot.InputRichMessage
}

func (v richMessageWithAttach) Attach(mediaName string, w *multipart.Writer) error {
	for idx, m := range v.Media {
		if m.Media == nil {
			continue
		}
		if err := m.Media.Attach(fmt.Sprintf("%s_%d", mediaName, idx), w); err != nil {
			return fmt.Errorf("failed to attach rich message media: %w", err)
		}
	}
	return nil
}

func sendAsArticle(
	b *gotgbot.Bot,
	ctx *ext.Context,
	postInfo downloader.PostInfo,
	url string,
	i18n func(string, ...map[string]any) string,
) ([]gotgbot.Message, error) {
	if ctx.EffectiveMessage == nil {
		return nil, fmt.Errorf("missing effective message")
	}
	chatID := ctx.EffectiveMessage.Chat.Id

	articleHTML := truncateArticleHTML(postInfo.Article.HTML)
	mediaList := postInfo.Article.Media

	const maxRichMessageMedia = 50
	if len(mediaList) > maxRichMessageMedia {
		return nil, fmt.Errorf("too many media for rich message: %d", len(mediaList))
	}

	buttonText := i18n("open-link", map[string]any{"service": postInfo.Service})
	keyboard := openLinkKeyboard(buttonText, url)

	waitForMediaSendSlot(chatID, utils.IsGroupLikeChat(ctx.EffectiveMessage.Chat.Type), 1)
	waitForGlobalSlot()

	if !isCachedRichMedia(mediaList) {
		if _, err := b.SendChatActionWithContext(context.Background(), chatID, chatActionUploadDoc, nil); err != nil {
			slog.Debug("failed to send chat action", "error", err)
		}
	}

	raw, err := b.RequestWithContext(context.Background(), "sendRichMessage", map[string]any{
		"chat_id": chatID,
		"rich_message": richMessageWithAttach{InputRichMessage: gotgbot.InputRichMessage{
			Html:  articleHTML,
			Media: mediaList,
		}},
		"reply_parameters": &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		"reply_markup":     &keyboard,
	}, nil)
	if err != nil {
		return nil, err
	}
	var msg gotgbot.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, err
	}
	return []gotgbot.Message{msg}, nil
}

const maxArticleRunes = 32768

func truncateArticleHTML(s string) string {
	if utf8.RuneCountInString(s) <= maxArticleRunes {
		return s
	}
	runes := []rune(s)
	truncated := string(runes[:maxArticleRunes])
	if i := strings.LastIndex(truncated, "<"); i >= 0 {
		if strings.IndexByte(truncated[i:], '>') < 0 {
			truncated = truncated[:i]
		}
	}
	return truncated
}

func normalizeShowCaptionAboveMedia(medias []gotgbot.InputMedia) {
	if len(medias) <= 1 {
		return
	}
	var target *bool
	for _, m := range medias {
		switch v := m.(type) {
		case *gotgbot.InputMediaPhoto:
			if target == nil {
				b := v.ShowCaptionAboveMedia
				target = &b
			}
			v.ShowCaptionAboveMedia = *target
		case *gotgbot.InputMediaVideo:
			if target == nil {
				b := v.ShowCaptionAboveMedia
				target = &b
			}
			v.ShowCaptionAboveMedia = *target
		}
	}
}

type downloadFlight struct {
	done   chan struct{}
	result downloadResult
}

type downloadResult struct {
	postInfo downloader.PostInfo
	noMedia  bool
	retry    bool
}

var (
	inFlightMu        sync.Mutex
	inFlightDownloads = map[string]*downloadFlight{}
)

const downloadWaitTimeout = 2 * time.Minute

func acquireDownload(url string) (leader bool, flight *downloadFlight) {
	inFlightMu.Lock()
	defer inFlightMu.Unlock()
	if f, ok := inFlightDownloads[url]; ok {
		return false, f
	}
	f := &downloadFlight{done: make(chan struct{})}
	inFlightDownloads[url] = f
	return true, f
}

func completeDownload(url string, f *downloadFlight, result downloadResult) {
	f.result = result
	inFlightMu.Lock()
	delete(inFlightDownloads, url)
	inFlightMu.Unlock()
	close(f.done)
}

func mediaDownloadHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil || !shouldProcessMedia(ctx.EffectiveMessage) {
		return nil
	}
	if !canPostInChat(b, &ctx.EffectiveMessage.Chat) {
		return nil
	}
	i18n := localization.Get(ctx)
	url, found := extractURL(ctx.EffectiveMessage.Text)
	if !found {
		sendMessageWithEphemeralFallback(b, ctx.EffectiveMessage.Chat.Id, i18n("no-link-provided"), &gotgbot.SendMessageOpts{
			ParseMode:                  gotgbot.ParseModeHTML,
			ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
			EphemeralMessageParameters: ephemeralParams(ctx),
		})
		return nil
	}

	leader, flight := acquireDownload(url)
	if leader {
		completeDownload(url, flight, downloadAndSend(b, ctx, url, i18n))
		return nil
	}

	select {
	case <-flight.done:
	case <-time.After(downloadWaitTimeout):
		downloadAndSend(b, ctx, url, i18n)
		return nil
	}

	result := flight.result
	if result.retry {
		downloadAndSend(b, ctx, url, i18n)
		return nil
	}
	if result.noMedia {
		handleNoMediaNotice(b, ctx, result.postInfo, i18n)
		return nil
	}
	cached, err := downloader.GetMediaCache(result.postInfo.ID)
	if err != nil {
		downloadAndSend(b, ctx, url, i18n)
		return nil
	}
	if len(cached.Medias) > 0 {
		if !prepareCaption(&cached, url, i18n) {
			return nil
		}
	}
	sendMedia(b, ctx, cached, url, i18n)
	return nil
}

func downloadAndSend(b *gotgbot.Bot, ctx *ext.Context, url string, i18n func(string, ...map[string]any) string) downloadResult {
	if ctx.EffectiveMessage != nil && !canPostInChat(b, &ctx.EffectiveMessage.Chat) {
		return downloadResult{}
	}

	postInfo := processMedia(url, downloader.Options{BotPremium: b.User.IsPremium})
	defer func() {
		if postInfo.Cleanup != nil {
			postInfo.Cleanup()
		}
	}()

	if len(postInfo.Medias) == 0 && postInfo.Article == nil {
		handleNoMediaNotice(b, ctx, postInfo, i18n)
		return downloadResult{postInfo: postInfo, noMedia: true}
	}

	if len(postInfo.Medias) > 0 {
		if !prepareCaption(&postInfo, url, i18n) {
			return downloadResult{postInfo: postInfo, noMedia: true}
		}
	}

	allSent, complete := sendMedia(b, ctx, postInfo, url, i18n)
	if !complete {
		return downloadResult{retry: true}
	}

	cacheSkipped := false
	if err := downloader.SetMediaCache(allSent, postInfo); err != nil {
		if errors.Is(err, downloader.ErrNoCacheableMedia) {
			cacheSkipped = true
		} else {
			slog.Error("Couldn't set media cache", "error", err)
		}
	}

	cached, err := downloader.GetMediaCache(postInfo.ID)
	if err != nil {
		if cacheSkipped {
			slog.Info("downloadAndSend: cache unavailable after send, waiters will re-download",
				"postID", postInfo.ID, "error", err)
		} else {
			slog.Warn("downloadAndSend: cache unavailable after send, waiters will re-download",
				"postID", postInfo.ID, "error", err)
		}
		return downloadResult{retry: true}
	}
	return downloadResult{postInfo: cached}
}

func deleteLinkMessageIfEnabled(b *gotgbot.Bot, chat gotgbot.Chat, messageID int64) {
	if messageID <= 0 || !utils.IsGroupLikeChat(chat.Type) || !getMediasDeleteLink(chat.Id) {
		return
	}
	if _, err := b.DeleteMessageWithContext(context.Background(), chat.Id, messageID, nil); err != nil {
		slog.Debug("Couldn't delete link message", "ChatID", chat.Id, "MessageID", messageID, "Error", err.Error())
	}
}

func sendMedia(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, url string, i18n func(string, ...map[string]any) string) ([]gotgbot.Message, bool) {
	msg := ctx.EffectiveMessage
	if msg == nil {
		return nil, false
	}
	var sent []gotgbot.Message
	expected := len(postInfo.Medias)
	if msg.Chat.Type != gotgbot.ChatTypePrivate && !getMediasCaption(msg.Chat.Id) {
		text := i18n("open-link", map[string]any{"service": postInfo.Service})
		postInfo.Caption = fmt.Sprintf("<a href='%s'>🔗 %s</a>", html.EscapeString(url), html.EscapeString(text))
	} else if postInfo.Article != nil {
		article, err := sendAsArticle(b, ctx, postInfo, url, i18n)
		if err != nil {
			slog.Warn("Couldn't send media as article, falling back to traditional send", "postUrl", url, "error", err)
		} else {
			sent = article
			expected = 1
		}
	}

	if sent == nil {
		sent = sendMediaBatches(b, ctx, postInfo, url, i18n)
	}
	complete := !postInfo.Incomplete && expected > 0 && len(sent) == expected
	if complete {
		deleteLinkMessageIfEnabled(b, msg.Chat, msg.MessageId)
	}
	return sent, complete
}

func sendMediaBatches(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, url string, i18n func(string, ...map[string]any) string) []gotgbot.Message {
	const maxSendRetries = 3
	var allSent []gotgbot.Message
	for i := 0; i < len(postInfo.Medias); i += 10 {
		end := min(i+10, len(postInfo.Medias))
		batch := postInfo
		batch.Medias = make([]gotgbot.InputMedia, end-i)
		for j, media := range postInfo.Medias[i:end] {
			if photo, ok := media.(*gotgbot.InputMediaPhoto); ok && photo != nil {
				local := *photo
				normalizeMediaPhoto(&local, false)
				media = &local
			}
			batch.Medias[j] = media
		}
		if i > 0 {
			batch.Caption = ""
		}

		rewindMediaBatch(batch.Medias)

		var sent []gotgbot.Message
		var err error
		cachedBatch := isCachedMediaBatch(batch.Medias)
		repairedPhotos := false
		for attempt := 0; attempt <= maxSendRetries; attempt++ {
			sent, err = sendMediaBatch(b, ctx, batch, url, i18n, attempt == 0 && !cachedBatch)
			if err == nil {
				break
			}
			if len(sent) > 0 {
				break
			}
			if retryAfter, isFlood := parseFloodWaitError(err); isFlood {
				handleFloodWait(ctx.EffectiveMessage.Chat.Id, retryAfter)
				if attempt < maxSendRetries && rewindMediaBatch(batch.Medias) {
					continue
				}
				break
			}
			if isTransientNetworkError(err) && attempt < maxSendRetries {
				if !rewindMediaBatch(batch.Medias) {
					break
				}
				backoff := time.Duration(1<<attempt) * time.Second
				slog.Info("Transient network error, retrying",
					"postUrl", url, "error", err, "attempt", attempt+1, "backoff", backoff)
				if !sleepRetryOrShutdown(backoff) {
					break
				}
				continue
			}
			if !repairedPhotos && attempt < maxSendRetries && repairRejectedPhotos(batch.Medias, err) {
				repairedPhotos = true
				if !rewindMediaBatch(batch.Medias) {
					break
				}
				slog.Info("Retrying with re-encoded photos", "postUrl", url, "error", err)
				continue
			}
			break
		}

		if err != nil {
			if isChatUnavailableError(err) {
				blockChat(ctx.EffectiveMessage.Chat.Id, err.Error())
				return allSent
			}
			if isIgnorableMediaSendError(err) {
				continue
			}
			slog.Error("Couldn't send media batch", "ChatID", ctx.EffectiveMessage.Chat.Id, "postUrl", url, "error", err.Error(), "batch", i/10+1)
			continue
		}
		allSent = append(allSent, sent...)
	}
	return allSent
}

func sleepRetryOrShutdown(d time.Duration) bool {
	ctx := downloader.ShutdownContext()
	if ctx.Err() != nil {
		return false
	}
	if ctx.Done() == nil {
		sleepFunc(d)
		return true
	}
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		if !timer.Stop() {
			<-timer.C
		}
		return false
	case <-timer.C:
		return true
	}
}

func ephemeralParams(ctx *ext.Context) *gotgbot.EphemeralMessageParameters {
	if !utils.IsGroupLikeChat(ctx.EffectiveMessage.Chat.Type) || ctx.EffectiveMessage.From == nil {
		return nil
	}
	return &gotgbot.EphemeralMessageParameters{ReceiverUserId: ctx.EffectiveMessage.From.Id}
}

func sendMessageWithEphemeralFallback(b *gotgbot.Bot, chatID int64, text string, opts *gotgbot.SendMessageOpts) {
	if _, err := b.SendMessageWithContext(context.Background(), chatID, text, opts); err != nil && opts.EphemeralMessageParameters != nil {
		slog.Warn("Couldn't send ephemeral message, falling back to a regular one", "ChatID", chatID, "Error", err.Error())
		opts.EphemeralMessageParameters = nil
		_, _ = b.SendMessageWithContext(context.Background(), chatID, text, opts)
	}
}

func sendRichMessageWithEphemeralFallback(b *gotgbot.Bot, chatID int64, richMessage gotgbot.InputRichMessage, opts *gotgbot.SendRichMessageOpts) {
	if _, err := b.SendRichMessageWithContext(context.Background(), chatID, richMessage, opts); err != nil && opts.EphemeralMessageParameters != nil {
		slog.Warn("Couldn't send ephemeral message, falling back to a regular one", "ChatID", chatID, "Error", err.Error())
		opts.EphemeralMessageParameters = nil
		_, _ = b.SendRichMessageWithContext(context.Background(), chatID, richMessage, opts)
	}
}

func handleNoMediaNotice(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, i18n func(string, ...map[string]any) string) {
	chatID := ctx.EffectiveMessage.Chat.Id
	chatType := ctx.EffectiveMessage.Chat.Type

	if postInfo.NoMedia {
		if postInfo.FileTooLarge {
			var text string
			if postInfo.FileTooLargeSize > 0 {
				text = i18n("video-too-large-with-size", map[string]any{"size": utils.FormatBytes(postInfo.FileTooLargeSize)})
			} else {
				text = i18n("video-too-large")
			}
			html := utils.RichHTML(text)

			var requestedUserID int64
			if ctx.EffectiveMessage.From != nil {
				requestedUserID = ctx.EffectiveMessage.From.Id
			}
			canOfferButtons := postInfo.ID != "" && requestedUserID != 0

			bigSectionShown := false
			if canOfferButtons && postInfo.FileTooLargeSize > 0 && postInfo.FileTooLargeSize <= downloader.MaxBigVideoSize {
				status := referral.GetBigVideoStatus(requestedUserID)
				switch {
				case status.CanDownload():
					html += "\n<hr/>\n" + utils.RichHTML(i18n("video-too-large-full-quality", map[string]any{
						"size":         utils.FormatBytes(postInfo.FileTooLargeSize),
						"daily":        status.DailyRemaining,
						"daily-quota":  referral.BigVideoDailyQuota,
						"weekly":       status.WeeklyRemaining,
						"weekly-quota": referral.BigVideoWeeklyQuota,
					}))
					callbackData := fmt.Sprintf("_bvid|%s|%d|%d", postInfo.ID, ctx.EffectiveMessage.MessageId, requestedUserID)
					html += "\n" + utils.RichMessageButtonRow(utils.RichMessageButton(i18n("full-quality-download-button",
						map[string]any{"size": utils.FormatBytes(postInfo.FileTooLargeSize)}), "primary", "callback_data", "data", callbackData))
				case status.Unlocked():
					html += "\n<hr/>\n" + utils.RichHTML(i18n("video-too-large-full-quota", map[string]any{
						"daily-quota":  referral.BigVideoDailyQuota,
						"weekly-quota": referral.BigVideoWeeklyQuota,
					}))
				default:
					html += "\n<hr/>\n" + utils.RichHTML(i18n("video-too-large-full-locked",
						map[string]any{"required": referral.RequiredReferrals}))
					html += "\n" + utils.RichMessageButtonRow(utils.RichMessageButton(i18n("referral-unlock-button", map[string]any{
						"count":    status.Referrals,
						"required": referral.RequiredReferrals,
					}), "primary", "callback_data", "data", "_refpnl"))
				}
				html += "\n" + utils.RichMessageButtonRow(utils.RichMessageButton(i18n("donation-button"), "success", "url", "url", fmt.Sprintf("https://t.me/%s?start=donate", b.User.Username)))
				bigSectionShown = true
			}

			if postInfo.FileTooLargeAlternativeSize > 0 {
				html += "\n<hr/>\n" + utils.RichHTML(i18n("video-too-large-alternative",
					map[string]any{"size": utils.FormatBytes(postInfo.FileTooLargeAlternativeSize)}))
				if canOfferButtons {
					callbackData := fmt.Sprintf("_qvid|%s|%d|%d", postInfo.ID, ctx.EffectiveMessage.MessageId, requestedUserID)
					html += "\n" + utils.RichMessageButtonRow(utils.RichMessageButton(i18n("download-small-variant-button"), "primary", "callback_data", "data", callbackData))
				}
			}

			if !bigSectionShown {
				html += "\n" + utils.RichMessageButtonRow(utils.RichMessageButton(i18n("donation-button"), "success", "url", "url", fmt.Sprintf("https://t.me/%s?start=donate", b.User.Username)))
			}

			sendRichMessageWithEphemeralFallback(b, chatID, gotgbot.InputRichMessage{Html: html}, &gotgbot.SendRichMessageOpts{
				ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
				EphemeralMessageParameters: ephemeralParams(ctx),
			})
			return
		}
		if postInfo.Unavailable {
			if utils.IsGroupLikeChat(chatType) && postInfo.UnavailableReason == "" && !getMediasErrors(chatID) {
				return
			}
			sendNoMediaNotice(b, ctx, postInfo, i18n)
		}
		return
	}

	if utils.IsGroupLikeChat(chatType) && !getMediasErrors(chatID) {
		return
	}
	sendNoMediaNotice(b, ctx, postInfo, i18n)
}

func sendNoMediaNotice(b *gotgbot.Bot, ctx *ext.Context, postInfo downloader.PostInfo, i18n func(string, ...map[string]any) string) {
	opts := &gotgbot.SendMessageOpts{
		ParseMode:                  gotgbot.ParseModeHTML,
		ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		EphemeralMessageParameters: ephemeralParams(ctx),
	}
	if !isAgeRestricted(postInfo) {
		opts.ReplyMarkup = noMediaSupportKeyboard(i18n)
	}
	sendMessageWithEphemeralFallback(b, ctx.EffectiveMessage.Chat.Id, noMediaMessage(ctx, postInfo), opts)
}

func isAgeRestricted(postInfo downloader.PostInfo) bool {
	return postInfo.Unavailable && strings.EqualFold(strings.TrimSpace(postInfo.UnavailableReason), "age-restricted")
}

func mediasInlineQuery(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.InlineQuery == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	var results []gotgbot.InlineQueryResult
	query := ctx.InlineQuery.Query
	if mediaRegex.MatchString(query) {
		results = []gotgbot.InlineQueryResult{gotgbot.InlineQueryResultArticle{
			Id:          "media",
			Title:       i18n("click-to-download-media"),
			Description: "Link: " + query,
			InputMessageContent: gotgbot.InputTextMessageContent{
				MessageText: "Baixando...",
				ParseMode:   gotgbot.ParseModeHTML,
			},
			ReplyMarkup: &gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{Text: "⏳", CallbackData: "NONE"}}}},
		}}
	} else {
		results = []gotgbot.InlineQueryResult{gotgbot.InlineQueryResultArticle{
			Id:          "unsupported-link",
			Title:       i18n("unsupported-link-title"),
			Description: i18n("unsupported-link-description"),
			InputMessageContent: gotgbot.InputTextMessageContent{
				MessageText: i18n("unsupported-link"),
				ParseMode:   gotgbot.ParseModeHTML,
			},
			ReplyMarkup: &gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{{Text: "❌", CallbackData: "NONE"}}}},
		}}
	}
	cacheTime := int64(0)
	_, _ = b.AnswerInlineQueryWithContext(context.Background(), ctx.InlineQuery.Id, results, &gotgbot.AnswerInlineQueryOpts{CacheTime: &cacheTime})
	return nil
}

func MediasInline(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.ChosenInlineResult == nil {
		return nil
	}
	i18n := localization.Get(ctx)
	inlineResult := ctx.ChosenInlineResult
	postInfo := processMedia(inlineResult.Query, downloader.Options{BotPremium: b.User.IsPremium})
	defer func() {
		if postInfo.Cleanup != nil {
			postInfo.Cleanup()
		}
	}()
	if len(postInfo.Medias) == 0 {
		if postInfo.NoMedia {
			return nil
		}
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
			Text:            noMediaMessage(ctx, postInfo),
			InlineMessageId: inlineResult.InlineMessageId,
			ParseMode:       gotgbot.ParseModeHTML,
			ReplyMarkup:     noMediaSupportKeyboard(i18n),
		})
		return nil
	}
	captionMultiple := ""
	if len(postInfo.Medias) > 1 {
		captionMultiple = "\n\n" + i18n("media-multiple-items", map[string]any{"count": len(postInfo.Medias)})
	}
	postInfo.Caption = utils.SanitizeTelegramHTML(postInfo.Caption)
	available := maxSizeCaption - utf8.RuneCountInString(captionMultiple)
	if utf8.RuneCountInString(postInfo.Caption) > available {
		if truncate := available - 3; truncate > 0 {
			postInfo.Caption = string([]rune(postInfo.Caption)[:truncate]) + "..."
		}
	}
	postInfo.Caption += captionMultiple

	uploaded, err := uploadMediaToLogChannel(context.Background(), b, postInfo.Medias[0], postInfo.InvertMedia)
	if err != nil {
		errorID := utils.NewUserErrorID(inlineResult.From.Id)
		utils.LogErrorWithID("Failed to upload media to log channel", errorID, err, "query", inlineResult.Query)
		sendInlineError(ctx, b, inlineResult.InlineMessageId, i18n, errorID)
		return nil
	}
	_, _ = b.DeleteMessageWithContext(context.Background(), uploaded.Chat.Id, uploaded.MessageId, nil)
	var media gotgbot.InputMedia
	buttonText := i18n("open-link", map[string]any{"service": postInfo.Service})
	if uploaded.Photo != nil {
		media = &gotgbot.InputMediaPhoto{
			Media:                 gotgbot.InputFileByID(uploaded.Photo[0].FileId),
			Caption:               postInfo.Caption,
			ParseMode:             gotgbot.ParseModeHTML,
			ShowCaptionAboveMedia: postInfo.InvertMedia,
		}
	} else if uploaded.Video != nil {
		media = &gotgbot.InputMediaVideo{
			Media:                 gotgbot.InputFileByID(uploaded.Video.FileId),
			Caption:               postInfo.Caption,
			ParseMode:             gotgbot.ParseModeHTML,
			ShowCaptionAboveMedia: postInfo.InvertMedia,
			SupportsStreaming:     true,
		}
	}
	if media == nil {
		errorID := utils.NewUserErrorID(inlineResult.From.Id)
		utils.LogErrorWithID("Unable to determine inline media type", errorID, nil, "query", inlineResult.Query)
		sendInlineError(ctx, b, inlineResult.InlineMessageId, i18n, errorID)
		return nil
	}
	_, _, err = b.EditMessageMediaWithContext(context.Background(), media, &gotgbot.EditMessageMediaOpts{
		InlineMessageId: inlineResult.InlineMessageId,
		ReplyMarkup:     openLinkKeyboard(buttonText, inlineResult.Query),
	})
	if err != nil {
		errorID := utils.NewUserErrorID(inlineResult.From.Id)
		utils.LogErrorWithID("Failed to edit inline message media", errorID, err, "query", inlineResult.Query)
		sendInlineError(ctx, b, inlineResult.InlineMessageId, i18n, errorID)
	}
	return nil
}

func uploadMediaToLogChannel(ctx context.Context, b *gotgbot.Bot, media gotgbot.InputMedia, invert bool) (*gotgbot.Message, error) {
	normalizeMediaPhoto(media, false)
	rewindMedia(media)
	waitForMediaSendSlot(config.LogChannelID, true, 1)
	waitForGlobalSlot()
	switch v := media.(type) {
	case *gotgbot.InputMediaPhoto:
		return b.SendPhotoWithContext(ctx, config.LogChannelID, v.Media, &gotgbot.SendPhotoOpts{ShowCaptionAboveMedia: invert})
	case *gotgbot.InputMediaVideo:
		return b.SendVideoWithContext(ctx, config.LogChannelID, v.Media, &gotgbot.SendVideoOpts{
			SupportsStreaming:     v.SupportsStreaming,
			Thumbnail:             v.Thumbnail,
			ShowCaptionAboveMedia: invert,
		})
	default:
		return nil, fmt.Errorf("unsupported media type: %T", media)
	}
}

func sendInlineError(ctx *ext.Context, b *gotgbot.Bot, inlineID string, i18n func(string, ...map[string]any) string, errorID string) {
	_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
		Text:            utils.BuildErrorReportMessage(i18n, "media-error-summary", errorID),
		InlineMessageId: inlineID,
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyMarkup:     utils.ErrorReportKeyboard(i18n),
	})
}

func youtubeDownloadHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil {
		return nil
	}
	if !canPostInChat(b, &ctx.EffectiveMessage.Chat) {
		return nil
	}
	i18n := localization.Get(ctx)
	var videoURL string
	if ctx.EffectiveMessage.ReplyToMessage != nil && ctx.EffectiveMessage.ReplyToMessage.Text != "" {
		videoURL = ctx.EffectiveMessage.ReplyToMessage.Text
	} else if fields := strings.Fields(ctx.EffectiveMessage.Text); len(fields) > 1 {
		videoURL = fields[1]
	} else {
		sendMessageWithEphemeralFallback(b, ctx.EffectiveMessage.Chat.Id, i18n("youtube-no-url"), &gotgbot.SendMessageOpts{
			ParseMode:                  gotgbot.ParseModeHTML,
			ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
			EphemeralMessageParameters: ephemeralParams(ctx),
		})
		return nil
	}
	video, _, err := youtube.GetVideo(videoURL)
	if err != nil || video == nil || video.Formats == nil {
		msgKey := "youtube-invalid-url"
		if youtube.IsAgeRestrictedError(err) {
			msgKey = "media-unavailable-age-restricted"
		} else if youtube.IsGeoBlockedError(err) {
			msgKey = "media-unavailable-geoblocked"
		} else if youtube.IsUnavailableError(err) {
			msgKey = "media-unavailable"
		}
		sendMessageWithEphemeralFallback(b, ctx.EffectiveMessage.Chat.Id, i18n(msgKey), &gotgbot.SendMessageOpts{
			ParseMode:                  gotgbot.ParseModeHTML,
			ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
			EphemeralMessageParameters: ephemeralParams(ctx),
		})
		return nil
	}
	videoStream := youtube.GetBestQualityVideoStream(video.Formats.Type("video/mp4"))
	audioStream, audioErr := youtube.GetAudioFormat(video)
	if videoStream.ItagNo == 0 || audioErr != nil {
		sendMessageWithEphemeralFallback(b, ctx.EffectiveMessage.Chat.Id, i18n("youtube-invalid-url"), &gotgbot.SendMessageOpts{
			ParseMode:                  gotgbot.ParseModeHTML,
			ReplyParameters:            &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
			EphemeralMessageParameters: ephemeralParams(ctx),
		})
		return nil
	}
	text := i18n("youtube-video-info", map[string]any{
		"title":     video.Title,
		"author":    video.Author,
		"audioSize": fmt.Sprintf("%.2f", float64(audioStream.ContentLength)/(1024*1024)),
		"videoSize": fmt.Sprintf("%.2f", float64(videoStream.ContentLength+audioStream.ContentLength)/(1024*1024)),
		"duration":  video.Duration.String(),
	})
	keyboard := &gotgbot.InlineKeyboardMarkup{InlineKeyboard: [][]gotgbot.InlineKeyboardButton{{
		{Text: i18n("youtube-download-audio-button"), CallbackData: fmt.Sprintf("_aud|%s|%d|%d|%d|%d", video.ID, audioStream.ItagNo, audioStream.ContentLength, ctx.EffectiveMessage.MessageId, ctx.EffectiveMessage.From.Id)},
		{Text: i18n("youtube-download-video-button"), CallbackData: fmt.Sprintf("_vid|%s|%d|%d|%d|%d", video.ID, videoStream.ItagNo, videoStream.ContentLength+audioStream.ContentLength, ctx.EffectiveMessage.MessageId, ctx.EffectiveMessage.From.Id)},
	}}}
	_, _ = b.SendMessageWithContext(context.Background(), ctx.EffectiveMessage.Chat.Id, text, &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
		ReplyMarkup:     keyboard,
	})
	return nil
}

func youtubeDownloadCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	i18n := localization.Get(ctx)
	if !canPostInChat(b, &chat) {
		answerChatUnavailable(b, ctx, i18n)
		return nil
	}
	messageID := ctx.CallbackQuery.Message.GetMessageId()
	data := strings.Split(ctx.CallbackQuery.Data, "|")
	if len(data) < 6 {
		errorID := utils.NewUserErrorID(ctx.CallbackQuery.From.Id)
		utils.LogErrorWithID("Invalid youtube callback data", errorID, fmt.Errorf("invalid callback payload"), "data", ctx.CallbackQuery.Data)
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: utils.BuildErrorReportAlert(i18n, "youtube-error-summary", errorID), ShowAlert: true})
		return nil
	}
	requestedUser, _ := strconv.Atoi(data[5])
	if ctx.CallbackQuery.From.Id != int64(requestedUser) {
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("denied-button-alert"), ShowAlert: true})
		return nil
	}
	replyToMessageID, err := strconv.ParseInt(data[4], 10, 64)
	if err != nil || replyToMessageID <= 0 {
		replyToMessageID = messageID
	}
	size, _ := strconv.ParseInt(data[3], 10, 64)
	sizeLimit := int64(1572864000)
	if config.BotAPIURL == "" {
		sizeLimit = 52428800
	}
	if size > sizeLimit {
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: i18n("video-exceeds-limit", map[string]any{"size": sizeLimit}), ShowAlert: true})
		return nil
	}
	_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: i18n("downloading"), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML})
	format := "audio"
	if data[0] == "_vid" {
		format = "video"
	}
	cacheFound, cacheErr := trySendCachedYoutubeMedia(ctx, b, data, format, replyToMessageID)
	if cacheFound && cacheErr == nil {
		_, _ = b.DeleteMessageWithContext(context.Background(), chat.Id, messageID, nil)
		if replyToMessageID != messageID {
			deleteLinkMessageIfEnabled(b, chat, replyToMessageID)
		}
		return nil
	}
	mediaFile, cleanup, video, err := youtube.Downloader(data)
	if err != nil {
		errorID := utils.NewUserErrorID(ctx.CallbackQuery.From.Id)
		utils.LogErrorWithID("Failed to download youtube media", errorID, err, "videoID", data[1])
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: utils.BuildErrorReportMessage(i18n, "youtube-error-summary", errorID), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML, ReplyMarkup: utils.ErrorReportKeyboard(i18n)})
		return nil
	}
	if cleanup != nil {
		defer cleanup()
	}
	itag, _ := strconv.Atoi(data[2])
	_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: i18n("uploading"), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML})
	action := chatActionUploadVoice
	if data[0] == "_vid" {
		action = chatActionUploadVideo
	}
	_, _ = b.SendChatActionWithContext(context.Background(), chat.Id, action, nil)
	thumbnailBytes, _ := downloader.FetchBytesFromURL(youtube.ThumbnailURL(video))
	caption := fmt.Sprintf("<b>%s:</b> %s", video.Author, video.Title)
	filename := utils.SanitizeString(fmt.Sprintf("SmudgeLord-%s_%s", video.Author, video.Title))
	var sent *gotgbot.Message
	switch data[0] {
	case "_aud":
		waitForMediaSendSlot(chat.Id, utils.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		sent, err = b.SendAudioWithContext(context.Background(), chat.Id, gotgbot.InputFileByReader(filename, mediaFile), &gotgbot.SendAudioOpts{
			Caption:         caption,
			ParseMode:       gotgbot.ParseModeHTML,
			Performer:       video.Author,
			Title:           video.Title,
			Thumbnail:       gotgbot.InputFileByReader(filename, bytes.NewReader(thumbnailBytes)),
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: replyToMessageID},
		})
	case "_vid":
		waitForMediaSendSlot(chat.Id, utils.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		sent, err = b.SendVideoWithContext(context.Background(), chat.Id, gotgbot.InputFileByReader(filename, mediaFile), &gotgbot.SendVideoOpts{
			Caption:           caption,
			ParseMode:         gotgbot.ParseModeHTML,
			SupportsStreaming: true,
			Width:             int64(video.Formats.Itag(itag)[0].Width),
			Height:            int64(video.Formats.Itag(itag)[0].Height),
			Thumbnail:         gotgbot.InputFileByReader(filename, bytes.NewReader(thumbnailBytes)),
			ReplyParameters:   &gotgbot.ReplyParameters{MessageId: replyToMessageID},
		})
	}
	if err != nil {
		errorID := utils.NewUserErrorID(ctx.CallbackQuery.From.Id)
		utils.LogErrorWithID("Couldn't send youtube media", errorID, err, "format", data[0], "videoID", data[1])
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{Text: utils.BuildErrorReportMessage(i18n, "youtube-error-summary", errorID), ChatId: chat.Id, MessageId: messageID, ParseMode: gotgbot.ParseModeHTML, ReplyMarkup: utils.ErrorReportKeyboard(i18n)})
		return nil
	}
	_, _ = b.DeleteMessageWithContext(context.Background(), chat.Id, messageID, nil)
	if replyToMessageID != messageID {
		deleteLinkMessageIfEnabled(b, chat, replyToMessageID)
	}
	if cacheErr := downloader.SetYoutubeCache(sent, data[1]); cacheErr != nil {
		slog.Error("Couldn't set youtube cache", "error", cacheErr)
	}
	return nil
}

func variantDownloadCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	callbackChat := ctx.CallbackQuery.Message.GetChat()
	i18n := localization.Get(ctx)
	if !canPostInChat(b, &callbackChat) {
		answerChatUnavailable(b, ctx, i18n)
		return nil
	}
	big := strings.HasPrefix(ctx.CallbackQuery.Data, "_bvid")
	failedKey := "video-too-large-no-alternative"
	if big {
		failedKey = "video-too-large-full-failed"
	}

	data := strings.Split(ctx.CallbackQuery.Data, "|")
	if len(data) != 4 {
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
			Text: utils.StripTags(i18n(failedKey)), ShowAlert: true,
		})
		return nil
	}
	requestedUser, _ := strconv.Atoi(data[3])
	if requestedUser == 0 || ctx.CallbackQuery.From.Id != int64(requestedUser) {
		_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
			Text: i18n("denied-button-alert"), ShowAlert: true,
		})
		return nil
	}
	var reservationID int64
	if big {
		id, ok, err := referral.ReserveBigVideoDownload(int64(requestedUser))
		if err != nil {
			slog.Error("Couldn't reserve big video download", "UserID", requestedUser, "Error", err.Error())
			_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
				Text: utils.StripTags(i18n(failedKey)), ShowAlert: true,
			})
			return nil
		}
		if !ok {
			if !referral.IsUnlocked(int64(requestedUser)) {
				_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
					Text: utils.StripTags(i18n("video-too-large-full-locked", map[string]any{"required": referral.RequiredReferrals})), ShowAlert: true,
				})
			} else {
				_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
					Text: utils.StripTags(i18n("video-too-large-full-quota", map[string]any{
						"daily-quota":  referral.BigVideoDailyQuota,
						"weekly-quota": referral.BigVideoWeeklyQuota,
					})), ShowAlert: true,
				})
			}
			return nil
		}
		reservationID = id
	}
	var success bool
	defer func() {
		if reservationID != 0 && !success {
			referral.ReleaseBigVideoDownload(reservationID)
		}
	}()

	chat := ctx.CallbackQuery.Message.GetChat()
	noticeMessageID := ctx.CallbackQuery.Message.GetMessageId()
	replyToMessageID, _ := strconv.ParseInt(data[2], 10, 64)
	if replyToMessageID <= 0 {
		replyToMessageID = noticeMessageID
	}

	_, _ = b.AnswerCallbackQueryWithContext(context.Background(), ctx.CallbackQuery.Id, nil)
	_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
		RichMessage: &gotgbot.InputRichMessage{Html: utils.RichHTML(i18n("downloading"))},
		ChatId:      chat.Id,
		MessageId:   noticeMessageID,
	})

	postURL := fmt.Sprintf("https://x.com/i/web/status/%s", data[1])
	postInfo := processMedia(postURL, downloader.Options{
		BotPremium:       b.User.IsPremium,
		ForceSmallVideos: !big,
		ForceBigVideos:   big,
	})
	defer func() {
		if postInfo.Cleanup != nil {
			postInfo.Cleanup()
		}
	}()

	if len(postInfo.Medias) == 0 {
		slog.Warn("variantDownloadCallback: no media downloaded",
			"postURL", postURL, "big", big, "FileTooLarge", postInfo.FileTooLarge)
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
			RichMessage: &gotgbot.InputRichMessage{Html: utils.RichHTML(i18n(failedKey))},
			ChatId:      chat.Id,
			MessageId:   noticeMessageID,
		})
		return nil
	}

	if !prepareCaption(&postInfo, postURL, i18n) {
		return nil
	}

	ctx.EffectiveMessage = &gotgbot.Message{
		MessageId: replyToMessageID,
		Chat:      chat,
		From:      &gotgbot.User{Id: ctx.CallbackQuery.From.Id},
	}
	allSent, complete := sendMedia(b, ctx, postInfo, postURL, i18n)
	if complete {
		if err := downloader.SetMediaCache(allSent, postInfo); err != nil && !errors.Is(err, downloader.ErrNoCacheableMedia) {
			slog.Error("Couldn't set media cache", "error", err)
		}
		success = true
		_, _ = b.DeleteMessageWithContext(context.Background(), chat.Id, noticeMessageID, nil)
	} else {
		_, _, _ = b.EditMessageTextWithContext(context.Background(), &gotgbot.EditMessageTextOpts{
			RichMessage: &gotgbot.InputRichMessage{Html: utils.RichHTML(i18n(failedKey))},
			ChatId:      chat.Id,
			MessageId:   noticeMessageID,
		})
	}
	return nil
}

func trySendCachedYoutubeMedia(ctx *ext.Context, b *gotgbot.Bot, data []string, format string, replyToMessageID int64) (bool, error) {
	fileID, caption, err := downloader.GetYoutubeCache(data[1], format)
	if err != nil {
		return false, err
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	reply := &gotgbot.ReplyParameters{MessageId: replyToMessageID}
	switch data[0] {
	case "_aud":
		waitForMediaSendSlot(chat.Id, utils.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		_, err = b.SendAudioWithContext(context.Background(), chat.Id, gotgbot.InputFileByID(fileID), &gotgbot.SendAudioOpts{Caption: caption, ParseMode: gotgbot.ParseModeHTML, ReplyParameters: reply})
	case "_vid":
		waitForMediaSendSlot(chat.Id, utils.IsGroupLikeChat(chat.Type), 1)
		waitForGlobalSlot()
		_, err = b.SendVideoWithContext(context.Background(), chat.Id, gotgbot.InputFileByID(fileID), &gotgbot.SendVideoOpts{Caption: caption, ParseMode: gotgbot.ParseModeHTML, ReplyParameters: reply})
	}
	return err == nil, err
}

func Load(dispatcher *ext.Dispatcher) {
	dispatcher.AddHandler(handlers.NewInlineQuery(func(iq *gotgbot.InlineQuery) bool {
		return mediaRegex.MatchString(iq.Query)
	}, mediasInlineQuery))
	dispatcher.AddHandler(handlers.NewMessage(func(m *gotgbot.Message) bool {
		return m != nil && mediaRegex.MatchString(m.Text)
	}, mediaDownloadHandler))
	dispatcher.AddHandler(utils.NewDisableableCommand("ytdl", youtubeDownloadHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_vid"), youtubeDownloadCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_aud"), youtubeDownloadCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_qvid"), variantDownloadCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("_bvid"), variantDownloadCallback))
	dispatcher.AddHandler(handlers.NewMyChatMember(nil, myChatMemberHandler))

	utils.SaveHelp("medias")
}
