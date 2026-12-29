package telegram

import (
	"log/slog"

	"github.com/PaulSonOfLars/gotgbot/v2"
)

func IsGroupChat(chat *gotgbot.Chat) bool {
	return chat != nil && IsGroupLikeChat(chat.Type)
}

func IsPrivateChat(chat *gotgbot.Chat) bool {
	return chat != nil && chat.Type == gotgbot.ChatTypePrivate
}

func IsAnonymousAdmin(sender *gotgbot.Sender) bool {
	return sender != nil && sender.IsAnonymousAdmin()
}

func IsGroupAdmin(b *gotgbot.Bot, chatID, userID int64, sender *gotgbot.Sender) bool {
	if IsAnonymousAdmin(sender) {
		return true
	}
	if userID == 0 {
		return false
	}
	member, err := b.GetChatMember(chatID, userID, nil)
	if err != nil {
		slog.Info("Couldn't check chat member admin status", "ChatID", chatID, "UserID", userID, "Error", err.Error())
		return false
	}
	switch member.GetStatus() {
	case gotgbot.ChatMemberStatusCreator, gotgbot.ChatMemberStatusAdministrator:
		return true
	default:
		return false
	}
}

func IsGroupLikeChat(chatType string) bool {
	return chatType == gotgbot.ChatTypeGroup || chatType == gotgbot.ChatTypeSupergroup
}
