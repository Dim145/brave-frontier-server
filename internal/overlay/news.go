package overlay

// The "news" domain (batch W9, docs/web/news.md): the game's news posts
// (news/posts.json, hot-reloaded on each Initialize or UserInfo if it changed) and the
// game's links (MST overrides url_mst and banner_info_mst, read at startup).
//
// For the forms: posts.json read and rewritten whole (forge format), the visible posts and
// the NEW badge computed with the rules of internal/gme/boot (a test compares them), the
// two link tables as the next startup will read them and the override file that makes them
// the wanted table. The domain's own effects are added to the preview of Validate.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/i18n"
)

// Files of the domain written by its forms.
const (
	PathNews    = "news/posts.json"
	PathURLMst  = "server/mst/url_mst.json"
	PathBanners = "server/mst/banner_info_mst.json"
)

// Row keys: url_mst (a single row) and banner_info_mst (one link of Links per row).
// Neither is a key known to the forge: the override names it.
const (
	ColURLID    = "ut3nd0yV"
	ColBannerID = "oL71Fz3a"
)

// linksKeys maps the link tables to their key.
var linksKeys = map[string]string{"url_mst.json": ColURLID, "banner_info_mst.json": ColBannerID}

// NewsPaths returns the files of the domain written by its forms.
func NewsPaths() []string { return []string{PathNews, PathURLMst, PathBanners} }

// NewsPost is a news post, in the posts.json format (UTC times "YYYY-MM-DD HH:MM:SS"). The
// French fields are optional: a file without them is written as it always was.
type NewsPost struct {
	ID        int32  `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	HTML      string `json:"html"`
	Start     string `json:"start"`
	End       string `json:"end"`
	Priority  int32  `json:"priority"`
	Published string `json:"published"`
	TitleFR   string `json:"title_fr,omitempty"`
	BodyFR    string `json:"body_fr,omitempty"`
	HTMLFR    string `json:"html_fr,omitempty"`
}

// Boot returns the post in the form of internal/gme/boot, which also knows its language
// (gmeboot.NewsPost.In).
func (p NewsPost) Boot() gmeboot.NewsPost {
	return gmeboot.NewsPost{ID: p.ID, Title: p.Title, Body: p.Body, HTML: p.HTML, Start: p.Start,
		End: p.End, Priority: p.Priority, Published: p.Published, TitleFR: p.TitleFR, BodyFR: p.BodyFR, HTMLFR: p.HTMLFR}
}

// NewsPage is the header of the news page.
type NewsPage struct {
	Title string `json:"title"`
	CSS   string `json:"css"`
	Empty string `json:"empty"`
}

// NewsFile is posts.json.
type NewsFile struct {
	Page  NewsPage   `json:"page"`
	Posts []NewsPost `json:"posts"`
}

// DefaultNewsPage returns the page without a file (server values).
func DefaultNewsPage() NewsPage {
	p := gmeboot.NewNewsPage()
	return NewsPage{Title: p.Title, CSS: p.CSS, Empty: p.Empty}
}

// ParseNews reads posts.json for the forms. Strict read: a key the format does not have, a
// number as text or a second document send to expert mode (ErrForm), so as to lose nothing
// when rewriting the file. Absent (nil): the default page.
func ParseNews(b []byte) (*NewsFile, error) {
	f := &NewsFile{Page: DefaultNewsPage()}
	if b == nil {
		return f, nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(f); err != nil {
		return nil, &ErrForm{PathNews, tr.M("the file cannot be read as posts.json (%s)", err.Error())}
	}
	if dec.More() {
		return nil, &ErrForm{PathNews, tr.N("the file holds more than one JSON document")}
	}
	return f, nil
}

// Marshal returns posts.json as the admin writes it (two-space indentation, LF line
// endings, < > & kept).
func (f *NewsFile) Marshal() ([]byte, error) {
	out := *f
	if out.Posts == nil {
		out.Posts = []NewsPost{}
	}
	return encodeJSON(out)
}

// Post returns post id, or false.
func (f *NewsFile) Post(id int32) (NewsPost, bool) {
	for _, p := range f.Posts {
		if p.ID == id {
			return p, true
		}
	}
	return NewsPost{}, false
}

// NextID returns a free id (the largest, plus one).
func (f *NewsFile) NextID() int32 {
	next := int32(1)
	for _, p := range f.Posts {
		if p.ID >= next && p.ID < 1<<31-1 {
			next = p.ID + 1
		}
	}
	return next
}

// News returns posts.json as it is written in the overlay, and its digest ("": absent).
func (s *Service) News() (*NewsFile, string, error) {
	data, present, err := s.readFile(PathNews)
	if err != nil {
		return nil, "", err
	}
	if !present {
		f, _ := ParseNews(nil)
		return f, "", nil
	}
	f, err := ParseNews(data)
	return f, sha(data), err
}

// NewsChange returns the change of news/posts.json that writes f (baseSHA: the digest on
// which the form was prepared).
func (s *Service) NewsChange(f *NewsFile, baseSHA string) (Change, error) {
	b, err := f.Marshal()
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathNews, Content: b, BaseSHA: baseSHA}, nil
}

// FormatNewsTime formats a time in the news format (UTC, to the second).
func FormatNewsTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05") }

// NewsValid reports whether the server keeps the post (id > 0, a title, readable times:
// otherwise it is skipped at load time, with a warning in the log).
func NewsValid(p NewsPost) bool {
	return p.ID > 0 && p.Title != "" && gmeboot.ParseNewsTime(p.Start) >= 0 &&
		(p.End == "" || gmeboot.ParseNewsTime(p.End) >= 0) &&
		(p.Published == "" || gmeboot.ParseNewsTime(p.Published) >= 0)
}

// States of a news post at an instant.
const (
	NewsVisible  = "visible"
	NewsUpcoming = "upcoming"
	NewsExpired  = "expired"
	NewsSkipped  = "skipped"
)

// NewsStatus returns the state of p at now (Unix seconds).
func NewsStatus(p NewsPost, now int64) string {
	switch {
	case !NewsValid(p):
		return NewsSkipped
	case gmeboot.ParseNewsTime(p.Start) > now:
		return NewsUpcoming
	case p.End != "" && gmeboot.ParseNewsTime(p.End) <= now:
		return NewsExpired
	}
	return NewsVisible
}

// NewsVisibleAt returns the posts visible at now in game order (highest priority, then the
// most recent start, then the largest id), without a cap; those the server sets aside are
// not included.
func NewsVisibleAt(posts []NewsPost, now int64) []NewsPost {
	var out []NewsPost
	for _, p := range posts {
		if NewsStatus(p, now) == NewsVisible {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := &out[i], &out[j]
		if a.Priority != b.Priority {
			return a.Priority > b.Priority
		}
		sa, sb := gmeboot.ParseNewsTime(a.Start), gmeboot.ParseNewsTime(b.Start)
		if sa != sb {
			return sa > sb
		}
		return a.ID > b.ID
	})
	return out
}

// NewsAppears returns the moment p appears (and turns NEW on): its start or its publication,
// whichever is later.
func NewsAppears(p NewsPost) int64 {
	at := gmeboot.ParseNewsTime(p.Start)
	if p.Published != "" {
		at = max(at, gmeboot.ParseNewsTime(p.Published))
	}
	return at
}

// NewsBadgeAt returns the NoticeInfo id the game would send at now (0: nothing visible, no
// badge) and the appearance moment it stands for; rules of gmeboot.GetNewsNotice (at most
// KMaxPagePosts posts counted).
func NewsBadgeAt(posts []NewsPost, now int64) (int32, int64) {
	visible := NewsVisibleAt(posts, now)
	if len(visible) == 0 {
		return 0, 0
	}
	if len(visible) > gmeboot.KMaxPagePosts {
		visible = visible[:gmeboot.KMaxPagePosts]
	}
	appeared := int64(0)
	for _, p := range visible {
		appeared = max(appeared, NewsAppears(p))
	}
	minutes := min(max((appeared-gmeboot.KNewsEpoch)/60, 0), int64(1<<31-1)-int64(gmeboot.KNewsIDBase))
	return gmeboot.KNewsIDBase + int32(minutes), appeared
}

// BootPosts returns the posts in the form of internal/gme/boot (in-game page, data: page).
func BootPosts(posts []NewsPost) []gmeboot.NewsPost {
	out := make([]gmeboot.NewsPost, 0, len(posts))
	for _, p := range posts {
		out = append(out, p.Boot())
	}
	return out
}

// BootPage returns the page in the form of internal/gme/boot.
func (p NewsPage) BootPage() gmeboot.NewsPage {
	return gmeboot.NewsPage{Title: p.Title, CSS: p.CSS, Empty: p.Empty}
}

// NewsBoardAt returns the page and the posts the game would show at now (KMaxPagePosts at
// most), like gmeboot.NewsBoard on this file.
func NewsBoardAt(f *NewsFile, now int64) (gmeboot.NewsPage, []gmeboot.NewsPost) {
	visible := NewsVisibleAt(f.Posts, now)
	if len(visible) > gmeboot.KMaxPagePosts {
		visible = visible[:gmeboot.KMaxPagePosts]
	}
	return f.Page.BootPage(), BootPosts(visible)
}

// ---- Link tables (url_mst, banner_info_mst) ---------------------------------------------

// LinksTable returns url_mst.json or banner_info_mst.json as the next startup will read them
// (override included if it can be read in rows mode; otherwise the image, and Problem says
// so).
func (s *Service) LinksTable(table string) (*MstTable, error) {
	key, ok := linksKeys[table]
	if !ok {
		return nil, fmt.Errorf("%s: table outside the news domain", table)
	}
	base, err := s.mstBaseRows(table)
	if err != nil {
		return nil, err
	}
	t := &MstTable{Table: table, Key: key, Base: map[string]bool{}, Overlay: map[string]bool{}}
	for _, r := range base {
		t.Base[r.Text(key)] = true
	}
	p := "server/mst/" + table
	data, present, err := s.readFile(p)
	if err != nil {
		return nil, err
	}
	t.Rows = base
	if !present {
		return t, nil
	}
	t.SHA = sha(data)
	f, err := parseRowsFile(p, data)
	if err != nil {
		t.Problem = errMsg(err)
		return t, nil
	}
	repl := map[string]Row{}
	var added []Row
	for _, raw := range f.Rows {
		r, err := decodeRow(raw)
		if err != nil {
			continue
		}
		k := r.Text(key)
		if _, dup := repl[k]; dup {
			continue
		}
		repl[k] = r
		t.Overlay[k] = true
		if !t.Base[k] {
			added = append(added, r)
		}
	}
	del := map[string]bool{}
	for _, d := range f.Delete {
		k := rawText(d)
		del[k] = true
		t.Deleted = append(t.Deleted, k)
	}
	t.Rows = nil
	for _, r := range base {
		k := r.Text(key)
		switch {
		case del[k]:
		case repl[k] != nil:
			t.Rows = append(t.Rows, repl[k])
		default:
			t.Rows = append(t.Rows, r)
		}
	}
	t.Rows = append(t.Rows, added...)
	return t, nil
}

// LinksImageRows returns the rows of url_mst.json or banner_info_mst.json in the image,
// without override.
func (s *Service) LinksImageRows(table string) ([]Row, error) {
	if _, ok := linksKeys[table]; !ok {
		return nil, fmt.Errorf("%s: table outside the news domain", table)
	}
	return s.mstBaseRows(table)
}

// rowsEqual reports same columns, same values (canonical JSON).
func rowsEqual(a, b Row) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(ja, jb)
}

// linksFile is the override in rows mode, with a named key (the forge does not know it).
type linksFile struct {
	Format int               `json:"format"`
	Table  string            `json:"table"`
	Key    []string          `json:"key"`
	Rows   []json.RawMessage `json:"rows"`
	Delete []string          `json:"delete,omitempty"`
}

// LinksChange returns the change of server/mst/<table> that makes rows the whole table: the
// rows that differ from the image or are added to it (rows), the image's rows that are
// absent (delete). Nothing different: the override is deleted (false if it does not exist:
// nothing to write). An override that cannot be read in rows mode is not replaced by a form
// (ErrForm: expert mode).
func (s *Service) LinksChange(table string, rows []Row, baseSHA string) (Change, bool, error) {
	t, err := s.LinksTable(table)
	if err != nil {
		return Change{}, false, err
	}
	p := "server/mst/" + table
	if !t.Problem.IsZero() {
		return Change{}, false, &ErrForm{p, t.Problem}
	}
	base, err := s.mstBaseRows(table)
	if err != nil {
		return Change{}, false, err
	}
	byKey := map[string]Row{}
	for _, r := range base {
		byKey[r.Text(t.Key)] = r
	}
	f := linksFile{Format: 1, Table: table, Key: []string{t.Key}, Rows: []json.RawMessage{}}
	seen := map[string]bool{}
	for _, r := range rows {
		k := r.Text(t.Key)
		if k == "" {
			return Change{}, false, tr.Errorf("%s: a row without key %s", table, t.Key)
		}
		if seen[k] {
			return Change{}, false, tr.Errorf("%s: row %s is given twice", table, k)
		}
		seen[k] = true
		if b, ok := byKey[k]; ok && rowsEqual(b, r) {
			continue
		}
		raw, err := marshal(r)
		if err != nil {
			return Change{}, false, err
		}
		f.Rows = append(f.Rows, raw)
	}
	for _, r := range base {
		if k := r.Text(t.Key); !seen[k] {
			f.Delete = append(f.Delete, k)
		}
	}
	if len(f.Rows) == 0 && len(f.Delete) == 0 {
		if t.SHA == "" {
			return Change{}, false, nil
		}
		return Change{Path: p, Delete: true, BaseSHA: baseSHA}, true, nil
	}
	out, err := encodeJSON(f)
	if err != nil {
		return Change{}, false, err
	}
	return Change{Path: p, Content: out, BaseSHA: baseSHA}, true, nil
}

// ---- Effects specific to the domain -----------------------------------------------------

func init() { domainEffects = append(domainEffects, newsDomainEffects) }

func newsDomainEffects(s *Service, spec Spec, cur, next *env) []i18n.Msg {
	if _, touched := next.changes[spec.Path]; !touched {
		return nil
	}
	switch spec.Path {
	case PathNews:
		return newsEffects(s.now().Unix(), cur.readOpt(PathNews), next.readOpt(PathNews))
	case PathURLMst:
		return []i18n.Msg{tr.N("Game links: sent in Initialize after the next startup of the server. The game's title screen (News, Support) reads its local copy of url_mst: it only sees them at the next launch of the game.")}
	case PathBanners:
		return []i18n.Msg{tr.N("Links: banner_info_mst goes out in Initialize after the next startup, but the client's Links screen reads the downloaded table F_BANNER_INFO_MST (.dat), which wins. The change will only show there with a new published version of this table (batch W15).")}
	}
	return nil
}

// newsEffects returns the visible posts and NEW badge before and after, at now.
func newsEffects(now int64, before, after []byte) []i18n.Msg {
	var cur *NewsFile
	if before == nil {
		cur, _ = ParseNews(nil)
	} else if f, err := ParseNews(before); err == nil {
		cur = f
	}
	next, err := ParseNews(after)
	if after == nil || err != nil {
		return nil
	}
	var out []i18n.Msg
	visAfter := NewsVisibleAt(next.Posts, now)
	idAfter, appeared := NewsBadgeAt(next.Posts, now)
	if cur != nil {
		visBefore := NewsVisibleAt(cur.Posts, now)
		idBefore, _ := NewsBadgeAt(cur.Posts, now)
		out = append(out, tr.M("News visible now: %d → %d.", len(visBefore), len(visAfter)))
		switch {
		case idAfter == 0:
			out = append(out, tr.N("NEW badge: none (nothing visible)."))
		case idAfter > idBefore:
			out = append(out, tr.M("NEW badge: id %d → %d (appeared %s UTC): it lights up for each player at their next login.",
				int(idBefore), int(idAfter), FormatNewsTime(time.Unix(appeared, 0))))
		default:
			out = append(out, tr.M("NEW badge unchanged (id %d): editing a post does not light it up again.", int(idAfter)))
		}
	}
	if len(visAfter) > gmeboot.KMaxPagePosts {
		out = append(out, tr.M("%d news visible: the page only shows %d (give an end to the old ones).",
			len(visAfter), gmeboot.KMaxPagePosts))
	}
	var soon []i18n.Msg
	for _, p := range next.Posts {
		if NewsStatus(p, now) == NewsUpcoming {
			if old, ok := cur.postOrNil(p.ID); !ok || old.Start != p.Start {
				soon = append(soon, tr.M("\"%s\" will appear on %s UTC.", p.Title, p.Start))
			}
		}
	}
	slices.SortFunc(soon, func(a, b i18n.Msg) int { return strings.Compare(a.String(), b.String()) })
	out = append(out, soon...)
	return capEffects(out)
}

// postOrNil is Post on a file that may be absent.
func (f *NewsFile) postOrNil(id int32) (NewsPost, bool) {
	if f == nil {
		return NewsPost{}, false
	}
	return f.Post(id)
}
