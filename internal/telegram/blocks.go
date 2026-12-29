package telegram

import (
	"github.com/PaulSonOfLars/gotgbot/v2"
)

func RichText(s string) gotgbot.RichTextString {
	return gotgbot.RichTextString(s)
}

func RichBold(s string) gotgbot.RichTextBold {
	return gotgbot.RichTextBold{Text: RichText(s)}
}

func RichItalic(s string) gotgbot.RichTextItalic {
	return gotgbot.RichTextItalic{Text: RichText(s)}
}

func RichParagraph(parts ...gotgbot.RichText) gotgbot.InputRichBlockParagraph {
	if len(parts) == 1 {
		return gotgbot.InputRichBlockParagraph{Text: parts[0]}
	}
	return gotgbot.InputRichBlockParagraph{Text: gotgbot.RichTextArray(parts)}
}

func RichHeading(size int64, parts ...gotgbot.RichText) gotgbot.InputRichBlockSectionHeading {
	if len(parts) == 1 {
		return gotgbot.InputRichBlockSectionHeading{Size: size, Text: parts[0]}
	}
	return gotgbot.InputRichBlockSectionHeading{Size: size, Text: gotgbot.RichTextArray(parts)}
}

func RichFooter(parts ...gotgbot.RichText) gotgbot.InputRichBlockFooter {
	if len(parts) == 1 {
		return gotgbot.InputRichBlockFooter{Text: parts[0]}
	}
	return gotgbot.InputRichBlockFooter{Text: gotgbot.RichTextArray(parts)}
}

func RichDivider() gotgbot.InputRichBlock {
	return gotgbot.InputRichBlockDivider{}
}

func RichButton(label, style, data string) gotgbot.RichMessageButton {
	return gotgbot.RichMessageButton{
		Text:         RichText(label),
		Style:        style,
		CallbackData: data,
	}
}

func RichButtons(align string, buttons ...gotgbot.RichMessageButton) gotgbot.InputRichBlockButtons {
	return gotgbot.InputRichBlockButtons{
		Align:   align,
		Buttons: buttons,
	}
}
