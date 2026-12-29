package utils

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	maxConcurrentFFmpeg  = 2
	maxFFmpegStderrBytes = 32 * 1024
	DefaultFFmpegTimeout = 90 * time.Second
)

var (
	ffmpegSem   = make(chan struct{}, maxConcurrentFFmpeg)
	shutdownCtx = context.Background()
	shutdownMu  sync.RWMutex
)

func SetShutdownContext(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	shutdownMu.Lock()
	shutdownCtx = ctx
	shutdownMu.Unlock()
}

func ShutdownContext() context.Context {
	shutdownMu.RLock()
	defer shutdownMu.RUnlock()
	return shutdownCtx
}

type FFmpegResult struct {
	Stdout []byte
	Stderr string
}

type ffmpegStderrTail struct {
	data [maxFFmpegStderrBytes]byte
	next int
	full bool
}

func (tail *ffmpegStderrTail) Write(p []byte) (int, error) {
	n := len(p)
	if n >= len(tail.data) {
		copy(tail.data[:], p[n-len(tail.data):])
		tail.next, tail.full = 0, true
		return n, nil
	}
	first := copy(tail.data[tail.next:], p)
	copy(tail.data[:], p[first:])
	tail.next += n
	if tail.next >= len(tail.data) {
		tail.next -= len(tail.data)
		tail.full = true
	}
	return n, nil
}

func (tail *ffmpegStderrTail) String() string {
	if !tail.full {
		return string(tail.data[:tail.next])
	}
	return string(tail.data[tail.next:]) + string(tail.data[:tail.next])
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
	if err := ctx.Err(); err != nil {
		return FFmpegResult{}, err
	}

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Stdin = stdin
	var stdout bytes.Buffer
	var stderr ffmpegStderrTail
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cancelProcess := cmd.Cancel
	var interrupted error
	cmd.Cancel = func() error {
		err := cancelProcess()
		if err == nil {
			interrupted = ctx.Err()
		}
		return err
	}
	err := cmd.Run()
	if interrupted != nil {
		err = interrupted
	}
	return FFmpegResult{
		Stdout: stdout.Bytes(),
		Stderr: strings.TrimSpace(stderr.String()),
	}, err
}
