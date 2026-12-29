// Package config manages per-chat configuration such as disabled commands.
package config

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers"
	"github.com/PaulSonOfLars/gotgbot/v2/ext/handlers/filters/callbackquery"

	"github.com/ruizlenato/smudgelord/internal/database"
	"github.com/ruizlenato/smudgelord/internal/localization"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

func isGroup(ctx *ext.Context) bool {
	return ctx.EffectiveChat != nil && (ctx.EffectiveChat.Type == gotgbot.ChatTypeGroup || ctx.EffectiveChat.Type == gotgbot.ChatTypeSupergroup)
}

func isGroupAdmin(b *gotgbot.Bot, chatID, userID int64, sender *gotgbot.Sender) bool {
	if sender != nil && sender.IsAnonymousAdmin() {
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

func sendEphemeralNotice(b *gotgbot.Bot, ctx *ext.Context, text string) {
	opts := &gotgbot.SendMessageOpts{
		ParseMode:       gotgbot.ParseModeHTML,
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
	}
	if ctx.EffectiveMessage.From != nil {
		opts.EphemeralMessageParameters = &gotgbot.EphemeralMessageParameters{
			ReceiverUserId: ctx.EffectiveMessage.From.Id,
		}
	}
	if _, err := b.SendMessage(ctx.EffectiveChat.Id, text, opts); err != nil && opts.EphemeralMessageParameters != nil {
		slog.Info("Couldn't send ephemeral message, falling back to a regular one", "ChatID", ctx.EffectiveChat.Id, "Error", err.Error())
		opts.EphemeralMessageParameters = nil
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, text, opts)
	}
}

func requireGroupAdminMessage(b *gotgbot.Bot, ctx *ext.Context) bool {
	var userID int64
	if ctx.EffectiveMessage.From != nil {
		userID = ctx.EffectiveMessage.From.Id
	}
	if isGroupAdmin(b, ctx.EffectiveChat.Id, userID, ctx.EffectiveSender) {
		return true
	}
	i18n := localization.Get(ctx)
	sendEphemeralNotice(b, ctx, i18n("only-admins"))
	return false
}

func requireGroupAdminCallback(b *gotgbot.Bot, ctx *ext.Context, chat gotgbot.Chat) bool {
	if !utils.IsGroupLikeChat(chat.Type) {
		return true
	}
	if isGroupAdmin(b, chat.Id, ctx.CallbackQuery.From.Id, nil) {
		return true
	}
	i18n := localization.Get(ctx)
	_, _ = b.AnswerCallbackQuery(ctx.CallbackQuery.Id, &gotgbot.AnswerCallbackQueryOpts{
		Text:      i18n("only-admins"),
		ShowAlert: true,
	})
	return false
}

func disableableHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil {
		return nil
	}
	if !isGroup(ctx) {
		i18n := localization.Get(ctx)
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("only-groups"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}

	i18n := localization.Get(ctx)
	var text strings.Builder
	text.WriteString(i18n("disableables-commands"))
	for _, command := range utils.DisableableCommands {
		text.WriteString("\n- <code>")
		text.WriteString(command)
		text.WriteString("</code>")
	}

	_, _ = b.SendMessage(ctx.EffectiveChat.Id, text.String(), &gotgbot.SendMessageOpts{
		ParseMode: gotgbot.ParseModeHTML,
		LinkPreviewOptions: &gotgbot.LinkPreviewOptions{
			PreferLargeMedia: true,
			ShowAboveText:    true,
		},
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
	})
	return nil
}

func disableHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil {
		return nil
	}
	if !isGroup(ctx) {
		i18n := localization.Get(ctx)
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("only-groups"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}
	if !requireGroupAdminMessage(b, ctx) {
		return nil
	}

	i18n := localization.Get(ctx)
	fields := strings.Fields(ctx.EffectiveMessage.GetText())
	if len(fields) <= 1 {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("disable-commands-usage"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
		return nil
	}

	command := utils.NormalizeCommand(fields[1])
	if command == "" {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("disable-commands-usage"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
		return nil
	}
	if !slices.Contains(utils.DisableableCommands, command) {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("command-not-deactivatable", map[string]any{"command": command}), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
		return nil
	}

	if utils.CheckDisabledCommand(command, ctx.EffectiveChat.Id) {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("command-already-disabled", map[string]any{"command": command}), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
		return nil
	}

	if err := insertDisabledCommand(ctx.EffectiveChat.Id, command); err != nil {
		slog.Error("Error inserting command", "error", err.Error())
		return nil
	}

	_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("command-disabled", map[string]any{"command": command}), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
	return nil
}

func enableHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil {
		return nil
	}
	if !isGroup(ctx) {
		i18n := localization.Get(ctx)
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("only-groups"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}
	if !requireGroupAdminMessage(b, ctx) {
		return nil
	}

	i18n := localization.Get(ctx)
	fields := strings.Fields(ctx.EffectiveMessage.GetText())
	if len(fields) <= 1 {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("enable-commands-usage"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
		return nil
	}

	command := utils.NormalizeCommand(fields[1])
	if command == "" {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("enable-commands-usage"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
		return nil
	}
	if !utils.CheckDisabledCommand(command, ctx.EffectiveChat.Id) {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("command-already-enabled", map[string]any{"command": command}), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
		return nil
	}

	if err := deleteDisabledCommand(ctx.EffectiveChat.Id, command); err != nil {
		slog.Error("Error deleting command", "error", err.Error())
		return nil
	}

	_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("command-enabled", map[string]any{"command": command}), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
	return nil
}

func disabledHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil {
		return nil
	}
	if !isGroup(ctx) {
		i18n := localization.Get(ctx)
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("only-groups"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}

	i18n := localization.Get(ctx)
	commands, err := getDisabledCommands(ctx.EffectiveChat.Id)
	if err != nil {
		return nil
	}
	if len(commands) == 0 {
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("no-disabled-commands"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
		return nil
	}

	var text strings.Builder
	text.WriteString(i18n("disabled-commands"))
	for _, command := range commands {
		text.WriteString("\n- <code>")
		text.WriteString(command)
		text.WriteString("</code>")
	}

	_, _ = b.SendMessage(ctx.EffectiveChat.Id, text.String(), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML, ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId}})
	return nil
}

func languageMenuCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	if !requireGroupAdminCallback(b, ctx, chat) {
		return nil
	}
	i18n := localization.Get(ctx)

	availableLocales := localization.AvailableLocales()
	buttons := make([][]gotgbot.InlineKeyboardButton, 0, len(availableLocales))
	for _, lang := range availableLocales {
		loaded, ok := localization.GetBundle(lang)
		if !ok {
			slog.Error("Language not found in the cache", "lang", lang, "availableLocales", availableLocales)
			continue
		}
		languageFlag, _, _ := loaded.FormatMessage("language-flag")
		languageName, _, _ := loaded.FormatMessage("language-name")
		buttons = append(buttons, []gotgbot.InlineKeyboardButton{{Text: languageFlag + languageName, CallbackData: fmt.Sprintf("setLang %s", lang)}})
	}

	msgID := ctx.CallbackQuery.Message.GetMessageId()
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
		Text:        i18n("language-menu", map[string]any{"languageFlag": i18n("language-flag"), "languageName": i18n("language-name")}),
		ChatId:      chat.Id,
		MessageId:   msgID,
		ParseMode:   gotgbot.ParseModeHTML,
		ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: buttons},
	})
	return nil
}

func setLanguageCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	if !requireGroupAdminCallback(b, ctx, chat) {
		return nil
	}
	i18n := localization.Get(ctx)
	lang := strings.ReplaceAll(ctx.CallbackQuery.Data, "setLang ", "")

	dbQuery := "UPDATE chats SET language = ? WHERE id = ?;"
	if chat.Type == gotgbot.ChatTypePrivate {
		dbQuery = "UPDATE users SET language = ? WHERE id = ?;"
	}
	if _, err := database.DB.Exec(dbQuery, lang, chat.Id); err != nil {
		slog.Error("Couldn't update language", "ChatID", chat.Id, "Error", err.Error())
	} else {
		localization.SetCachedLanguage(chat.Id, chat.Type != gotgbot.ChatTypePrivate, lang)
	}

	buttons := make([][]gotgbot.InlineKeyboardButton, 0, 1)
	if chat.Type == gotgbot.ChatTypePrivate {
		buttons = append(buttons, []gotgbot.InlineKeyboardButton{{Text: i18n("back-button"), CallbackData: "start"}})
	} else {
		buttons = append(buttons, []gotgbot.InlineKeyboardButton{{Text: i18n("back-button"), CallbackData: "config"}})
	}

	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
		Text:        i18n("language-changed"),
		ChatId:      chat.Id,
		MessageId:   ctx.CallbackQuery.Message.GetMessageId(),
		ParseMode:   gotgbot.ParseModeHTML,
		ReplyMarkup: gotgbot.InlineKeyboardMarkup{InlineKeyboard: buttons},
	})
	return nil
}

func editConfigMenu(b *gotgbot.Bot, chatID, messageID int64, blocks []gotgbot.InputRichBlock) {
	_, _, _ = b.EditMessageText(&gotgbot.EditMessageTextOpts{
		ChatId:      chatID,
		MessageId:   messageID,
		RichMessage: &gotgbot.InputRichMessage{Blocks: blocks},
	})
}

func configHandler(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.EffectiveMessage == nil {
		return nil
	}
	if !isGroup(ctx) {
		i18n := localization.Get(ctx)
		_, _ = b.SendMessage(ctx.EffectiveChat.Id, i18n("only-groups"), &gotgbot.SendMessageOpts{ParseMode: gotgbot.ParseModeHTML})
		return nil
	}

	if !requireGroupAdminMessage(b, ctx) {
		return nil
	}

	i18n := localization.Get(ctx)
	_, _ = b.SendRichMessage(ctx.EffectiveChat.Id, gotgbot.InputRichMessage{Blocks: configBlocks(i18n)}, &gotgbot.SendRichMessageOpts{
		ReplyParameters: &gotgbot.ReplyParameters{MessageId: ctx.EffectiveMessage.MessageId},
	})
	return nil
}

func configCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	if !requireGroupAdminCallback(b, ctx, chat) {
		return nil
	}
	i18n := localization.Get(ctx)
	editConfigMenu(b, chat.Id, ctx.CallbackQuery.Message.GetMessageId(), configBlocks(i18n))
	return nil
}

func mediaConfigCallback(b *gotgbot.Bot, ctx *ext.Context) error {
	if ctx.CallbackQuery == nil || ctx.CallbackQuery.Message == nil {
		return nil
	}
	chat := ctx.CallbackQuery.Message.GetChat()
	if !requireGroupAdminCallback(b, ctx, chat) {
		return nil
	}
	cfg, err := getMediaConfig(chat.Id)
	if err != nil {
		slog.Error("Couldn't query media config", "ChatID", chat.Id, "Error", err.Error())
		return nil
	}

	configType := strings.ReplaceAll(ctx.CallbackQuery.Data, "mediaConfig ", "")
	if configType != "mediaConfig" {
		query := fmt.Sprintf("UPDATE chats SET %s = ? WHERE id = ?;", configType)
		switch configType {
		case "mediasCaption":
			cfg.Caption = !cfg.Caption
			_, err = database.DB.Exec(query, cfg.Caption, chat.Id)
		case "mediasAuto":
			cfg.Auto = !cfg.Auto
			_, err = database.DB.Exec(query, cfg.Auto, chat.Id)
		case "mediasErrors":
			cfg.Errors = !cfg.Errors
			_, err = database.DB.Exec(query, cfg.Errors, chat.Id)
		case "mediasDeleteLink":
			cfg.DeleteLink = !cfg.DeleteLink
			_, err = database.DB.Exec(query, cfg.DeleteLink, chat.Id)
		}
		if err != nil {
			return nil
		}
		database.SetChatMediaConfig(chat.Id, cfg)
	}

	i18n := localization.Get(ctx)
	editConfigMenu(b, chat.Id, ctx.CallbackQuery.Message.GetMessageId(),
		mediaConfigBlocks(i18n, cfg))
	return nil
}

func Load(dispatcher *ext.Dispatcher) {
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Equal("languageMenu"), languageMenuCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("setLang"), setLanguageCallback))
	dispatcher.AddHandler(handlers.NewCommand("config", configHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Equal("config"), configCallback))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Prefix("mediaConfig"), mediaConfigCallback))
	dispatcher.AddHandler(handlers.NewCommand("disableable", disableableHandler))
	dispatcher.AddHandler(handlers.NewCommand("disable", disableHandler))
	dispatcher.AddHandler(handlers.NewCommand("enable", enableHandler))
	dispatcher.AddHandler(handlers.NewCommand("disabled", disabledHandler))
	dispatcher.AddHandler(handlers.NewCallback(callbackquery.Equal("disableable"), disableableHandler))

	utils.SaveHelp("config")
}
