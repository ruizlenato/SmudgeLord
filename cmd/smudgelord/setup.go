package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/database"
	"github.com/ruizlenato/smudgelord/internal/database/cache"
	"github.com/ruizlenato/smudgelord/internal/localization"
)

func initializeServices(b *gotgbot.Bot, ctx context.Context, logChatID int64) error {
	cleanupStaleTempFiles()

	slog.Info("loading languages")
	if err := localization.LoadLanguages(); err != nil {
		return fmt.Errorf("load languages: %w", err)
	}
	slog.Info("languages loaded", "count", len(database.AvailableLocales))

	slog.Info("opening database", "path", config.DatabaseFile)
	if err := database.Open(config.DatabaseFile); err != nil {
		return fmt.Errorf("open database: %w", err)
	}

	slog.Info("creating database tables")
	if err := database.CreateTables(); err != nil {
		return fmt.Errorf("create tables: %w", err)
	}
	slog.Info("database ready")

	if !config.RedisEnabled {
		slog.Info("Redis disabled, using in-memory cache")
	} else if err := cache.RedisClient(config.RedisAddr, config.RedisPassword, config.RedisDB); err != nil {
		slog.Warn("Redis unavailable, using in-memory cache", "error", err)
	} else {
		slog.Info("Redis cache connected")
	}

	slog.Info("services initialized")
	startDatabaseBackupRoutine(ctx, b, logChatID)
	return nil
}

const (
	maxTelegramMessageRunes = 4096
	telegramCodeOpen        = "\n<pre><code class=\"language-json\">"
	telegramCodeClose       = "</code></pre>"
)

type attrEntry struct {
	groups []string
	attr   slog.Attr
}

type telegramLogState struct {
	mu     sync.RWMutex
	closed bool
	logCh  chan string
	done   chan struct{}
	once   sync.Once
}

type ColorHandler struct {
	handler  slog.Handler
	out      io.Writer
	mu       *sync.Mutex
	wdParent string
	colors   map[slog.Level]string
	opts     *slog.HandlerOptions
	b        *gotgbot.Bot
	chatID   int64
	tg       *telegramLogState
	attrs    []attrEntry
	groups   []string
}

func NewColorHandler(out io.Writer, opts *slog.HandlerOptions, b *gotgbot.Bot, chatID int64) *ColorHandler {
	if opts == nil {
		opts = &slog.HandlerOptions{}
	}

	wdParent := ""
	if wd, err := os.Getwd(); err == nil {
		wdParent = filepath.Dir(wd)
	}

	h := &ColorHandler{
		handler:  slog.NewTextHandler(out, opts),
		out:      out,
		mu:       &sync.Mutex{},
		wdParent: wdParent,
		opts:     opts,
		b:        b,
		chatID:   chatID,
		colors: map[slog.Level]string{
			slog.LevelError: "\033[0;31m",
			slog.LevelWarn:  "\033[0;33m",
			slog.LevelInfo:  "\033[0;36m",
			slog.LevelDebug: "\033[0;32m",
		},
	}

	if b != nil && chatID != 0 {
		h.tg = &telegramLogState{
			logCh: make(chan string, 64),
			done:  make(chan struct{}),
		}
		go h.telegramLogWorker()
	}

	return h
}

func (h *ColorHandler) Close() {
	if h == nil || h.tg == nil {
		return
	}

	h.tg.once.Do(func() {
		h.tg.mu.Lock()
		h.tg.closed = true
		close(h.tg.logCh)
		h.tg.mu.Unlock()
		<-h.tg.done
	})
}

func (h *ColorHandler) telegramLogWorker() {
	defer close(h.tg.done)
	for msg := range h.tg.logCh {
		_, err := h.b.SendMessage(h.chatID, msg, &gotgbot.SendMessageOpts{
			ParseMode:   gotgbot.ParseModeHTML,
			RequestOpts: &gotgbot.RequestOpts{Timeout: 5 * time.Second},
		})
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "failed to send slog to telegram: %v\n", err)
		}
	}
}

func normalizeAttrValue(v any) any {
	if err, ok := v.(error); ok {
		return err.Error()
	}
	return v
}

func addAttrToMap(target map[string]any, groups []string, a slog.Attr) bool {
	a.Value = a.Value.Resolve()
	if a.Equal(slog.Attr{}) {
		return false
	}

	if a.Value.Kind() == slog.KindGroup {
		groupAttrs := a.Value.Group()
		if len(groupAttrs) == 0 {
			return false
		}
		nextGroups := groups
		if a.Key != "" {
			nextGroups = append(slices.Clone(groups), a.Key)
		}
		added := false
		for _, ga := range groupAttrs {
			if addAttrToMap(target, nextGroups, ga) {
				added = true
			}
		}
		return added
	}

	if a.Key == "" {
		return false
	}

	curr := target
	for _, g := range groups {
		next, ok := curr[g].(map[string]any)
		if !ok {
			next = make(map[string]any)
			curr[g] = next
		}
		curr = next
	}
	curr[a.Key] = normalizeAttrValue(a.Value.Any())
	return true
}

func (h *ColorHandler) Handle(ctx context.Context, r slog.Record) error {
	timestamp := r.Time.Format("[01/02 15:04]")
	colorCode, ok := h.colors[r.Level]
	if !ok {
		colorCode = "\033[0m"
	}

	colorReset := "\033[0m"
	colorGray := "\033[90m"
	colorWhiteBold := "\033[1;37m"

	attrs := make(map[string]any)
	if h.opts.AddSource {
		if pc := r.PC; pc != 0 {
			fs := runtime.Frame{}
			frames := runtime.CallersFrames([]uintptr{pc})
			if frame, _ := frames.Next(); frame != (runtime.Frame{}) {
				fs = runtime.Frame{File: frame.File, Line: frame.Line}
			}

			file := fs.File
			if h.wdParent != "" {
				if rel, err := filepath.Rel(h.wdParent, file); err == nil {
					file = "./" + rel
				}
			}
			attrs["Source"] = file + ":" + strconv.Itoa(fs.Line)
		}
	}

	hasAttrs := false
	for _, entry := range h.attrs {
		if addAttrToMap(attrs, entry.groups, entry.attr) {
			hasAttrs = true
		}
	}

	r.Attrs(func(a slog.Attr) bool {
		if addAttrToMap(attrs, h.groups, a) {
			hasAttrs = true
		}
		return true
	})

	var jsonAttrs string
	if hasAttrs {
		jsonBytes, err := json.MarshalIndent(attrs, "", "  ")
		if err == nil {
			jsonAttrs = string(jsonBytes)
		}
	}

	terminalAttrs := ""
	if jsonAttrs != "" {
		terminalAttrs = " " + jsonAttrs
	}

	msg := fmt.Sprintf("%s%s %s%s%s: %s%s%s\n",
		colorGray,
		timestamp,
		colorCode,
		r.Level.String(),
		colorWhiteBold,
		r.Message,
		colorReset,
		terminalAttrs,
	)

	h.mu.Lock()
	_, err := h.out.Write([]byte(msg))
	h.mu.Unlock()
	h.sendToTelegram(r, jsonAttrs)
	return err
}

func escapeAndTruncate(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	escaped := html.EscapeString(s)
	if utf8.RuneCountInString(escaped) <= maxRunes {
		return escaped
	}
	if maxRunes <= 3 {
		return strings.Repeat(".", maxRunes)
	}
	limit := maxRunes - 3
	var b strings.Builder
	count := 0
	for _, r := range s {
		enc := html.EscapeString(string(r))
		n := utf8.RuneCountInString(enc)
		if count+n > limit {
			break
		}
		b.WriteString(enc)
		count += n
	}
	b.WriteString("...")
	return b.String()
}

func formatTelegramMessage(level slog.Level, msg string, jsonAttrs string) string {
	prefix := fmt.Sprintf("<b>%s</b>: ", strings.ToUpper(level.String()))
	remaining := maxTelegramMessageRunes - utf8.RuneCountInString(prefix)
	if jsonAttrs == "" {
		return prefix + escapeAndTruncate(msg, remaining)
	}

	escapedMsg := html.EscapeString(msg)
	escapedMsgLen := utf8.RuneCountInString(escapedMsg)
	codeTagsLen := utf8.RuneCountInString(telegramCodeOpen) + utf8.RuneCountInString(telegramCodeClose)
	if escapedMsgLen+codeTagsLen+3 >= remaining {
		return prefix + escapeAndTruncate(msg, remaining)
	}

	attrsBudget := remaining - escapedMsgLen - codeTagsLen
	return prefix + escapedMsg + telegramCodeOpen + escapeAndTruncate(jsonAttrs, attrsBudget) + telegramCodeClose
}

func (h *ColorHandler) sendToTelegram(r slog.Record, jsonAttrs string) {
	if h.b == nil || h.chatID == 0 || h.tg == nil {
		return
	}

	if r.Level == slog.LevelDebug || r.Level == slog.LevelInfo {
		return
	}

	message := formatTelegramMessage(r.Level, r.Message, jsonAttrs)

	h.tg.mu.RLock()
	if !h.tg.closed {
		select {
		case h.tg.logCh <- message:
		default:
		}
	}
	h.tg.mu.RUnlock()
}

func (h *ColorHandler) clone() *ColorHandler {
	return &ColorHandler{
		handler:  h.handler,
		out:      h.out,
		mu:       h.mu,
		wdParent: h.wdParent,
		opts:     h.opts,
		b:        h.b,
		chatID:   h.chatID,
		colors:   h.colors,
		tg:       h.tg,
		attrs:    slices.Clone(h.attrs),
		groups:   slices.Clone(h.groups),
	}
}

func (h *ColorHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	clone := h.clone()
	clone.handler = h.handler.WithAttrs(attrs)
	for _, a := range attrs {
		clone.attrs = append(clone.attrs, attrEntry{
			groups: clone.groups,
			attr:   a,
		})
	}
	return clone
}

func (h *ColorHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	clone := h.clone()
	clone.handler = h.handler.WithGroup(name)
	clone.groups = append(clone.groups, name)
	return clone
}

func (h *ColorHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.handler.Enabled(ctx, level)
}

func startDatabaseBackupRoutine(ctx context.Context, b *gotgbot.Bot, logChatID int64) {
	if b == nil || logChatID == 0 || config.DatabaseFile == "" {
		return
	}

	ticker := time.NewTicker(time.Hour)

	go func() {
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := sendDatabaseBackup(b, logChatID); err != nil {
					slog.Error("failed to send database backup", "error", err.Error())
				}
			}
		}
	}()
}

func sendDatabaseBackup(b *gotgbot.Bot, logChatID int64) error {
	backupPath, err := database.CreateBackupFile()
	if err != nil {
		return err
	}

	defer func() {
		if err := os.Remove(backupPath); err != nil {
			slog.Warn("failed to remove temporary backup file", "path", backupPath, "error", err.Error())
		}
	}()

	backupFile, err := os.Open(backupPath)
	if err != nil {
		return fmt.Errorf("open backup file: %w", err)
	}
	defer func() { _ = backupFile.Close() }()

	_, err = b.SendDocument(logChatID, gotgbot.InputFileByReader(filepath.Base(backupPath), backupFile), &gotgbot.SendDocumentOpts{
		Caption:   "<b>DATABASE BACKUP</b>",
		ParseMode: gotgbot.ParseModeHTML,
		RequestOpts: &gotgbot.RequestOpts{
			Timeout: 30 * time.Second,
		},
	})
	if err != nil {
		return fmt.Errorf("send backup to telegram: %w", err)
	}

	return nil
}

func cleanupStaleTempFiles() {
	patterns := []string{
		"smudgelord-media-*",
		"SmudgeLord*.mp4",
		"merge-output-*.mp4",
		"Smudgeinput_*.mp4",
	}
	removed := 0
	for _, pattern := range patterns {
		matches, err := filepath.Glob(filepath.Join(os.TempDir(), pattern))
		if err != nil {
			continue
		}
		for _, path := range matches {
			if err := os.Remove(path); err == nil {
				removed++
			}
		}
	}
	if removed > 0 {
		slog.Info("cleaned up stale temp files", "count", removed)
	}
}
