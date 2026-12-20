package webpublic

// Bounties (docs/web/public-site.md): /bounty, the list of what the server is missing and
// that the community can help find, and /bounty/lists/<anchor>.txt, the complete list of a
// bounty as plain text.
//
// The page is enabled and disabled from the admin (text bounty.enabled, value of the
// default language of the site, like site.indexing). Disabled, it is not a path of the
// site: Match rejects it, the game port responds as for any unknown path, and the link
// leaves the navigation. An automatic section (bounty.auto) adds what the server itself
// knows of its gaps (gaps.go).
//
// The site receives no file: "how to send" is an editable text (bounty.howto) that says
// whom to write to. The bounties are in the database (internal/bounty); they are reloaded
// in one block, at most every 30 seconds and only when the page is enabled: no page reads
// the database.

import (
	"context"
	"fmt"
	"hash/fnv"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"bfserver/internal/bounty"
)

// Text keys of the page.
const (
	keyBounty      = "bounty.enabled"
	keyBountyAuto  = "bounty.auto"
	keyBountyIntro = "bounty.intro"
	keyBountyHowto = "bounty.howto"
	keyBountyHave  = "bounty.have"
)

// bountyTTL is the lifetime of the bounties in memory.
const bountyTTL = 30 * time.Second

// inlineList: a list of at most this number of lines is read in the page; beyond that, the
// page gives only its plain-text link.
const inlineList = 12

// bountySet holds the bounties in the database at an instant, in the order of the page.
type bountySet struct {
	notices []bounty.Notice
	stamp   uint64
}

var noBounties = &bountySet{}

func newBountySet(notices []bounty.Notice) *bountySet {
	b := &bountySet{notices: notices}
	h := fnv.New64a()
	for _, n := range notices {
		fmt.Fprintf(h, "%d|%s|%s|%d|%s|%s|%d|%d\x00", n.ID, n.Code, n.Category, n.Order, n.State, n.Priority, n.UpdatedAt, len(n.List))
		for _, t := range []bounty.Text{n.EN, n.FR} {
			for _, part := range []string{t.Title, t.What, t.Where, t.Look, t.Accept, t.Found} {
				_, _ = h.Write([]byte(part))
				_, _ = h.Write([]byte{0})
			}
		}
		_, _ = h.Write([]byte(n.List))
		for _, l := range n.Links {
			fmt.Fprintf(h, "\x00%s\x00%s", l.Label, l.URL)
		}
	}
	b.stamp = h.Sum64()
	return b
}

// byAnchor returns the bounty of an anchor ("combat-1").
func (b *bountySet) byAnchor(anchor string) (bounty.Notice, bool) {
	for _, n := range b.notices {
		if n.Anchor() == anchor {
			return n, true
		}
	}
	return bounty.Notice{}, false
}

// flagIn reports whether the yes-no text key is "true" in the default language of the site.
// The setting applies to the whole site, like site.indexing; the value of another language
// never counts, even as a fallback: a page does not exist in one language only.
func (s *Site) flagIn(ts *textSet, key string) bool {
	body := ""
	if t, ok := ts.stored[key][s.cfg.Lang]; ok {
		body = t.Body
	} else if s.cfg.DefaultText != nil {
		_, body, _ = s.cfg.DefaultText(key, s.cfg.Lang)
	}
	return strings.TrimSpace(body) == "true"
}

// bountyOn reports whether the bounties page is enabled. The texts are those the site keeps
// 30 seconds: at most one query per period, and only for a path under /bounty.
func (s *Site) bountyOn() bool {
	return s.flagIn(s.textsNow(context.Background(), s.cfg.Now()), keyBounty)
}

// bountiesNow returns the bounties in the database, reloaded at most every 30 s. A read that
// fails keeps the last known bounties.
func (s *Site) bountiesNow(ctx context.Context, now time.Time) *bountySet {
	if s.cfg.Bounties == nil {
		return noBounties
	}
	s.bountyMu.Lock()
	defer s.bountyMu.Unlock()
	if s.bounties != nil && !now.Before(s.bountyTime) && now.Sub(s.bountyTime) < bountyTTL {
		return s.bounties
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rows, err := s.loadBounties(cctx)
	s.bountyTime = now
	if err != nil {
		s.log.Warn("public site: unreadable bounties, last known bounties kept", "error", err)
		if s.bounties == nil {
			s.bounties = noBounties
		}
		return s.bounties
	}
	s.bounties = newBountySet(rows)
	return s.bounties
}

// loadBounties is the read, a panic of the database turned into an error.
func (s *Site) loadBounties(ctx context.Context) (rows []bounty.Notice, err error) {
	defer func() {
		if r := recover(); r != nil {
			rows, err = nil, errPanic{r}
		}
	}()
	return s.cfg.Bounties(ctx)
}

// bountyListRoute: "/bounty/lists/<name>.txt": the name of the list, if the path is one.
func bountyListRoute(path string) (string, bool) {
	rest, ok := strings.CutPrefix(path, "/bounty/lists/")
	if !ok {
		return "", false
	}
	name, ok := strings.CutSuffix(rest, ".txt")
	if !ok || !(bounty.ValidAnchor(name) || autoList(name)) {
		return "", false
	}
	return name, true
}

// ---- Views ---------------------------------------------------------------------------------

type bountyStateView struct {
	Key   string // wanted, partial, found
	Label string
	Icon  string
}

type bountyFieldView struct {
	Label string
	Body  template.HTML
}

type bountyLinkView struct {
	Label string
	Href  string
}

// bountyListView is the complete list of a bounty.
type bountyListView struct {
	Href  string
	Count string           // "523 lines"
	Lines []bountyLineView // the whole list, when it is short
}

// bountyLineView is a line of a short list. A tab-separated line ("F_X_MST<TAB>version 2<TAB>0
// rows") reads as its first cell, then the others joined by the no-break dot; a line without a
// tab is Head alone.
type bountyLineView struct {
	Head string
	Rest string
}

// bountyLine splits a line of a list on its tabs, empty cells left out.
func bountyLine(line string) bountyLineView {
	var cells []string
	for _, cell := range strings.Split(line, "\t") {
		if cell = strings.TrimSpace(cell); cell != "" {
			cells = append(cells, cell)
		}
	}
	if len(cells) == 0 {
		return bountyLineView{Head: strings.TrimSpace(line)}
	}
	return bountyLineView{Head: cells[0], Rest: strings.Join(cells[1:], dot)}
}

type bountyNoticeView struct {
	Anchor   string
	Code     string
	Title    string
	State    bountyStateView
	Priority string // "High priority"
	High     bool
	TextLang string // the language of the texts, when it is not that of the page
	Fields   []bountyFieldView
	Links    []bountyLinkView
	List     *bountyListView
}

type bountyGroupView struct {
	ID      string
	Icon    string
	Title   string
	Count   string // "3 notices"
	Open    string // "2 still to find"; "": none
	Lead    string // Count, then Open after the no-break dot
	Notices []bountyNoticeView
}

// bountyTextView is a section of editable text ("how to send", "we already have").
type bountyTextView struct {
	Title    string
	Body     template.HTML
	TextLang string
}

type bountyView struct {
	Lang      string
	Title     string
	Intro     template.HTML
	IntroLang string

	Total   string // "9 notices"
	Split   splitView
	Anchors []anchorView
	Groups  []bountyGroupView

	Send    bountyTextView
	Discord string
	Have    bountyTextView
	Auto    *bountyAutoView
}

var bountyStateIcons = map[string]string{bounty.StateWanted: "search", bounty.StatePartial: "hourglass", bounty.StateFound: "circle-check"}

func (c *pageCtx) bountyState(state string) bountyStateView {
	icon, ok := bountyStateIcons[state]
	if !ok {
		state, icon = bounty.StateWanted, bountyStateIcons[bounty.StateWanted]
	}
	return bountyStateView{Key: state, Label: c.t("bounty.state." + state), Icon: icon}
}

// bountyText returns a section of editable text; the title of the text, otherwise that of the
// catalog.
func (c *pageCtx) bountyText(key, titleKey string) bountyTextView {
	v := bountyTextView{Title: c.t(titleKey)}
	title, body, lang, ok := c.text(key)
	if !ok {
		return v
	}
	if title != "" {
		v.Title = title
	}
	v.Body = c.markdown(body)
	if lang != c.lang {
		v.TextLang = lang
	}
	return v
}

// linkLabel returns the label of a link: that of the bounty, otherwise the host of the
// address.
func linkLabel(l bounty.Link) string {
	if l.Label != "" {
		return l.Label
	}
	if u, err := url.Parse(l.URL); err == nil && u.Host != "" {
		return u.Host
	}
	return l.URL
}

func (c *pageCtx) bountyNotice(n bounty.Notice) bountyNoticeView {
	t, lang := n.In(c.lang)
	v := bountyNoticeView{Anchor: n.Anchor(), Code: n.Code, Title: c.frText(t.Title), State: c.bountyState(n.State),
		Priority: c.t("bounty.priority." + n.Priority), High: n.Priority == bounty.PriorityHigh}
	if lang != c.lang {
		v.TextLang = lang
	}
	for _, f := range []struct{ key, body string }{
		{"bounty.field.what", t.What}, {"bounty.field.where", t.Where}, {"bounty.field.look", t.Look},
		{"bounty.field.accept", t.Accept}, {"bounty.field.found", t.Found},
	} {
		if f.body != "" {
			v.Fields = append(v.Fields, bountyFieldView{Label: c.t(f.key), Body: c.markdown(f.body)})
		}
	}
	for _, l := range n.Links {
		v.Links = append(v.Links, bountyLinkView{Label: c.frText(linkLabel(l)), Href: l.URL})
	}
	if lines := n.ListLines(); lines > 0 {
		lv := &bountyListView{Href: "/bounty/lists/" + n.Anchor() + ".txt", Count: c.count(lines, "bounty.list.line1", "bounty.list.lines")}
		if lines <= inlineList {
			for _, l := range strings.Split(n.List, "\n") {
				if strings.TrimSpace(l) != "" {
					lv.Lines = append(lv.Lines, bountyLine(c.frText(l)))
				}
			}
		}
		v.List = lv
	}
	return v
}

// bountySplit returns the distribution of the bounties by state: the segmented gauge of the
// site, the legend carries the numbers.
func (c *pageCtx) bountySplit(counts map[string]int, total int) splitView {
	var v splitView
	var states []string
	var percents []float64
	for _, st := range bounty.States {
		if counts[st] > 0 {
			states = append(states, st)
			percents = append(percents, 100*float64(counts[st])/float64(total))
		}
	}
	xs, ws := splitWidths(percents)
	for i, st := range states {
		v.Segs = append(v.Segs, segView{Class: st, X: xs[i], W: ws[i]})
	}
	// The legend cites the three states, even empty: "0 found" says where the search stands.
	for _, st := range bounty.States {
		v.Legend = append(v.Legend, legendView{Class: st, Label: template.HTML(esc(c.t("bounty.state." + st))), Value: c.num(counts[st]),
			Units: c.t("bounty.share", c.pct0(counts[st], total))})
	}
	return v
}

// pct0 returns the share of n in total, in percent without decimals.
func (c *pageCtx) pct0(n, total int) string {
	if total <= 0 {
		return percent(c.lang, 0, 0)
	}
	return percent(c.lang, 100*float64(n)/float64(total), 0)
}

// bounty returns the bounties page.
func (c *pageCtx) bounty() built {
	set := c.w.bounties
	if set == nil {
		return c.errorPage(http.StatusNotFound, "notfound")
	}
	v := bountyView{Lang: c.lang, Title: c.t("bounty.title"), Discord: c.link(keyDiscord)}
	desc := c.t("bounty.lead")
	if title, body, lang, ok := c.text(keyBountyIntro); ok {
		if title != "" {
			v.Title = title
		}
		if strings.TrimSpace(body) != "" {
			v.Intro = c.markdown(body)
			desc = excerpt(plainText(v.Intro), 160)
		}
		if lang != c.lang {
			v.IntroLang = lang
		}
	}
	if v.Intro == "" {
		v.Intro = template.HTML("<p>" + esc(c.t("bounty.lead")) + "</p>")
	}

	counts := map[string]int{}
	groups := map[string]*bountyGroupView{}
	wanted := map[string]int{}
	for _, n := range set.notices {
		g := groups[n.Category]
		if g == nil {
			g = &bountyGroupView{ID: "cat-" + n.Category}
			groups[n.Category] = g
		}
		nv := c.bountyNotice(n)
		counts[nv.State.Key]++
		if nv.State.Key != bounty.StateFound {
			wanted[n.Category]++
		}
		g.Notices = append(g.Notices, nv)
	}
	for _, cat := range bounty.Categories {
		g := groups[cat.Key]
		if g == nil {
			continue
		}
		g.Icon, g.Title = cat.Icon, c.t("bounty.cat."+cat.Key)
		g.Count = c.count(len(g.Notices), "bounty.count1", "bounty.counts")
		g.Lead = g.Count
		if n := wanted[cat.Key]; n > 0 {
			g.Open = c.count(n, "bounty.open1", "bounty.opens")
			g.Lead += dot + g.Open
		}
		v.Groups = append(v.Groups, *g)
		v.Anchors = append(v.Anchors, anchorView{Href: "#" + g.ID, Icon: cat.Icon, Label: g.Title})
	}
	if total := len(set.notices); total > 0 {
		v.Total = c.count(total, "bounty.count1", "bounty.counts")
		v.Split = c.bountySplit(counts, total)
	}

	v.Send = c.bountyText(keyBountyHowto, "bounty.send.title")
	v.Have = c.bountyText(keyBountyHave, "bounty.have.title")
	v.Anchors = append(v.Anchors, anchorView{Href: "#send", Icon: "mail", Label: v.Send.Title})
	if v.Have.Body != "" {
		v.Anchors = append(v.Anchors, anchorView{Href: "#have", Icon: "badge-check", Label: v.Have.Title})
	}
	if c.s.flagIn(c.w.texts, keyBountyAuto) {
		v.Auto = c.bountyAuto()
		v.Anchors = append(v.Anchors, anchorView{Href: "#auto", Icon: "server", Label: c.t("bounty.auto.nav")})
	}

	p := c.page("bounty", v.Title, desc, nil)
	p.Data = v
	return built{name: "bounty", page: p, status: http.StatusOK}
}

// bountyList returns the complete list of a bounty, or a list of the automatic section, as
// plain text; false: no list of that name.
func (c *pageCtx) bountyList(name string) ([]byte, bool) {
	set := c.w.bounties
	if set == nil {
		return nil, false
	}
	if autoList(name) {
		if !c.s.flagIn(c.w.texts, keyBountyAuto) {
			return nil, false
		}
		return c.w.gapsNow(c.s).list(name)
	}
	n, ok := set.byAnchor(name)
	if !ok || n.ListLines() == 0 {
		return nil, false
	}
	return []byte(n.List + "\n"), true
}

// serveBountyList serves /bounty/lists/<name>.txt, from the render cache if the list is
// still there.
func (s *Site) serveBountyList(w http.ResponseWriter, r *http.Request, c *pageCtx, name string) {
	key := "txt " + c.path
	if e := s.cache.get(key, c.w.gen, c.now); e != nil {
		e.write(w, r)
		return
	}
	body, ok := c.bountyList(name)
	if !ok {
		s.serveError(w, r, c, http.StatusNotFound, "notfound")
		return
	}
	e := newEntry(http.StatusOK, body)
	e.ctype = "text/plain; charset=utf-8"
	e.gen, e.expires = c.w.gen, c.now.Add(cacheTTL)
	s.cache.put(key, e, c.now)
	e.write(w, r)
}
