package boot

// Port of gme/common/NewsPosts.hpp and NewsPosts.cpp: the operator's announcements
// ("what's new"), behind the INFO button of the home screen.
//
// The client does not use the native news list (FUNC_NOTICE_LIST is never set) but
// NoticeInfo (Pj6zDW3m, read in ANY response): the home screen shows the NEW badge on INFO as
// long as the last opened id is lower than NoticeInfo.id, and INFO opens a WebView on
// NoticeInfo.url. A publication therefore becomes a NoticeInfo whose id goes up when an
// announcement appears, and whose url is a self-contained data: page with all the visible
// announcements.
//
// The announcements live in <balance_root>/news/posts.json, reloaded when the file changes;
// an unreadable file keeps the last good copy.

import (
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/storage"
)

// KNewsIDBase and KNewsEpoch: NoticeInfo id = kNewsIdBase + minutes since kNewsEpoch
// (2026-01-01 00:00 UTC) of the moment the most recent visible announcement appeared.
const (
	KNewsIDBase int32 = 10000
	KNewsEpoch  int64 = 1767225600
)

// KMaxPagePosts is the maximum number of announcements on the page (each login re-encodes
// it, and the WebView rejects URLs over 2 MiB).
const KMaxPagePosts = 30

// NewsPost is an announcement of posts.json.
type NewsPost struct {
	ID        int32
	Title     string
	Body      string
	HTML      string // pre-rendered by the author, may be empty
	Start     string // UTC, "YYYY-MM-DD HH:MM:SS"
	End       string // UTC, or empty
	Priority  int32  // highest first; on a tie, the most recent start
	Published string // UTC, first publication, or empty

	// Go extension (docs/intended-deviations.md X40): the optional French version.
	TitleFR string
	BodyFR  string
	HTMLFR  string
}

// French reports whether the announcement has a whole French version: whatever the English one
// has among a title, a body and a pre-rendered page, the French one has too.
func (p *NewsPost) French() bool {
	return p.TitleFR != "" && (p.BodyFR != "" || p.Body == "") && (p.HTMLFR != "" || p.HTML == "")
}

// In returns the announcement as a player whose game is in lang reads it: in French when lang is
// "fr" and the French version is whole, in English otherwise. Never a part of each.
func (p NewsPost) In(lang string) NewsPost {
	if lang == "fr" && p.French() {
		p.Title, p.Body, p.HTML = p.TitleFR, p.BodyFR, p.HTMLFR
	}
	return p
}

// NewsIn returns the announcements in language lang (In).
func NewsIn(posts []NewsPost, lang string) []NewsPost {
	out := make([]NewsPost, len(posts))
	for i, p := range posts {
		out[i] = p.In(lang)
	}
	return out
}

// NewsPage is the page header (default values of the C++ struct).
type NewsPage struct {
	Title string
	CSS   string
	Empty string
}

// NewNewsPage is NewsPage{} (initialised members of the C++ struct).
func NewNewsPage() NewsPage {
	return NewsPage{Title: "What's new", Empty: "No news right now."}
}

// NewsNotice is the NoticeInfo to send (xJNom6i0, jsRoN50z).
type NewsNotice struct {
	ID  int32
	URL string
}

// newsFile is NewsFile, the content of posts.json.
type newsFile struct {
	page  NewsPage
	posts []NewsPost
}

func (p *NewsPage) fields() []forge.GlzField {
	return []forge.GlzField{
		{Key: "title", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.Title) }},
		{Key: "css", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.CSS) }},
		{Key: "empty", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.Empty) }},
	}
}

func (p *NewsPost) fields() []forge.GlzField {
	return []forge.GlzField{
		{Key: "id", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&p.ID) }},
		{Key: "title", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.Title) }},
		{Key: "body", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.Body) }},
		{Key: "html", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.HTML) }},
		{Key: "start", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.Start) }},
		{Key: "end", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.End) }},
		{Key: "priority", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&p.Priority) }},
		{Key: "published", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.Published) }},
		{Key: "title_fr", Read: func(r *forge.GlzReader) { r.String(&p.TitleFR) }},
		{Key: "body_fr", Read: func(r *forge.GlzReader) { r.String(&p.BodyFR) }},
		{Key: "html_fr", Read: func(r *forge.GlzReader) { r.String(&p.HTMLFR) }},
	}
}

func (f *newsFile) fields() []forge.GlzField {
	return []forge.GlzField{
		{Key: "page", Required: true, Read: func(r *forge.GlzReader) { r.Object(f.page.fields()) }},
		{Key: "posts", Required: true, Read: func(r *forge.GlzReader) {
			// std::vector: a fresh element (NewsPost{}) per entry.
			var posts []NewsPost
			r.Array(func(i int) {
				posts = append(posts, NewsPost{})
				r.Object(posts[i].fields())
			})
			f.posts = posts
		}},
	}
}

// newsCache is NewsCache, the file read and its state on disk at read time (on S3, the ETag
// too: a same-size rewrite within the same second is noticed).
var newsCache struct {
	sync.Mutex
	seen  bool // a file was there last time
	size  int64
	mtime time.Time
	etag  string
	page  NewsPage
	posts []NewsPost
}

func init() { newsCache.page = NewNewsPage() }

// postsPath returns <balance_root>/news/posts.json, "" when the overlay is disabled.
func postsPath() string {
	root := balanceRoot()
	if root == "" {
		return ""
	}
	return filepath.Join(resolve(root), "news", "posts.json")
}

// refreshNews is refresh(c, path): it reloads posts.json if it appeared, disappeared or
// changed. The caller holds the lock.
func refreshNews(path string) {
	c := &newsCache
	var st fs.FileInfo
	present := false
	if path != "" {
		if s, err := storage.Stat(path); err == nil && s.Mode().IsRegular() {
			st, present = s, true
		}
	}
	if !present {
		if c.seen {
			logInfo("News: " + path + " is gone; the board is empty")
		}
		c.seen = false
		c.page = NewNewsPage()
		c.posts = nil
		return
	}

	size, mtime, etag := st.Size(), st.ModTime(), storage.ETag(st)
	if c.seen && size == c.size && mtime.Equal(c.mtime) && etag == c.etag {
		return
	}

	text, err := storage.ReadFile(path)
	if err != nil {
		return
	}

	file := newsFile{page: NewNewsPage()}
	r := forge.NewGlzReader(text, glzLenientOpts)
	if err := r.Read(func(r *forge.GlzReader) { r.Object(file.fields()) }); err != nil {
		// The last good copy stays, without rereading the same bytes on each request.
		logError("News: " + path + " does not parse, keeping the previous " +
			itoa(len(c.posts)) + " post(s): " + forge.PlainReadError(err, text))
		c.seen = true
		c.size = size
		c.mtime = mtime
		c.etag = etag
		return
	}

	var kept []NewsPost
	for _, post := range file.posts {
		if post.ID <= 0 || post.Title == "" || ParseNewsTime(post.Start) < 0 ||
			(post.End != "" && ParseNewsTime(post.End) < 0) ||
			(post.Published != "" && ParseNewsTime(post.Published) < 0) {
			logWarn("News: skipping post " + itoa(post.ID) + " (needs an id > 0, a title and valid times)")
			continue
		}
		kept = append(kept, post)
	}

	c.seen = true
	c.size = size
	c.mtime = mtime
	c.etag = etag
	c.page = file.page
	c.posts = kept
	logInfo("News: loaded " + itoa(len(c.posts)) + " post(s) from " + path)
}

// isSpace is isspace of the "C" locale.
func isSpace(c byte) bool { return c == ' ' || (c >= '\t' && c <= '\r') }

// sscanf is std::sscanf(text, format, …) for only the directives parseNewsTime uses: "%Nd"
// (whitespace skipped, sign counted in the width), "%n", a whitespace (zero or more
// whitespace characters of the input) and ordinary characters. Returns the number of
// conversions, the values read and the position of "%n" (-1 if not reached).
func sscanf(text, format string) (n int, vals []int, used int) {
	used = -1
	pos := 0
	for i := 0; i < len(format); i++ {
		f := format[i]
		switch {
		case f == '%' && i+1 < len(format) && format[i+1] == 'n':
			used = pos
			i++
		case f == '%':
			width := 0
			for i+1 < len(format) && format[i+1] >= '0' && format[i+1] <= '9' {
				i++
				width = width*10 + int(format[i]-'0')
			}
			i++ // the "d"
			for pos < len(text) && isSpace(text[pos]) {
				pos++
			}
			if pos >= len(text) {
				return n, vals, used
			}
			start, neg, value, digits := pos, false, 0, 0
			if text[pos] == '+' || text[pos] == '-' {
				neg = text[pos] == '-'
				pos++
			}
			for pos < len(text) && pos-start < width && text[pos] >= '0' && text[pos] <= '9' {
				value = value*10 + int(text[pos]-'0')
				pos++
				digits++
			}
			if digits == 0 {
				return n, vals, used
			}
			if neg {
				value = -value
			}
			vals = append(vals, value)
			n++
		case isSpace(f):
			for pos < len(text) && isSpace(text[pos]) {
				pos++
			}
		default:
			if pos >= len(text) || text[pos] != f {
				return n, vals, used
			}
			pos++
		}
	}
	return n, vals, used
}

// ParseNewsTime is parseNewsTime(text): "YYYY-MM-DD HH:MM:SS" (UTC) to Unix seconds, -1 if
// malformed. "YYYY-MM-DD" alone means midnight; "T" can replace the space and a trailing "Z"
// is ignored. The whole string must match.
func ParseNewsTime(text string) int64 {
	t := strings.ReplaceAll(text, "T", " ")
	t = strings.TrimSuffix(t, "Z")
	var y, mo, d, h, mi, s int
	n, v, used := sscanf(t, "%4d-%2d-%2d %2d:%2d:%2d%n")
	whole := n == 6 && used == len(t)
	if whole {
		y, mo, d, h, mi, s = v[0], v[1], v[2], v[3], v[4], v[5]
	} else {
		n, v, used = sscanf(t, "%4d-%2d-%2d %2d:%2d%n")
		whole = n == 5 && used == len(t)
		if whole {
			y, mo, d, h, mi = v[0], v[1], v[2], v[3], v[4]
		}
	}
	if !whole {
		n, v, used = sscanf(t, "%4d-%2d-%2d%n")
		whole = n == 3 && used == len(t)
		if whole {
			y, mo, d = v[0], v[1], v[2]
		}
	}
	if !whole {
		return -1
	}
	if y < 2000 || y > 2100 || mo < 1 || mo > 12 || d < 1 || d > 31 || h < 0 || h > 23 || mi < 0 || mi > 59 ||
		s < 0 || s > 59 {
		return -1
	}
	// year_month_day::ok(): the day must exist in that month.
	midnight := time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC)
	if midnight.Day() != d {
		return -1
	}
	return midnight.Unix() + int64(h)*3600 + int64(mi)*60 + int64(s)
}

// newsSnapshot is snapshot(nowUnix): the page (reloaded if the file changed) and the
// announcements visible at nowUnix, sorted.
func newsSnapshot(nowUnix uint64) (NewsPage, []NewsPost) {
	newsCache.Lock()
	refreshNews(postsPath())
	page := newsCache.page
	posts := append([]NewsPost(nil), newsCache.posts...)
	newsCache.Unlock()

	now := int64(nowUnix)
	visible := posts[:0]
	for _, p := range posts {
		if ParseNewsTime(p.Start) > now || (p.End != "" && ParseNewsTime(p.End) <= now) {
			continue
		}
		visible = append(visible, p)
	}
	sort.SliceStable(visible, func(i, j int) bool {
		a, b := &visible[i], &visible[j]
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		sa, sb := ParseNewsTime(a.Start), ParseNewsTime(b.Start)
		if sa != sb {
			return sa > sb
		}
		return a.ID > b.ID
	})
	return page, visible
}

func escapeHTML(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); i++ {
		switch ch := text[i]; ch {
		case '&':
			out.WriteString("&amp;")
		case '<':
			out.WriteString("&lt;")
		case '>':
			out.WriteString("&gt;")
		case '"':
			out.WriteString("&quot;")
		default:
			out.WriteByte(ch)
		}
	}
	return out.String()
}

// plainPostHTML renders an announcement without pre-rendered HTML (posts.json written by
// hand): escaped, line breaks kept.
func plainPostHTML(post *NewsPost) string {
	body := escapeHTML(post.Body)
	var withBreaks strings.Builder
	for i := 0; i < len(body); i++ {
		switch ch := body[i]; ch {
		case '\n':
			withBreaks.WriteString("<br>")
		case '\r':
		default:
			withBreaks.WriteByte(ch)
		}
	}
	date := post.Start[:min(10, len(post.Start))]
	return "<article><h2>" + escapeHTML(post.Title) + "</h2><p class=\"date\">" +
		escapeHTML(date) + "</p><p>" + withBreaks.String() + "</p></article>"
}

// percentEncode keeps the RFC 3986 unreserved characters and the sub-delimiters a data: URL
// path can carry; "%", "#", "?" and all non-ASCII are escaped.
func percentEncode(text string) string {
	const hex = "0123456789ABCDEF"
	const keep = "-._~!$&'()*+,;=:@/"
	var out strings.Builder
	out.Grow(len(text) * 2)
	for i := 0; i < len(text); i++ {
		ch := text[i]
		alnum := (ch >= '0' && ch <= '9') || (ch >= 'A' && ch <= 'Z') || (ch >= 'a' && ch <= 'z')
		if alnum || strings.IndexByte(keep, ch) >= 0 {
			out.WriteByte(ch)
		} else {
			out.WriteByte('%')
			out.WriteByte(hex[ch>>4])
			out.WriteByte(hex[ch&0xF])
		}
	}
	return out.String()
}

const kFallbackCSS = "html{background:#0b1114}body{margin:0;padding:14px 16px 28px;color:#e8e2d0;" +
	"font:15px/1.55 sans-serif}h2{margin:0 0 2px;font-size:18px;color:#f5cf6b}" +
	".date{margin:0 0 10px;font-size:12px;color:#9aa7ab}article{margin:0 0 22px}"

// VisibleNewsPosts is visibleNewsPosts(nowUnix): the visible announcements, highest priority
// first, then the most recent. Empty if balance_root is disabled or if nothing is published.
func VisibleNewsPosts(nowUnix uint64) []NewsPost {
	_, posts := newsSnapshot(nowUnix)
	return posts
}

// AllNewsPosts is a Go extension (seasonal themes, batch T4, docs/web/themes.md): all the
// announcements of posts.json, visible or not, in file order. Read-only.
func AllNewsPosts() []NewsPost {
	newsCache.Lock()
	defer newsCache.Unlock()
	refreshNews(postsPath())
	return append([]NewsPost(nil), newsCache.posts...)
}

// NewsBoard is a Go extension (web interface, docs/web.md): the page and the announcements
// visible at nowUnix, in game order, KMaxPagePosts at most. Same source and same order as the
// data: page of NoticeInfo, read-only: NoticeInfo does not depend on it. Empty when
// balance_root is disabled.
func NewsBoard(nowUnix uint64) (NewsPage, []NewsPost) {
	page, posts := newsSnapshot(nowUnix)
	if len(posts) > KMaxPagePosts {
		posts = posts[:KMaxPagePosts]
	}
	return page, posts
}

// NewsPageURL is newsPageUrl(page, posts), the page as a data: URL.
func NewsPageURL(page NewsPage, posts []NewsPost) string {
	css := page.CSS
	if css == "" {
		css = kFallbackCSS
	}
	html := "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">" +
		"<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><title>" +
		escapeHTML(page.Title) + "</title><style>" + css + "</style></head><body>"
	if len(posts) == 0 {
		html += "<p class=\"empty\">" + escapeHTML(page.Empty) + "</p>"
	}
	for i := range posts {
		if posts[i].HTML == "" {
			html += plainPostHTML(&posts[i])
		} else {
			html += posts[i].HTML
		}
	}
	// The client appends "?friendId=<id>&os=<n>" to what it opens; an unclosed
	// comment keeps it out of the page.
	html += "</body></html><!--"
	return "data:text/html;charset=utf-8," + percentEncode(html)
}

// GetNewsNotice is newsNotice(nowUnix), the NoticeInfo to send: the page of the visible
// announcements, or (id 0, no badge) a "nothing new" page. ok is false only when balance_root
// is disabled: system/notice_info.json is then kept. lang is the player's game language: it
// chooses the version of each announcement (NewsPost.In), never the id.
func GetNewsNotice(nowUnix uint64, lang string) (NewsNotice, bool) {
	if balanceRoot() == "" {
		return NewsNotice{}, false
	}

	page, posts := newsSnapshot(nowUnix)
	if len(posts) == 0 {
		// Modified clients open this URL from INFO: never the dead gumi page.
		return NewsNotice{ID: 0, URL: NewsPageURL(page, posts)}, true
	}
	if len(posts) > KMaxPagePosts {
		logWarn("News: " + itoa(len(posts)) + " posts are visible; the page shows the first " +
			itoa(KMaxPagePosts) + " (give old ones an end time)")
		posts = posts[:KMaxPagePosts]
	}

	// The badge goes up when an announcement appears: at its publication or at its start,
	// the later of the two. Editing a live announcement does not move it.
	appeared := int64(0)
	for i := range posts {
		published := int64(0)
		if posts[i].Published != "" {
			published = ParseNewsTime(posts[i].Published)
		}
		appeared = max(appeared, ParseNewsTime(posts[i].Start), published)
	}
	minutes := min(max((appeared-KNewsEpoch)/60, 0), int64(1<<31-1)-int64(KNewsIDBase))
	return NewsNotice{ID: KNewsIDBase + int32(minutes), URL: NewsPageURL(page, NewsIn(posts, lang))}, true
}

// ApplyNewsNotice is applyNewsNotice(info): it replaces info with newsNotice(now), in the
// player's game language lang; it leaves it alone when balance_root is disabled.
func ApplyNewsNotice(info *packets.NoticeInfo, lang string) {
	if news, ok := GetNewsNotice(gme.GameClock.NowSeconds(), lang); ok {
		info.ID = packets.I32Str(news.ID)
		info.URL = news.URL
	}
}
