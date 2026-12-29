package medias

import (
	"io"
	"log/slog"
	"regexp"
	"strconv"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/images"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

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

	data, err := images.NormalizeTelegramPhoto(reader, force)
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
