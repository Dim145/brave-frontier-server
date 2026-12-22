package summon

// The whole order of the weekly rotation (summon_rotation.json, /rotation/pool; the board of the
// weeks and its guided changes are in board.go): past and upcoming weeks, the
// pool whose order is the calendar (move up, move down, remove, add at the end), the settings;
// each move shows the weeks that change, before the dry-run validation and the write.

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// Weeks shown: two past, the current week, ten upcoming.
const (
	weeksBefore = 2
	weeksAfter  = 10
)

type rotEntry struct {
	Index       int
	Gate        uint32
	Title       string
	Art         string
	Preview     string
	Known       bool
	First, Last bool
}

type weekRow struct {
	Label         string
	Start         int64
	Past, Current bool
	Changed       bool
	Gates         []railGate
	Before        string // the gates before the change (changed week)
}

type rotationView struct {
	Tabs        []tab
	CanWrite    bool
	Files       []overlay.FileState
	Pending     bool
	FromOverlay bool
	Problem     string
	R           overlay.Rotation
	SlotText    string
	Entries     []rotEntry
	Weeks       []weekRow
	Changed     int
	Dirty       bool
	Base        string
	Report      *overlay.Report
	Errors      []fieldErr
	Images      []string
	DefaultArt  string
	Grace       string
	AfterTile   string
	FirstWeek   string
	CanRun      bool
}

// ErrFor returns the error of field field ("": none).
func (v rotationView) ErrFor(field string) string {
	for _, e := range v.Errors {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

// parseRotationForm returns the rotation the form carries, and its errors (in lang).
func parseRotationForm(lang string, r *http.Request, cur overlay.Rotation) (overlay.Rotation, rotationView) {
	var v rotationView
	f := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	d := overlay.Rotation{About: cur.About, SlotTiles: slices.Clone(cur.SlotTiles)}
	if about := r.PostFormValue("about"); about != "" {
		d.About = about
	}
	v.FirstWeek, v.Grace, v.DefaultArt, v.AfterTile = f("first_week"), f("grace_seconds"), f("default_art"), f("after_tile")
	d.FirstWeek, d.DefaultArt = v.FirstWeek, v.DefaultArt
	if n, err := strconv.ParseInt(v.Grace, 10, 64); err == nil {
		d.GraceSeconds = n
	} else {
		v.Errors = append(v.Errors, fieldErr{"grace_seconds", tr.T(lang, "The grace period is a number of seconds, from 0 to 86,400.")})
	}
	if n, err := strconv.ParseInt(v.AfterTile, 10, 32); err == nil {
		d.AfterTile = int32(n)
	} else {
		v.Errors = append(v.Errors, fieldErr{"after_tile", tr.T(lang, "The tile the slots come after is a tile id.")})
	}
	gates, arts := r.PostForm["gate"], r.PostForm["art"]
	for i, g := range gates {
		id, ok := parseUint(g)
		if !ok {
			continue
		}
		art := ""
		if i < len(arts) {
			art = strings.TrimSpace(arts[i])
		}
		d.Pool = append(d.Pool, overlay.RotationGate{Gate: id, Art: art})
	}
	return d, v
}

// applyOp applies monter:i, descendre:i, retirer:i, ajouter; the error is in lang.
func (m *module) applyOp(lang, op string, d *overlay.Rotation, r *http.Request) (string, bool) {
	verb, arg, _ := strings.Cut(op, ":")
	i, err := strconv.Atoi(arg)
	switch verb {
	case "up":
		if err == nil && i > 0 && i < len(d.Pool) {
			d.Pool[i-1], d.Pool[i] = d.Pool[i], d.Pool[i-1]
		}
		return "", true
	case "down":
		if err == nil && i >= 0 && i < len(d.Pool)-1 {
			d.Pool[i+1], d.Pool[i] = d.Pool[i], d.Pool[i+1]
		}
		return "", true
	case "remove":
		if err == nil && i >= 0 && i < len(d.Pool) {
			d.Pool = slices.Delete(d.Pool, i, i+1)
		}
		return "", true
	case "add":
		gate := strings.TrimSpace(r.PostFormValue("add"))
		if gate == "" {
			gate = strings.TrimSpace(r.PostFormValue("add_text"))
		}
		id, ok := parseUint(gate)
		if !ok || id == 0 {
			return tr.T(lang, "Choose a gate from the list, or type its id."), true
		}
		if slices.ContainsFunc(d.Pool, func(e overlay.RotationGate) bool { return e.Gate == id }) {
			return tr.T(lang, "Gate %d is already in the pool: each gate appears in it only once.", id), true
		}
		d.Pool = append(d.Pool, overlay.RotationGate{Gate: id, Art: strings.TrimSpace(r.PostFormValue("add_image"))})
		return "", true
	}
	return "", false
}

// checkRotation runs the field checks, before the dry-run validation (which judges the rest
// like the server: gates present and unique, slots, after_tile). The errors are in lang.
func (m *module) checkRotation(lang string, d overlay.Rotation) []fieldErr {
	var errs []fieldErr
	if t, err := time.Parse("2006-01-02", d.FirstWeek); err != nil || t.Weekday() != time.Monday {
		errs = append(errs, fieldErr{"first_week", tr.T(lang, "The first week is a Monday, in the YYYY-MM-DD format.")})
	}
	if d.GraceSeconds < 0 || d.GraceSeconds > 86400 {
		errs = append(errs, fieldErr{"grace_seconds", tr.T(lang, "The grace period goes from 0 to 86,400 seconds.")})
	}
	if !m.imageOK(d.DefaultArt) {
		errs = append(errs, fieldErr{"default_art", tr.T(lang, "Choose the default image among the files of content/gacha/.")})
	}
	for i, e := range d.Pool {
		if e.Art != "" && !m.imageOK(e.Art) {
			errs = append(errs, fieldErr{"art-" + strconv.Itoa(i), tr.T(lang, "Gate %d: \"%s\" is not an image of content/gacha/.", e.Gate, e.Art)})
		}
	}
	return errs
}

// rotationPage returns the page for rotation d (st: the one written today).
func (m *module) rotationPage(r *http.Request, c *webadmin.Ctx, st overlay.RotationState, d overlay.Rotation, v rotationView) rotationView {
	v.Tabs, v.CanWrite = m.tabs(c, "/rotation"), c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	v.Files = m.fileStates(r, overlay.PathRotation)
	v.Pending = anyPending(v.Files)
	v.FromOverlay, v.Problem, v.R = st.FromOverlay, c.Text(st.Problem), d
	if v.Base == "" {
		v.Base = st.SHA
	}
	if v.FirstWeek == "" && v.Grace == "" {
		v.FirstWeek, v.DefaultArt = d.FirstWeek, d.DefaultArt
		v.Grace, v.AfterTile = strconv.FormatInt(d.GraceSeconds, 10), strconv.Itoa(int(d.AfterTile))
	}
	slots := make([]string, 0, len(d.SlotTiles))
	for _, t := range d.SlotTiles {
		slots = append(slots, strconv.Itoa(int(t)))
	}
	v.SlotText = strings.Join(slots, ", ")
	gates, _ := m.s.SummonGates()
	title := func(id uint32) (string, bool) {
		if gates != nil {
			if g, ok := gates.Gate(id); ok {
				return gateTitle(g), true
			}
		}
		return "#" + strconv.FormatUint(uint64(id), 10), false
	}
	for i, e := range d.Pool {
		t, known := title(e.Gate)
		v.Entries = append(v.Entries, rotEntry{Index: i, Gate: e.Gate, Title: t, Art: e.Art, Preview: m.gachaArt(e.Art),
			Known: known, First: i == 0, Last: i == len(d.Pool)-1})
	}
	week := gme.GameWeekAt(m.now().Unix())
	from := week - weeksBefore
	after, okA := overlay.RotationWeeks(d, from, weeksBefore+1+weeksAfter)
	before, okB := overlay.RotationWeeks(st.Rotation, from, weeksBefore+1+weeksAfter)
	v.CanRun = okA
	for i := 0; okA && i < len(after); i++ {
		wk := after[i]
		row := weekRow{Label: weekLabel(c.Lang, wk.Week-week, wk.Start), Start: wk.Start, Past: wk.Week < week, Current: wk.Week == week}
		for _, g := range wk.Gates {
			t, known := title(g)
			row.Gates = append(row.Gates, railGate{ID: g, Title: t, Known: known})
		}
		if okB && !slices.Equal(before[i].Gates, wk.Gates) {
			row.Changed = true
			names := make([]string, 0, len(before[i].Gates))
			for _, g := range before[i].Gates {
				t, _ := title(g)
				names = append(names, t)
			}
			row.Before = strings.Join(names, ", ")
			if !row.Past {
				v.Changed++
			}
		}
		v.Weeks = append(v.Weeks, row)
	}
	v.Dirty = !rotationEqual(st.Rotation, d)
	if gates != nil {
		v.Images = m.knownImages(gates)
	}
	return v
}

func rotationEqual(a, b overlay.Rotation) bool {
	return a.About == b.About && a.FirstWeek == b.FirstWeek && a.GraceSeconds == b.GraceSeconds && a.DefaultArt == b.DefaultArt &&
		a.AfterTile == b.AfterTile && slices.Equal(a.SlotTiles, b.SlotTiles) && slices.Equal(a.Pool, b.Pool)
}

func (m *module) rotationPool(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	st, err := m.s.SummonRotation()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.renderRotation(w, r, c, http.StatusOK, m.rotationPage(r, c, st, st.Rotation, rotationView{}), "")
}

func (m *module) renderRotation(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v rotationView, problem string) {
	p := m.page(r, c, c.T("Order of the rotation"), web.Crumb{Label: c.T("Rotation"), Href: "/rotation"}, webCrumb(c.T("Order")))
	p.Path = "/rotation"
	p.Lead = c.T("The whole list, in the order of the calendar, and the settings of the rotation.")
	webadmin.Guide(p, c.T("To move or replace one gate, the board of the weeks is quicker. Here you rebuild the whole list."), web.MoodNeutral)
	if problem != "" {
		p.Problem = problem
	} else if v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c.Lang, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	p.Data = v
	m.render(w, r, status, "order", p)
}

func (m *module) saveRotation(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	st, err := m.s.SummonRotation()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	d, v := parseRotationForm(c.Lang, r, st.Rotation)
	v.Base = r.PostFormValue("base")
	op := r.PostFormValue("op")
	if msg, isMove := m.applyOp(c.Lang, op, &d, r); isMove {
		if msg != "" {
			v.Errors = append(v.Errors, fieldErr{"add_text", msg})
		}
		status := http.StatusOK
		if len(v.Errors) > 0 {
			status = http.StatusUnprocessableEntity
		}
		m.renderRotation(w, r, c, status, m.rotationPage(r, c, st, d, v), "")
		return
	}
	v.Errors = append(v.Errors, m.checkRotation(c.Lang, d)...)
	if len(v.Errors) > 0 || op == "preview" {
		status := http.StatusOK
		if len(v.Errors) > 0 {
			status = http.StatusUnprocessableEntity
		}
		m.renderRotation(w, r, c, status, m.rotationPage(r, c, st, d, v), "")
		return
	}
	change, err := m.s.RotationChange(d, v.Base)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if op != "save" {
		rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Report = rep
		m.renderRotation(w, r, c, http.StatusOK, m.rotationPage(r, c, st, d, v), "")
		return
	}
	summary := i18n.Encode(tr.M("gate rotation: %d gate(s), %d slot(s)", len(d.Pool), len(d.SlotTiles)))
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, summary, []overlay.Change{change})
	if err != nil {
		v.Report = rep
		if msg := writeError(c.Lang, err); msg != "" {
			m.renderRotation(w, r, c, http.StatusConflict, m.rotationPage(r, c, st, d, v), msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "saved"
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, "/rotation/pool?done="+code, http.StatusSeeOther)
}
