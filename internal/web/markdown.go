package web

// Restricted Markdown: the format of the texts entered in the admin (announcements, pages,
// batch W9), rendered as safe HTML by the server. All the text is escaped; only these forms
// become HTML:
//
//	# Title, ## Title       -> <h3>, ### Title -> <h4>
//	- item, * item          -> <ul><li>
//	1. item                 -> <ol><li>
//	> quote                 -> <blockquote>
//	---                     -> <hr>
//	**bold**, *italic*      -> <strong>, <em>
//	`code`                  -> <code>
//	[text](address)         -> <a>, http, https, mailto, /path or #anchor address only,
//	                           text of 1 KiB at most (maxLinkText)
//	blank line              -> new paragraph; line break -> <br>
//
// No raw HTML, no free attribute: a link to another address (javascript:, data:…) stays
// text.

import (
	"html"
	"html/template"
	"strings"
)

// maxMarkdown is the size beyond which the text is truncated (protects the rendering).
const maxMarkdown = 64 << 10

// Markdown renders a text as safe HTML.
func Markdown(src string) template.HTML {
	if len(src) > maxMarkdown {
		src = src[:maxMarkdown]
	}
	src = strings.ToValidUTF8(strings.ReplaceAll(src, "\r\n", "\n"), "")
	src = strings.ReplaceAll(src, "\r", "\n")
	lines := strings.Split(src, "\n")
	var b strings.Builder
	var para []string
	flushPara := func() {
		if len(para) == 0 {
			return
		}
		b.WriteString("<p>")
		for i, l := range para {
			if i > 0 {
				b.WriteString("<br>")
			}
			b.WriteString(inline(strings.TrimSpace(l), 0))
		}
		b.WriteString("</p>\n")
		para = para[:0]
	}
	for i := 0; i < len(lines); {
		line := lines[i]
		trim := strings.TrimSpace(line)
		switch {
		case trim == "":
			flushPara()
			i++
		case trim == "---" || trim == "***":
			flushPara()
			b.WriteString("<hr>\n")
			i++
		case strings.HasPrefix(trim, "#"):
			level := 0
			for level < len(trim) && trim[level] == '#' {
				level++
			}
			if level > 6 || level >= len(trim) || trim[level] != ' ' {
				para = append(para, line)
				i++
				continue
			}
			flushPara()
			tag := "h3"
			if level >= 3 {
				tag = "h4"
			}
			b.WriteString("<" + tag + ">" + inline(strings.TrimSpace(trim[level:]), 0) + "</" + tag + ">\n")
			i++
		case isBullet(trim) || isOrdered(trim):
			flushPara()
			ordered := isOrdered(trim)
			tag := "ul"
			if ordered {
				tag = "ol"
			}
			b.WriteString("<" + tag + ">\n")
			for i < len(lines) {
				t := strings.TrimSpace(lines[i])
				if ordered && isOrdered(t) {
					b.WriteString("<li>" + inline(strings.TrimSpace(t[strings.IndexByte(t, '.')+1:]), 0) + "</li>\n")
				} else if !ordered && isBullet(t) {
					b.WriteString("<li>" + inline(strings.TrimSpace(t[2:]), 0) + "</li>\n")
				} else {
					break
				}
				i++
			}
			b.WriteString("</" + tag + ">\n")
		case strings.HasPrefix(trim, ">"):
			flushPara()
			var quote []string
			for i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), ">") {
				quote = append(quote, strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), ">")))
				i++
			}
			b.WriteString("<blockquote><p>")
			for j, q := range quote {
				if j > 0 {
					b.WriteString("<br>")
				}
				b.WriteString(inline(q, 0))
			}
			b.WriteString("</p></blockquote>\n")
		default:
			para = append(para, line)
			i++
		}
	}
	flushPara()
	return template.HTML(b.String())
}

func isBullet(t string) bool { return strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") }

func isOrdered(t string) bool {
	n := 0
	for n < len(t) && n < 4 && t[n] >= '0' && t[n] <= '9' {
		n++
	}
	return n > 0 && n+1 < len(t) && t[n] == '.' && t[n+1] == ' '
}

// SafeURL reports whether the address of a link is allowed: http, https, mailto, absolute
// path of the site (not "//") or anchor; without whitespace, quote, angle bracket or control
// character.
func SafeURL(u string) bool {
	if u == "" || len(u) > 2048 {
		return false
	}
	for i := 0; i < len(u); i++ {
		c := u[i]
		if c <= 0x20 || c == 0x7f || c == '"' || c == '\'' || c == '<' || c == '>' || c == '`' || c == '\\' {
			return false
		}
	}
	lower := strings.ToLower(u)
	switch {
	case strings.HasPrefix(lower, "https://"):
		return len(u) > len("https://")
	case strings.HasPrefix(lower, "http://"):
		return len(u) > len("http://")
	case strings.HasPrefix(lower, "mailto:"):
		return len(u) > len("mailto:")
	case strings.HasPrefix(u, "#"):
		return true
	case strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//"):
		return true
	}
	return false
}

// inline renders the forms of a line; everything else is escaped.
func inline(s string, depth int) string {
	if depth > 3 {
		return html.EscapeString(s)
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && strings.IndexByte("\\`*_[]()#>-!.", s[i+1]) >= 0:
			b.WriteString(html.EscapeString(s[i+1 : i+2]))
			i += 2
		case c == '`':
			if end := strings.IndexByte(s[i+1:], '`'); end > 0 {
				b.WriteString("<code>" + html.EscapeString(s[i+1:i+1+end]) + "</code>")
				i += end + 2
				continue
			}
			b.WriteString("`")
			i++
		case c == '*' && strings.HasPrefix(s[i:], "**"):
			if end := strings.Index(s[i+2:], "**"); end > 0 {
				b.WriteString("<strong>" + inline(s[i+2:i+2+end], depth+1) + "</strong>")
				i += end + 4
				continue
			}
			b.WriteString("**")
			i += 2
		case c == '*':
			if end := strings.IndexByte(s[i+1:], '*'); end > 0 && s[i+1] != ' ' {
				b.WriteString("<em>" + inline(s[i+1:i+1+end], depth+1) + "</em>")
				i += end + 2
				continue
			}
			b.WriteString("*")
			i++
		case c == '[':
			if text, href, n, ok := parseLink(s[i:]); ok {
				attrs := ""
				if strings.HasPrefix(strings.ToLower(href), "http") {
					attrs = ` rel="noopener noreferrer"`
				}
				b.WriteString(`<a href="` + html.EscapeString(href) + `"` + attrs + ">" + inline(text, depth+1) + "</a>")
				i += n
				continue
			}
			b.WriteString("[")
			i++
		default:
			// One character, escaped (the following UTF-8 bytes pass through as is).
			j := i + 1
			for j < len(s) && strings.IndexByte("\\`*[", s[j]) < 0 {
				j++
			}
			b.WriteString(html.EscapeString(s[i:j]))
			i = j
		}
	}
	return b.String()
}

// maxLinkText is the length beyond which "[" no longer opens a link. parseLink looks for the
// "]" that closes the text byte by byte; without a bound, a text made of "[" without "]"
// would cost quadratic time (64 KiB: 2 s per render, batch 128, review 5-06).
const maxLinkText = 1024

// parseLink parses "[text](address)" at the start of s, with an allowed address (SafeURL);
// it returns the text, the address and the consumed length.
func parseLink(s string) (text, href string, n int, ok bool) {
	depth := 0
	closeText := -1
	for i := 0; i < len(s) && i <= maxLinkText; i++ {
		switch s[i] {
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				closeText = i
			}
		}
		if closeText >= 0 {
			break
		}
	}
	if closeText <= 1 || closeText+1 >= len(s) || s[closeText+1] != '(' {
		return "", "", 0, false
	}
	end := strings.IndexByte(s[closeText+2:], ')')
	if end < 0 {
		return "", "", 0, false
	}
	href = s[closeText+2 : closeText+2+end]
	if !SafeURL(href) {
		return "", "", 0, false
	}
	return s[1:closeText], href, closeText + 3 + end, true
}
