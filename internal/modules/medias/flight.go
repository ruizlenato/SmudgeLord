package medias

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/metrics"
	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
)

type downloadFlight struct {
	ready      chan struct{}
	users      int
	post       downloader.PostInfo
	err        error
	batchIDs   atomic.Pointer[[]string]
	articleIDs atomic.Pointer[[]string]
}

var (
	inFlightMu        sync.Mutex
	inFlightDownloads = map[string]*downloadFlight{}
)

func (f *downloadFlight) prepare(load func() downloader.PostInfo) {
	defer close(f.ready)
	defer func() {
		if failure := recover(); failure != nil {
			f.err = fmt.Errorf("shared download failed: %v", failure)
		}
	}()
	f.post = load().Normalized()
}

func (f *downloadFlight) release(key string) {
	inFlightMu.Lock()
	f.users--
	last := f.users == 0
	if last {
		delete(inFlightDownloads, key)
	}
	inFlightMu.Unlock()
	if last && f.post.Cleanup != nil {
		f.post.Cleanup()
	}
}

func acquireSharedDelivery(ctx context.Context, key string, load func() downloader.PostInfo) (downloader.PostInfo, *downloadFlight, func(), error) {
	if err := ctx.Err(); err != nil {
		return downloader.PostInfo{}, nil, nil, err
	}
	inFlightMu.Lock()
	f, exists := inFlightDownloads[key]
	if !exists {
		f = &downloadFlight{ready: make(chan struct{})}
		inFlightDownloads[key] = f
	}
	f.users++
	inFlightMu.Unlock()

	release := sync.OnceFunc(func() { f.release(key) })
	if !exists {
		f.prepare(load)
	} else {
		metrics.RecordShared()
		select {
		case <-f.ready:
		case <-ctx.Done():
			release()
			return downloader.PostInfo{}, nil, nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		release()
		return downloader.PostInfo{}, nil, nil, err
	}
	if f.err != nil {
		release()
		return downloader.PostInfo{}, nil, nil, f.err
	}
	post, err := deliveryPost(f.post)
	if err != nil {
		release()
		return downloader.PostInfo{}, nil, nil, err
	}
	return post, f, release, nil
}

func (f *downloadFlight) publishDelivery(post downloader.PostInfo, sent []gotgbot.Message, article bool) (downloader.DeliveredMedia, bool) {
	delivered, ok := downloader.ExtractDeliveredMedia(sent, post)
	if !ok || delivered.IsArticle() != article {
		return downloader.DeliveredMedia{}, false
	}
	if f != nil {
		ids := delivered.FileIDs()
		if article {
			f.articleIDs.CompareAndSwap(nil, &ids)
		} else {
			f.batchIDs.CompareAndSwap(nil, &ids)
		}
	}
	return delivered, true
}

func mediaWithFileID(media gotgbot.InputMedia, id string) gotgbot.InputMedia {
	switch m := media.(type) {
	case *gotgbot.InputMediaPhoto:
		photo := *m
		photo.Media = gotgbot.InputFileByID(id)
		return &photo
	case *gotgbot.InputMediaVideo:
		video := *m
		video.Media = gotgbot.InputFileByID(id)
		video.Thumbnail = nil
		return &video
	default:
		return media
	}
}

func (f *downloadFlight) reuseBatch(medias []gotgbot.InputMedia, offset int) ([]gotgbot.InputMedia, bool) {
	if f == nil || isCachedMediaBatch(medias) {
		return nil, false
	}
	ids := f.batchIDs.Load()
	if ids == nil || offset < 0 || offset > len(*ids) || len(medias) > len(*ids)-offset {
		return nil, false
	}
	reused := make([]gotgbot.InputMedia, len(medias))
	for i, media := range medias {
		reused[i] = mediaWithFileID(media, (*ids)[offset+i])
	}
	return reused, true
}

func (f *downloadFlight) reuseArticle(medias []gotgbot.InputRichMessageMedia) ([]gotgbot.InputRichMessageMedia, bool) {
	if f == nil || isCachedRichMedia(medias) {
		return nil, false
	}
	ids := f.articleIDs.Load()
	if ids == nil || len(medias) != len(*ids) {
		return nil, false
	}
	reused := slices.Clone(medias)
	for i, item := range reused {
		reused[i].Media = mediaWithFileID(item.Media, (*ids)[i])
	}
	return reused, true
}

func deliveryPost(post downloader.PostInfo) (downloader.PostInfo, error) {
	post.Cleanup = nil
	post.Medias = slices.Clone(post.Medias)
	for i, media := range post.Medias {
		item, err := deliveryMedia(media)
		if err != nil {
			return downloader.PostInfo{}, err
		}
		post.Medias[i] = item
	}
	if post.Article != nil {
		article := *post.Article
		article.Media = slices.Clone(article.Media)
		for i, media := range article.Media {
			item, err := deliveryMedia(media.Media)
			if err != nil {
				return downloader.PostInfo{}, err
			}
			article.Media[i].Media = item
		}
		post.Article = &article
	}
	return post, nil
}

func deliveryMedia(media gotgbot.InputMedia) (gotgbot.InputMedia, error) {
	switch m := media.(type) {
	case *gotgbot.InputMediaPhoto:
		if m == nil {
			return nil, fmt.Errorf("missing shared photo")
		}
		photo := *m
		var err error
		photo.Media, err = deliveryFile(m.Media)
		return &photo, err
	case *gotgbot.InputMediaVideo:
		if m == nil {
			return nil, fmt.Errorf("missing shared video")
		}
		video := *m
		var err error
		video.Media, err = deliveryFile(m.Media)
		if err != nil {
			return nil, err
		}
		video.Thumbnail, err = deliveryFile(m.Thumbnail)
		return &video, err
	default:
		return nil, fmt.Errorf("%w for shared delivery: %T", downloader.ErrUnsupportedMedia, media)
	}
}

func deliveryFile[T gotgbot.InputFileOrString](input T) (T, error) {
	file, ok := any(input).(*gotgbot.FileReader)
	if !ok || file == nil || file.Data == nil {
		return input, nil
	}
	clone := *file
	switch data := file.Data.(type) {
	case *os.File:
		info, err := data.Stat()
		if err != nil {
			return input, err
		}
		clone.Data = io.NewSectionReader(data, 0, info.Size())
	case interface {
		io.ReaderAt
		Size() int64
	}:
		clone.Data = io.NewSectionReader(data, 0, data.Size())
	default:
		return input, fmt.Errorf("%w reader for shared delivery: %T", downloader.ErrUnsupportedMedia, data)
	}
	return any(&clone).(T), nil
}
