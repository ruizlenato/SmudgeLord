package medias

import (
	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/database"
	"github.com/ruizlenato/smudgelord/internal/telegram"
)

func mediaConfig(chat gotgbot.Chat) database.ChatMediaConfig {
	if !telegram.IsPrivateChat(&chat) {
		if cfg, err := database.GetChatMediaConfig(chat.Id); err == nil {
			return cfg
		}
	}
	return database.ChatMediaConfig{Caption: true}
}

func getMediasDeleteLink(chatID int64) bool {
	cfg, err := database.GetChatMediaConfig(chatID)
	if err != nil {
		return false
	}
	return cfg.DeleteLink
}
