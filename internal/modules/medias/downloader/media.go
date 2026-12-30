package downloader

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/ruizlenato/smudgelord/internal/ffmpeg"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
)

// MergeAudioVideoFiles merges video and audio temp files using ffmpeg and returns
// the merged file. The caller must call the returned cleanup function when done.
func MergeAudioVideoFiles(videoPath, audioPath string) (*os.File, func(), error) {
	ctx := lifecycle.ShutdownContext()
	var estimatedSize int64
	for _, path := range []string{videoPath, audioPath} {
		info, err := os.Stat(path)
		if err != nil {
			return nil, nil, err
		}
		estimatedSize += min(info.Size(), MaxBigVideoSize-estimatedSize)
	}
	return muxMediaFile(ctx, 2*time.Minute, "merge-output-*.mp4", estimatedSize, MaxBigVideoSize,
		"-i", videoPath,
		"-i", audioPath,
		"-c", "copy",
		"-shortest",
	)
}

func muxMediaFile(ctx context.Context, timeout time.Duration, pattern string, estimatedSize, limit int64, args ...string) (*os.File, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if err := CheckDiskSpace(min(estimatedSize, limit)); err != nil {
		return nil, nil, err
	}
	tempOutput, err := os.CreateTemp("", pattern)
	if err != nil {
		return nil, nil, err
	}
	tempOutputName := tempOutput.Name()
	if err := tempOutput.Close(); err != nil {
		_ = os.Remove(tempOutputName)
		return nil, nil, err
	}

	args = append(args, "-fs", strconv.FormatInt(limit+1, 10), "-y", tempOutputName)
	res, err := ffmpeg.Run(ctx, timeout, nil, args...)

	if err != nil {
		info, statErr := os.Stat(tempOutputName)
		_ = os.Remove(tempOutputName)
		if ctx.Err() == nil && statErr == nil {
			if sizeErr := checkMediaSize(info.Size(), limit); sizeErr != nil {
				return nil, nil, sizeErr
			}
		}
		if res.Stderr != "" {
			return nil, nil, fmt.Errorf("%w: %s", err, res.Stderr)
		}
		return nil, nil, err
	}

	outFile, err := os.Open(tempOutputName)
	if err != nil {
		_ = os.Remove(tempOutputName)
		return nil, nil, err
	}

	outFile, err = verifyMediaFile(ctx, outFile, limit)
	if err != nil {
		return nil, nil, err
	}
	return outFile, tempFileCleanup(outFile), nil
}

func verifyMediaFile(ctx context.Context, file *os.File, limit int64) (*os.File, error) {
	info, err := file.Stat()
	if err == nil {
		err = checkMediaSize(info.Size(), limit)
		if err == nil && info.Size() == 0 {
			err = fmt.Errorf("empty media output")
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		tempFileCleanup(file)()
		return nil, err
	}
	return file, nil
}
