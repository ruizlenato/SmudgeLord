package utils

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"os/exec"
	"strconv"

	"github.com/anthonynsimon/bild/transform"
	"golang.org/x/image/webp"
)

const MaxStaticStickerBytes = 512 * 1024

func ResizeSticker(input []byte) ([]byte, string, error) {
	img, err := decodeImage(bytes.NewReader(input))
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
	if originalWidth > 320 || originalHeight > 320 {
		aspectRatio := float64(originalWidth) / float64(originalHeight)
		var newWidth, newHeight int
		if originalWidth > originalHeight {
			newWidth = 320
			newHeight = int(float64(newWidth) / aspectRatio)
		} else {
			newHeight = 320
			newWidth = int(float64(newHeight) * aspectRatio)
		}
		img = transform.Resize(img, newWidth, newHeight, transform.Linear)
	}

	quality := 100
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		return nil, err
	}

	for int64(buf.Len()) > 200*1024 && quality > 10 {
		quality -= 10
		buf.Reset()
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
			return nil, err
		}
	}

	return buf.Bytes(), nil
}

func ResizeThumbnail(input []byte) ([]byte, error) {
	img, err := decodeImage(bytes.NewReader(input))
	if err != nil {
		return nil, err
	}
	return processThumbnailImage(img)
}

func ReencodeImage(input []byte) ([]byte, error) {
	img, err := decodeImage(bytes.NewReader(input))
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

func decodeImage(r *bytes.Reader) (image.Image, error) {
	header := make([]byte, 12)
	n, err := r.Read(header)
	if err != nil || n < 12 {
		return nil, err
	}

	r.Seek(0, 0)

	if len(header) >= 12 && string(header[0:4]) == "RIFF" && string(header[8:12]) == "WEBP" {
		return webp.Decode(r)
	}

	img, _, err := image.Decode(r)
	return img, err
}
