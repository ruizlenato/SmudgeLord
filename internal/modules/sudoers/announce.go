package sudoers

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf16"

	"github.com/PaulSonOfLars/gotgbot/v2"
)

type announceContent struct {
	text     string
	entities []gotgbot.MessageEntity
	blocks   []gotgbot.InputRichBlock
}

func newAnnounceContent(message *gotgbot.Message) (announceContent, bool) {
	if message == nil {
		return announceContent{}, false
	}

	text := message.Text
	entities := message.Entities
	if text == "" {
		text = message.Caption
		entities = message.CaptionEntities
	}
	if strings.TrimSpace(text) == "" {
		return announceContent{}, false
	}

	body, bodyEntities := trimAnnounceCommand(text, entities)
	if strings.TrimSpace(body) == "" {
		return announceContent{}, false
	}

	return announceContent{
		text:     body,
		entities: bodyEntities,
		blocks:   announceBlocks(body, bodyEntities),
	}, true
}

func trimAnnounceCommand(text string, entities []gotgbot.MessageEntity) (string, []gotgbot.MessageEntity) {
	units := utf16.Encode([]rune(text))
	cut := int64(0)

	for _, entity := range entities {
		if entity.Type != "bot_command" || entity.Offset != 0 {
			continue
		}
		end := entity.Offset + entity.Length
		if end > int64(len(units)) {
			end = int64(len(units))
		}
		if end > cut {
			cut = end
		}
	}

	if cut == 0 && strings.HasPrefix(text, "/announce") {
		command := "/announce"
		rest := text[len(command):]
		if strings.HasPrefix(rest, "@") {
			if index := strings.IndexAny(rest, " \n"); index >= 0 {
				command = text[:len(command)+index]
			} else {
				command = text
			}
		}
		cut = int64(len(utf16.Encode([]rune(command))))
	}

	for cut < int64(len(units)) && (units[cut] == ' ' || units[cut] == '\n' || units[cut] == '\t' || units[cut] == '\r') {
		cut++
	}

	body := units[cut:]
	bodyEntities := make([]gotgbot.MessageEntity, 0, len(entities))
	for _, entity := range entities {
		if entity.Type == "bot_command" && entity.Offset == 0 {
			continue
		}

		start := entity.Offset - cut
		end := entity.Offset + entity.Length - cut
		if end <= 0 {
			continue
		}
		if start < 0 {
			start = 0
		}
		if end > int64(len(body)) {
			end = int64(len(body))
		}
		if start >= end {
			continue
		}

		entity.Offset = start
		entity.Length = end - start
		bodyEntities = append(bodyEntities, entity)
	}

	return string(utf16.Decode(body)), bodyEntities
}

func announceBlocks(text string, entities []gotgbot.MessageEntity) []gotgbot.InputRichBlock {
	units := utf16.Encode([]rune(text))
	if len(units) == 0 {
		return nil
	}

	normalized := normalizeAnnounceEntities(entities, int64(len(units)))
	blocks := make([]gotgbot.InputRichBlock, 0, len(normalized)+1)
	pending := make([]gotgbot.RichText, 0, 8)
	cursor := int64(0)

	flush := func() {
		if len(pending) == 0 {
			return
		}
		blocks = append(blocks, gotgbot.InputRichBlockParagraph{Text: joinAnnounceRichText(pending)})
		pending = pending[:0]
	}

	for _, index := range announceTopIndexes(normalized) {
		entity := normalized[index]
		if entity.Offset > cursor {
			pending = append(pending, announceRichTextNodes(units, cursor, entity.Offset, normalized)...)
		}

		entityEnd := entity.Offset + entity.Length
		inner := joinAnnounceRichText(announceRichTextNodes(units, entity.Offset, entityEnd, announceChildEntities(normalized, index)))

		switch entity.Type {
		case "blockquote":
			flush()
			blocks = append(blocks, gotgbot.InputRichBlockBlockQuotation{
				Blocks: []gotgbot.InputRichBlock{gotgbot.InputRichBlockParagraph{Text: inner}},
			})
		case "expandable_blockquote":
			flush()
			blocks = append(blocks, gotgbot.InputRichBlockExpandableBlockQuotation{Text: inner})
		case "pre":
			flush()
			blocks = append(blocks, gotgbot.InputRichBlockPreformatted{Text: inner, Language: entity.Language})
		default:
			pending = append(pending, announceWrapEntity(entity, inner))
		}

		cursor = entityEnd
	}

	if cursor < int64(len(units)) {
		pending = append(pending, announceRichTextNodes(units, cursor, int64(len(units)), normalized)...)
	}
	flush()

	return blocks
}

func normalizeAnnounceEntities(entities []gotgbot.MessageEntity, total int64) []gotgbot.MessageEntity {
	seen := make(map[string]bool, len(entities))
	normalized := make([]gotgbot.MessageEntity, 0, len(entities))

	for _, entity := range entities {
		start := entity.Offset
		end := entity.Offset + entity.Length
		if start < 0 {
			start = 0
		}
		if end > total {
			end = total
		}
		if start >= end {
			continue
		}

		entity.Offset = start
		entity.Length = end - start

		key := fmt.Sprintf("%s|%d|%d|%s|%s|%s", entity.Type, entity.Offset, entity.Length, entity.Url, entity.CustomEmojiId, entity.Language)
		if seen[key] {
			continue
		}
		seen[key] = true
		normalized = append(normalized, entity)
	}

	sort.SliceStable(normalized, func(i, j int) bool {
		if normalized[i].Offset != normalized[j].Offset {
			return normalized[i].Offset < normalized[j].Offset
		}
		return normalized[i].Length > normalized[j].Length
	})

	return normalized
}

func announceTopIndexes(entities []gotgbot.MessageEntity) []int {
	prev := int64(0)
	tops := make([]int, 0, len(entities))

	for index, entity := range entities {
		if entity.Offset < prev {
			continue
		}
		tops = append(tops, index)
		prev = entity.Offset + entity.Length
	}

	return tops
}

func announceChildEntities(entities []gotgbot.MessageEntity, parentIndex int) []gotgbot.MessageEntity {
	parent := entities[parentIndex]
	end := parent.Offset + parent.Length
	children := make([]gotgbot.MessageEntity, 0, len(entities))

	for index, entity := range entities {
		if index == parentIndex || entity.Offset < parent.Offset {
			continue
		}
		if entity.Offset >= end {
			break
		}
		children = append(children, entity)
	}

	return children
}

func announceRichTextNodes(units []uint16, start, end int64, entities []gotgbot.MessageEntity) []gotgbot.RichText {
	scoped := make([]gotgbot.MessageEntity, 0, len(entities))
	for _, entity := range entities {
		if entity.Offset >= start && entity.Offset+entity.Length <= end {
			scoped = append(scoped, entity)
		}
	}

	nodes := make([]gotgbot.RichText, 0, len(scoped)*2+1)
	cursor := start

	for _, index := range announceTopIndexes(scoped) {
		entity := scoped[index]
		if entity.Offset > cursor {
			nodes = append(nodes, gotgbot.RichTextString(utf16Slice(units, cursor, entity.Offset)))
		}

		entityEnd := entity.Offset + entity.Length
		inner := joinAnnounceRichText(announceRichTextNodes(units, entity.Offset, entityEnd, announceChildEntities(scoped, index)))
		nodes = append(nodes, announceWrapEntity(entity, inner))
		cursor = entityEnd
	}

	if cursor < end {
		nodes = append(nodes, gotgbot.RichTextString(utf16Slice(units, cursor, end)))
	}

	return nodes
}

func announceWrapEntity(entity gotgbot.MessageEntity, content gotgbot.RichText) gotgbot.RichText {
	if _, isCustomEmoji := content.(gotgbot.RichTextCustomEmoji); isCustomEmoji {
		return content
	}

	return wrapAnnounceEntity(entity, content)
}

func wrapAnnounceEntity(entity gotgbot.MessageEntity, content gotgbot.RichText) gotgbot.RichText {
	plain := gotgbot.RichTextContent(content)

	switch entity.Type {
	case "bold":
		return gotgbot.RichTextBold{Text: content}
	case "italic":
		return gotgbot.RichTextItalic{Text: content}
	case "underline":
		return gotgbot.RichTextUnderline{Text: content}
	case "strikethrough":
		return gotgbot.RichTextStrikethrough{Text: content}
	case "spoiler":
		return gotgbot.RichTextSpoiler{Text: content}
	case "code":
		return gotgbot.RichTextCode{Text: content}
	case "text_link":
		if entity.Url == "" {
			return content
		}
		return gotgbot.RichTextUrl{Text: content, Url: entity.Url}
	case "url":
		return gotgbot.RichTextUrl{Text: content, Url: plain}
	case "mention":
		return gotgbot.RichTextMention{Text: content, Username: strings.TrimPrefix(plain, "@")}
	case "hashtag":
		return gotgbot.RichTextHashtag{Text: content, Hashtag: strings.TrimPrefix(plain, "#")}
	case "cashtag":
		return gotgbot.RichTextCashtag{Text: content, Cashtag: strings.TrimPrefix(plain, "$")}
	case "bot_command":
		return gotgbot.RichTextBotCommand{Text: content, BotCommand: strings.TrimPrefix(plain, "/")}
	case "email":
		return gotgbot.RichTextEmailAddress{Text: content, EmailAddress: plain}
	case "phone_number":
		return gotgbot.RichTextPhoneNumber{Text: content, PhoneNumber: plain}
	case "bank_card_number":
		return gotgbot.RichTextBankCardNumber{Text: content, BankCardNumber: plain}
	case "ton_address":
		return gotgbot.RichTextTonAddress{Text: content, Address: plain}
	case "text_mention":
		if entity.User == nil {
			return content
		}
		return gotgbot.RichTextTextMention{Text: content, User: *entity.User}
	case "custom_emoji":
		if entity.CustomEmojiId == "" {
			return content
		}
		return gotgbot.RichTextCustomEmoji{CustomEmojiId: entity.CustomEmojiId, AlternativeText: plain}
	case "date_time":
		return gotgbot.RichTextDateTime{Text: content, UnixTime: entity.UnixTime, DateTimeFormat: entity.DateTimeFormat}
	default:
		return content
	}
}

func joinAnnounceRichText(nodes []gotgbot.RichText) gotgbot.RichText {
	switch len(nodes) {
	case 0:
		return gotgbot.RichTextString("")
	case 1:
		return nodes[0]
	default:
		return gotgbot.RichTextArray(nodes)
	}
}

func utf16Slice(units []uint16, start, end int64) string {
	if start < 0 {
		start = 0
	}
	if end > int64(len(units)) {
		end = int64(len(units))
	}
	if start >= end {
		return ""
	}
	return string(utf16.Decode(units[start:end]))
}
