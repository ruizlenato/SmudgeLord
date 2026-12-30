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

var errMediaCacheMiss = errors.New("media cache miss")

type DeliveredMedia struct {
	files       []deliveredFile
	article     bool
	invertMedia bool
}

type deliveredFile struct {
	kind string
	id   string
}

func (delivery DeliveredMedia) IsArticle() bool {
	return delivery.article
}

func (delivery DeliveredMedia) FileIDs() []string {
	ids := make([]string, len(delivery.files))
	for i, file := range delivery.files {
		ids[i] = file.id
	}
	return ids
}

func ExtractDeliveredMedia(messages []gotgbot.Message, post PostInfo) (DeliveredMedia, bool) {
	if post.Incomplete || len(messages) == 0 {
		return DeliveredMedia{}, false
	}
	if rich := messages[0].RichMessage; rich != nil {
		if len(messages) != 1 || post.Article == nil {
			return DeliveredMedia{}, false
		}
		files := appendRichDeliveredFiles(nil, rich.Blocks)
		if len(files) == 0 || !matchesArticle(files, post.Article) {
			return DeliveredMedia{}, false
		}
		return DeliveredMedia{files: files, article: true, invertMedia: post.InvertMedia}, true
	}

	if len(messages) != len(post.Medias) {
		return DeliveredMedia{}, false
	}
	delivery := DeliveredMedia{files: make([]deliveredFile, len(messages))}
	for i, message := range messages {
		if message.RichMessage != nil {
			return DeliveredMedia{}, false
		}
		var file deliveredFile
		switch {
		case len(message.Photo) > 0:
			file = deliveredFile{gotgbot.InputMediaTypePhoto, bestPhotoID(message.Photo)}
		case message.Video != nil:
			file = deliveredFile{gotgbot.InputMediaTypeVideo, message.Video.FileId}
		}
		if !file.matches(post.Medias[i]) {
			return DeliveredMedia{}, false
		}
		delivery.files[i] = file
		delivery.invertMedia = delivery.invertMedia || message.ShowCaptionAboveMedia
	}
	return delivery, true
}

func (file deliveredFile) matches(media gotgbot.InputMedia) bool {
	if file.id == "" {
		return false
	}
	switch m := media.(type) {
	case *gotgbot.InputMediaPhoto:
		return m != nil && file.kind == gotgbot.InputMediaTypePhoto
	case *gotgbot.InputMediaVideo:
		return m != nil && file.kind == gotgbot.InputMediaTypeVideo
	case gotgbot.InputMediaPhoto, gotgbot.InputMediaVideo:
		return file.kind == media.GetType()
	default:
		return false
	}
}

func matchesArticle(files []deliveredFile, article *ArticleContent) bool {
	if article == nil || len(files) != len(article.Media) {
		return false
	}
	for i, file := range files {
		if !file.matches(article.Media[i].Media) {
			return false
		}
	}
	return true
}

func bestPhotoID(photos []gotgbot.PhotoSize) string {
	var best gotgbot.PhotoSize
	for _, photo := range photos {
		if photo.FileId != "" && (best.FileId == "" || photo.Width*photo.Height > best.Width*best.Height) {
			best = photo
		}
	}
	return best.FileId
}

func appendRichDeliveredFiles(files []deliveredFile, blocks gotgbot.RichBlockArray) []deliveredFile {
	for _, block := range blocks {
		switch b := block.(type) {
		case gotgbot.RichBlockPhoto:
			files = append(files, deliveredFile{gotgbot.InputMediaTypePhoto, bestPhotoID(b.Photo)})
		case gotgbot.RichBlockVideo:
			files = append(files, deliveredFile{gotgbot.InputMediaTypeVideo, b.Video.FileId})
		case gotgbot.RichBlockSlideshow:
			files = appendRichDeliveredFiles(files, b.Blocks)
		case gotgbot.RichBlockCollage:
			files = appendRichDeliveredFiles(files, b.Blocks)
		case gotgbot.RichBlockBlockQuotation:
			files = appendRichDeliveredFiles(files, b.Blocks)
		case gotgbot.RichBlockDetails:
			files = appendRichDeliveredFiles(files, b.Blocks)
		case gotgbot.RichBlockList:
			for _, item := range b.Items {
				files = appendRichDeliveredFiles(files, item.Blocks)
			}
		}
	}
	return files
}

const (
	cachedPhotoPrefix = "p:"
	cachedVideoPrefix = "v:"
)

func cachedFileIDs(files []deliveredFile) []string {
	var ids []string
	for _, file := range files {
		prefix := cachedPhotoPrefix
		if file.kind == gotgbot.InputMediaTypeVideo {
			prefix = cachedVideoPrefix
		}
		ids = append(ids, prefix+file.id)
	}
	return ids
}

func (delivery DeliveredMedia) cacheEntry(post PostInfo) (Medias, error) {
	if post.Incomplete || len(delivery.files) == 0 {
		return Medias{}, ErrNoCacheableMedia
	}
	album := Medias{Caption: sanitizeCaptionForCache(post.Caption), InvertMedia: delivery.invertMedia}
	ids := cachedFileIDs(delivery.files)
	if delivery.article {
		if post.Article == nil || len(post.Medias) > len(delivery.files) {
			return Medias{}, ErrNoCacheableMedia
		}
		for i, media := range post.Medias {
			if !delivery.files[i].matches(media) {
				return Medias{}, ErrNoCacheableMedia
			}
		}
		if len(post.Medias) > 0 {
			album.Medias = ids[:len(post.Medias)]
		}
		album.Article = post.Article.HTML
		album.ArticleMedias = ids
	} else {
		album.Medias = ids
		if matchesArticle(delivery.files, post.Article) {
			album.Article = post.Article.HTML
			album.ArticleMedias = ids
		}
	}
	return album, nil
}

func SetMediaCache(delivery DeliveredMedia, postInfo PostInfo) error {
	album, err := delivery.cacheEntry(postInfo)
	if err != nil {
		return err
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

func GetMediaCache(postID string) (PostInfo, error) {
	cached, found, err := cache.Lookup("media-cache:" + postID)
	if err != nil {
		return PostInfo{}, err
	}
	if !found {
		return PostInfo{}, errMediaCacheMiss
	}
	return decodeMediaCache(postID, cached)
}

func decodeMediaCache(postID, cached string) (PostInfo, error) {
	var medias Medias
	if err := json.Unmarshal([]byte(cached), &medias); err != nil {
		return PostInfo{}, fmt.Errorf("couldn't unmarshal medias JSON: %v", err)
	}

	inputMedias := make([]gotgbot.InputMedia, 0, len(medias.Medias))
	for _, raw := range medias.Medias {
		if media := decodeCachedMedia(raw, medias.InvertMedia, true); media != nil {
			inputMedias = append(inputMedias, media)
		}
	}

	var articleContent *ArticleContent
	if medias.Article != "" && len(medias.ArticleMedias) > 0 {
		articleMedia := make([]gotgbot.InputRichMessageMedia, 0, len(medias.ArticleMedias))
		for i, raw := range medias.ArticleMedias {
			if media := decodeCachedMedia(raw, false, false); media != nil {
				articleMedia = append(articleMedia, gotgbot.InputRichMessageMedia{
					Id:    strconv.Itoa(i + 1),
					Media: media,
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

func decodeCachedMedia(raw string, invertMedia, streaming bool) gotgbot.InputMedia {
	var kind string
	switch {
	case strings.HasPrefix(raw, cachedPhotoPrefix):
		kind = gotgbot.InputMediaTypePhoto
		raw = strings.TrimPrefix(raw, cachedPhotoPrefix)
	case strings.HasPrefix(raw, cachedVideoPrefix):
		kind = gotgbot.InputMediaTypeVideo
		raw = strings.TrimPrefix(raw, cachedVideoPrefix)
	default:
		switch utils.FileTypeByFileID(raw) {
		case 2:
			kind = gotgbot.InputMediaTypePhoto
		case 4, 9:
			kind = gotgbot.InputMediaTypeVideo
		default:
			return nil
		}
	}
	if kind == gotgbot.InputMediaTypePhoto {
		return &gotgbot.InputMediaPhoto{
			Media:                 gotgbot.InputFileByID(raw),
			ShowCaptionAboveMedia: invertMedia,
		}
	}
	return &gotgbot.InputMediaVideo{
		Media:                 gotgbot.InputFileByID(raw),
		ShowCaptionAboveMedia: invertMedia,
		SupportsStreaming:     streaming,
	}
}

func SetYoutubeCache(replied *gotgbot.Message, youtubeID string) error {
	var youtube YouTube

	cached, found, err := cache.Lookup("youtube-cache:" + youtubeID)
	if err != nil && !errors.Is(err, cache.ErrRedisUnavailable) {
		return err
	}
	if found {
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
	cached, found, err := cache.Lookup("youtube-cache:" + youtubeID)
	if err != nil {
		return "", "", err
	}
	if !found {
		return "", "", errMediaCacheMiss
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
