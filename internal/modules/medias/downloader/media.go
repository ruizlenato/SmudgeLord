package downloader

import (
	"fmt"
	"os"
	"time"

	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

// MergeAudioVideoFiles merges video and audio temp files using ffmpeg and returns
// the merged file. The caller must call the returned cleanup function when done.
func MergeAudioVideoFiles(videoPath, audioPath string) (*os.File, func(), error) {
	tempOutput, err := os.CreateTemp("", "merge-output-*.mp4")
	if err != nil {
		return nil, nil, err
	}
	tempOutputName := tempOutput.Name()
	_ = tempOutput.Close()

	res, err := utils.RunFFmpeg(lifecycle.ShutdownContext(), 2*time.Minute, nil,
		"-i", videoPath,
		"-i", audioPath,
		"-c", "copy",
		"-shortest",
		"-y", tempOutputName,
	)

	if err != nil {
		os.Remove(tempOutputName)
		if res.Stderr != "" {
			return nil, nil, fmt.Errorf("%w: %s", err, res.Stderr)
		}
		return nil, nil, err
	}

	outFile, err := os.Open(tempOutputName)
	if err != nil {
		os.Remove(tempOutputName)
		return nil, nil, err
	}

	cleanup := func() {
		_ = outFile.Close()
		_ = os.Remove(tempOutputName)
	}
	return outFile, cleanup, nil
}
