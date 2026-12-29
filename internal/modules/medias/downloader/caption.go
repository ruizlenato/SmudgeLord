package downloader

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/ruizlenato/smudgelord/internal/utils"
)

const (
	maxCaptionLength = 1024
	captionOmission  = "..."
)

var captionLexeme = regexp.MustCompile(`(?i)<(/?)(b|strong|i|em|u|ins|s|strike|del|span|tg-spoiler|a|code|pre|blockquote|tg-emoji)(?:\s+(?:"[^"]*"|'[^']*'|[^"'<>])*)?>|&(?:#[0-9]+|#[xX][0-9a-f]+|[a-z][a-z0-9]*);`)
var captionAttribute = regexp.MustCompile(`(?i)\s+([a-z][a-z0-9-]*)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

type captionToken struct {
	markup  string
	text    string
	tag     string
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
	for _, token := range tokens {
		if token.tag == "a" && !token.closing {
			for _, attr := range captionAttribute.FindAllStringSubmatch(token.markup, -1) {
				if strings.EqualFold(attr[1], "href") && html.UnescapeString(attr[2]+attr[3]+attr[4]) == url {
					return true
				}
			}
		}
	}
	return false
}

func tokenizeCaption(input string) []captionToken {
	var tokens []captionToken
	var openTags []string
	appendText := func(text string) {
		if text != "" {
			tokens = append(tokens, captionToken{text: text, length: utf8.RuneCountInString(text)})
		}
	}
	closeTag := func(name string) {
		tokens = append(tokens, captionToken{markup: "</" + name + ">", tag: name, closing: true})
	}
	position := 0
	for _, match := range captionLexeme.FindAllStringSubmatchIndex(input, -1) {
		appendText(input[position:match[0]])
		lexeme := input[match[0]:match[1]]
		position = match[1]
		if lexeme[0] == '&' {
			decoded := html.UnescapeString(lexeme)
			length := utf8.RuneCountInString(decoded)
			if length > 2 {
				appendText(lexeme)
				continue
			}
			switch lexeme {
			case "&lt;", "&gt;", "&amp;", "&quot;":
			default:
				if lexeme[1] != '#' {
					lexeme = utils.EscapeHTML(decoded)
				}
			}
			tokens = append(tokens, captionToken{markup: lexeme, length: length})
			continue
		}

		name := strings.ToLower(input[match[4]:match[5]])
		if match[2] == match[3] {
			tokens = append(tokens, captionToken{markup: lexeme, tag: name})
			openTags = append(openTags, name)
			continue
		}
		matchIndex := len(openTags) - 1
		for matchIndex >= 0 && openTags[matchIndex] != name {
			matchIndex--
		}
		if matchIndex < 0 {
			appendText(lexeme)
			continue
		}
		for i := len(openTags) - 1; i >= matchIndex; i-- {
			closeTag(openTags[i])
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

func clipCaptionTokens(tokens []captionToken, limit int) (string, int) {
	if limit <= 0 {
		return "", 0
	}
	remaining := limit
	end := 0
	partial := ""
	for i, token := range tokens {
		if token.length > remaining {
			if token.text != "" && remaining > 0 {
				byteEnd := 0
				for range remaining {
					_, width := utf8.DecodeRuneInString(token.text[byteEnd:])
					byteEnd += width
				}
				partial = token.text[:byteEnd]
				end = i
				remaining = 0
			}
			break
		}
		if token.length > 0 {
			end = i + 1
			remaining -= token.length
		}
	}

	var out strings.Builder
	var openTags []string
	for _, token := range tokens[:end] {
		writeCaptionToken(&out, token)
		if token.tag != "" {
			if token.closing {
				openTags = openTags[:len(openTags)-1]
			} else {
				openTags = append(openTags, token.tag)
			}
		}
	}
	out.WriteString(utils.EscapeHTML(partial))
	for i := len(openTags) - 1; i >= 0; i-- {
		out.WriteString("</" + openTags[i] + ">")
	}
	return out.String(), limit - remaining
}

func AppendCaptionParagraph(sb *strings.Builder, caption string) {
	if caption == "" {
		return
	}
	sb.WriteString("<p>")
	sb.WriteString(strings.ReplaceAll(caption, "\n", "<br/>"))
	sb.WriteString("</p>\n")
}
