package medias

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"sync"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/modules/medias/downloader"
)

type downloadFlight struct {
	ready chan struct{}
	users int
	post  downloader.PostInfo
	err   error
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
	f.post = load()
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

func acquireSharedPost(ctx context.Context, key string, load func() downloader.PostInfo) (downloader.PostInfo, func(), error) {
	if err := ctx.Err(); err != nil {
		return downloader.PostInfo{}, nil, err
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
		select {
		case <-f.ready:
		case <-ctx.Done():
			release()
			return downloader.PostInfo{}, nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		release()
		return downloader.PostInfo{}, nil, err
	}
	if f.err != nil {
		release()
		return downloader.PostInfo{}, nil, f.err
	}
	post, err := deliveryPost(f.post)
	if err != nil {
		release()
		return downloader.PostInfo{}, nil, err
	}
	return post, release, nil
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
		return nil, fmt.Errorf("unsupported shared media: %T", media)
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
		return input, fmt.Errorf("unsupported shared reader: %T", data)
	}
	return any(&clone).(T), nil
}
