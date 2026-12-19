package channeltelegram

import (
	"html"
	"regexp"
	"strings"
	"unicode/utf16"
)

const telegramSendChunkUTF16 = 4000

var (
	tgCodeFenceRE  = regexp.MustCompile("(?s)```([a-zA-Z0-9_+-]*)\n?(.*?)```")
	tgInlineCodeRE = regexp.MustCompile("`([^`\n]+)`")
	tgBoldRE       = regexp.MustCompile(`\*\*([^\*\n]+)\*\*`)
	tgLinkRE       = regexp.MustCompile(`\[([^\]]+)\]\((https?://[^\s)]+)\)`)
)

// markdownToTelegramHTML converts common Markdown (fenced code, inline code, bold, links)
// into safe Telegram Bot API HTML while strictly escaping raw HTML characters.
func markdownToTelegramHTML(md string) string {
	if strings.TrimSpace(md) == "" {
		return ""
	}
	var placeholders []string
	stash := func(rendered string) string {
		idx := len(placeholders)
		placeholders = append(placeholders, rendered)
		return "\x00TGPH" + string(rune('A'+idx%26)) + "_" + itoaSimple(idx) + "\x00"
	}

	// 1. Extract fenced code blocks before escaping.
	work := tgCodeFenceRE.ReplaceAllStringFunc(md, func(match string) string {
		sub := tgCodeFenceRE.FindStringSubmatch(match)
		if len(sub) < 3 {
			return html.EscapeString(match)
		}
		lang := strings.TrimSpace(sub[1])
		code := html.EscapeString(strings.TrimSuffix(sub[2], "\n"))
		if lang != "" {
			return stash(`<pre><code class="language-` + html.EscapeString(lang) + `">` + code + `</code></pre>`)
		}
		return stash(`<pre><code>` + code + `</code></pre>`)
	})

	// 2. Extract inline code spans.
	work = tgInlineCodeRE.ReplaceAllStringFunc(work, func(match string) string {
		sub := tgInlineCodeRE.FindStringSubmatch(match)
		if len(sub) < 2 {
			return html.EscapeString(match)
		}
		return stash(`<code>` + html.EscapeString(sub[1]) + `</code>`)
	})

	// 3. Extract markdown links.
	work = tgLinkRE.ReplaceAllStringFunc(work, func(match string) string {
		sub := tgLinkRE.FindStringSubmatch(match)
		if len(sub) < 3 {
			return html.EscapeString(match)
		}
		return stash(`<a href="` + html.EscapeString(sub[2]) + `">` + html.EscapeString(sub[1]) + `</a>`)
	})

	// 4. Escape remaining raw HTML.
	work = html.EscapeString(work)

	// 5. Convert **bold** on escaped plain text.
	work = tgBoldRE.ReplaceAllString(work, `<b>$1</b>`)

	// 6. Restore stashed HTML fragments.
	for idx, rendered := range placeholders {
		token := "\x00TGPH" + string(rune('A'+idx%26)) + "_" + itoaSimple(idx) + "\x00"
		work = strings.ReplaceAll(work, token, rendered)
	}
	return work
}

// buildTelegramStreamPayload formats accumulated content + optional reasoning into both
// Telegram Bot API HTML (using native <blockquote expandable> for thinking) and a plain fallback.
func buildTelegramStreamPayload(content, reasoning string, isFinal bool) (htmlText string, plainText string) {
	c := strings.TrimSpace(content)
	r := strings.TrimSpace(reasoning)

	if r == "" {
		if c == "" {
			return "", ""
		}
		return markdownToTelegramHTML(c), c
	}

	rTrunc := truncateRunesTG(r, 1200)
	if c == "" {
		title := "💭 <b>Thinking...</b>"
		plainTitle := "💭 Thinking..."
		if isFinal {
			title = "💭 <b>Thinking</b>"
			plainTitle = "💭 Thinking"
		}
		return title + "\n<blockquote expandable>" + html.EscapeString(rTrunc) + "</blockquote>",
			plainTitle + "\n" + rTrunc
	}

	thinkingHTML := "<blockquote expandable>💭 <b>Thinking</b>\n" + html.EscapeString(rTrunc) + "</blockquote>\n\n"
	thinkingPlain := "💭 Thinking\n" + rTrunc + "\n\n"
	return thinkingHTML + markdownToTelegramHTML(c), thinkingPlain + c
}

func truncateRunesTG(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "…"
}

func utf16Len(s string) int {
	return len(utf16.Encode([]rune(s)))
}

// chunkTelegramText splits text into chunks each within Telegram's UTF-16 code unit limit.
func chunkTelegramText(text string, maxUnits int) []string {
	if maxUnits <= 0 {
		maxUnits = telegramSendChunkUTF16
	}
	if text == "" {
		return nil
	}
	if utf16Len(text) <= maxUnits {
		return []string{text}
	}

	var chunks []string
	runes := []rune(text)
	for len(runes) > 0 {
		units := 0
		cut := 0
		lastNL := -1
		lastSpace := -1
		for i, r := range runes {
			sz := 1
			if r > 0xFFFF {
				sz = 2
			}
			if units+sz > maxUnits {
				break
			}
			units += sz
			cut = i + 1
			if r == '\n' {
				lastNL = cut
			} else if r == ' ' {
				lastSpace = cut
			}
		}
		if cut == 0 {
			cut = 1
		}
		if cut < len(runes) {
			if lastNL > cut/2 {
				cut = lastNL
			} else if lastSpace > cut/2 {
				cut = lastSpace
			}
		}
		chunk := strings.TrimRight(string(runes[:cut]), " ")
		if chunk != "" {
			chunks = append(chunks, chunk)
		}
		runes = runes[cut:]
		for len(runes) > 0 && (runes[0] == '\n' || runes[0] == ' ') {
			runes = runes[1:]
		}
	}
	return chunks
}

func itoaSimple(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [20]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}
