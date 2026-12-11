package main

import (
	"fmt"
	"html"
	"regexp"
	"strings"
)

var (
	codeRe        = regexp.MustCompile("(?s)```.*?```|~~~.*?~~~|`[^`\n]+`")
	htmlCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	detailsTagRe  = regexp.MustCompile(`(?i)<details\b[^>]*>|</details\s*>`)
	summaryRe     = regexp.MustCompile(`(?is)^\s*<summary\b[^>]*>(.*?)</summary\s*>`)
	tagRe         = regexp.MustCompile(`(?i)<(/?)([a-z][a-z0-9]*)\b[^<>]*>`)
	altRe         = regexp.MustCompile(`(?i)\balt="([^"]*)"`)
	blankLinesRe  = regexp.MustCompile(`\n{3,}`)
	emptyItemRe   = regexp.MustCompile(`(?m)^- *\n+`) // a list item whose text starts on the next line
	placeholderRe = regexp.MustCompile("\x00(\\d+)\x00")
)

// noiseSections are collapsed blocks that review bots attach for their own
// bookkeeping or for other tools; an agent reading the finding does not need
// them. Matched against the start of the block's summary line.
var noiseSections = []string{
	"analysis chain", "prompt to fix", "prompt for ai", "run configuration", "review info",
	"recent review info", "files selected for processing", "commits", "learnings added",
}

func isNoiseSection(title string) bool {
	t := strings.ToLower(strings.TrimLeft(title, " \t🧩🤖📝ℹ️"))
	for _, n := range noiseSections {
		if t == n || strings.HasPrefix(t, n+" ") || strings.HasPrefix(t, n+":") {
			return true
		}
	}
	return false
}

// plainBody turns a GitHub comment body (Markdown with embedded HTML) into
// text that reads without a renderer: HTML comments and tags go, collapsed
// <details> blocks are opened, bot bookkeeping blocks are dropped. Code spans
// and fenced blocks are left exactly as written.
func plainBody(s string) string {
	var code []string
	s = strings.ReplaceAll(s, "\x00", "")
	s = codeRe.ReplaceAllStringFunc(s, func(m string) string {
		code = append(code, m)
		return fmt.Sprintf("\x00%d\x00", len(code)-1)
	})
	s = htmlCommentRe.ReplaceAllString(s, "")
	s = openDetails(s)
	s = stripTags(s)
	s = html.UnescapeString(s)

	lines := strings.Split(strings.ReplaceAll(s, "\r", ""), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	s = emptyItemRe.ReplaceAllString(strings.Join(lines, "\n"), "- ")
	s = blankLinesRe.ReplaceAllString(s, "\n\n")
	s = placeholderRe.ReplaceAllStringFunc(s, func(m string) string {
		var i int
		fmt.Sscanf(m, "\x00%d\x00", &i)
		if i < len(code) {
			return code[i]
		}
		return ""
	})
	return strings.TrimSpace(s)
}

// openDetails replaces each <details> block with its summary line and its
// content, or with nothing when it is a noise section.
func openDetails(s string) string {
	var b strings.Builder
	for {
		toks := detailsTagRe.FindAllStringIndex(s, -1)
		if len(toks) == 0 || s[toks[0][0]+1] == '/' {
			b.WriteString(s)
			return b.String()
		}
		depth, end, innerEnd := 0, -1, -1
		for _, t := range toks {
			if s[t[0]+1] == '/' {
				depth--
			} else {
				depth++
			}
			if depth == 0 {
				innerEnd, end = t[0], t[1]
				break
			}
		}
		if end < 0 { // unbalanced: leave the rest alone
			b.WriteString(s)
			return b.String()
		}
		b.WriteString(s[:toks[0][0]])
		inner, title := s[toks[0][1]:innerEnd], ""
		if m := summaryRe.FindStringSubmatchIndex(inner); m != nil {
			title = strings.Join(strings.Fields(html.UnescapeString(stripTags(inner[m[2]:m[3]]))), " ")
			inner = inner[m[1]:]
		}
		if !isNoiseSection(title) {
			if title != "" {
				b.WriteString("\n\n[" + title + "]\n")
			}
			b.WriteString(openDetails(inner) + "\n")
		}
		s = s[end:]
	}
}

// stripTags removes the HTML tags GitHub allows in comments, keeping what
// they say. Anything that is not a known tag (a generic like <T>, say) stays.
func stripTags(s string) string {
	return tagRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := tagRe.FindStringSubmatch(m)
		closing, name := sub[1] == "/", strings.ToLower(sub[2])
		switch name {
		case "img":
			if a := altRe.FindStringSubmatch(m); a != nil {
				return a[1]
			}
			return ""
		case "br", "hr":
			return "\n"
		case "li":
			if closing {
				return "\n"
			}
			return "\n- "
		case "p", "div", "tr", "ol", "ul", "dl", "dd", "dt", "table", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6":
			return "\n"
		case "td", "th":
			return " "
		case "code", "kbd", "samp":
			return "`"
		case "strong", "b":
			return "**"
		case "a", "picture", "source", "sub", "sup", "span", "i", "em", "u", "del", "ins", "pre",
			"summary", "details", "thead", "tbody", "center", "font":
			return ""
		}
		return m
	})
}

func plainEvents(events []event) {
	for i := range events {
		events[i].Body = plainBody(events[i].Body)
		for j := range events[i].Inline {
			events[i].Inline[j].Body = plainBody(events[i].Inline[j].Body)
		}
	}
}
