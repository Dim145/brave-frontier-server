package boot

// Dry-run validation of news/posts.json (Go extension, batch W3 of the web interface,
// docs/web/overlay.md): what refreshNews would do with these bytes, without touching the
// announcements in service; plus the rejection of active content (batch 128, review 5-01),
// which the admin does not write.

import (
	"html"
	"strconv"
	"strings"

	"bfserver/internal/forge"
)

// NewsVerdict is the verdict of the news board on a posts.json.
type NewsVerdict struct {
	// Error: the file does not parse (the last good copy is still served), or it carries
	// active content the admin refuses to write (newsUnsafe); "" otherwise.
	Error string
	// Kept: the announcements kept; Skipped: the ids of the skipped announcements
	// (invalid id, title or dates).
	Kept    int
	Skipped []int32
	Page    NewsPage
}

// ValidateNewsPosts runs refreshNews on these bytes; active content is rejected as a whole.
func ValidateNewsPosts(text []byte) NewsVerdict {
	file := newsFile{page: NewNewsPage()}
	r := forge.NewGlzReader(text, glzLenientOpts)
	if err := r.Read(func(r *forge.GlzReader) { r.Object(file.fields()) }); err != nil {
		return NewsVerdict{Error: "does not parse: " + forge.PlainReadError(err, text)}
	}
	if why := newsUnsafe(&file); why != "" {
		return NewsVerdict{Error: why}
	}
	v := NewsVerdict{Page: file.page}
	for _, post := range file.posts {
		if post.ID <= 0 || post.Title == "" || ParseNewsTime(post.Start) < 0 ||
			(post.End != "" && ParseNewsTime(post.End) < 0) ||
			(post.Published != "" && ParseNewsTime(post.Published) < 0) {
			v.Skipped = append(v.Skipped, post.ID)
			continue
		}
		v.Kept++
	}
	return v
}

// ---- Active content (batch 128, review 5-01) ----------------------------------------------
//
// The data: page of NoticeInfo has no CSP: page.css goes into <style> and the html of each
// announcement into the page, as is (NewsPageURL); the in-game page (notice/indexCtrl.php)
// shows the same html. The News module only writes safely rendered Markdown (ArticleHTML)
// and rejects "</style" in the stylesheet. The expert editor, the import and the content
// command line go through this validation, which therefore rejects what the module never
// produces:
//   - "</style" in the stylesheet: it would close the page's tag;
//   - in the html of an announcement: the elements that execute, load, redirect or
//     send (newsBlockedTags), on… attributes, an attribute value in javascript: or
//     vbscript: (entities decoded, whitespace removed);
//   - html that does not end outside any tag: the page puts the announcements one after
//     another, and the next one would end the open tag, comment or stylesheet.
// The reading follows HTML tokenization (tags, comments, raw text such as <style>); where it
// hesitates, it closes earlier, and so reads more tags than the browser.

// newsBlockedTags are the elements rejected in the html of an announcement. svg and math too:
// their content is tokenized differently (CDATA, <style> that is no longer raw text).
var newsBlockedTags = map[string]bool{"script": true, "meta": true, "base": true, "iframe": true, "frame": true,
	"frameset": true, "object": true, "embed": true, "applet": true, "form": true, "link": true, "svg": true,
	"math": true, "plaintext": true}

// newsRawText are the elements whose content is text up to their end tag.
var newsRawText = map[string]bool{"style": true, "textarea": true, "title": true, "xmp": true, "noembed": true,
	"noframes": true, "noscript": true}

// newsUnsafe returns the reason file is rejected, "" if it carries nothing active.
func newsUnsafe(file *newsFile) string {
	if strings.Contains(strings.ToLower(file.page.CSS), "</style") {
		return "unsafe: page.css contains </style (it would close the page's <style> element)"
	}
	for _, post := range file.posts {
		if why := unsafeHTML(post.HTML); why != "" {
			return "unsafe: the html of post " + strconv.Itoa(int(post.ID)) + " " + why
		}
		if why := unsafeHTML(post.HTMLFR); why != "" {
			return "unsafe: the html_fr of post " + strconv.Itoa(int(post.ID)) + " " + why
		}
	}
	return ""
}

func isTagSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r' }

func isASCIIAlpha(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// unsafeHTML returns what the fragment s carries that is active, "" otherwise.
func unsafeHTML(s string) string {
	lower := asciiLower(s)
	const unfinished = "does not end outside of any tag, comment or <style> (the next post would finish it)"
	for i := 0; i < len(s); {
		lt := strings.IndexByte(s[i:], '<')
		if lt < 0 {
			return ""
		}
		i += lt + 1
		if i >= len(s) {
			return unfinished
		}
		switch c := s[i]; {
		case isASCIIAlpha(c) || c == '/' && i+1 < len(s) && isASCIIAlpha(s[i+1]):
			end := c == '/'
			if end {
				i++
			}
			t, why := scanTag(s, i)
			if why != "" {
				return why
			}
			if t.end < 0 {
				return unfinished
			}
			i = t.end
			if end {
				continue
			}
			if newsBlockedTags[t.name] {
				return "has a <" + t.name + "> element"
			}
			if newsRawText[t.name] {
				endAt := rawTextEnd(lower, i, t.name)
				if endAt < 0 {
					return unfinished
				}
				i = endAt
			}
		case c == '!' && strings.HasPrefix(s[i:], "!--"):
			// Comment: it ends at the first ">" preceded by "--" or "--!", including
			// <!--> and <!--->.
			j := i + 1
			for {
				k := strings.IndexByte(s[j:], '>')
				if k < 0 {
					return unfinished
				}
				j += k
				if strings.HasSuffix(s[:j], "--") || strings.HasSuffix(s[:j], "--!") {
					break
				}
				j++
			}
			i = j + 1
		case c == '!' || c == '?' || c == '/':
			// Doctype, CDATA outside svg and math, bogus comment, "</" followed by something
			// other than a letter: up to the first ">" ("</>" produces nothing).
			k := strings.IndexByte(s[i:], '>')
			if k < 0 {
				return unfinished
			}
			i += k + 1
		}
	}
	return ""
}

// tag is a tag read by scanTag; end: the index after its ">", -1 if s ends before.
type tag struct {
	name string
	end  int
}

// scanTag reads the tag whose name starts at s[i]: name, attributes (rejected: on…,
// javascript:, vbscript:), end. why: the reason for a rejection.
func scanTag(s string, i int) (t tag, why string) {
	t.end = -1
	j := i
	for j < len(s) && !isTagSpace(s[j]) && s[j] != '/' && s[j] != '>' {
		j++
	}
	t.name = strings.ToLower(s[i:j])
	for j < len(s) {
		// Before an attribute name.
		switch c := s[j]; {
		case isTagSpace(c) || c == '/':
			j++
			continue
		case c == '>':
			t.end = j + 1
			return t, ""
		}
		// The name: a leading "=" is part of it.
		k := j + 1
		for k < len(s) && !isTagSpace(s[k]) && s[k] != '/' && s[k] != '>' && s[k] != '=' {
			k++
		}
		name := strings.ToLower(s[j:k])
		if strings.HasPrefix(name, "on") {
			return t, "has an event attribute (" + name + ")"
		}
		j = k
		for j < len(s) && isTagSpace(s[j]) {
			j++
		}
		if j >= len(s) || s[j] != '=' {
			continue
		}
		j++
		for j < len(s) && isTagSpace(s[j]) {
			j++
		}
		if j >= len(s) {
			return t, ""
		}
		var value string
		switch q := s[j]; q {
		case '"', '\'':
			k := strings.IndexByte(s[j+1:], q)
			if k < 0 {
				return t, ""
			}
			value = s[j+1 : j+1+k]
			j += k + 2
		case '>':
			continue
		default:
			k := j
			for k < len(s) && !isTagSpace(s[k]) && s[k] != '>' {
				k++
			}
			value = s[j:k]
			j = k
		}
		if scriptURL(value) {
			return t, "has a javascript: or vbscript: address (" + name + ")"
		}
	}
	return t, ""
}

// scriptURL reports whether the attribute value v, entities decoded, leads to a script.
// Whitespace and control characters are removed everywhere (the browser removes some of them).
func scriptURL(v string) bool {
	for _, x := range []string{v, html.UnescapeString(v)} {
		x = strings.Map(func(r rune) rune {
			if r <= ' ' {
				return -1
			}
			return r
		}, strings.ToLower(x))
		if strings.HasPrefix(x, "javascript:") || strings.HasPrefix(x, "vbscript:") {
			return true
		}
	}
	return false
}

// rawTextEnd returns the index of the "<" of the end tag of element name, whose raw text
// starts at lower[i] (the fragment in ASCII lowercase); -1 if lower ends before.
func rawTextEnd(lower string, i int, name string) int {
	for {
		k := strings.Index(lower[i:], "</"+name)
		if k < 0 {
			return -1
		}
		k += i
		after := k + 2 + len(name)
		if after >= len(lower) || isTagSpace(lower[after]) || lower[after] == '/' || lower[after] == '>' {
			return k
		}
		i = after
	}
}

// asciiLower returns s in ASCII lowercase only; the indices do not move (strings.ToLower can
// change the length of a non-ASCII character). HTML tag names are only compared in ASCII.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
