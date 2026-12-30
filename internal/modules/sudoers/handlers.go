// Package sudoers manages bot administrator users and permissions.
package sudoers

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers/filters/callbackquery"

	"github.com/ruizlenato/smudgelord/internal/config"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/telegram"
)

func announceLanguageBlocks(id string) []gotgbot.InputRichBlock {
	availableLocales := localization.AvailableLocales()
	buttons := make([]gotgbot.RichMessageButton, 0, len(availableLocales))
	for _, locale := range availableLocales {
		loaded, ok := localization.GetBundle(locale)
		if !ok {
			slog.Error("Language not found in the cache", "lang", locale)
			continue
		}

		languageFlag, _, _ := loaded.FormatMessage("language-flag")
		languageName, _, _ := loaded.FormatMessage("language-name")

		buttons = append(buttons, telegram.RichButton(languageFlag+languageName, "primary", fmt.Sprintf("announce:lang:%s:%s", locale, id)))
	}

	blocks := []gotgbot.InputRichBlock{telegram.RichParagraph(telegram.RichBold("Choose a language:"))}
	for _, button := range buttons {
		blocks = append(blocks, telegram.RichButtons("center", button))
	}

	return blocks
}

func announceTypeBlocks(id string) []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		telegram.RichParagraph(telegram.RichBold("Choose broadcast type:")),
		telegram.RichButtons("center", telegram.RichButton("Users", "primary", "announce:type:users:"+id)),
		telegram.RichButtons("center", telegram.RichButton("Groups", "primary", "announce:type:groups:"+id)),
		telegram.RichButtons("center", telegram.RichButton("All", "primary", "announce:type:all:"+id)),
	}
}

func announceConfirmBlocks(id string, content announceContent) []gotgbot.InputRichBlock {
	blocks := make([]gotgbot.InputRichBlock, 0, len(content.blocks)+3)
	blocks = append(blocks, content.blocks...)
	blocks = append(blocks,
		telegram.RichDivider(),
		telegram.RichParagraph(telegram.RichBold("Do you really want to send this message?")),
		telegram.RichButtons("center",
			telegram.RichButton("Yes", "success", "announce:confirm:yes:"+id),
			telegram.RichButton("No", "danger", "announce:confirm:no:"+id),
		),
	)

	return blocks
}

func editAnnounceMessage(b *gotgbot.Bot, chatID, messageID int64, blocks []gotgbot.InputRichBlock) {
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
		ChatId:      chatID,
		MessageId:   messageID,
		RichMessage: &gotgbot.InputRichMessage{Blocks: blocks},
	})
}

func updateAnnounceMessage(b *gotgbot.Bot, chatID, messageID int64, blocks []gotgbot.InputRichBlock) {
	if _, _, err := b.EditMessageText(&gotgbot.EditMessageTextOpts{
		ChatId:      chatID,
		MessageId:   messageID,
		RichMessage: &gotgbot.InputRichMessage{Blocks: blocks},
	}); err == nil {
		return
	}

	_, _ = b.SendRichMessage(chatID, gotgbot.InputRichMessage{Blocks: blocks}, &gotgbot.SendRichMessageOpts{})
}

func announceHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	message := ctx.EffectiveMessage
	callbackData := ""

	if ctx.CallbackQuery != nil {
		callbackData = ctx.CallbackQuery.Data
	}

	if (ctx.EffectiveUser == nil || ctx.EffectiveUser.Id != config.OwnerID) &&
		!telegram.IsCallbackOwner(ctx.CallbackQuery, config.OwnerID) {
		return nil
	}

	if callbackData != "" && (ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil) {
		return nil
	}

	if callbackData == "" {
		if message == nil {
			return nil
		}

		content, ok := newAnnounceContent(message)
		if !ok {
			_, _ = b.SendMessage(message.Chat.Id, "Use the command as: <code>/announce your message</code>", &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
			return nil
		}

		id := beginAnnouncement(message.Chat.Id, content)

		_, _ = b.SendRichMessage(message.Chat.Id, gotgbot.InputRichMessage{Blocks: announceLanguageBlocks(id)}, &gotgbot.SendRichMessageOpts{
			ReplyParameters: &gotgbot.ReplyParameters{MessageId: message.MessageId},
		})

		return nil
	}

	parts := strings.Split(callbackData, ":")
	if len(parts) != 4 || parts[0] != "announce" || !telegram.IsCallbackOwner(ctx.CallbackQuery, config.OwnerID) {
		return nil
	}
	action, value, id := parts[1], parts[2], parts[3]
	if action == "lang" {
		if _, ok := localization.GetBundle(value); !ok {
			return nil
		}
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	msgID := ctx.CallbackQuery.Message.GetMessageId()
	campaign, ok := advanceAnnouncement(chat.Id, id, action, value)
	if !ok {
		_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{Text: "This action has expired."})
		return nil
	}
	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, nil)
	switch action {
	case "lang":
		updateAnnounceMessage(b, chat.Id, msgID, announceTypeBlocks(id))
	case "type":
		updateAnnounceMessage(b, chat.Id, msgID, announceConfirmBlocks(id, campaign.content))
	case "confirm":
		if value == "no" {
			updateAnnounceMessage(b, chat.Id, msgID, []gotgbot.InputRichBlock{
				telegram.RichParagraph(telegram.RichBold("Broadcast canceled.")),
			})
			return nil
		}
		editAnnounceMessage(b, chat.Id, msgID, announceSendingBlocks())
		go announceBroadcast(b, chat.Id, msgID, campaign.content, campaign.lang, campaign.broadcastType)
	}
	return nil
}

func Load(dispatcher *ext.Dispatcher) {
	dispatcher.AddHandler(handlers.NewCommand("stats", statsHandler))
	dispatcher.AddHandler(handlers.NewCommand("announce", announceHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("announce"), announceHandler))
}
