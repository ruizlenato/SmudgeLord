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
	if post.Status != PostReady || len(messages) == 0 {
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
	if post.Status != PostReady || len(delivery.files) == 0 {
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
	if postInfo.mediaCacheKey == "" || (!delivery.article && postInfo.Article != nil && len(postInfo.Article.Media) > len(delivery.files)) {
		return ErrNoCacheableMedia
	}
	album, err := delivery.cacheEntry(postInfo)
	if err != nil {
		return err
	}

	jsonValue, err := json.Marshal(album)
	if err != nil {
		return fmt.Errorf("couldn't marshal JSON: %w", err)
	}

	return cache.SetCacheBytes(postInfo.mediaCacheKey, jsonValue, 48*time.Hour)
}

var trailingOpenLinkRegex = regexp.MustCompile(`(?s)\s*<a\s+href=['"][^'"]+['"]>\s*🔗\s*[^<]*</a>\s*$`)

func sanitizeCaptionForCache(caption string) string {
	if caption == "" {
		return caption
	}

	return strings.TrimSpace(trailingOpenLinkRegex.ReplaceAllString(caption, ""))
}

func GetMediaCache(key MediaCacheKey) (PostInfo, bool, error) {
	storageKey := key.storageKey()
	if storageKey == "" {
		return PostInfo{}, false, nil
	}
	cached, found, err := cache.LookupWithLegacy(storageKey, key.legacyStorageKey())
	if err != nil || !found {
		return PostInfo{}, false, err
	}
	post, err := decodeMediaCache(key.postID, cached)
	return post, err == nil, err
}

func decodeMediaCache(postID, cached string) (PostInfo, error) {
	var medias Medias
	if err := json.Unmarshal([]byte(cached), &medias); err != nil {
		return PostInfo{}, fmt.Errorf("couldn't unmarshal medias JSON: %w", err)
	}
	hasArticle := medias.Article != ""
	if (!hasArticle && len(medias.ArticleMedias) > 0) || (hasArticle && len(medias.Medias) > 0 && len(medias.ArticleMedias) == 0) || (hasArticle && strings.TrimSpace(medias.Article) == "") {
		return PostInfo{}, errors.New("inconsistent cached article")
	}
	if len(medias.Medias) == 0 && !hasArticle {
		return PostInfo{}, errors.New("cached album has no media")
	}

	inputMedias := make([]gotgbot.InputMedia, 0, len(medias.Medias))
	for i, raw := range medias.Medias {
		media := decodeCachedMedia(raw, medias.InvertMedia, true)
		if media == nil {
			return PostInfo{}, fmt.Errorf("invalid cached album media at index %d", i)
		}
		inputMedias = append(inputMedias, media)
	}

	var articleContent *ArticleContent
	if hasArticle {
		articleMedia := make([]gotgbot.InputRichMessageMedia, 0, len(medias.ArticleMedias))
		for i, raw := range medias.ArticleMedias {
			media := decodeCachedMedia(raw, false, false)
			if media == nil {
				return PostInfo{}, fmt.Errorf("invalid cached article media at index %d", i)
			}
			articleMedia = append(articleMedia, gotgbot.InputRichMessageMedia{
				Id:    strconv.Itoa(i + 1),
				Media: media,
			})
		}
		articleContent = &ArticleContent{HTML: medias.Article, Media: articleMedia}
	}

	post := NewMediaPostInfo(PostInfo{
		ID:          postID,
		Medias:      inputMedias,
		Caption:     medias.Caption,
		InvertMedia: medias.InvertMedia,
		Article:     articleContent,
	}, false)
	if post.Status != PostReady {
		return post, ErrNoCacheableMedia
	}
	return post, nil
}

var cachedMediaID = regexp.MustCompile(`^[A-Za-z0-9_-]+={0,2}$`)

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
	if !cachedMediaID.MatchString(raw) {
		return nil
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

type YouTubeFile struct {
	FileID  string `json:"file_id"`
	Caption string `json:"caption"`
}

func youtubeFileKey(id, format string, itag int) string {
	return "youtube-cache:v2:" + format + ":" + strconv.Itoa(itag) + ":" + id
}

func SetYoutubeCache(replied *gotgbot.Message, id string, itag int) error {
	if replied == nil || id == "" || itag <= 0 {
		return ErrNoCacheableMedia
	}
	var format, fileID string
	switch {
	case replied.Video != nil:
		format, fileID = "video", replied.Video.FileId
	case replied.Audio != nil:
		format, fileID = "audio", replied.Audio.FileId
	}
	if fileID == "" {
		return ErrNoCacheableMedia
	}
	payload, err := json.Marshal(YouTubeFile{FileID: fileID, Caption: replied.Caption})
	if err != nil {
		return err
	}
	return cache.SetCacheBytes(youtubeFileKey(id, format, itag), payload, 168*time.Hour)
}

func GetYoutubeCache(id, format string, itag int) (YouTubeFile, bool, error) {
	if id == "" || itag <= 0 || (format != "video" && format != "audio") {
		return YouTubeFile{}, false, ErrUnsupportedMedia
	}
	data, found, err := cache.LookupBytes(youtubeFileKey(id, format, itag))
	if err != nil || !found {
		return YouTubeFile{}, false, err
	}
	var file YouTubeFile
	if err := json.Unmarshal(data, &file); err != nil {
		return YouTubeFile{}, false, fmt.Errorf("decode cached YouTube file: %w", err)
	}
	if file.FileID == "" {
		return YouTubeFile{}, false, ErrNoCacheableMedia
	}
	return file, true, nil
}
