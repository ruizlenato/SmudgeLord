package medias

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	chatMembershipTTL = 10 * time.Minute
)

var unavailableChats = struct {
	mu    sync.Mutex
	until map[int64]time.Time
}{
	until: make(map[int64]time.Time),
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
