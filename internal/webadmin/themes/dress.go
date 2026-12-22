package themes

// "Dress the game for an occasion": what, when, check, then the receipt. The state is carried by
// the addresses; the only writes are those of the theme's page and of the manual switch.
//
//	GET  /themes/dress                     what: my themes and the archived ones, in pictures
//	GET  /themes/dress/when                when: dates of an occasion, or now
//	GET  /themes/dress/check               the sentence, the checklist, what the dates run into
//	POST /themes/dress                     give the theme its dates (content.write)
//	GET  /themes/dress/done                the receipt, its undo, what to do next
//	GET  /themes/dress/dress.js            the script of the "when" step
//	GET  /themes/archive/preview/{key}     home screen with an archived theme (JPEG)
//	GET  /themes/archive/title/{key}       title screen of an archived theme (JPEG)
//	GET  /themes/game/preview              home screen of the game, without a theme (JPEG)
//
// "Now" posts to /themes/switch, the manual switch and its password.

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	core "bfserver/internal/themes"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const dressPath = "/themes/dress"

//go:embed dress.js
var dressJS []byte

var dressJSURL = func() string {
	sum := sha256.Sum256(dressJS)
	return dressPath + "/dress.js?v=" + hex.EncodeToString(sum[:4])
}()

func (m *module) mountDress(mux *webadmin.Mux) {
	mux.Page(dressPath, adminauth.PermContentWrite, m.dressWhat)
	mux.Page(dressPath+"/when", adminauth.PermContentWrite, m.dressWhen)
	mux.Page(dressPath+"/check", adminauth.PermContentWrite, m.dressCheck)
	mux.Action(dressPath, adminauth.PermContentWrite, m.dress)
	mux.Page(dressPath+"/done", adminauth.PermContentWrite, m.dressDone)
	mux.Page(dressPath+"/dress.js", adminauth.PermView, func(w http.ResponseWriter, _ *http.Request, _ *webadmin.Ctx) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		_, _ = w.Write(dressJS)
	})
	mux.Page("/themes/archive/preview/{key}", adminauth.PermView, m.archivePreview)
	mux.Page("/themes/archive/title/{key}", adminauth.PermView, m.archiveTitle)
	mux.Page("/themes/game/preview", adminauth.PermView, m.gamePreview)
}

// diagnose returns the diagnostics of the themes: the same as /mcp and the "To do" list.
func (m *module) diagnose() *diag.Service {
	return diag.New(diag.Config{Themes: m.svc, Log: m.log})
}

// ---- The state ----------------------------------------------------------------------------

// dressState is what the operator chose so far.
type dressState struct {
	What       string // "theme-12" or "archive-christmas2016"
	When       string // "dates" or "now"
	Start, End string // datetime-local
	Yearly     bool
	Until      string // datetime-local, with "now"; "": until someone stops it
	Win        bool   // above the other themes of these dates
}

func readDress(v url.Values) dressState {
	s := dressState{What: v.Get("what"), When: v.Get("when"), Start: v.Get("start"), End: v.Get("end"),
		Yearly: v.Get("yearly") == "1", Until: v.Get("until"), Win: v.Get("win") == "1"}
	if s.When != "now" {
		s.When = "dates"
	}
	return s
}

func (s dressState) values() url.Values {
	v := url.Values{"what": {s.What}, "when": {s.When}, "asked": {"1"}}
	set := func(k, x string) {
		if x != "" {
			v.Set(k, x)
		}
	}
	set("start", s.Start)
	set("end", s.End)
	set("until", s.Until)
	if s.Yearly {
		v.Set("yearly", "1")
	}
	if s.Win {
		v.Set("win", "1")
	}
	return v
}

// Link returns the address of a step with this state.
func (s dressState) Link(step string) string {
	return dressPath + "/" + step + "?" + s.values().Encode()
}

// theme returns the id of the saved theme (0: an archived one, by its key).
func (s dressState) theme() (id int64, preset string) {
	if x, ok := strings.CutPrefix(s.What, "theme-"); ok {
		id, _ = strconv.ParseInt(x, 10, 64)
		return id, ""
	}
	return 0, strings.TrimPrefix(s.What, "archive-")
}

// occasion is a usual period: month and day, last day included.
type occasion struct {
	Key        string
	Label      i18n.Msg
	Start, End string // "12-24"
}

var occasions = []occasion{
	{"christmas", tr.N("Christmas"), "12-24", "12-26"},
	{"december", tr.N("All December"), "12-01", "12-31"},
	{"new-year", tr.N("New Year"), "12-31", "01-02"},
	{"halloween", tr.N("Halloween"), "10-24", "11-01"},
	{"anniversary", tr.N("Anniversary"), "11-05", "11-29"},
}

// next returns the occurrence of the occasion that is under way or comes next.
func (o occasion) next(now time.Time) (start, end string) {
	for y := now.Year() - 1; ; y++ {
		a, _ := time.ParseInLocation("2006-01-02", strconv.Itoa(y)+"-"+o.Start, now.Location())
		b, _ := time.ParseInLocation("2006-01-02 15:04", strconv.Itoa(y)+"-"+o.End+" 23:59", now.Location())
		if b.Before(a) {
			b = b.AddDate(1, 0, 0)
		}
		if b.After(now) {
			return a.Format(localLayout), b.Format(localLayout)
		}
	}
}

// presetOccasion is the usual occasion of each archived theme.
var presetOccasion = map[string]string{"christmas2016": "christmas", "christmas2015": "christmas", "halloween2015": "halloween",
	"anniversary2015": "anniversary"}

// dressWork is a request of the journey, read.
type dressWork struct {
	s        dressState
	svc      *core.Service
	theme    *core.Theme // nil: an archived theme, not created yet
	preset   string
	name     string
	card     dressCard
	errs     []fieldErr
	p        diag.ThemeProposal
	review   diag.ThemeReview
	ok       bool // reviewed
	priority int64
	done     bool // already applied: the receipt
}

type fieldErr struct{ Field, Msg string }

// dressCard is a theme to choose, in pictures.
type dressCard struct {
	Key, Name, Text string
	State, When     string
	Home, Title     string // addresses of the pictures ("": the game's own title screen)
	Changes         string
	Current         bool
	ID              int64
	Missing         int
}

// dressWork reads the state in v; false when it has answered (nothing chosen, no service).
func (m *module) dressWork(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, v url.Values) (*dressWork, bool) {
	k := &dressWork{s: readDress(v), svc: m.svc()}
	if k.svc == nil {
		m.absent(w, r, c)
		return nil, false
	}
	id, key := k.s.theme()
	k.preset = key
	if id > 0 {
		t, err := k.svc.Get(r.Context(), id)
		if err != nil && !errors.Is(err, core.ErrNotFound) {
			m.fail(w, r, c, err)
			return nil, false
		}
		if t != nil {
			k.theme, k.name, k.card = t, t.Name, m.themeCard(c, k.svc, t)
		}
	} else if p, ok := core.PresetByKey(key); ok {
		k.card = m.archiveCard(c, k.svc, p)
		k.name = k.card.Name
	}
	if k.name == "" {
		m.renderDressWhat(w, r, c, http.StatusUnprocessableEntity, c.T("Choose what the game will wear first."))
		return nil, false
	}
	if v.Get("asked") == "" && k.s.Start == "" && k.s.End == "" {
		k.suggest()
	}
	k.read(c)
	if len(k.errs) > 0 {
		return k, true
	}
	if err := m.review(r.Context(), k); err != nil {
		if !errors.Is(err, diag.ErrInput) {
			m.fail(w, r, c, err)
			return nil, false
		}
		k.errs = append(k.errs, fieldErr{"end", c.T("These dates cannot be used: check them.")})
	}
	return k, true
}

// suggest fills the dates: those of the theme, or of its usual occasion.
func (k *dressWork) suggest() {
	now := k.svc.Now().In(k.svc.Location())
	if t := k.theme; t != nil && (t.Rule == core.RuleWindow || t.Rule == core.RuleYearly) {
		if ivs := k.svc.Occurrences(t, now, now.AddDate(1, 0, 1)); len(ivs) > 0 {
			k.s.Start, k.s.End = ivs[0].Start.Format(localLayout), ivs[0].End.Add(-time.Minute).Format(localLayout)
			k.s.Yearly = t.Rule == core.RuleYearly
			return
		}
	}
	key := k.preset
	if k.theme != nil {
		key = k.theme.Preset
	}
	for _, o := range occasions {
		if o.Key == presetOccasion[key] {
			k.s.Start, k.s.End = o.next(now)
		}
	}
}

// read checks what was typed and prepares the proposal.
func (k *dressWork) read(c *webadmin.Ctx) {
	id := int64(0)
	if k.theme != nil {
		id, k.priority = k.theme.ID, k.theme.Priority
	}
	k.p = diag.ThemeProposal{Theme: id, Preset: k.preset, Priority: &k.priority}
	if id > 0 {
		k.p.Preset = ""
	}
	loc, now := k.svc.Location(), k.svc.Now()
	bad := func(field, msg string) { k.errs = append(k.errs, fieldErr{field, msg}) }
	if k.s.When == "now" {
		k.p.Now = true
		if k.s.Until == "" {
			return
		}
		t, err := time.ParseInLocation(localLayout, k.s.Until, loc)
		switch {
		case err != nil:
			bad("until", c.T("This date cannot be read: give a day and a time, or nothing."))
		case !t.After(now):
			bad("until", c.T("This moment has already passed. Choose a later one, or leave it empty."))
		default:
			k.p.Until = t.Unix()
		}
		return
	}
	a, erra := time.ParseInLocation(localLayout, k.s.Start, loc)
	b, errb := time.ParseInLocation(localLayout, k.s.End, loc)
	if erra != nil {
		bad("start", c.T("Give the day and the time it starts."))
	}
	if errb != nil {
		bad("end", c.T("Give the last day and the last minute."))
	}
	if len(k.errs) > 0 {
		return
	}
	switch {
	case !b.After(a):
		bad("end", c.T("The end must come after the start."))
	case k.s.Yearly && b.Sub(a) >= 364*24*time.Hour:
		bad("end", c.T("A theme that comes back every year must last less than a year."))
	case !k.s.Yearly && !b.After(now):
		bad("end", c.T("These dates are already over. Choose later ones."))
	}
	k.p.Rule, k.p.Starts, k.p.Ends = core.RuleWindow, a.Format("2006-01-02 15:04"), b.Format("2006-01-02 15:04")
	if k.s.Yearly {
		k.p.Rule, k.p.Starts, k.p.Ends = core.RuleYearly, a.Format("01-02 15:04"), b.Format("01-02 15:04")
	}
}

// review reads the proposal; with Win, above the themes that would hide it.
func (m *module) review(ctx context.Context, k *dressWork) error {
	d := m.diagnose()
	r, err := d.ThemeProposalReview(ctx, k.p, k.svc.Now())
	if err != nil {
		return err
	}
	if k.s.Win && !k.p.Now {
		list, err := k.svc.List(ctx)
		if err != nil {
			return err
		}
		for _, f := range r.Findings {
			for _, it := range f.Facts.Items {
				for _, t := range list {
					if f.Facts.Reason == "priority" && strconv.FormatInt(t.ID, 10) == it.ID {
						k.priority = min(max(k.priority, t.Priority+1), 1000)
					}
				}
			}
		}
		if r, err = d.ThemeProposalReview(ctx, k.p, k.svc.Now()); err != nil {
			return err
		}
	}
	k.review, k.ok = r, true
	return nil
}

// blocked reports whether scheduling it would be pointless.
func (k *dressWork) blocked() bool {
	for _, f := range k.review.Findings {
		if f.Severity == diag.Urgent && f.Code != "theme.never_shown" {
			return true
		}
	}
	return !k.ok
}

// ---- Words --------------------------------------------------------------------------------

var weekDays = [7]i18n.Msg{tr.N("Sun##day"), tr.N("Mon##day"), tr.N("Tue##day"), tr.N("Wed##day"), tr.N("Thu##day"), tr.N("Fri##day"), tr.N("Sat##day")}

// moment writes "Thu 24 Dec at 00:00", server time, with the year when it is not this one.
func moment(c *webadmin.Ctx, unix int64) string {
	t := gme.GameTime(unix)
	day := c.Text(weekDays[t.Weekday()]) + " " + i18n.DayMonth(t).In(c.Lang)
	if t.Year() != gme.GameTime(time.Now().Unix()).Year() {
		day += " " + strconv.Itoa(t.Year())
	}
	return c.T("%s at %s##instant", day, t.Format("15:04"))
}

// lastMinute writes the end of a period, whose end is exclusive.
func lastMinute(c *webadmin.Ctx, end int64) string { return moment(c, end-60) }

// slotNames name the pictures inside a sentence, the title screen first.
var slotNames = []struct {
	id   string
	name i18n.Msg
}{
	{core.WallpaperSlot, tr.N("the title screen")}, {"background", tr.N("the home background")},
	{"summoner_background", tr.N("the background of the Summoner page")}, {"squad_frame", tr.N("the squad frame")},
	{"footer", tr.N("the menu buttons")}, {"new_button1", tr.N("the \"New\" button")}, {"new_button2", tr.N("the \"New\" button")},
}

// changesOf lists the pictures present, in words: "the title screen, the home background and
// the menu buttons".
func changesOf(c *webadmin.Ctx, has func(slot string) bool) string {
	var names []string
	for _, s := range slotNames {
		if n := c.Text(s.name); has(s.id) && !contains(names, n) {
			names = append(names, n)
		}
	}
	switch n := len(names); n {
	case 0:
		return ""
	case 1:
		return names[0]
	default:
		return c.T("%s and %s##list", strings.Join(names[:n-1], ", "), names[n-1])
	}
}

func reviewChanges(c *webadmin.Ctx, r diag.ThemeReview) string {
	return changesOf(c, func(slot string) bool {
		for _, s := range r.Slots {
			if s.ID == slot {
				return s.State == "ready"
			}
		}
		return false
	})
}

// sentence is the read-back of the state.
func (k *dressWork) sentence(c *webadmin.Ctx) template.HTML {
	esc := template.HTMLEscapeString
	name, what := esc(k.name), esc(reviewChanges(c, k.review))
	if what == "" {
		what = esc(c.T("nothing yet"))
	}
	if k.p.Now && k.done {
		if k.p.Until == 0 {
			return template.HTML(c.T("From now on and <strong>until you stop it</strong>, the game wears <strong>%s</strong>: %s.", name, what))
		}
		return template.HTML(c.T("From now on and until <strong>%s</strong>, the game wears <strong>%s</strong>: %s.", esc(moment(c, k.p.Until)), name, what))
	}
	if k.p.Now {
		if k.p.Until == 0 {
			return template.HTML(c.T("As soon as you confirm and <strong>until you stop it</strong>, the game wears <strong>%s</strong>: %s.", name, what))
		}
		return template.HTML(c.T("As soon as you confirm and until <strong>%s</strong>, the game wears <strong>%s</strong>: %s.",
			esc(moment(c, k.p.Until)), name, what))
	}
	if k.review.From == 0 {
		return ""
	}
	from, to := esc(moment(c, int64(k.review.From))), esc(lastMinute(c, int64(k.review.Until)))
	if k.s.Yearly {
		return template.HTML(c.T("From <strong>%s</strong> to <strong>%s</strong>, then <strong>every year</strong> on the same days, the game wears <strong>%s</strong>: %s.",
			from, to, name, what))
	}
	return template.HTML(c.T("From <strong>%s</strong> to <strong>%s</strong>, the game wears <strong>%s</strong>: %s.", from, to, name, what))
}

type dressNote struct {
	Kind, Icon, Title, Text string // Kind: "warn", "err" or "info"
	Choices                 []dressChoice
}

type dressChoice struct {
	Label, Href string
	On          bool
}

// notes says what the dates run into.
func (k *dressWork) notes(c *webadmin.Ctx, step string) []dressNote {
	out := findingNotes(c, k.review, k.name)
	hidden := k.s.Win
	for _, f := range k.review.Findings {
		hidden = hidden || f.Facts.Reason == "priority"
	}
	if hidden && !k.p.Now {
		leave, win := k.s, k.s
		leave.Win, win.Win = false, true
		ch := []dressChoice{{c.T("Show \"%s\" instead", k.name), win.Link(step), k.s.Win}, {c.T("Leave it as it is"), leave.Link(step), !k.s.Win}}
		for i := range out {
			if out[i].Kind != "info" || k.s.Win {
				out[i].Choices = ch
				break
			}
		}
	}
	return out
}

// findingNotes puts the findings of a review in the reader's language.
func findingNotes(c *webadmin.Ctx, r diag.ThemeReview, name string) (out []dressNote) {
	for _, f := range r.Findings {
		x := f.Facts
		other, from, to := "", moment(c, int64(x.At)), lastMinute(c, int64(x.Until))
		if len(x.Items) > 0 {
			other = x.Items[0].Name
		}
		n := dressNote{Kind: "warn", Icon: "triangle-alert"}
		if f.Severity == diag.Urgent {
			n.Kind, n.Icon = "err", "octagon-alert"
		}
		switch {
		case f.Code == "theme.no_picture":
			n.Title, n.Text = c.T("It would change nothing"), c.T("The server has none of its pictures. Add at least one on the page of the theme.")
		case f.Code == "theme.file_missing":
			n.Title = tr.Plural(c.Lang, len(x.Paths), "%d file is missing on the server", "%d files are missing on the server", len(x.Paths))
			n.Text = c.T("The game keeps its own pictures there: %s.", strings.Join(x.Paths, ", "))
		case f.Code == "theme.over":
			n.Title, n.Text = c.T("These dates are already over"), c.T("Nobody would see it. Choose later dates.")
		case f.Code == "theme.service_off":
			n.Title, n.Text = c.T("No theme can reach the phones"), c.T("The themes service is off on this server: the technical state of the themes says why.")
		case x.Reason == "by_hand":
			n.Title = c.T("A look chosen by hand comes first")
			n.Text = c.T("From %s to %s, it hides \"%s\". Let the calendar decide again on the page of the themes.", from, to, name)
		case x.Reason == "priority":
			n.Title = c.T("\"%s\" is already planned on these days", other)
			if f.Code == "theme.never_shown" {
				n.Text = c.T("It has priority: \"%s\" would never show.", name)
			} else {
				n.Text = c.T("From %s to %s, players see \"%s\", not \"%s\".", from, to, other, name)
			}
		case f.Code == "theme.hides":
			n.Kind, n.Icon = "info", "info"
			n.Title = c.T("\"%s\" is already planned on these days", other)
			n.Text = c.T("From %s to %s, players see \"%s\" instead of it. It keeps its dates.", from, to, name)
		default:
			n.Title, n.Text = f.Text, ""
		}
		out = append(out, n)
	}
	return out
}

// checksOf puts the checklist in the reader's language.
func checksOf(c *webadmin.Ctx, r diag.ThemeReview, page string) (out []web.Check) {
	for _, x := range r.Checks {
		ck := web.Check{OK: x.State == diag.CheckOK}
		switch x.Code {
		case diag.ThemePictures:
			ck.Label = c.T("It changes at least one picture")
			if ck.OK {
				ck.Note = tr.Plural(c.Lang, int(x.Facts.Count), "%d picture of the game", "%d pictures of the game", x.Facts.Count)
			} else {
				ck.Note = c.T("Add one below: until then, nothing changes.")
			}
		case diag.ThemeFiles:
			ck.Label = c.T("The server has every file")
			if !ck.OK {
				ck.Note = c.T("Missing: %s", strings.Join(x.Facts.Paths, ", "))
			}
		case diag.ThemeSizes:
			ck.Label = c.T("Each picture fits its place")
			if !ck.OK {
				var names []string
				for _, id := range x.Facts.Paths {
					names = append(names, slotLabel(c, id))
				}
				ck.Note = c.T("Not the size of the game's picture: %s", strings.Join(names, ", "))
			}
		case diag.ThemeDates:
			ck.Label = c.T("It has dates to come")
			if x.Facts.At != 0 {
				ck.Note = c.T("From %s to %s", moment(c, int64(x.Facts.At)), lastMinute(c, int64(x.Facts.Until)))
			} else if ck.OK {
				ck.Note = c.T("Without an end")
			}
		case diag.ThemeEnabled:
			ck.Label = c.T("The calendar may show it")
			if !ck.OK {
				ck.Note = c.T("It is a draft: choose when it shows.")
			}
		case diag.ThemeShown:
			ck.Label = c.T("Nothing hides it on its dates")
			if x.Facts.Reason == "always" {
				ck.Note = c.T("Something else shows during all its dates")
			} else if !ck.OK {
				ck.Note = c.T("Something else shows during a part of its dates")
			}
		case diag.ThemeService:
			ck.Label = c.T("The server can tell the phones")
			ck.Note = c.T("The themes service is off")
		}
		if !ck.OK && page != "" {
			switch x.Code {
			case diag.ThemePictures, diag.ThemeFiles, diag.ThemeSizes:
				ck.Href = "#slots"
			case diag.ThemeDates, diag.ThemeEnabled, diag.ThemeShown:
				if r.ID != 0 {
					if at := dressPath + "/when?what=theme-" + strconv.FormatInt(r.ID, 10); c.Opens(at) {
						ck.Href = at
					}
				}
			}
		}
		out = append(out, ck)
	}
	return out
}

// ---- The cards ----------------------------------------------------------------------------

func (m *module) themeCard(c *webadmin.Ctx, s *core.Service, t *core.Theme) dressCard {
	base := "/themes/" + strconv.FormatInt(t.ID, 10)
	d := dressCard{Key: "theme-" + strconv.FormatInt(t.ID, 10), Name: t.Name, Text: t.Description, ID: t.ID,
		Home:    m.homeAddress(s, base+"/preview", func(slot string) (core.File, bool) { f, ok := t.Files[slot]; return f, ok }),
		Changes: changesOf(c, func(slot string) bool { f, ok := fileOf(t, slot); return ok && s.Present(f) })}
	if s.Present(t.Wallpaper) {
		d.Title = base + "/file/" + core.WallpaperSlot
	} else {
		d.Title = m.gameTitle()
	}
	return d
}

func (m *module) archiveCard(c *webadmin.Ctx, s *core.Service, p core.Preset) dressCard {
	d := dressCard{Key: "archive-" + p.Key, Name: p.Name, Text: p.Description, Title: m.gameTitle(),
		Home: m.homeAddress(s, "/themes/archive/preview/"+p.Key, func(slot string) (core.File, bool) {
			rel, ok := p.Files[slot]
			return core.File{Source: core.SourceGame, Ref: rel}, ok
		})}
	if name, desc, ok := presetTexts(c, p.Key); ok {
		d.Name, d.Text = name, desc
	}
	game := func(rel string) bool { return rel != "" && s.Present(core.File{Source: core.SourceGame, Ref: rel}) }
	if game(p.Wallpaper) {
		d.Title = "/themes/archive/title/" + p.Key
	}
	for _, rel := range p.Files {
		if !game(rel) {
			d.Missing++
		}
	}
	d.Changes = changesOf(c, func(slot string) bool {
		if slot == core.WallpaperSlot {
			return game(p.Wallpaper)
		}
		return game(p.Files[slot])
	})
	return d
}

// homeAddress returns addr, the address of a composed home screen, or "" when the server has no
// background to compose it on, neither the theme's nor the game's: the page then says so
// instead of showing an empty frame.
func (m *module) homeAddress(s *core.Service, addr string, file func(slot string) (core.File, bool)) string {
	if f, ok := file("background"); ok && s.Present(f) {
		return addr
	}
	if sl, ok := core.SlotByID("background"); ok && m.gameHas(sl.Path) {
		return addr
	}
	return ""
}

// noPictures reports whether the server has neither screen of the game: nothing can be previewed.
func (m *module) noPictures(s *core.Service) bool {
	return m.gameTitle() == "" && m.homeAddress(s, "home", func(string) (core.File, bool) { return core.File{}, false }) == ""
}

// gameTitle is the address of the game's own title screen ("": unknown).
func (m *module) gameTitle() string {
	if rel, ok := m.originPath(core.WallpaperSlot); ok && m.gameHas(rel) {
		return "/themes/game/file/" + core.WallpaperSlot
	}
	return ""
}

// planned returns theme id in the plan. The plan and the list of the themes are two reads:
// another account may have deleted a theme, or made one, in between.
func planned(plan diag.ThemesPlan, id int64) diag.ThemeCard {
	for _, x := range plan.Themes {
		if x.ID == id {
			return x
		}
	}
	return diag.ThemeCard{ID: id, State: diag.ThemeDraft}
}

// stateText says when a theme shows, in a few words.
func stateText(c *webadmin.Ctx, x diag.ThemeCard) string {
	switch x.State {
	case diag.ThemeLive, diag.ThemeEnding:
		if x.Until != 0 {
			return c.T("Until %s", lastMinute(c, int64(x.Until)))
		}
		return c.T("Until you stop it")
	case diag.ThemeScheduled, diag.ThemeFix:
		if x.From != 0 && x.Until == 0 { // shown by hand, without an end
			return c.T("Until you stop it")
		}
		if x.From != 0 {
			return c.T("From %s to %s", moment(c, int64(x.From)), lastMinute(c, int64(x.Until)))
		}
		if x.State == diag.ThemeFix {
			return c.T("A picture is missing")
		}
		return c.T("When the game calls for it")
	case diag.ThemeEnded:
		return c.T("Its dates are over")
	}
	return c.T("The calendar does not show it")
}

// ---- Pages --------------------------------------------------------------------------------

type dressView struct {
	Steps    []web.Step
	S        dressState
	Hidden   []hidden
	Card     dressCard
	Mine     []dressCard
	Archives []dressCard
	NoArt    bool // the game's files are missing: no preview
	Script   string
	Zone     string
	Offset   int
	Errors   []fieldErr

	Occasions []dressChoice
	Read      template.HTML
	Notes     []dressNote
	Checks    []web.Check
	Blocked   bool
	Saved     bool // it is a theme of the admin: its own dates change
	Revision  int64
	Button    string
	Priority  int64

	Undo     []hidden
	UndoTo   string
	UndoText string
	Announce string
	ThemeID  int64
	Now      bool
	Early    bool // not shown yet
}

// ErrFor returns the error of the field field ("": none).
func (v dressView) ErrFor(field string) string {
	for _, e := range v.Errors {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

type hidden struct{ Name, Value string }

func (m *module) dressPage(r *http.Request, c *webadmin.Ctx) *web.Page {
	p := m.page(r, c, c.T("Dress the game for an occasion"), web.Crumb{Label: c.T("Dress the game")})
	p.Lead = c.T("Title screen, home background, menu buttons: for Christmas, an anniversary, or right now.")
	return p
}

func dressSteps(c *webadmin.Ctx, s dressState, name string, at int) []web.Step {
	out := []web.Step{{Name: c.T("What##step"), Note: name}, {Name: c.T("When##step")}, {Name: c.T("Check##step")}}
	for i, step := range []string{"", "when", "check"} {
		out[i].Done, out[i].Current = i < at, i == at
		if i < at {
			out[i].Href = s.Link(step)
		}
	}
	if at > 0 {
		out[0].Href = dressPath + "?" + s.values().Encode()
	}
	return out
}

func (m *module) dressWhat(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.renderDressWhat(w, r, c, http.StatusOK, "")
}

func (m *module) renderDressWhat(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, problem string) {
	s := m.svc()
	if s == nil {
		m.absent(w, r, c)
		return
	}
	v := dressView{S: readDress(r.URL.Query()), NoArt: m.noPictures(s)}
	v.Steps = dressSteps(c, v.S, "", 0)
	list, err := s.List(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	plan, err := m.diagnose().ThemesPlan(r.Context(), s.Now(), 1)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	made := map[string]bool{}
	for _, t := range list {
		made[t.Preset] = true
		d, x := m.themeCard(c, s, t), planned(plan, t.ID)
		d.State, d.When, d.Current = x.State, stateText(c, x), d.Key == v.S.What
		v.Mine = append(v.Mine, d)
	}
	for _, p := range core.Presets {
		if !made[p.Key] {
			d := m.archiveCard(c, s, p)
			d.Current = d.Key == v.S.What
			v.Archives = append(v.Archives, d)
		}
	}
	// The rest of the state, for the next step.
	for _, h := range hiddenOf(v.S) {
		if h.Name != "what" && r.URL.Query().Get("asked") != "" {
			v.Hidden = append(v.Hidden, h)
		}
	}
	p := m.dressPage(r, c)
	p.Problem, p.Data = problem, v
	webadmin.Guide(p, c.T("Choose the look closest to your idea. You can change its pictures afterwards."), web.MoodNeutral)
	m.render(w, r, status, "dress-what", p)
}

func hiddenOf(s dressState) (out []hidden) {
	v := s.values()
	for _, k := range []string{"what", "when", "start", "end", "until", "yearly", "win", "asked"} {
		if v.Has(k) {
			out = append(out, hidden{k, v.Get(k)})
		}
	}
	return out
}

func (m *module) dressWhen(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	k, ok := m.dressWork(w, r, c, r.URL.Query())
	if !ok {
		return
	}
	m.renderWhen(w, r, c, k, http.StatusOK)
}

func (m *module) renderWhen(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, k *dressWork, status int) {
	now := k.svc.Now().In(k.svc.Location())
	_, offset := now.Zone()
	v := dressView{S: k.s, Card: k.card, Script: dressJSURL, Zone: gme.ZoneName(), Offset: offset, Errors: k.errs, Saved: k.theme != nil,
		Steps: dressSteps(c, k.s, k.name, 1)}
	for _, o := range occasions {
		s := k.s
		s.When, s.Win = "dates", false
		s.Start, s.End = o.next(now)
		v.Occasions = append(v.Occasions, dressChoice{Label: c.Text(o.Label), Href: s.Link("when"),
			On: k.s.When == "dates" && s.Start == k.s.Start && s.End == k.s.End})
	}
	if k.ok {
		v.Read, v.Notes = k.sentence(c), k.notes(c, "when")
	}
	p := m.dressPage(r, c)
	p.Data = v
	line, mood := c.T("Type the server's time. Yours shows next to it."), web.MoodNeutral
	if len(v.Notes) > 0 && v.Notes[0].Kind != "info" {
		line, mood = c.T("Something stands in the way on these days. Read the note before going on."), web.MoodWorried
	}
	webadmin.Guide(p, line, mood)
	m.render(w, r, status, "dress-when", p)
}

func (m *module) dressCheck(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	k, ok := m.dressWork(w, r, c, r.URL.Query())
	if !ok {
		return
	}
	if !k.ok {
		m.renderWhen(w, r, c, k, http.StatusUnprocessableEntity)
		return
	}
	m.renderCheck(w, r, c, k, http.StatusOK, "")
}

func (m *module) renderCheck(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, k *dressWork, status int, problem string) {
	v := dressView{S: k.s, Card: k.card, Steps: dressSteps(c, k.s, k.name, 2), Hidden: hiddenOf(k.s), Read: k.sentence(c),
		Notes: k.notes(c, "check"), Checks: checksOf(c, k.review, ""), Blocked: k.blocked(), Saved: k.theme != nil, Priority: k.priority, Now: k.p.Now}
	if k.theme != nil {
		v.Revision, v.ThemeID = k.theme.Revision, k.theme.ID
	}
	switch {
	case k.p.Now:
		v.Button = c.T("Dress the game now")
	case k.review.From != 0 && int64(k.review.From) <= k.svc.Now().Unix():
		v.Button = c.T("Dress the game until %s", lastMinute(c, int64(k.review.Until)))
	default:
		v.Button = c.T("Schedule \"%s\"", k.name)
	}
	p := m.dressPage(r, c)
	p.Data, p.Problem = v, problem
	line, mood := c.T("Everything is in order. Players change nothing: the game does it for them."), web.MoodHappy
	if len(v.Notes) > 0 && (v.Notes[0].Kind != "info" || v.Blocked) {
		line, mood = c.T("Read the note before you confirm: it says what players will see."), web.MoodWorried
	}
	webadmin.Guide(p, line, mood)
	m.render(w, r, status, "dress-check", p)
}

// dress gives the theme its dates: the archived theme is created first, then the theme is saved
// like on its page.
func (m *module) dress(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	_ = r.ParseForm()
	k, ok := m.dressWork(w, r, c, r.PostForm)
	if !ok {
		return
	}
	if !k.ok || k.p.Now { // "now" is the manual switch
		m.renderWhen(w, r, c, k, http.StatusUnprocessableEntity)
		return
	}
	if k.blocked() {
		m.renderCheck(w, r, c, k, http.StatusUnprocessableEntity, c.T("Nothing was scheduled: settle the point in red first."))
		return
	}
	t := k.theme
	was := ""
	if t == nil {
		var err error
		if t, err = m.createPreset(r.Context(), c, k.svc, k.preset); err != nil {
			m.fail(w, r, c, err)
			return
		}
	} else {
		was = previous(t)
		if rev, _ := strconv.ParseInt(r.PostFormValue("revision"), 10, 64); rev != t.Revision {
			m.renderCheck(w, r, c, k, http.StatusConflict, c.T("Nothing was scheduled: this theme was changed in the meantime. Here is what your dates give now."))
			return
		}
	}
	_, err := k.svc.Update(r.Context(), actorOf(c), t.ID, t.Revision, core.Input{Name: t.Name, Description: t.Description, Enabled: true,
		Priority: k.priority, Rule: k.p.Rule, Starts: k.p.Starts, Ends: k.p.Ends, Links: t.Links})
	if msg := invalidMsg(c, err); msg != "" {
		m.renderCheck(w, r, c, k, http.StatusUnprocessableEntity, c.T("Nothing was scheduled: %s", msg))
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, dressPath+"/done?"+url.Values{"theme": {strconv.FormatInt(t.ID, 10)}, "was": {was}, "seal": {c.Seal(was)}}.Encode(), http.StatusSeeOther)
}

// createPreset creates an archived theme, disabled, with its texts in the reader's language.
func (m *module) createPreset(ctx context.Context, c *webadmin.Ctx, s *core.Service, key string) (*core.Theme, error) {
	t, missing, err := s.FromPreset(ctx, actorOf(c), key)
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		m.log.Warn("themes: preset files missing", "theme", t.ID, "missing", missing)
	}
	return m.localizePreset(ctx, c, s, t, key)
}

// previous writes the rule of a theme for the undo of the receipt.
func previous(t *core.Theme) string {
	on := "0"
	if t.Enabled {
		on = "1"
	}
	return url.Values{"rule": {t.Rule}, "starts": {t.Starts}, "ends": {t.Ends}, "on": {on},
		"priority": {strconv.FormatInt(t.Priority, 10)}, "condition": {t.Condition.Kind + "|" + t.Condition.Ref}}.Encode()
}

// dressDone is the receipt. ?theme= the theme; ?was= its previous dates (empty: it was just
// created); ?now=1 with ?was= the previous manual switch; ?seal= the seal of ?was= (Ctx.Seal).
func (m *module) dressDone(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.svc()
	if s == nil {
		m.absent(w, r, c)
		return
	}
	q := r.URL.Query()
	id, _ := strconv.ParseInt(q.Get("theme"), 10, 64)
	t, err := s.Get(r.Context(), id)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	review, err := m.diagnose().ThemeReview(r.Context(), t.ID, s.Now())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	k := &dressWork{svc: s, theme: t, name: t.Name, review: review, s: dressState{Yearly: t.Rule == core.RuleYearly}}
	v := dressView{Card: m.themeCard(c, s, t), ThemeID: t.ID, Now: q.Get("now") == "1"}
	// The "Undo" button acts on ?was=: only the state this session was given is taken, not the
	// one a link written elsewhere would carry.
	was := url.Values{}
	if raw := q.Get("was"); c.Sealed(raw, q.Get("seal")) {
		was, _ = url.ParseQuery(raw)
	}
	if v.Now {
		st, err := s.State(r.Context())
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		k.p.Now, k.p.Until, k.done = true, st.Force.Until, true
		v.UndoTo, v.UndoText = "/themes/switch", c.T("Undo: stop it now")
		v.Undo = []hidden{{"mode", or(core.CanonForce(was.Get("mode")), core.ForceAuto)}, {"theme", was.Get("theme")}, {"until", was.Get("until")}}
	} else {
		v.UndoTo, v.UndoText = "/themes/"+strconv.FormatInt(t.ID, 10), c.T("Undo: go back to the previous dates")
		f := themeFormOf(t)
		if len(was) > 0 {
			old := *t
			kind, ref, _ := strings.Cut(was.Get("condition"), "|")
			old.Rule, old.Starts, old.Ends, old.Enabled = was.Get("rule"), was.Get("starts"), was.Get("ends"), was.Get("on") == "1"
			old.Priority, _ = strconv.ParseInt(was.Get("priority"), 10, 64)
			old.Condition = core.Condition{Kind: kind, Ref: ref}
			f = themeFormOf(&old)
		} else {
			f.Enabled, v.UndoText = false, c.T("Undo: keep it as a draft")
		}
		v.Undo = f.hidden()
		v.Early = int64(review.From) > s.Now().Unix()
	}
	v.Read = k.sentence(c)
	v.Announce = m.announceLink(c, k)
	p := m.dressPage(r, c)
	p.Data = v
	webadmin.Guide(p, c.T("Tell your players: a new look is a good reason to come back."), web.MoodHappy)
	m.render(w, r, http.StatusOK, "dress-done", p)
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// hidden returns the form as the fields its page posts.
func (f themeForm) hidden() []hidden {
	out := []hidden{{"name", f.Name}, {"description", f.Description}, {"priority", f.Priority}, {"rule", f.Rule},
		{"window_start", f.WinStart}, {"window_end", f.WinEnd}, {"yearly_start", f.YearStart}, {"yearly_end", f.YearEnd},
		{"condition", f.Condition}, {"free_condition", f.CondFree}, {"revision", strconv.FormatInt(f.Revision, 10)}}
	if f.Enabled {
		out = append(out, hidden{"active", "1"})
	}
	for _, l := range f.Links {
		out = append(out, hidden{"link", l})
	}
	return out
}

// announceLink opens the announcement journey with a text ready to edit, on the dates of the
// theme. The game is in English: so is the text.
func (m *module) announceLink(c *webadmin.Ctx, k *dressWork) string {
	q := url.Values{"title": {k.name}, "body": {"The game has a new look!\n\nClose the game and open it again to see it."}, "news": {"1"}}
	now, loc := k.svc.Now().Unix(), k.svc.Location()
	from, to := int64(k.review.From), int64(k.review.Until)
	if k.p.Now {
		from, to = 0, k.p.Until
	}
	if from > now {
		q.Set("start", time.Unix(from, 0).In(loc).Format(localLayout))
	}
	if to > now {
		q.Set("end", time.Unix(to-60, 0).In(loc).Format(localLayout))
	}
	return "/news/announce?" + q.Encode()
}

// ---- Pictures -----------------------------------------------------------------------------

// serveHome serves the home screen composed with the files read gives (the game's otherwise).
func (m *module) serveHome(w http.ResponseWriter, r *http.Request, s *core.Service, file func(slot string) (core.File, bool)) {
	read := func(slot string) []byte {
		if f, ok := file(slot); ok && !f.Empty() {
			if b, err := s.ReadFile(f); err == nil {
				return b
			}
		}
		if sl, ok := core.SlotByID(slot); ok {
			if b, err := s.ReadGameFile(sl.Path); err == nil {
				return b
			}
		}
		return nil
	}
	frames, _ := m.footerFrames(s)
	data, err := composeHome(read("background"), read("squad_frame"), read("footer"), frames)
	if err != nil {
		m.log.Error("themes: home screen preview", "path", r.URL.Path, "error", err)
		http.NotFound(w, r)
		return
	}
	serveImage(w, r, data)
}

func (m *module) archivePreview(w http.ResponseWriter, r *http.Request, _ *webadmin.Ctx) {
	s := m.svc()
	p, ok := core.PresetByKey(r.PathValue("key"))
	if s == nil || !ok {
		http.NotFound(w, r)
		return
	}
	m.serveHome(w, r, s, func(slot string) (core.File, bool) {
		rel, ok := p.Files[slot]
		return core.File{Source: core.SourceGame, Ref: rel}, ok
	})
}

func (m *module) archiveTitle(w http.ResponseWriter, r *http.Request, _ *webadmin.Ctx) {
	s := m.svc()
	p, ok := core.PresetByKey(r.PathValue("key"))
	if s == nil || !ok || p.Wallpaper == "" {
		http.NotFound(w, r)
		return
	}
	data, err := s.ReadGameFile(p.Wallpaper)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	serveImage(w, r, data)
}

func (m *module) gamePreview(w http.ResponseWriter, r *http.Request, _ *webadmin.Ctx) {
	s := m.svc()
	if s == nil {
		http.NotFound(w, r)
		return
	}
	m.serveHome(w, r, s, func(string) (core.File, bool) { return core.File{}, false })
}
