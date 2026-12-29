package sudoers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/database"
	"github.com/ruizlenato/smudgelord/internal/lifecycle"
	"github.com/ruizlenato/smudgelord/internal/telegram"
)

const (
	announceProgressInterval = 5 * time.Second
	announceSendInterval     = 35 * time.Millisecond
)

type announceFailure struct {
	ChatID   int64  `json:"chat_id"`
	Stage    string `json:"stage"`
	Category string `json:"category"`
	Error    string `json:"error"`
}

type announceFailureReport struct {
	GeneratedAt   string            `json:"generated_at"`
	Language      string            `json:"language"`
	BroadcastType string            `json:"broadcast_type"`
	Sent          int               `json:"sent"`
	Unsent        int               `json:"unsent"`
	Unknown       int               `json:"delivery_unknown"`
	Failures      []announceFailure `json:"failures"`
}

func announceSendingBlocks() []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		telegram.RichParagraph(telegram.RichBold("Sending…")),
	}
}

func announceProgressBlocks(processed, successCount, errorCount, total int) []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		telegram.RichParagraph(telegram.RichBold("Sending…")),
		telegram.RichParagraph(telegram.RichText(fmt.Sprintf("%d/%d", processed, total))),
		telegram.RichParagraph(
			telegram.RichBold("Sent:"),
			telegram.RichText(fmt.Sprintf(" %d", successCount)),
			telegram.RichText("  "),
			telegram.RichBold("Unconfirmed:"),
			telegram.RichText(fmt.Sprintf(" %d", errorCount)),
		),
	}
}

func announceReportBlocks(successCount, errorCount, unknownCount int) []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		telegram.RichParagraph(
			telegram.RichBold("Messages sent successfully:"),
			telegram.RichText(fmt.Sprintf(" %d", successCount)),
		),
		telegram.RichParagraph(
			telegram.RichBold("Messages unsent:"),
			telegram.RichText(fmt.Sprintf(" %d", errorCount)),
		),
		telegram.RichParagraph(telegram.RichBold("Delivery unknown:"), telegram.RichText(fmt.Sprintf(" %d", unknownCount))),
	}
}

func announceRecipients(lang, broadcastType string) ([]int64, error) {
	var query string
	var args []any
	switch broadcastType {
	case "groups":
		query = "SELECT id FROM chats WHERE language = ?;"
		args = []any{lang}
	case "users":
		query = "SELECT id FROM users WHERE language = ?;"
		args = []any{lang}
	default:
		query = "SELECT id FROM users WHERE language = ? UNION ALL SELECT id FROM chats WHERE language = ?;"
		args = []any{lang, lang}
	}

	rows, err := database.DB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	chatIDs := make([]int64, 0, 64)
	for rows.Next() {
		var chatID int64
		if err := rows.Scan(&chatID); err != nil {
			continue
		}
		chatIDs = append(chatIDs, chatID)
	}

	return chatIDs, rows.Err()
}

func announceBroadcast(b *gotgbot.Bot, chatID, messageID int64, content announceContent, lang, broadcastType string) {
	chatIDs, err := announceRecipients(lang, broadcastType)
	if err != nil {
		slog.Error("Couldn't list announce recipients", "Lang", lang, "Type", broadcastType, "Error", err.Error())
		editAnnounceMessage(b, chatID, messageID, []gotgbot.InputRichBlock{
			telegram.RichParagraph(telegram.RichBold("Broadcast failed:")),
			telegram.RichParagraph(telegram.RichText(err.Error())),
		})
		return
	}

	var successCount, errorCount, unknownCount int
	ctx := lifecycle.ShutdownContext()
	var nextSend time.Time
	failures := make([]announceFailure, 0, 32)
	lastProgress := time.Now()

	for index, target := range chatIDs {
		if waitAnnouncement(ctx, nextSend) != nil {
			return
		}
		nextSend = time.Now().Add(announceSendInterval)
		onPause := func(resume time.Time) {
			blocks := announceProgressBlocks(index, successCount, len(failures), len(chatIDs))
			blocks = append(blocks, telegram.RichParagraph(telegram.RichText("Rate limited. Resuming at "+resume.UTC().Format(time.RFC3339))))
			editAnnounceMessage(b, chatID, messageID, blocks)
		}
		stage, err := sendAnnounce(ctx, b, target, content, onPause)
		if ctx.Err() != nil {
			return
		}
		if wait, limited := announceFloodWait(err); limited && index+1 < len(chatIDs) {
			nextSend = time.Now().Add(wait)
			onPause(nextSend)
			lastProgress = time.Now()
		}
		if err != nil {
			category := announceErrorCategory(err)
			if category == "delivery_unknown" {
				unknownCount++
			} else {
				errorCount++
			}
			failures = append(failures, announceFailure{ChatID: target, Stage: stage, Category: category, Error: err.Error()})
		} else {
			successCount++
		}

		if index+1 < len(chatIDs) && time.Since(lastProgress) >= announceProgressInterval {
			lastProgress = time.Now()
			editAnnounceMessage(b, chatID, messageID, announceProgressBlocks(index+1, successCount, len(failures), len(chatIDs)))
		}
	}

	slog.Info("Announce broadcast finished", "Lang", lang, "Type", broadcastType, "Sent", successCount, "Unsent", errorCount, "Unknown", unknownCount)
	editAnnounceMessage(b, chatID, messageID, announceReportBlocks(successCount, errorCount, unknownCount))

	if len(failures) > 0 {
		sendAnnounceFailureReport(b, failures, successCount, errorCount, unknownCount, lang, broadcastType)
	}
}

func sendAnnounceFailureReport(b *gotgbot.Bot, failures []announceFailure, successCount, errorCount, unknownCount int, lang, broadcastType string) {
	report := announceFailureReport{
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Language:      lang,
		BroadcastType: broadcastType,
		Sent:          successCount,
		Unsent:        errorCount,
		Unknown:       unknownCount,
		Failures:      failures,
	}

	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		slog.Error("Couldn't encode announce failure report", "Error", err.Error())
		return
	}

	filename := fmt.Sprintf("announce-errors-%s.json", time.Now().UTC().Format("20060102-150405"))
	caption := fmt.Sprintf("<b>Announce:</b> %d sent, %d unsent, %d unknown", successCount, errorCount, unknownCount)

	if _, err := b.SendDocument(config.OwnerID, gotgbot.InputFileByReader(filename, bytes.NewReader(data)), &gotgbot.SendDocumentOpts{
		Caption:   caption,
		ParseMode: gotgbot.ParseModeHTML,
	}); err != nil {
		slog.Error("Couldn't send announce failure report", "Error", err.Error())
	}
}
