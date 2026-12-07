package config

import (
	"github.com/PaulSonOfLars/gotgbot/v2"

	"github.com/ruizlenato/smudgelord/internal/database"
	"github.com/ruizlenato/smudgelord/internal/utils"
)

type mediaOption struct {
	titleKey string
	descKey  string
	column   string
	enabled  bool
}

func configBlocks(i18n func(string, ...map[string]any) string) []gotgbot.InputRichBlock {
	return []gotgbot.InputRichBlock{
		utils.RichParagraph(utils.RichBold(i18n("config-title")), utils.RichText("\n"+i18n("config-subtitle"))),
		utils.RichDivider(),
		utils.RichButtons("", utils.RichButton(i18n("medias"), "primary", "mediaConfig")),
		utils.RichButtons("", utils.RichButton(i18n("language-flag")+i18n("language-button"), "primary", "languageMenu")),
	}
}

func mediaConfigBlocks(i18n func(string, ...map[string]any) string, cfg database.ChatMediaConfig) []gotgbot.InputRichBlock {
	blocks := []gotgbot.InputRichBlock{
		utils.RichHeading(1, utils.RichText(i18n("config-medias-title"))),
		utils.RichFooter(utils.RichItalic(i18n("config-medias-subtitle"))),
		utils.RichParagraph(utils.RichText(i18n("config-medias-help"))),
		utils.RichDivider(),
	}
	return append(blocks, mediaOptionBlocks(i18n, []mediaOption{
		{titleKey: "caption-button", descKey: "menu-caption-desc", column: "mediasCaption", enabled: cfg.Caption},
		{titleKey: "automatic-button", descKey: "menu-auto-desc", column: "mediasAuto", enabled: cfg.Auto},
		{titleKey: "errors-button", descKey: "menu-errors-desc", column: "mediasErrors", enabled: cfg.Errors},
		{titleKey: "delete-link-button", descKey: "menu-delete-link-desc", column: "mediasDeleteLink", enabled: cfg.DeleteLink},
	})...)
}

func stateButton(i18n func(string, ...map[string]any) string, enabled bool, data string) gotgbot.RichMessageButton {
	if enabled {
		return utils.RichButton(i18n("state-on"), "success", data)
	}
	return utils.RichButton(i18n("state-off"), "danger", data)
}

func mediaOptionBlocks(i18n func(string, ...map[string]any) string, options []mediaOption) []gotgbot.InputRichBlock {
	blocks := make([]gotgbot.InputRichBlock, 0, len(options)*4+1)
	for _, option := range options {
		blocks = append(blocks,
			utils.RichParagraph(utils.RichBold(i18n(option.titleKey))),
			utils.RichParagraph(utils.RichText(i18n(option.descKey))),
			utils.RichButtons("", stateButton(i18n, option.enabled, "mediaConfig "+option.column)),
			utils.RichDivider(),
		)
	}
	return append(blocks, utils.RichButtons("center", utils.RichButton(i18n("back-button"), "primary", "config")))
}
