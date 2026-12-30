package downloader

import (
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	maxCaptionLength = 1024
	captionOmission  = "..."
	captionReference = `&(?:#[xX][0-9a-fA-F]+|#[0-9]+|[a-zA-Z]+);?`
	captionTagSpace  = " \t\n\r\v"
)

var (
	captionLexeme    = regexp.MustCompile(`<(/?)([a-zA-Z][a-zA-Z0-9-]*)([` + captionTagSpace + `\f]+(?:"[^"]*"|'[^']*'|[^"'<>])*)?>|` + captionReference)
	captionEntity    = regexp.MustCompile(captionReference)
	captionAttribute = regexp.MustCompile(`^[` + captionTagSpace + `]+([^` + captionTagSpace + `\f=<>/"'\x00]+)(?:[` + captionTagSpace + `]*=[` + captionTagSpace + `]*(?:"([^"\x00]*)"|'([^'\x00]*)'|([a-zA-Z0-9.-]*)))?`)
)

type captionToken struct {
	markup  string
	text    string
	tag     string
	href    string
	closing bool
	length  int
}

func TruncateUTF8Caption(caption, url, text string, mediaCount int) string {
	if mediaCount <= 1 {
		return TruncateHTMLCaption(caption, "")
	}

	if footer := trailingOpenLinkRegex.FindStringIndex(caption); footer != nil && hasCaptionLink(tokenizeCaption(caption[footer[0]:]), url) {
		caption = caption[:footer[0]]
	}

	body := tokenizeCaption(caption)
	suffix := fmt.Sprintf("\n\n<a href='%s'>🔗 %s</a>", html.EscapeString(url), html.EscapeString(text))
	tail := tokenizeCaption(suffix)
	if hasCaptionLink(body, url) {
		fitted := fitCaptionBody(body, maxCaptionLength)
		if hasCaptionLink(tokenizeCaption(fitted), url) {
			return fitted
		}
		prefix := fitCaptionBody(body, maxCaptionLength-captionLength(tail))
		if hasCaptionLink(tokenizeCaption(prefix), url) {
			return prefix
		}
	}

	return fitCaption(body, tail)
}

func TruncateHTMLCaption(caption, suffix string) string {
	return fitCaption(tokenizeCaption(caption), tokenizeCaption(suffix))
}

func fitCaption(body, suffix []captionToken) string {
	available := maxCaptionLength - captionLength(suffix)
	if available <= 0 {
		fitted, _ := truncateCaptionTokens(suffix, maxCaptionLength, captionOmission)
		return fitted
	}
	return fitCaptionBody(body, available) + renderCaption(suffix)
}

func fitCaptionBody(body []captionToken, limit int) string {
	if limit <= 0 {
		return ""
	}
	if captionLength(body) <= limit {
		return renderCaption(body)
	}

	if start, end, ok := captionQuote(body); ok && limit > len(captionOmission) {
		before, quote, after := body[:start], body[start+1:end], body[end+1:]
		beforeLength := captionLength(before)
		if beforeLength > 0 {
			quoteHTML, quoteLength := truncateCaptionTokens(quote, captionQuoteLimit(quote, limit, beforeLength), "\n"+captionOmission)
			if beforeLength+quoteLength+captionLength(after) <= limit {
				return renderCaption(body[:start+1]) + quoteHTML + renderCaption(body[end:])
			}
			prefix, _ := clipCaptionTokens(before, limit-quoteLength-len(captionOmission))
			return prefix + captionOmission + body[start].markup + quoteHTML + body[end].markup
		}
	}
	fitted, _ := truncateCaptionTokens(body, limit, captionOmission)
	return fitted
}

func captionQuote(body []captionToken) (int, int, bool) {
	start, depth := -1, 0
	for i, token := range body {
		if token.tag != "blockquote" {
			continue
		}
		if !token.closing {
			if start < 0 {
				start = i
			}
			depth++
		} else {
			depth--
			if depth == 0 {
				return start, i, true
			}
		}
	}
	return 0, 0, false
}

func captionQuoteLimit(quote []captionToken, limit, beforeLength int) int {
	const maxQuotedTextRunes = 248
	available := limit - len(captionOmission)
	length := captionLength(quote)
	headerLength := 0
	for _, token := range quote {
		if newline := strings.IndexByte(token.text, '\n'); newline >= 0 {
			headerLength += utf8.RuneCountInString(token.text[:newline+1])
			length = min(length, headerLength+maxQuotedTextRunes+len("\n"+captionOmission))
			break
		}
		headerLength += token.length
	}
	if length > available {
		return min(available, max(maxQuotedTextRunes, limit-beforeLength))
	}
	return length
}

func hasCaptionLink(tokens []captionToken, url string) bool {
	depth := 0
	outerMatches := false
	for _, token := range tokens {
		if token.tag == "a" {
			if token.closing {
				depth--
			} else {
				if depth == 0 {
					outerMatches = token.href != "" && token.href == url
				}
				depth++
			}
		} else if depth > 0 && outerMatches && strings.TrimSpace(token.text) != "" {
			return true
		}
	}
	return false
}

func captionEntityRune(reference string) rune {
	reference = strings.TrimSuffix(reference, ";")
	switch reference {
	case "&lt":
		return '<'
	case "&gt":
		return '>'
	case "&amp":
		return '&'
	case "&quot":
		return '"'
	}
	if !strings.HasPrefix(reference, "&#") || len(reference) >= 10 {
		return 0
	}
	digits, base := reference[2:], 10
	if digits[0] == 'x' || digits[0] == 'X' {
		digits, base = digits[1:], 16
	}
	value, err := strconv.ParseUint(digits, base, 32)
	if err != nil || value == 0 || value >= utf8.MaxRune || !utf8.ValidRune(rune(value)) {
		return 0
	}
	return rune(value)
}

func decodeCaptionAttribute(value string) string {
	return captionEntity.ReplaceAllStringFunc(value, func(reference string) string {
		if decoded := captionEntityRune(reference); decoded != 0 {
			return string(decoded)
		}
		return reference
	})
}

func captionTagArgument(name, attributes string) (string, bool) {
	var argument string
	for strings.Trim(attributes, captionTagSpace) != "" {
		match := captionAttribute.FindStringSubmatch(attributes)
		if match == nil {
			return "", false
		}
		attributes = attributes[len(match[0]):]
		if attributes != "" && strings.IndexByte(captionTagSpace, attributes[0]) < 0 {
			return "", false
		}
		switch {
		case name == "a" && match[1] == "href", name == "tg-emoji" && match[1] == "emoji-id":
			argument = decodeCaptionAttribute(match[2] + match[3] + strings.ToLower(match[4]))
		case name == "span" && match[1] == "class":
			if value := decodeCaptionAttribute(match[2] + match[3] + strings.ToLower(match[4])); strings.HasPrefix(value, "tg-") {
				argument = value
			}
		}
	}
	switch name {
	case "span":
		return "", argument == "tg-spoiler"
	case "tg-emoji":
		id, err := strconv.ParseInt(argument, 10, 64)
		return "", err == nil && id != 0 && strconv.FormatInt(id, 10) == argument
	}
	return argument, true
}

func tokenizeCaption(input string) []captionToken {
	type captionTag struct {
		name    string
		literal bool
	}
	var tokens []captionToken
	var openTags []captionTag
	appendText := func(text string) {
		if text != "" {
			tokens = append(tokens, captionToken{text: text, length: utf8.RuneCountInString(text)})
		}
	}
	closeTag := func(tag captionTag) {
		if !tag.literal {
			tokens = append(tokens, captionToken{markup: "</" + tag.name + ">", tag: tag.name, closing: true})
		}
	}
	position := 0
	for _, match := range captionLexeme.FindAllStringSubmatchIndex(input, -1) {
		appendText(input[position:match[0]])
		lexeme := input[match[0]:match[1]]
		position = match[1]
		if lexeme[0] == '&' {
			decoded := captionEntityRune(lexeme)
			if decoded == 0 {
				appendText(lexeme)
			} else {
				if !strings.HasSuffix(lexeme, ";") {
					lexeme += ";"
				}
				tokens = append(tokens, captionToken{markup: lexeme, text: string(decoded), length: 1})
			}
			continue
		}

		name := strings.ToLower(input[match[4]:match[5]])
		switch name {
		case "b", "strong", "i", "em", "u", "ins", "s", "strike", "del", "span", "tg-spoiler", "a", "code", "pre", "blockquote", "tg-emoji":
		default:
			appendText(lexeme)
			continue
		}
		var attributes string
		if match[6] >= 0 {
			attributes = input[match[6]:match[7]]
		}
		if match[2] == match[3] {
			argument, valid := captionTagArgument(name, attributes)
			if valid {
				tokens = append(tokens, captionToken{markup: lexeme, tag: name, href: argument})
			} else {
				appendText(lexeme)
			}
			openTags = append(openTags, captionTag{name: name, literal: !valid})
			continue
		}
		if strings.Trim(attributes, captionTagSpace) != "" {
			appendText(lexeme)
			continue
		}
		matchIndex := len(openTags) - 1
		for matchIndex >= 0 && openTags[matchIndex].name != name {
			matchIndex--
		}
		if matchIndex < 0 {
			appendText(lexeme)
			continue
		}
		for i := len(openTags) - 1; i >= matchIndex; i-- {
			closeTag(openTags[i])
		}
		if openTags[matchIndex].literal {
			appendText(lexeme)
		}
		openTags = openTags[:matchIndex]
	}
	appendText(input[position:])
	for i := len(openTags) - 1; i >= 0; i-- {
		closeTag(openTags[i])
	}
	return tokens
}

func captionLength(tokens []captionToken) int {
	length := 0
	for _, token := range tokens {
		length += token.length
	}
	return length
}

func renderCaption(tokens []captionToken) string {
	var out strings.Builder
	for _, token := range tokens {
		writeCaptionToken(&out, token)
	}
	return out.String()
}

func writeCaptionToken(out *strings.Builder, token captionToken) {
	if token.markup != "" {
		out.WriteString(token.markup)
	} else {
		out.WriteString(utils.EscapeHTML(token.text))
	}
}

func truncateCaptionTokens(tokens []captionToken, limit int, omission string) (string, int) {
	if limit <= 0 {
		return "", 0
	}
	if length := captionLength(tokens); length <= limit {
		return renderCaption(tokens), length
	}
	if limit <= len(omission) {
		return omission[len(omission)-limit:], limit
	}
	fitted, length := clipCaptionTokens(tokens, limit-len(omission))
	return fitted + omission, length + len(omission)
}

type captionCut struct {
	token  int
	bytes  int
	length int
}

func captionCutoff(tokens []captionToken, limit int) captionCut {
	var cut, combinationStart captionCut
	for i, token := range tokens {
		for offset := 0; offset < len(token.text); {
			r, width := utf8.DecodeRuneInString(token.text[offset:])
			combining := unicode.IsMark(r)
			if cut.length == limit {
				if combining {
					return combinationStart
				}
				return cut
			}
			if !combining {
				combinationStart = cut
			}
			offset += width
			if offset == len(token.text) {
				cut = captionCut{token: i + 1, length: cut.length + 1}
			} else {
				cut = captionCut{token: i, bytes: offset, length: cut.length + 1}
			}
		}
	}
	return cut
}

func clipCaptionTokens(tokens []captionToken, limit int) (string, int) {
	if limit <= 0 {
		return "", 0
	}
	cut := captionCutoff(tokens, limit)
	var out strings.Builder
	var openTags []string
	for _, token := range tokens[:cut.token] {
		writeCaptionToken(&out, token)
		if token.tag != "" {
			if token.closing {
				openTags = openTags[:len(openTags)-1]
			} else {
				openTags = append(openTags, token.tag)
			}
		}
	}
	if cut.bytes > 0 {
		out.WriteString(utils.EscapeHTML(tokens[cut.token].text[:cut.bytes]))
	}
	for i := len(openTags) - 1; i >= 0; i-- {
		out.WriteString("</")
		out.WriteString(openTags[i])
		out.WriteByte('>')
	}
	return out.String(), cut.length
}

func AppendCaptionParagraph(sb *strings.Builder, caption string) {
	if caption == "" {
		return
	}
	sb.WriteString("<p>")
	sb.WriteString(strings.ReplaceAll(caption, "\n", "<br/>"))
	sb.WriteString("</p>\n")
}
