package images

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"strconv"
	"time"

	"github.com/anthonynsimon/bild/transform"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/ruizlenato/smudgelord/internal/ffmpeg"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
)

const MaxStaticStickerBytes = 512 * 1024

func ResizeSticker(input []byte) ([]byte, string, error) {
	ctx := lifecycle.ShutdownContext()
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	img, _, err := image.Decode(bytes.NewReader(input))
	if err != nil {
		return nil, "", err
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	var targetW, targetH int
	if w >= h {
		targetW = 512
		targetH = max(1, int(math.Round(float64(h)*512.0/float64(w))))
	} else {
		targetH = 512
		targetW = max(1, int(math.Round(float64(w)*512.0/float64(h))))
	}
	resizedImg := transform.Resize(img, targetW, targetH, transform.Lanczos)
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}

	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	if err := encoder.Encode(&buf, resizedImg); err != nil {
		return nil, "", err
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}

	pngBytes := buf.Bytes()
	if len(pngBytes) <= MaxStaticStickerBytes {
		return pngBytes, ".png", nil
	}

	webpBytes, err := encodeStickerWebP(ctx, pngBytes)
	if err != nil {
		return nil, "", err
	}
	return webpBytes, ".webp", nil
}

func encodeStickerWebP(ctx context.Context, pngBytes []byte) ([]byte, error) {
	qualities := []int{90, 80, 70, 60, 50}
	var lastSize int
	for _, quality := range qualities {
		res, err := ffmpeg.Run(
			ctx,
			30*time.Second,
			bytes.NewReader(pngBytes),
			"-loglevel", "error",
			"-f", "png_pipe", "-i", "pipe:0",
			"-c:v", "libwebp",
			"-quality", strconv.Itoa(quality),
			"-compression_level", "6",
			"-f", "webp", "pipe:1",
		)
		if err != nil {
			return nil, fmt.Errorf("ffmpeg webp encode (q=%d): %w: %s", quality, err, res.Stderr)
		}
		lastSize = len(res.Stdout)
		if lastSize > 0 && lastSize <= MaxStaticStickerBytes {
			return res.Stdout, nil
		}
	}
	return nil, fmt.Errorf("static sticker too big after webp compression: %d bytes (limit: %d)", lastSize, MaxStaticStickerBytes)
}

const (
	thumbnailMaxInputPixels = 32_000_000
	thumbnailMaxInputSide   = 16_384
	thumbnailMaxDimension   = 320
	thumbnailMaxBytes       = 200 * 1024
)

func processThumbnailImage(img image.Image) ([]byte, error) {
	var buf bytes.Buffer

	originalWidth := img.Bounds().Dx()
	originalHeight := img.Bounds().Dy()
	if originalWidth <= 0 || originalHeight <= 0 {
		return nil, fmt.Errorf("invalid image dimensions: %dx%d", originalWidth, originalHeight)
	}
	if originalWidth > thumbnailMaxDimension || originalHeight > thumbnailMaxDimension {
		aspectRatio := float64(originalWidth) / float64(originalHeight)
		var newWidth, newHeight int
		if originalWidth > originalHeight {
			newWidth = thumbnailMaxDimension
			newHeight = max(1, int(float64(newWidth)/aspectRatio))
		} else {
			newHeight = thumbnailMaxDimension
			newWidth = max(1, int(float64(newHeight)*aspectRatio))
		}
		img = transform.Resize(img, newWidth, newHeight, transform.Linear)
	}

	qualities := []int{85, 70, 50, 30, 15}
	for _, quality := range qualities {
		buf.Reset()
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, err
		}
		if buf.Len() <= thumbnailMaxBytes {
			return buf.Bytes(), nil
		}
	}

	return nil, fmt.Errorf("JPEG thumbnail exceeds %d bytes", thumbnailMaxBytes)
}

func ResizeThumbnail(input []byte) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(input))
	if err != nil {
		return nil, fmt.Errorf("read thumbnail dimensions: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || max(cfg.Width, cfg.Height) > thumbnailMaxInputSide || cfg.Width > thumbnailMaxInputPixels/cfg.Height {
		return nil, fmt.Errorf("unsupported thumbnail dimensions: %dx%d", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(input))
	if err != nil {
		return nil, err
	}
	if !img.Bounds().In(image.Rect(0, 0, cfg.Width, cfg.Height)) {
		return nil, fmt.Errorf("unexpected decoded thumbnail bounds: %v", img.Bounds())
	}
	return processThumbnailImage(img)
}

const (
	telegramPhotoMaxBytes        = 10 * 1024 * 1024
	telegramPhotoMaxDimensionSum = 10_000
	telegramPhotoMaxRatio        = 20
	telegramPhotoMaxInputPixels  = 32_000_000
	telegramPhotoMaxOutputPixels = 16_000_000
)

var errTelegramPhotoTooLarge = errors.New("JPEG exceeds Telegram's 10 MiB photo limit")

func NormalizeTelegramPhoto(r io.ReadSeeker, force bool) ([]byte, error) {
	size, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, fmt.Errorf("measure Telegram photo: %w", err)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewind Telegram photo: %w", err)
	}
	cfg, _, err := image.DecodeConfig(io.LimitReader(r, size))
	if err != nil {
		return nil, fmt.Errorf("read Telegram photo dimensions: %w", err)
	}
	width, height := cfg.Width, cfg.Height
	if width <= 0 || height <= 0 || width > telegramPhotoMaxInputPixels/height {
		return nil, fmt.Errorf("unsupported Telegram photo dimensions: %dx%d", width, height)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewind Telegram photo: %w", err)
	}
	if !force && size <= telegramPhotoMaxBytes && width+height <= telegramPhotoMaxDimensionSum &&
		max(width, height) <= telegramPhotoMaxRatio*min(width, height) {
		return nil, nil
	}

	src, _, err := image.Decode(io.LimitReader(r, size))
	if err != nil {
		return nil, fmt.Errorf("decode Telegram photo: %w", err)
	}
	photoBounds := image.Rect(0, 0, width, height)
	if bounds := src.Bounds(); bounds.Empty() || !bounds.In(photoBounds) {
		return nil, fmt.Errorf("unexpected decoded Telegram photo bounds: %v", bounds)
	} else if bounds != photoBounds {
		src = telegramPhotoFrame{Image: src, canvas: photoBounds}
	}
	canvas, content := telegramPhotoLayout(width, height)
	dst := image.NewRGBA(canvas)
	draw.Draw(dst, canvas, image.White, image.Point{}, draw.Src)
	if content.Size() == photoBounds.Size() {
		draw.Draw(dst, content, src, photoBounds.Min, draw.Over)
	} else {
		draw.ApproxBiLinear.Scale(dst, content, src, photoBounds, draw.Over, nil)
	}
	return encodeTelegramPhotoJPEG(dst)
}

type telegramPhotoFrame struct {
	image.Image
	canvas image.Rectangle
}

func (f telegramPhotoFrame) Bounds() image.Rectangle { return f.canvas }

func (f telegramPhotoFrame) ColorModel() color.Model { return color.NRGBAModel }

func (f telegramPhotoFrame) At(x, y int) color.Color {
	if !image.Pt(x, y).In(f.Image.Bounds()) {
		return color.Transparent
	}
	return f.Image.At(x, y)
}

func telegramPhotoLayout(width, height int) (canvas, content image.Rectangle) {
	long, short := max(width, height), min(width, height)
	dimensions := func(targetLong int) (targetShort, paddedShort int) {
		targetShort = max(1, int((int64(short)*int64(targetLong)+int64(long)/2)/int64(long)))
		paddedShort = max(targetShort, (targetLong+telegramPhotoMaxRatio-1)/telegramPhotoMaxRatio)
		return targetShort, paddedShort
	}
	low, high := 1, min(long, telegramPhotoMaxDimensionSum-1)
	for low < high {
		middle := (low + high + 1) / 2
		_, paddedShort := dimensions(middle)
		if middle+paddedShort <= telegramPhotoMaxDimensionSum && middle*paddedShort <= telegramPhotoMaxOutputPixels {
			low = middle
		} else {
			high = middle - 1
		}
	}
	targetShort, paddedShort := dimensions(low)
	offset := (paddedShort - targetShort) / 2
	if width >= height {
		return image.Rect(0, 0, low, paddedShort), image.Rect(0, offset, low, offset+targetShort)
	}
	return image.Rect(0, 0, paddedShort, low), image.Rect(offset, 0, offset+targetShort, low)
}

type telegramPhotoJPEGBuffer struct {
	buffer bytes.Buffer
}

func (b *telegramPhotoJPEGBuffer) Write(p []byte) (int, error) {
	if len(p) > telegramPhotoMaxBytes-b.buffer.Len() {
		return 0, errTelegramPhotoTooLarge
	}
	return b.buffer.Write(p)
}

func encodeTelegramPhotoJPEG(img image.Image) ([]byte, error) {
	var buf telegramPhotoJPEGBuffer
	for _, quality := range [...]int{90, 80, 70, 55, 40, 25, 10} {
		buf.buffer.Reset()
		err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
		if err == nil {
			return buf.buffer.Bytes(), nil
		}
		if !errors.Is(err, errTelegramPhotoTooLarge) {
			return nil, fmt.Errorf("encode Telegram photo: %w", err)
		}
	}
	return nil, errTelegramPhotoTooLarge
}
