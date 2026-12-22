package news

// The game links (url_mst, Q14) and Links (banner_info_mst), by an MST override read at
// startup. Relative paths (prefixed by the client with its server's address) for the pages
// we serve; absolute addresses built from BF_WEB_BASE_URL for the contact, the transfer and
// the official site. Links: the client's screen reloads the downloaded table
// F_BANNER_INFO_MST (.dat), which takes precedence (docs/web/news.md, "Accepted and
// documented limit").

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// gameLink is a url_mst field that the page edits.
type gameLink struct {
	Col      string // url_mst column
	Name     string // field name (kdl)
	Label    i18n.Msg
	Where    i18n.Msg // where the client opens it
	Abs      bool     // absolute address (otherwise a relative path, prefixed by the client)
	Required bool
	Suggest  string // suggested path under BF_WEB_BASE_URL ("": none)
	Note     i18n.Msg
}

var gameLinks = []gameLink{
	{"cH0Kdchp", "notice_url", tr.N("News"), tr.N("WebView: News of the title screen, INFO of the home screen, News of the menu"), false, true, "",
		tr.N("served page: /bf/web/notice/indexCtrl.php")},
	{"iVgm9n6v", "credit_url", tr.N("Credits"), tr.N("WebView: Menu › Credits"), false, true, "", tr.N("served page: /bf/web/info/html/credit.html")},
	{"UMRh8tS2", "contact_url", tr.N("Contact"), tr.N("WebView: Help › Contact Us; Support of the title screen (copy saved at login)"), true, false,
		"/bf/web/contact", tr.N("our page; the Support of the title receives neither friendId nor os")},
	{"Rf63vLu7", "transfer_site_url", tr.N("Account transfer"), tr.N("browser: \"Details\" of the transfer entry"), true, false, "/p/transfer",
		tr.N("our page (free page \"transfer\")")},
	{"ME4h3vDn", "official_site", tr.N("Official site"), tr.N("browser: links to the official site"), true, false, "/", tr.N("home of the public site")},
	{"R4Dk2FYs", "friend_refeer_url", tr.N("Referral"), tr.N("browser, with ?friend_id=; no button of the Global client opens it"), false, false, "", i18n.Msg{}},
	{"qlO1kVZZ", "gacha_contents_url", tr.N("Gate contents"), tr.N("WebView of a gate's details"), false, false, "",
		tr.N("our page: /bf/web/gacha/html/index.php (units and rates of the gate); empty, the WebView opens anyway, on the server root")},
}

// Columns of banner_info_mst shown.
const (
	colBannerName  = "NyYKc1A5"
	colBannerOS    = "aL70hVYQ"
	colBannerOrder = "XuJL4pc5"
	colBannerURL   = "jsRoN50z"
	colBannerImage = "1gDkL6XR"
)

var (
	osListRe = regexp.MustCompile(`^[0-9]+(,[0-9]+)*$`)
	imageRe  = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
)

type gameLinkLine struct {
	gameLink
	Image   string // value in the game image
	Value   string // form value
	Overlay bool   // differs from the image
	Propose string // suggested address ("": none)
}

type bannerLine struct {
	Index                           int
	ID, Name, URL, Image, Order, OS string
	Overlay, InImage                bool
}

type linksView struct {
	Tabs     []tab
	CanWrite bool
	Files    []overlay.FileState
	Pending  bool
	BaseURL  string

	URLBase    string
	URLProblem string
	Game       []gameLinkLine
	GameErrors []fieldErr
	GameReport *overlay.Report

	BannerBase    string
	BannerProblem string
	Banners       []bannerLine
	NewBanner     bannerLine
	BannerErrors  []fieldErr
	BannerReport  *overlay.Report
	Deleted       []string
	Images        []string
}

// GameErr, BannerErr return the error of a field ("": none).
func (v linksView) GameErr(field string) string   { return errFor(v.GameErrors, field) }
func (v linksView) BannerErr(field string) string { return errFor(v.BannerErrors, field) }

// baseURL returns BF_WEB_BASE_URL without a trailing "/".
func (m *module) baseURL() string { return strings.TrimRight(strings.TrimSpace(m.cfg.BaseURL), "/") }

// linksPage returns the page, with the tables reloaded; game and banners: the form values
// (nil: those of the tables).
func (m *module) linksPage(r *http.Request, c *webadmin.Ctx, v linksView, game []gameLinkLine, banners []bannerLine) (linksView, error) {
	v.Tabs, v.CanWrite, v.BaseURL = m.tabs(c, "/links"), canWrite(c) && m.s.Enabled(), m.baseURL()
	v.Files = m.fileStates(r, overlay.PathURLMst, overlay.PathBanners)
	v.Pending = anyPending(v.Files)
	ut, err := m.s.LinksTable("url_mst.json")
	if err != nil {
		return v, err
	}
	bt, err := m.s.LinksTable("banner_info_mst.json")
	if err != nil {
		return v, err
	}
	v.URLProblem, v.BannerProblem, v.Deleted = c.Text(ut.Problem), c.Text(bt.Problem), bt.Deleted
	if v.URLBase == "" {
		v.URLBase = ut.SHA
	}
	if v.BannerBase == "" {
		v.BannerBase = bt.SHA
	}
	var cur, img overlay.Row
	if len(ut.Rows) > 0 {
		cur = ut.Rows[0]
	}
	if rows, err := m.s.LinksImageRows("url_mst.json"); err == nil && len(rows) > 0 {
		img = rows[0]
	}
	if game == nil {
		for _, g := range gameLinks {
			game = append(game, gameLinkLine{gameLink: g, Value: cur.Text(g.Col)})
		}
	}
	for i := range game {
		g := &game[i]
		g.Image = img.Text(g.Col)
		g.Overlay = cur.Text(g.Col) != g.Image
		if g.Suggest != "" && v.BaseURL != "" {
			g.Propose = v.BaseURL + g.Suggest
		}
	}
	v.Game = game
	if banners == nil {
		for i, row := range bt.Rows {
			banners = append(banners, bannerLine{Index: i, ID: row.Text(overlay.ColBannerID), Name: row.Text(colBannerName),
				URL: row.Text(colBannerURL), Image: row.Text(colBannerImage), Order: row.Text(colBannerOrder), OS: row.Text(colBannerOS)})
		}
	}
	seen := map[string]bool{}
	for i := range banners {
		b := &banners[i]
		b.Overlay, b.InImage = bt.Overlay[b.ID], bt.Base[b.ID]
		if b.Image != "" && !seen[b.Image] {
			seen[b.Image] = true
			v.Images = append(v.Images, b.Image)
		}
	}
	v.Banners = banners
	if v.NewBanner.OS == "" {
		v.NewBanner.OS = "1,2,3,4,5,6,7,8"
	}
	return v, nil
}

func (m *module) links(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	v, err := m.linksPage(r, c, linksView{}, nil, nil)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.renderLinks(w, r, c, http.StatusOK, v, "")
}

func (m *module) renderLinks(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v linksView, problem string) {
	p := m.page(r, c, c.T("Links of the game"), web.Crumb{Label: c.T("Links of the game")})
	p.Path, p.Lead = "/links", c.T("The addresses behind the buttons of the game, and its Links screen. A change needs a restart of the server.")
	webadmin.Guide(p, c.T("Change these only when a button of the game leads nowhere: the addresses given with the server work."), web.MoodNeutral)
	if problem != "" {
		p.Problem = problem
	}
	p.Data = v
	m.render(w, r, status, "links", p)
}

// checkRelative checks a relative url_mst path (prefixed by the server's address); a zero
// message: valid.
func checkRelative(s string) i18n.Msg {
	switch {
	case len(s) > 256:
		return tr.M("%d characters at most.", 256)
	case !strings.HasPrefix(s, "/"):
		return tr.N("A relative path starts with \"/\" (the client prefixes it with the address of its server).")
	case strings.ContainsAny(s, " \t\r\n\"<>\\`"):
		return tr.N("The path contains a space or a forbidden character.")
	}
	return i18n.Msg{}
}

// checkAbsolute checks a complete http(s) address; a zero message: valid.
func checkAbsolute(s string, max int) i18n.Msg {
	if len(s) > max {
		return tr.M("%d characters at most.", max)
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.ContainsAny(s, " \t\r\n\"<>\\`") {
		return tr.N("A complete address is expected: http:// or https://, a host, no space.")
	}
	return i18n.Msg{}
}

func (m *module) saveGameLinks(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	op := r.PostFormValue("op")
	v := linksView{URLBase: r.PostFormValue("base")}
	var game []gameLinkLine
	for _, g := range gameLinks {
		game = append(game, gameLinkLine{gameLink: g, Value: strings.TrimSpace(r.PostFormValue("url_" + g.Name))})
	}
	if op == "propose" {
		if m.baseURL() == "" {
			v.GameErrors = append(v.GameErrors, fieldErr{"url_contact_url", c.T("BF_WEB_BASE_URL is empty: absolute addresses that follow your server cannot be built. Set it (public address of the web pages), then restart.")})
		}
		for i := range game {
			if game[i].Suggest != "" && m.baseURL() != "" {
				game[i].Value = m.baseURL() + game[i].Suggest
			}
		}
		v, err := m.linksPage(r, c, v, game, nil)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		m.renderLinks(w, r, c, http.StatusOK, v, "")
		return
	}
	t, err := m.s.LinksTable("url_mst.json")
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if len(t.Rows) != 1 {
		m.fail(w, r, c, &overlay.ErrForm{Path: overlay.PathURLMst, Why: tr.N("url_mst does not have exactly one row")})
		return
	}
	row := t.Rows[0].Clone()
	if op == "image" {
		img, err := m.s.LinksImageRows("url_mst.json")
		if err == nil && len(img) != 1 {
			err = &overlay.ErrForm{Path: overlay.PathURLMst, Why: tr.N("url_mst of the image does not have exactly one row")}
		}
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		row = img[0].Clone()
	} else {
		for _, g := range game {
			field := "url_" + g.Name
			var msg i18n.Msg
			switch {
			case g.Value == "" && g.Required:
				msg = tr.N("This link is required: empty, the client hides the button that opens it.")
			case g.Value == "":
			case g.Abs:
				msg = checkAbsolute(g.Value, 512)
			default:
				msg = checkRelative(g.Value)
			}
			if !msg.IsZero() {
				v.GameErrors = append(v.GameErrors, fieldErr{field, c.Text(msg)})
				continue
			}
			_ = row.Set(g.Col, g.Value)
		}
	}
	if len(v.GameErrors) > 0 {
		v, err := m.linksPage(r, c, v, game, nil)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		m.renderLinks(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	change, ok, err := m.s.LinksChange("url_mst.json", []overlay.Row{row}, v.URLBase)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if !ok {
		http.Redirect(w, r, "/links?done=unchanged", http.StatusSeeOther)
		return
	}
	if op != "save" && op != "image" {
		rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.GameReport = rep
		v, err = m.linksPage(r, c, v, game, nil)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		m.renderLinks(w, r, c, http.StatusOK, v, "")
		return
	}
	summary := tr.N("game links (url_mst)")
	if op == "image" {
		summary = tr.N("game links (url_mst) restored to the image")
	}
	m.writeLinks(w, r, c, change, summary, "game-links", &v, game, nil)
}

// writeLinks writes a change to a links table, or shows the page again with the rejection.
func (m *module) writeLinks(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, change overlay.Change, summary i18n.Msg, code string,
	v *linksView, game []gameLinkLine, banners []bannerLine) {
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(summary), []overlay.Change{change})
	if err != nil {
		if code == "game-links" {
			v.GameReport = rep
		} else {
			v.BannerReport = rep
		}
		if msg := writeError(c.Lang, err); msg != "" {
			nv, perr := m.linksPage(r, c, *v, game, banners)
			if perr != nil {
				m.fail(w, r, c, perr)
				return
			}
			m.renderLinks(w, r, c, http.StatusConflict, nv, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, "/links?done="+code, http.StatusSeeOther)
}

func (m *module) saveBanners(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	op := r.PostFormValue("op")
	v := linksView{BannerBase: r.PostFormValue("base")}
	t, err := m.s.LinksTable("banner_info_mst.json")
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	at := func(vals []string, i int) string {
		if i < len(vals) {
			return strings.TrimSpace(vals[i])
		}
		return ""
	}
	removed := map[string]bool{}
	for _, k := range r.PostForm["removed"] {
		removed[k] = true
	}
	ids := r.PostForm["link_id"]
	var banners []bannerLine
	var rows []overlay.Row
	used := map[string]bool{}
	for i, id := range ids {
		id = strings.TrimSpace(id)
		row, ok := t.Row(id)
		if !ok {
			continue // a row gone in the meantime: the conflict will say so
		}
		used[id] = true
		b := bannerLine{Index: len(banners), ID: id, Name: at(r.PostForm["link_name"], i), URL: at(r.PostForm["link_url"], i),
			Image: at(r.PostForm["link_image"], i), Order: at(r.PostForm["link_order"], i), OS: at(r.PostForm["link_os"], i)}
		banners = append(banners, b)
		if removed[id] {
			continue
		}
		next := row.Clone()
		v.BannerErrors = append(v.BannerErrors, setBanner(c, next, b, strconv.Itoa(b.Index))...)
		rows = append(rows, next)
	}
	nb := bannerLine{ID: strings.TrimSpace(r.PostFormValue("new_id")), Name: strings.TrimSpace(r.PostFormValue("new_name")),
		URL: strings.TrimSpace(r.PostFormValue("new_url")), Image: strings.TrimSpace(r.PostFormValue("new_image")),
		Order: strings.TrimSpace(r.PostFormValue("new_order")), OS: strings.TrimSpace(r.PostFormValue("new_os"))}
	v.NewBanner = nb
	if nb.ID != "" || nb.Name != "" || nb.URL != "" {
		switch n, err := strconv.ParseInt(nb.ID, 10, 32); {
		case err != nil || n <= 0:
			v.BannerErrors = append(v.BannerErrors, fieldErr{"new_id", c.T("The id of a link is a positive whole number.")})
		case used[nb.ID] || t.Base[nb.ID]:
			v.BannerErrors = append(v.BannerErrors, fieldErr{"new_id", c.T("The id %s is already taken.", nb.ID)})
		case len(t.Rows) == 0:
			v.BannerErrors = append(v.BannerErrors, fieldErr{"new_id", c.T("The table has no row that can serve as a template.")})
		default:
			row := t.Rows[0].Clone()
			_ = row.Set(overlay.ColBannerID, nb.ID)
			if nb.Order == "" {
				nb.Order = "99"
			}
			v.BannerErrors = append(v.BannerErrors, setBanner(c, row, nb, "new")...)
			rows = append(rows, row)
		}
	}
	if op == "image" {
		img, err := m.s.LinksImageRows("banner_info_mst.json")
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		rows, v.BannerErrors = img, nil
	}
	if len(v.BannerErrors) > 0 {
		nv, err := m.linksPage(r, c, v, nil, banners)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		m.renderLinks(w, r, c, http.StatusUnprocessableEntity, nv, "")
		return
	}
	change, ok, err := m.s.LinksChange("banner_info_mst.json", rows, v.BannerBase)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if !ok {
		http.Redirect(w, r, "/links?done=unchanged", http.StatusSeeOther)
		return
	}
	if op != "save" && op != "image" {
		rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.BannerReport = rep
		nv, err := m.linksPage(r, c, v, nil, banners)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		m.renderLinks(w, r, c, http.StatusOK, nv, "")
		return
	}
	summary := tr.M("Links (banner_info_mst): %d link(s)", len(rows))
	if op == "image" {
		summary = tr.N("Links (banner_info_mst) restored to the image")
	}
	m.writeLinks(w, r, c, change, summary, "links", &v, nil, banners)
}

// setBanner sets the fields of a Links link; errors by field (suffix: the row index, or
// "new").
func setBanner(c *webadmin.Ctx, row overlay.Row, b bannerLine, suffix string) []fieldErr {
	var errs []fieldErr
	field := func(name string) string {
		if suffix == "new" {
			return "new_" + name
		}
		return "link-" + name + "-" + suffix
	}
	if b.Name == "" || utf8.RuneCountInString(b.Name) > 64 {
		errs = append(errs, fieldErr{field("name"), c.T("The name is required (64 characters at most).")})
	} else {
		_ = row.Set(colBannerName, b.Name)
	}
	if msg := checkAbsolute(b.URL, 512); !msg.IsZero() {
		errs = append(errs, fieldErr{field("url"), c.T("%s Links opens the external browser.", msg)})
	} else {
		_ = row.Set(colBannerURL, b.URL)
	}
	if !imageRe.MatchString(b.Image) || strings.Contains(b.Image, "..") || len(b.Image) > 128 {
		errs = append(errs, fieldErr{field("image"), c.T("The image is a file name of the content (banner_wikiV2.png…), without spaces.")})
	} else {
		_ = row.Set(colBannerImage, b.Image)
	}
	if _, err := strconv.ParseInt(b.Order, 10, 32); err != nil {
		errs = append(errs, fieldErr{field("order"), c.T("The display order is a whole number.")})
	} else {
		_ = row.Set(colBannerOrder, b.Order)
	}
	if !osListRe.MatchString(b.OS) {
		errs = append(errs, fieldErr{field("os"), c.T("The systems are numbers separated by commas (1,2,3…).")})
	} else {
		_ = row.Set(colBannerOS, b.OS)
	}
	return errs
}
