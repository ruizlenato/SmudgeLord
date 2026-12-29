package downloader

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/database/cache"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

var ErrNoCacheableMedia = errors.New("no cacheable media in sent messages")

func SetMediaCache(messages []gotgbot.Message, postInfo PostInfo) error {
	if postInfo.Incomplete || len(messages) == 0 {
		return ErrNoCacheableMedia
	}

	var (
		medias        []string
		article       string
		articleMedias []string
		invertMedia   bool
	)

	for _, message := range messages {
		if message.RichMessage != nil {
			medias = append(medias, richMessageFileIDs(message.RichMessage.Blocks, len(postInfo.Medias))...)
			if postInfo.Article != nil {
				articleMedias = richMessageFileIDs(message.RichMessage.Blocks, len(postInfo.Article.Media))
				if len(articleMedias) != len(postInfo.Article.Media) {
					return ErrNoCacheableMedia
				}
				article = postInfo.Article.HTML
			}
			invertMedia = invertMedia || postInfo.InvertMedia
			continue
		}
		invertMedia = invertMedia || message.ShowCaptionAboveMedia

		if len(message.Photo) > 0 {
			medias = append(medias, "p:"+message.Photo[0].FileId)
			continue
		}
		if message.Video != nil {
			medias = append(medias, "v:"+message.Video.FileId)
		}
	}

	if article == "" && postInfo.Article != nil &&
		len(postInfo.Article.Media) == len(postInfo.Medias) &&
		len(medias) == len(postInfo.Medias) {
		article = postInfo.Article.HTML
		articleMedias = medias
	}

	if len(medias) != len(postInfo.Medias) || (len(medias) == 0 && len(articleMedias) == 0) {
		return ErrNoCacheableMedia
	}

	album := Medias{
		Caption:       sanitizeCaptionForCache(postInfo.Caption),
		Medias:        medias,
		InvertMedia:   invertMedia,
		Article:       article,
		ArticleMedias: articleMedias,
	}

	jsonValue, err := json.Marshal(album)
	if err != nil {
		return fmt.Errorf("couldn't marshal JSON: %v", err)
	}

	if err := cache.SetCache("media-cache:"+postInfo.ID, jsonValue, 48*time.Hour); err != nil {
		if !strings.Contains(err.Error(), "connect: connection refused") {
			return err
		}
		return nil
	}

	return nil
}

var trailingOpenLinkRegex = regexp.MustCompile(`(?s)\s*<a\s+href=['"][^'"]+['"]>\s*🔗\s*[^<]*</a>\s*$`)

func sanitizeCaptionForCache(caption string) string {
	if caption == "" {
		return caption
	}

	return strings.TrimSpace(trailingOpenLinkRegex.ReplaceAllString(caption, ""))
}

func richMessageFileIDs(blocks gotgbot.RichBlockArray, max int) []string {
	ids := make([]string, 0, max)
	var walk func(blocks []gotgbot.RichBlock)
	walk = func(blocks []gotgbot.RichBlock) {
		if len(ids) >= max {
			return
		}
		for _, block := range blocks {
			if len(ids) >= max {
				return
			}
			switch b := block.(type) {
			case gotgbot.RichBlockPhoto:
				if len(b.Photo) > 0 {
					ids = append(ids, "p:"+b.Photo[0].FileId)
				}
			case gotgbot.RichBlockVideo:
				ids = append(ids, "v:"+b.Video.FileId)
			case gotgbot.RichBlockSlideshow:
				walk(b.Blocks)
			case gotgbot.RichBlockCollage:
				walk(b.Blocks)
			case gotgbot.RichBlockBlockQuotation:
				walk(b.Blocks)
			case gotgbot.RichBlockDetails:
				walk(b.Blocks)
			}
		}
	}
	walk(blocks)
	return ids
}

func GetMediaCache(postID string) (PostInfo, error) {
	cached, err := cache.GetCache("media-cache:" + postID)
	if err != nil {
		return PostInfo{}, err
	}

	var medias Medias
	if err := json.Unmarshal([]byte(cached), &medias); err != nil {
		return PostInfo{}, fmt.Errorf("couldn't unmarshal medias JSON: %v", err)
	}

	inputMedias := make([]gotgbot.InputMedia, 0, len(medias.Medias))
	for _, raw := range medias.Medias {
		mediaID := raw
		mediaType := ""

		if strings.HasPrefix(raw, "p:") {
			mediaType = "photo"
			mediaID = strings.TrimPrefix(raw, "p:")
		} else if strings.HasPrefix(raw, "v:") {
			mediaType = "video"
			mediaID = strings.TrimPrefix(raw, "v:")
		}

		if mediaType == "" {
			switch utils.FileTypeByFileID(mediaID) {
			case 2:
				mediaType = "photo"
			case 4, 9:
				mediaType = "video"
			default:
				continue
			}
		}

		switch mediaType {
		case "photo":
			inputMedias = append(inputMedias, &gotgbot.InputMediaPhoto{
				Media:                 gotgbot.InputFileByID(mediaID),
				ShowCaptionAboveMedia: medias.InvertMedia,
			})
		case "video":
			inputMedias = append(inputMedias, &gotgbot.InputMediaVideo{
				Media:                 gotgbot.InputFileByID(mediaID),
				ShowCaptionAboveMedia: medias.InvertMedia,
				SupportsStreaming:     true,
			})
		}
	}

	var articleContent *ArticleContent
	if medias.Article != "" && len(medias.ArticleMedias) > 0 {
		articleMedia := make([]gotgbot.InputRichMessageMedia, 0, len(medias.ArticleMedias))
		for i, raw := range medias.ArticleMedias {
			mediaID := raw
			mediaType := ""

			if strings.HasPrefix(raw, "p:") {
				mediaType = "photo"
				mediaID = strings.TrimPrefix(raw, "p:")
			} else if strings.HasPrefix(raw, "v:") {
				mediaType = "video"
				mediaID = strings.TrimPrefix(raw, "v:")
			}

			if mediaType == "" {
				switch utils.FileTypeByFileID(mediaID) {
				case 2:
					mediaType = "photo"
				case 4, 9:
					mediaType = "video"
				default:
					continue
				}
			}

			id := strconv.Itoa(i + 1)
			switch mediaType {
			case "photo":
				articleMedia = append(articleMedia, gotgbot.InputRichMessageMedia{
					Id:    id,
					Media: &gotgbot.InputMediaPhoto{Media: gotgbot.InputFileByID(mediaID)},
				})
			case "video":
				articleMedia = append(articleMedia, gotgbot.InputRichMessageMedia{
					Id:    id,
					Media: &gotgbot.InputMediaVideo{Media: gotgbot.InputFileByID(mediaID)},
				})
			}
		}
		if len(articleMedia) > 0 {
			articleContent = &ArticleContent{HTML: medias.Article, Media: articleMedia}
		}
	}

	return PostInfo{
		ID:          postID,
		Medias:      inputMedias,
		Caption:     medias.Caption,
		InvertMedia: medias.InvertMedia,
		Article:     articleContent,
	}, nil
}

func SetYoutubeCache(replied *gotgbot.Message, youtubeID string) error {
	var youtube YouTube

	cached, _ := cache.GetCache("youtube-cache:" + youtubeID)
	if cached != "" {
		if err := json.Unmarshal([]byte(cached), &youtube); err != nil {
			return fmt.Errorf("couldn't unmarshal youtube JSON: %w", err)
		}
	}

	if replied == nil {
		return errors.New("youtube message is nil")
	}

	if replied.Video != nil {
		youtube = YouTube{Caption: replied.Caption, Video: replied.Video.FileId, Audio: youtube.Audio}
	} else if replied.Audio != nil {
		youtube = YouTube{Caption: replied.Caption, Video: youtube.Video, Audio: replied.Audio.FileId}
	}

	jsonValue, err := json.Marshal(youtube)
	if err != nil {
		return fmt.Errorf("couldn't marshal youtube JSON: %w", err)
	}

	if err := cache.SetCache("youtube-cache:"+youtubeID, jsonValue, 168*time.Hour); err != nil {
		if !strings.Contains(err.Error(), "connect: connection refused") {
			return err
		}
		return nil
	}

	return nil
}

func GetYoutubeCache(youtubeID string, format string) (string, string, error) {
	cached, err := cache.GetCache("youtube-cache:" + youtubeID)
	if err != nil {
		return "", "", err
	}

	var youtube YouTube
	if err := json.Unmarshal([]byte(cached), &youtube); err != nil {
		return "", "", fmt.Errorf("couldn't unmarshal youtube JSON: %v", err)
	}

	if err := cache.SetCache("youtube-cache:"+youtubeID, cached, 168*time.Hour); err != nil {
		return "", "", fmt.Errorf("couldn't reset cache expiration: %v", err)
	}

	switch format {
	case "video":
		if youtube.Video == "" {
			return "", "", errors.New("video not found")
		}
		return youtube.Video, youtube.Caption, nil
	case "audio":
		if youtube.Audio == "" {
			return "", "", errors.New("audio not found")
		}
		return youtube.Audio, youtube.Caption, nil
	default:
		return "", "", nil
	}
}
