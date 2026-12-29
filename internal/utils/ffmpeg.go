package utils

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"strings"
	"time"
)

const (
	maxConcurrentFFmpeg  = 2
	DefaultFFmpegTimeout = 90 * time.Second
)

var ffmpegSem = make(chan struct{}, maxConcurrentFFmpeg)

type FFmpegResult struct {
	Stdout []byte
	Stderr string
}

func RunFFmpeg(ctx context.Context, timeout time.Duration, stdin io.Reader, args ...string) (FFmpegResult, error) {
	return runFFmpegWithSem(ctx, timeout, ffmpegSem, stdin, args...)
}

func runFFmpegWithSem(ctx context.Context, timeout time.Duration, sem chan struct{}, stdin io.Reader, args ...string) (FFmpegResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		case <-ctx.Done():
			return FFmpegResult{}, ctx.Err()
		}
	}

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Stdin = stdin
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return FFmpegResult{
		Stdout: stdout.Bytes(),
		Stderr: strings.TrimSpace(stderr.String()),
	}, err
}
