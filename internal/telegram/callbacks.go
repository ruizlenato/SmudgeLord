package telegram

import "github.com/PaulSonOfLars/gotgbot/v2"

func IsCallbackOwner(query *gotgbot.CallbackQuery, ownerID int64) bool {
	return query != nil && query.From.Id == ownerID
}
