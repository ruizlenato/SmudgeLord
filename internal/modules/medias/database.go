package medias

import (
	"github.com/ruizlenato/smudgelord/internal/database"
)

func getMediasAuto(chatID int64) bool {
	cfg, err := database.GetChatMediaConfig(chatID)
	if err != nil {
		return false
	}
	return cfg.Auto
}

func getMediasCaption(chatID int64) bool {
	cfg, err := database.GetChatMediaConfig(chatID)
	if err != nil {
		return true
	}
	return cfg.Caption
}

func getMediasErrors(chatID int64) bool {
	cfg, err := database.GetChatMediaConfig(chatID)
	if err != nil {
		return false
	}
	return cfg.Errors
}

func getMediasDeleteLink(chatID int64) bool {
	cfg, err := database.GetChatMediaConfig(chatID)
	if err != nil {
		return false
	}
	return cfg.DeleteLink
}
