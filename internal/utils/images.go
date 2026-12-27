package utils

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os/exec"
	"strconv"

	"github.com/anthonynsimon/bild/transform"
	_ "golang.org/x/image/webp"
)

const MaxStaticStickerBytes = 512 * 1024

func ResizeSticker(input []byte) ([]byte, string, error) {
	img, _, err := image.Decode(bytes.NewReader(input))
	if err != nil {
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

	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestCompression}
	if err := encoder.Encode(&buf, resizedImg); err != nil {
		return nil, "", err
	}

	pngBytes := buf.Bytes()
	if len(pngBytes) <= MaxStaticStickerBytes {
		return pngBytes, ".png", nil
	}

	webpBytes, err := encodeStickerWebP(pngBytes)
	if err != nil {
		return nil, "", err
	}
	return webpBytes, ".webp", nil
}

func encodeStickerWebP(pngBytes []byte) ([]byte, error) {
	qualities := []int{90, 80, 70, 60, 50}
	var lastSize int
	for _, quality := range qualities {
		cmd := exec.Command(
			"ffmpeg", "-loglevel", "error",
			"-f", "png_pipe", "-i", "pipe:0",
			"-c:v", "libwebp",
			"-quality", strconv.Itoa(quality),
			"-compression_level", "6",
			"-f", "webp", "pipe:1",
		)
		cmd.Stdin = bytes.NewReader(pngBytes)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("ffmpeg webp encode (q=%d): %w: %s", quality, err, stderr.String())
		}
		lastSize = stdout.Len()
		if lastSize > 0 && lastSize <= MaxStaticStickerBytes {
			return stdout.Bytes(), nil
		}
	}
	return nil, fmt.Errorf("static sticker too big after webp compression: %d bytes (limit: %d)", lastSize, MaxStaticStickerBytes)
}

func processThumbnailImage(img image.Image) ([]byte, error) {
	var buf bytes.Buffer

	originalWidth := img.Bounds().Dx()
	originalHeight := img.Bounds().Dy()
	if originalWidth <= 0 || originalHeight <= 0 {
		return nil, fmt.Errorf("invalid image dimensions: %dx%d", originalWidth, originalHeight)
	}
	if originalWidth > 320 || originalHeight > 320 {
		aspectRatio := float64(originalWidth) / float64(originalHeight)
		var newWidth, newHeight int
		if originalWidth > originalHeight {
			newWidth = 320
			newHeight = max(1, int(float64(newWidth)/aspectRatio))
		} else {
			newHeight = 320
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
		if int64(buf.Len()) <= 200*1024 {
			break
		}
	}

	return buf.Bytes(), nil
}

func ResizeThumbnail(input []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(input))
	if err != nil {
		return nil, err
	}
	return processThumbnailImage(img)
}

func ReencodeImage(input []byte) ([]byte, error) {
	img, _, err := image.Decode(bytes.NewReader(input))
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	switch img.(type) {
	case *image.NRGBA, *image.NRGBA64, *image.RGBA, *image.RGBA64, *image.Paletted:
		if err := png.Encode(&buf, img); err != nil {
			return nil, err
		}
	default:
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
			return nil, err
		}
	}

	return buf.Bytes(), nil
}
