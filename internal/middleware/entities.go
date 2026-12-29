package middleware

import (
	"log/slog"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"

	"github.com/ruizlenato/smudgelord/internal/database"
)

func SaveUsers(_ *gotgbot.Bot, ctx *ext.Context) error {
	if ctx == nil || ctx.Update == nil {
		return nil
	}

	var chatID int64
	var chatType string
	var sender *gotgbot.User

	update := ctx.Update
	switch {
	case update.Message != nil:
		chatID = update.Message.Chat.Id
		chatType = update.Message.Chat.Type
		sender = update.Message.From
	case update.CallbackQuery != nil:
		callback := update.CallbackQuery
		sender = &callback.From
		if callback.Message != nil {
			chat := callback.Message.GetChat()
			chatID = chat.Id
			chatType = chat.Type
		}
	case update.InlineQuery != nil:
		sender = &update.InlineQuery.From
		chatID = sender.Id
		chatType = gotgbot.ChatTypePrivate
	}

	if chatID == 0 || sender == nil {
		return nil
	}

	var save func() error
	switch chatType {
	case gotgbot.ChatTypePrivate:
		if database.UserMatchesUsername(chatID, sender.Username) {
			return nil
		}
		save = func() error { return database.UpsertUser(chatID, sender.Username, sender.LanguageCode) }
	case gotgbot.ChatTypeGroup, gotgbot.ChatTypeSupergroup:
		if database.GroupExists(chatID) {
			return nil
		}
		save = func() error { return database.InsertGroup(chatID) }
	default:
		return nil
	}

	slog.Debug("Chat does not exist in database, saving...", "ChatID", chatID, "ChatType", chatType)
	if err := save(); err != nil {
		slog.Error("Error saving chat", "error", err.Error())
	}
	return nil
}
