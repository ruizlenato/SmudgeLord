package stickers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/ffmpeg"
	"github.com/ruizlenato/smudgelord/internal/images"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/telegram"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

func prepareStickerUpload(b *gotgbot.Bot, userID int64, fileID, stickerType, stickerAction string) (string, error) {
	return prepareStickerUploadContext(lifecycle.ShutdownContext(), b, userID, fileID, stickerType, stickerAction)
}

func prepareStickerUploadContext(ctx context.Context, b *gotgbot.Bot, userID int64, fileID, stickerType, stickerAction string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	file, err := b.GetFileWithContext(ctx, fileID, nil)
	if err != nil {
		return "", fmt.Errorf("get file metadata: %w", err)
	}
	if file == nil || file.FilePath == "" {
		return "", errors.New("source file path is missing")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, b.FileURL(b.Token, file.FilePath, nil), nil)
	if err != nil {
		return "", fmt.Errorf("build source file request: %w", err)
	}
	resp, err := stickerHTTPClient.Do(request)
	if err != nil {
		return "", fmt.Errorf("download source file: %w", err)
	}
	defer resp.Body.Close()
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read source file body: %w", err)
	}
	var stickerExt string
	switch stickerAction {
	case "resize":
		bodyBytes, stickerExt, err = images.ResizeSticker(bodyBytes)
		if err != nil {
			return "", fmt.Errorf("resize sticker media: %w", err)
		}
	case "convert":
		bodyBytes, err = convertVideo(ctx, bodyBytes)
		if err != nil {
			return "", fmt.Errorf("convert video sticker media: %w", err)
		}
	}

	if stickerType == "static" && len(bodyBytes) > images.MaxStaticStickerBytes {
		return "", fmt.Errorf("static sticker too big after processing: %d bytes (limit: %d)", len(bodyBytes), images.MaxStaticStickerBytes)
	}
	if stickerType == "video" && len(bodyBytes) > maxVideoStickerBytes {
		return "", fmt.Errorf("video sticker too big after processing: %d bytes (limit: %d)", len(bodyBytes), maxVideoStickerBytes)
	}

	stickerFilename := normalizeStickerFilename(filepath.Base(file.FilePath), stickerAction, stickerExt)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	uploaded, err := b.UploadStickerFileWithContext(ctx, userID, gotgbot.InputFileByReader(stickerFilename, bytes.NewReader(bodyBytes)), stickerType, nil)
	if err != nil {
		return "", fmt.Errorf("uploadStickerFile (%s, %d bytes): %w", stickerType, len(bodyBytes), err)
	}
	return uploaded.FileId, nil
}

var emojiRegex = regexp.MustCompile(`[\x{1F000}-\x{1FAFF}]|[\x{2600}-\x{27BF}]|\x{200D}|[\x{FE00}-\x{FE0F}]|[\x{E0020}-\x{E007F}]|[\x{1F1E6}-\x{1F1FF}][\x{1F1E6}-\x{1F1FF}]`)

func extractEmojis(text string, replySticker *gotgbot.Sticker) []string {
	var emoji []string
	if text != "" {
		emoji = append(emoji, emojiRegex.FindAllString(text, -1)...)
	}
	if len(emoji) == 0 && replySticker != nil {
		replyStickerEmoji := strings.TrimSpace(replySticker.Emoji)
		if replyStickerEmoji != "" {
			emoji = append(emoji, replyStickerEmoji)
		}
	}
	if len(emoji) == 0 {
		emoji = append(emoji, defaultStickerEmoji)
	}
	return emoji
}

func isEmojiRejectedByTelegram(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "expected a Unicode emoji") ||
		strings.Contains(msg, "invalid sticker emojis")
}

func createStickerSetWithFallback(b *gotgbot.Bot, userID int64, name, title string, stickers []gotgbot.InputSticker, opts *gotgbot.CreateNewStickerSetOpts) (string, error) {
	_, err := b.CreateNewStickerSet(userID, name, title, stickers, opts)
	if err == nil || !isEmojiRejectedByTelegram(err) {
		if len(stickers) > 0 && len(stickers[0].EmojiList) > 0 {
			return stickers[0].EmojiList[0], err
		}
		return defaultStickerEmoji, err
	}
	fallback := make([]gotgbot.InputSticker, len(stickers))
	copy(fallback, stickers)
	for i := range fallback {
		fallback[i].EmojiList = []string{defaultStickerEmoji}
	}
	_, err = b.CreateNewStickerSet(userID, name, title, fallback, opts)
	return defaultStickerEmoji, err
}

func addStickerToSetWithFallback(b *gotgbot.Bot, userID int64, name string, sticker gotgbot.InputSticker, opts *gotgbot.AddStickerToSetOpts) (string, error) {
	_, err := b.AddStickerToSet(userID, name, sticker, opts)
	if err == nil || !isEmojiRejectedByTelegram(err) {
		if len(sticker.EmojiList) > 0 {
			return sticker.EmojiList[0], err
		}
		return defaultStickerEmoji, err
	}
	sticker.EmojiList = []string{defaultStickerEmoji}
	_, err = b.AddStickerToSet(userID, name, sticker, opts)
	return defaultStickerEmoji, err
}

func getStickerHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	msg := ctx.EffectiveMessage
	if msg == nil || msg.ReplyToMessage == nil || msg.ReplyToMessage.Sticker == nil {
		return nil
	}
	replySticker := msg.ReplyToMessage.Sticker
	if replySticker.IsAnimated {
		_, _ = b.SendMessage(msg.Chat.Id, localization.Get(ctx)("get-sticker-animated-not-supported"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: msg.MessageId}})
		return nil
	}
	file, err := b.GetFile(replySticker.FileId, nil)
	target := telegram.EphemeralTargetForMessage(msg)
	if err != nil || file == nil || file.FilePath == "" {
		sendKangErrorMessage(b, target, msg.MessageId, localization.Get(ctx), "Couldn't get file", err)
		return nil
	}
	resp, err := stickerHTTPClient.Get(b.FileURL(b.Token, file.FilePath, nil))
	if err != nil {
		sendKangErrorMessage(b, target, msg.MessageId, localization.Get(ctx), "Couldn't download file", err)
		return nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		sendKangErrorMessage(b, target, msg.MessageId, localization.Get(ctx), "Couldn't read body", err)
		return nil
	}
	filename := filepath.Base(file.FilePath)
	if replySticker.IsVideo {
		if len(filename) > 4 {
			filename = fmt.Sprintf("%s.gif", filename[:len(filename)-4])
		}
	}
	caption := fmt.Sprintf("<b>Emoji: %s</b>\n<b>ID:</b> <code>%s</code>", utils.EscapeHTML(replySticker.Emoji), utils.EscapeHTML(replySticker.FileId))
	_, _ = b.SendDocument(msg.Chat.Id, gotgbot.InputFileByReader(filename, bytes.NewReader(body)), &gotgbot.SendDocumentOpts{
		Caption:   caption,
		ParseMode: gotgbot.ParseModeHTML,
	})
	return nil
}

func getFileIDAndType(media *gotgbot.Message) (string, string, string) {
	if media == nil {
		return "", "", ""
	}
	switch {
	case media.Document != nil:
		fileID := media.Document.FileId
		switch {
		case strings.Contains(media.Document.MimeType, "image"):
			return "resize", "static", fileID
		case strings.Contains(media.Document.MimeType, "tgsticker"):
			return "", "animated", fileID
		case strings.Contains(media.Document.MimeType, "video"):
			return "convert", "video", fileID
		}
	case len(media.Photo) > 0:
		return "resize", "static", media.Photo[len(media.Photo)-1].FileId
	case media.Video != nil:
		return "convert", "video", media.Video.FileId
	case media.Animation != nil:
		return "convert", "video", media.Animation.FileId
	}
	if media.Sticker != nil {
		sticker := media.Sticker
		if sticker.IsAnimated {
			return "", "animated", sticker.FileId
		}
		if sticker.IsVideo {
			return "", "video", sticker.FileId
		}
		return "", "static", sticker.FileId
	}
	return "", "", ""
}

func normalizeStickerFilename(filename, stickerAction, ext string) string {
	if ext != "" {
		return strings.TrimSuffix(filename, filepath.Ext(filename)) + ext
	}
	if stickerAction == "resize" && filepath.Ext(filename) != ".webp" && filepath.Ext(filename) != ".png" {
		return strings.TrimSuffix(filename, filepath.Ext(filename)) + ".png"
	}
	if stickerAction == "convert" && filepath.Ext(filename) != ".webm" {
		return strings.TrimSuffix(filename, filepath.Ext(filename)) + ".webm"
	}
	return filename
}

func runVideoStickerFFmpeg(ctx context.Context, inputPath, outputPath, fps, bitrate, inputBSF string) (string, error) {
	args := []string{"-loglevel", "error"}
	if inputBSF != "" {
		args = append(args, "-bsf:v", inputBSF)
	}
	args = append(args,
		"-i", inputPath,
		"-t", "00:00:03",
		"-vf", fmt.Sprintf("fps=%s,scale='if(gte(iw,ih),512,-2)':'if(gt(ih,iw),512,-2)'", fps),
		"-c:v", "vp9",
		"-b:v", bitrate,
		"-preset", "ultrafast",
		"-y", "-an", "-f", "webm", outputPath,
	)

	res, err := ffmpeg.Run(ctx, 60*time.Second, nil, args...)
	return res.Stderr, err
}

func convertVideo(ctx context.Context, input []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	inputFile, err := os.CreateTemp("", "Smudgeinput_*.mp4")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(inputFile.Name()) }()
	if _, err := inputFile.Write(input); err != nil {
		_ = inputFile.Close()
		return nil, err
	}
	if err := inputFile.Close(); err != nil {
		return nil, err
	}
	tempOutput := inputFile.Name() + ".tmp.webm"
	defer func() { _ = os.Remove(tempOutput) }()

	profiles := []struct {
		fps     string
		bitrate string
	}{
		{fps: "30", bitrate: "500k"},
		{fps: "24", bitrate: "350k"},
		{fps: "20", bitrate: "280k"},
		{fps: "15", bitrate: "180k"},
		{fps: "10", bitrate: "120k"},
	}

	colorSpaceBSFs := []string{
		"h264_metadata=colour_primaries=2:transfer_characteristics=2:matrix_coefficients=2",
		"hevc_metadata=colour_primaries=2:transfer_characteristics=2:matrix_coefficients=2",
	}

	var inputBSF string
	var lastOutput []byte
	for _, profile := range profiles {
		stderr, err := runVideoStickerFFmpeg(ctx, inputFile.Name(), tempOutput, profile.fps, profile.bitrate, inputBSF)
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
			inputBSF == "" && strings.Contains(strings.ToLower(stderr), "invalid color space") {
			for _, bsf := range colorSpaceBSFs {
				retryStderr, retryErr := runVideoStickerFFmpeg(ctx, inputFile.Name(), tempOutput, profile.fps, profile.bitrate, bsf)
				if retryErr == nil {
					inputBSF = bsf
				} else if !errors.Is(retryErr, context.Canceled) && !errors.Is(retryErr, context.DeadlineExceeded) {
					continue
				}
				stderr, err = retryStderr, retryErr
				break
			}
		}
		if err != nil {
			if stderr != "" {
				return nil, fmt.Errorf("%w: %s", err, stderr)
			}
			return nil, err
		}

		outFile, err := os.Open(tempOutput)
		if err != nil {
			return nil, err
		}
		lastOutput, err = io.ReadAll(outFile)
		_ = outFile.Close()
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		if len(lastOutput) <= maxVideoStickerBytes {
			return lastOutput, nil
		}
	}

	return nil, fmt.Errorf("converted video is too big: %d bytes (limit: %d)", len(lastOutput), maxVideoStickerBytes)
}
