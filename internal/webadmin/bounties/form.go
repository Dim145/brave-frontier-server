package bounties

// The form of a bounty: creation, edit, preview. "Preview" shows the rendering of the texts in
// both languages without writing anything; "Save" writes through internal/bounty (validation,
// transaction, log).

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/bounty"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// linkRows is the number of link rows of the form beyond those filled in.
const linkRows = 3

type linkField struct {
	N     int // rank, from 1: id of the fields link-label-N and link-url-N
	Label string
	URL   string
}

// langFields holds the fields of one language.
type langFields struct {
	Lang string // en, fr
	Name string // English, French, in the language of the request
	bounty.Text
}

// previewField is a rendered field.
type previewField struct {
	Label string
	Body  template.HTML
}

// previewLang is the bounty as the visitor reads it in one language.
type previewLang struct {
	Lang     string
	Name     string
	TextLang string // the language of the texts shown (the other one, if this one is empty)
	Title    string
	Fields   []previewField
}

type formView struct {
	CanWrite bool
	New      bool
	Action   string // address of the form
	N        bounty.Notice
	Version  int64 // updated_at when opened: conflict check
	Langs    []langFields
	Links    []linkField

	Categories []bounty.Category
	States     []option
	Priorities []option
	Errors     []fieldErr

	Preview    []previewLang
	StateLabel string
	StatePill  string
	StateIcon  string
	Lines      int
	Open       []openLang
	Announce   string // the news, filled in from the bounty

	Models  []modelCard
	Read    template.HTML // the bounty in one sentence
	Points  []point
	Checked bool   // "Preview" was asked: nothing is written
	Receipt string // what has just been written
	PageOn  bool   // the public page is enabled
}

// ErrFor returns the error of the field field ("": none).
func (v formView) ErrFor(field string) string {
	for _, e := range v.Errors {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

func (m *module) formView(r *http.Request, c *webadmin.Ctx, n bounty.Notice) formView {
	v := formView{CanWrite: canWrite(c) && m.cfg.DB != nil, New: n.ID == 0, Action: "/bounties/new", N: n, Version: n.UpdatedAt,
		Categories: bounty.Categories, States: stateOptions(c), Priorities: priorityOptions(c),
		StateLabel: c.Text(bounty.StateLabel(n.State)), Lines: n.ListLines(), PageOn: m.flag(r, "bounty.enabled")}
	v.StatePill, v.StateIcon = statePill(n.State)
	v.Read, v.Points = readBack(c, n), points(c, n)
	if n.EN.Title != "" || n.FR.Title != "" {
		v.Preview = preview(c, n)
	}
	if n.ID != 0 {
		v.Action = "/bounties/" + strconv.FormatInt(n.ID, 10)
		v.Open = m.open(n.Anchor())
		v.Announce = m.announceURL(c, n)
	}
	v.Langs = []langFields{{"en", c.T("English##in a sentence"), n.EN}, {"fr", c.T("French##in a sentence"), n.FR}}
	if c.Lang == "fr" {
		v.Langs[0], v.Langs[1] = v.Langs[1], v.Langs[0]
	}
	for i, l := range n.Links {
		v.Links = append(v.Links, linkField{N: i + 1, Label: l.Label, URL: l.URL})
	}
	for len(v.Links) < bounty.MaxLinks && len(v.Links) < len(n.Links)+linkRows {
		v.Links = append(v.Links, linkField{N: len(v.Links) + 1})
	}
	return v
}

// announceURL opens the announcement of a bounty, already written in the language of the admin:
// its title, a line, and the public page.
func (m *module) announceURL(c *webadmin.Ctx, n bounty.Notice) string {
	t, _ := n.In(c.Lang)
	if t.Title == "" {
		return "/news/announce"
	}
	q := url.Values{"title": {web.Shorten(79, c.T("Wanted: %s", t.Title))},
		"text": {c.T("We are looking for something, and you may have it: %s.\n\nAll the details are on our site.", strings.TrimRight(t.Title, "."))}}
	if n.State == bounty.StateFound {
		q.Set("title", web.Shorten(79, c.T("Found: %s", t.Title)))
		q.Set("text", c.T("We were looking for it, and it is found: %s. Thank you!", strings.TrimRight(t.Title, ".")))
	}
	for _, o := range m.open(n.Anchor()) {
		if o.Lang == c.Lang && o.Href != "" {
			q.Set("link", o.Href)
		}
	}
	return "/news/announce?" + q.Encode()
}

// preview returns the bounty rendered in each language, as on the site: the texts of the
// language, or those of the other one when the bounty is written in only one.
func preview(c *webadmin.Ctx, n bounty.Notice) []previewLang {
	var out []previewLang
	langs := []struct{ lang, name string }{{"en", c.T("English")}, {"fr", c.T("French")}}
	if c.Lang == "fr" {
		langs[0], langs[1] = langs[1], langs[0]
	}
	for _, l := range langs {
		t, used := n.In(l.lang)
		p := previewLang{Lang: l.lang, Name: l.name, Title: t.Title}
		if used != l.lang {
			p.TextLang = used
		}
		for _, f := range []struct{ label, body string }{
			{c.T("What it is"), t.What}, {c.T("Where it is used"), t.Where}, {c.T("What to look for"), t.Look},
			{c.T("What we accept"), t.Accept}, {c.T("Found so far"), t.Found},
		} {
			if f.body != "" {
				p.Fields = append(p.Fields, previewField{f.label, web.Markdown(f.body)})
			}
		}
		out = append(out, p)
	}
	return out
}

func (m *module) renderForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v formView) {
	title := c.T("New bounty")
	if !v.New {
		title = c.T("Bounty %s", v.N.Code)
	}
	p := m.page(r, c, title, web.Crumb{Label: title})
	p.Lead = c.T("What is missing, where to look, what to send.")
	guideForm(p, c, v)
	p.Data = v
	m.render(w, r, status, "bounties", p)
}

func (m *module) newForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	all, err := m.store.List(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	n, model := m.startOf(r, all)
	v := m.formView(r, c, n)
	v.Models = modelCards(c, model)
	m.renderForm(w, r, c, http.StatusOK, v)
}

func (m *module) edit(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := noticeID(r)
	if !ok {
		m.notFound(w, r, c)
		return
	}
	n, found, err := m.store.Get(r.Context(), id)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if !found {
		m.notFound(w, r, c)
		return
	}
	v := m.formView(r, c, n)
	switch r.URL.Query().Get("done") {
	case "created":
		v.Receipt = c.T("The bounty %s is created.", n.Code)
	case "modified":
		v.Receipt = c.T("The bounty %s is saved.", n.Code)
	}
	m.renderForm(w, r, c, http.StatusOK, v)
}

// readNotice returns the entered bounty, formatted.
func readNotice(r *http.Request) bounty.Notice {
	text := func(lang string) bounty.Text {
		return bounty.Text{Title: r.PostFormValue("title-" + lang), What: r.PostFormValue("what-" + lang), Where: r.PostFormValue("usage-" + lang),
			Look: r.PostFormValue("seek-" + lang), Accept: r.PostFormValue("accepted-" + lang), Found: r.PostFormValue("found-" + lang)}
	}
	n := bounty.Notice{Code: r.PostFormValue("code"), Category: r.PostFormValue("section"), State: r.PostFormValue("state"),
		Priority: r.PostFormValue("priority"), EN: text("en"), FR: text("fr"), List: r.PostFormValue("list")}
	labels, urls := r.PostForm["link-label"], r.PostForm["link-url"]
	for i := 0; i < len(urls) || i < len(labels); i++ {
		var l bounty.Link
		if i < len(labels) {
			l.Label = labels[i]
		}
		if i < len(urls) {
			l.URL = urls[i]
		}
		n.Links = append(n.Links, l)
	}
	n.Normalize()
	return n
}

func (m *module) create(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.write(w, r, c, 0)
}

func (m *module) save(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := noticeID(r)
	if !ok {
		m.notFound(w, r, c)
		return
	}
	m.write(w, r, c, id)
}

// write handles the form of a new (zero id) or existing bounty. A validation rejection
// returns to the form, the error next to its field, and nothing is written.
func (m *module) write(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, id int64) {
	if m.noDB(w, r, c) {
		return
	}
	if err := r.ParseForm(); err != nil {
		m.message(w, r, c, http.StatusBadRequest, messageView{Icon: "circle-x", Title: c.T("Unreadable form"), Text: c.T("The form could not be read.")})
		return
	}
	n := readNotice(r)
	n.ID = id
	version, _ := strconv.ParseInt(r.PostFormValue("version"), 10, 64)
	if id != 0 {
		cur, found, err := m.store.Get(r.Context(), id)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		if !found {
			m.notFound(w, r, c)
			return
		}
		n.Order, n.CreatedAt, n.UpdatedAt = cur.Order, cur.CreatedAt, cur.UpdatedAt
	}
	if id == 0 && n.Code == "" { // left to the server
		all, err := m.store.List(r.Context())
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		n.Code = suggestCode(n.Category, all)
	}
	v := m.formView(r, c, n)
	v.Version = version
	if problems := n.Check(); len(problems) > 0 {
		v.Errors = fieldErrs(c, problems)
		m.renderForm(w, r, c, http.StatusUnprocessableEntity, v)
		return
	}
	if r.PostFormValue("op") != "save" {
		v.Checked = true
		m.renderForm(w, r, c, http.StatusOK, v)
		return
	}
	var err error
	if id == 0 {
		id, err = m.store.Create(r.Context(), actorOf(c), n)
	} else {
		err = m.store.Update(r.Context(), actorOf(c), n, version)
	}
	var invalid *bounty.Invalid
	switch {
	case errors.As(err, &invalid):
		v.Errors = fieldErrs(c, invalid.Problems)
		m.renderForm(w, r, c, http.StatusUnprocessableEntity, v)
		return
	case errors.Is(err, bounty.ErrConflict):
		p := c.T("Conflict: this bounty was changed since this page was opened (another tab, another account, an import). Nothing was written: copy your changes, reload the page, then try again.")
		v.Errors = []fieldErr{{"code", p}}
		m.renderForm(w, r, c, http.StatusConflict, v)
		return
	case errors.Is(err, bounty.ErrFull):
		v.Errors = []fieldErr{{"code", c.T("The list has reached %s bounties: delete some before creating more.", web.Number(c.Lang, bounty.MaxNotices))}}
		m.renderForm(w, r, c, http.StatusUnprocessableEntity, v)
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	m.invalidate()
	// To the sheet, which says what comes next; its number comes from the database.
	what := "?done=modified"
	if v.New {
		what = "?done=created"
	}
	http.Redirect(w, r, "/bounties/"+strconv.FormatInt(id, 10)+what, http.StatusSeeOther)
}
