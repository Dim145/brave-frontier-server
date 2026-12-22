package players

// Players' units (batch W5, docs/web/units.md): the Units tab (filterable list, giving
// through the Presents box or directly) and the page of a unit (sheet, edit, deletion).
// Writes go through admincore (GiveUnit, EditUnit, DeleteUnit): game lock, table bounds,
// audit in the transaction.

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

func init() {
	for k, v := range map[string]i18n.Msg{
		"unit-gift":            tr.N("Unit(s) sent to the Presents box: the player claims them in the game."),
		"unit-given":           tr.N("Unit(s) added directly: the player sees them at the next return to the home screen."),
		"unit-modified":        tr.N("Unit changed. The change is written to the audit log."),
		"unit-deleted":         tr.N("Unit deleted; its spheres went back to the item storage."),
		"unit-deleted-session": tr.N("Unit deleted; its spheres went back to the item storage and the game session is ended."),
		"altart-given":         tr.N("Alternate artwork unlocked: the player sees it after the next login, mission or summon."),
		"altart-removed":       tr.N("Alternate artwork removed; the player's units of that species show the ordinary artwork again."),
	} {
		notices[k] = v
	}
}

func (m *module) mountUnits(mux *webadmin.Mux) {
	view, write := adminauth.PermView, adminauth.PermPlayersWrite
	mux.Page("/players/{id}/units/{uid}", view, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		m.unitPage(w, r, c, http.StatusOK, nil)
	})
	mux.Action("/players/{id}/units/give", write, m.unitGive)
	mux.Action("/players/{id}/units/{uid}/edit", write, m.unitEdit)
	mux.Action("/players/{id}/units/{uid}/delete", write, m.unitDelete)
	mux.Action("/players/{id}/alt-arts/give", write, m.altArtGive)
	mux.Action("/players/{id}/alt-arts/remove", write, m.altArtRemove)
}

// unitTypes lists the unit types (unit_type_id).
var unitTypes = []struct {
	ID    int64
	Label i18n.Msg
}{{1, tr.N("Lord")}, {2, tr.N("Anima")}, {3, tr.N("Breaker")}, {4, tr.N("Guardian")}, {5, tr.N("Oracle")}, {6, tr.N("Rex")}}

func typeLabel(t int64) i18n.Msg {
	for _, x := range unitTypes {
		if x.ID == t {
			return x.Label
		}
	}
	return tr.M("type %d", t)
}

// ---- Units tab ------------------------------------------------------------------------

// unitRow is a unit in the list. Thumb is the thumbnail the player sees: the alternate one
// when the unit shows its alternate artwork (unit_img_type 2) and the file exists.
type unitRow struct {
	admincore.PlayerUnit
	Name, Element, Thumb, Href string
	TypeLabel                  i18n.Msg
	Rarity                     int
	HasAltArt                  bool   // the species has an alternate artwork (catalog)
	AltThumb, AltFull, Full    string // its files, "" if missing; Full: the ordinary artwork
}

// unitsTab is the Units tab.
type unitsTab struct {
	Rows                   []unitRow
	Total                  int
	Element, Rarity, State string // filters
	Elements               []string
	Rarities               []int
	Filtered               bool
	Types                  []struct {
		ID    int64
		Label i18n.Msg
	}
	MaxGift int
	// AltArts: the alternate artworks the player has unlocked; AltChoices: the species with
	// an alternate artwork they have not (the give form).
	AltArts    []altArtRow
	AltChoices []altArtChoice
}

// altArtRow is an alternate artwork the player has unlocked.
type altArtRow struct {
	admincore.AltArt
	Name, Thumb, Public string
}

// altArtChoice is a species of the give form.
type altArtChoice struct {
	ID    int64
	Label string
}

// unitStates lists the state filters.
var unitStates = []struct {
	Key   string
	Label i18n.Msg
}{
	{"locked", tr.N("locked##filter")}, {"squad", tr.N("in a squad or linked")}, {"leader", tr.N("squad leaders")},
	{"free", tr.N("free##filter")},
}

func (m *module) unitRow(u admincore.PlayerUnit, base string) unitRow {
	row := unitRow{PlayerUnit: u, Name: "#" + strconv.FormatInt(u.UnitID, 10), TypeLabel: typeLabel(u.Type),
		Href: base + "/units/" + strconv.FormatInt(u.UserUnitID, 10)}
	if snap := m.snapshot(); snap != nil {
		if cu, ok := snap.Unit(int32(u.UnitID)); ok {
			row.Name, row.Element, row.Rarity, row.Thumb = cu.Name, cu.Element, int(cu.Rarity), m.thumb(cu.Thumb())
			row.Full, row.HasAltArt = m.thumb(cu.Illustration()), cu.AltArt
			if cu.AltArt {
				row.AltThumb, row.AltFull = m.thumb(cu.AltThumb()), m.thumb(cu.AltIllustration())
				if u.ImgType == gme.UnitImgTypeAlt && row.AltThumb != "" {
					row.Thumb = row.AltThumb
				}
			}
		}
	}
	return row
}

// loadAltArts fills the alternate artworks of the Units tab.
func (m *module) loadAltArts(r *http.Request, v *sheetView, t *unitsTab) error {
	arts, err := m.svc.PlayerAltArts(r.Context(), v.P.ID)
	if err != nil {
		return err
	}
	snap := m.snapshot()
	name := func(id int64) string {
		if snap != nil {
			if cu, ok := snap.Unit(int32(id)); ok && cu.Name != "" {
				return cu.Name
			}
		}
		return "#" + strconv.FormatInt(id, 10)
	}
	have := map[int64]bool{}
	for _, a := range arts {
		have[a.UnitID] = true
		row := altArtRow{AltArt: a, Name: name(a.UnitID)}
		if snap != nil {
			if cu, ok := snap.Unit(int32(a.UnitID)); ok {
				row.Thumb = m.thumb(cu.AltThumb())
			}
		}
		t.AltArts = append(t.AltArts, row)
	}
	for _, id := range admincore.AltArtSpecies() {
		if !have[id] {
			t.AltChoices = append(t.AltChoices, altArtChoice{ID: id, Label: name(id) + " (" + strconv.FormatInt(id, 10) + ")"})
		}
	}
	slices.SortFunc(t.AltChoices, func(a, b altArtChoice) int { return strings.Compare(a.Label, b.Label) })
	return nil
}

// loadUnits loads the Units tab, filtered by ?element=&rarity=&state=.
func (m *module) loadUnits(r *http.Request, v *sheetView) error {
	list, err := m.svc.PlayerUnitList(r.Context(), v.P.ID)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	t := &unitsTab{Total: len(list), Element: q.Get("element"), Rarity: q.Get("rarity"), State: q.Get("state"),
		Types: unitTypes, MaxGift: admincore.MaxUnitGift}
	t.Filtered = t.Element != "" || t.Rarity != "" || t.State != ""
	for _, u := range list {
		row := m.unitRow(u, v.Base)
		if row.Element != "" && !slices.Contains(t.Elements, row.Element) {
			t.Elements = append(t.Elements, row.Element)
		}
		if row.Rarity > 0 && !slices.Contains(t.Rarities, row.Rarity) {
			t.Rarities = append(t.Rarities, row.Rarity)
		}
		if t.Element != "" && row.Element != t.Element {
			continue
		}
		if t.Rarity != "" && strconv.Itoa(row.Rarity) != t.Rarity {
			continue
		}
		switch t.State {
		case "locked":
			if !u.Locked {
				continue
			}
		case "squad":
			if !u.InSquad() {
				continue
			}
		case "leader":
			if !u.Leader() {
				continue
			}
		case "free":
			if u.Locked || u.InSquad() {
				continue
			}
		}
		t.Rows = append(t.Rows, row)
	}
	slices.Sort(t.Elements)
	slices.Sort(t.Rarities)
	if err := m.loadAltArts(r, v, t); err != nil {
		return err
	}
	v.Units = t
	return nil
}

// States returns the state filters (template).
func (t *unitsTab) States() []struct {
	Key   string
	Label i18n.Msg
} {
	return unitStates
}

// ---- Writes: rejections and feedback -------------------------------------------------

// auditForm logs a module rejection (input); those of admincore already are.
func (m *module) auditForm(r *http.Request, c *webadmin.Ctx, id, action string, res *result) {
	if res.audit {
		m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: action, TargetKind: "player",
			TargetID: id, Result: audit.ResultRefused, Summary: i18n.Encode(tr.N("form rejected")), Error: res.auditErr})
	}
}

// optInt reads an optional integer field; ok is false if the field is badly filled.
func optInt(r *http.Request, name string) (v int64, set, ok bool) {
	raw := strings.TrimSpace(strings.NewReplacer(" ", "", " ", "", " ", "").Replace(r.PostFormValue(name)))
	if raw == "" {
		return 0, false, true
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	return n, true, err == nil
}

func (m *module) unitGive(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id := r.PathValue("id")
	fail := func(res *result) {
		m.auditForm(r, c, id, "players.unit.give", res)
		res.failed = "donner"
		m.sheet(w, r, c, id, "units", res.status, res)
	}
	unitID, err := strconv.ParseInt(pickedID(r, "unit_id"), 10, 64)
	if err != nil || unitID <= 0 {
		fail(invalidForm(r, c, tr.N("Unit: pick a unit (or type its id).")))
		return
	}
	count, set, ok := optInt(r, "count")
	if !ok {
		fail(invalidForm(r, c, tr.N("Count: a whole number is expected.")))
		return
	}
	if !set {
		count = 1
	}
	g := admincore.UnitGift{UnitID: unitID, Count: count, Direct: r.PostFormValue("mode") == "direct",
		Text: r.PostFormValue("text"), Reason: reason(r)}
	if skill, set, ok := optInt(r, "elgif"); !ok {
		fail(invalidForm(r, c, tr.N("Carried skill: a numeric id is expected.")))
		return
	} else if set {
		g.ElgifSkill = skill
	}
	// The settings of the direct gift. The Presents box ignores them: one that asks for something
	// else than what the game gives (def) is refused, not dropped.
	needsDirect := func(label any) {
		fail(invalidForm(r, c, tr.M("%s: this setting needs the direct gift. Pick \"Directly\", or clear the direct gift settings (type, level, BB, SBB, Omni+).", label)))
	}
	for _, f := range []struct {
		name  string
		label any // i18n.Msg, or a name shown as it is
		def   int64
		dst   **int64
	}{{"level", tr.N("Level"), 1, &g.Edit.Level}, {"bb", "BB", 1, &g.Edit.BbLvl}, {"sbb", "SBB", 0, &g.Edit.SbbLvl}, {"omni", "Omni+", 0, &g.Edit.Omni}} {
		v, set, ok := optInt(r, f.name)
		if !ok {
			fail(invalidForm(r, c, tr.M("%s: a whole number is expected.", f.label)))
			return
		}
		if !set {
			continue
		}
		if g.Direct {
			*f.dst = &v
		} else if v != f.def {
			needsDirect(f.label)
			return
		}
	}
	if typ, _, _ := optInt(r, "type"); g.Direct {
		g.Type = typ
	} else if typ != 0 {
		needsDirect(tr.N("Type"))
		return
	}
	given, err := m.svc.GiveUnit(r.Context(), actor(c), id, g)
	if err != nil {
		fail(m.fail(r, c, err))
		return
	}
	base := "/players/" + url.PathEscape(id)
	switch {
	case !g.Direct:
		http.Redirect(w, r, base+"/units?ok=unit-gift"+m.entryQuery(r, c, id, "unit-gift"), http.StatusSeeOther)
	case len(given.UserUnitIDs) == 1:
		http.Redirect(w, r, base+"/units/"+strconv.FormatInt(given.UserUnitIDs[0], 10)+"?ok=unit-given"+m.entryQuery(r, c, id, "unit-given"), http.StatusSeeOther)
	default:
		http.Redirect(w, r, base+"/units?ok=unit-given"+m.entryQuery(r, c, id, "unit-given"), http.StatusSeeOther)
	}
}

// unitRef returns the player and the unit of the address; false (page already rendered) if
// they are invalid.
func (m *module) unitRef(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (string, int64, bool) {
	id := r.PathValue("id")
	uid, err := strconv.ParseInt(r.PathValue("uid"), 10, 64)
	if !admincore.ValidPlayerID(id) || err != nil || uid <= 0 {
		m.notFound(w, r, c, c.T("Invalid unit address."))
		return "", 0, false
	}
	return id, uid, true
}

func (m *module) unitEdit(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, uid, ok := m.unitRef(w, r, c)
	if !ok {
		return
	}
	fail := func(res *result) {
		m.auditForm(r, c, id, "players.unit.update", res)
		res.failed = "modifier"
		m.unitPage(w, r, c, res.status, res)
	}
	cur, err := m.svc.PlayerUnit(r.Context(), id, uid)
	if err != nil {
		fail(m.fail(r, c, err))
		return
	}
	// The form is prefilled: only the changed fields are sent (a unit already outside the
	// rules stays editable otherwise).
	e := admincore.UnitEdit{Reason: reason(r), ResetGrowth: r.PostFormValue("growth") == "remove"}
	for _, f := range []struct {
		name  string
		label any // i18n.Msg, or a name shown as it is
		cur   int64
		dst   **int64
	}{
		{"level", tr.N("Level"), cur.Level, &e.Level}, {"exp", "EXP", cur.Exp, &e.Exp}, {"type", tr.N("Type"), cur.Type, &e.Type},
		{"bb", "BB", cur.BbLvl, &e.BbLvl}, {"sbb", "SBB", cur.SbbLvl, &e.SbbLvl},
		{"imp_hp", tr.N("HP imps"), cur.Imps[0], &e.Imps[0]}, {"imp_atk", tr.N("ATK imps"), cur.Imps[1], &e.Imps[1]},
		{"imp_def", tr.N("DEF imps"), cur.Imps[2], &e.Imps[2]}, {"imp_rec", tr.N("REC imps"), cur.Imps[3], &e.Imps[3]},
		{"omni", "Omni+", cur.Omni, &e.Omni}, {"sp", "SP", cur.FeSp, &e.FeSp}, {"sp_limit", tr.N("SP limit"), cur.FeMaxSp, &e.FeMaxSp},
		{"elgif", tr.N("Elgif skill"), elgifOf(&cur), &e.ElgifSkill},
	} {
		v, set, ok := optInt(r, f.name)
		if !ok {
			fail(invalidForm(r, c, tr.M("%s: a whole number is expected.", f.label)))
			return
		}
		if set && v != f.cur {
			*f.dst = &v
		}
	}
	if b := r.PostFormValue("slot") == "1"; b != cur.SphereExt {
		e.SphereExt = &b
	}
	if b := r.PostFormValue("locked") == "1"; b != cur.Locked {
		e.Locked = &b
	}
	if raw := r.PostFormValue("art"); raw != "" {
		if b := raw == "alt"; b != (cur.ImgType == gme.UnitImgTypeAlt) {
			e.AltArt = &b
		}
	}
	before, after, err := m.svc.EditUnit(r.Context(), actor(c), id, uid, e)
	if err != nil {
		fail(m.fail(r, c, err))
		return
	}
	code := "unit-modified"
	if unitsEqual(&before, &after) {
		code = "unchanged"
	}
	http.Redirect(w, r, "/players/"+url.PathEscape(id)+"/units/"+strconv.FormatInt(uid, 10)+"?ok="+code+m.entryQuery(r, c, id, code), http.StatusSeeOther)
}

// elgifOf returns the editable skill (the one an Elgif carries, or the one the unit
// received).
func elgifOf(u *admincore.PlayerUnit) int64 {
	if admincore.UnitRulesFor(u, u.Omni).Elgif {
		return u.CarriedSkill
	}
	return u.ElgifSkill
}

// unitsEqual reports whether nothing editable has changed.
func unitsEqual(a, b *admincore.PlayerUnit) bool {
	return a.Level == b.Level && a.Exp == b.Exp && a.TotalExp == b.TotalExp && a.Type == b.Type && a.Base == b.Base &&
		a.Imps == b.Imps && a.BbLvl == b.BbLvl && a.SbbLvl == b.SbbLvl && a.Omni == b.Omni && a.SphereExt == b.SphereExt &&
		a.Frame2 == b.Frame2 && a.ElgifSkill == b.ElgifSkill && a.CarriedSkill == b.CarriedSkill && a.FeSp == b.FeSp &&
		a.FeMaxSp == b.FeMaxSp && a.Locked == b.Locked && a.ImgType == b.ImgType
}

// altArtUnit reads the species of an alternate artwork form.
func altArtUnit(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue("species")), 10, 64)
	return id, err == nil && id > 0
}

func (m *module) altArtGive(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id := r.PathValue("id")
	fail := func(res *result) {
		m.auditForm(r, c, id, "players.altart.give", res)
		res.failed = "altart-give"
		m.sheet(w, r, c, id, "units", res.status, res)
	}
	unitID, ok := altArtUnit(r)
	if !ok {
		fail(invalidForm(r, c, tr.N("Alternate artwork: pick a unit.")))
		return
	}
	if err := m.svc.GiveAltArt(r.Context(), actor(c), id, unitID, reason(r)); err != nil {
		fail(m.fail(r, c, err))
		return
	}
	http.Redirect(w, r, "/players/"+url.PathEscape(id)+"/units?ok=altart-given"+m.entryQuery(r, c, id, "altart-given"), http.StatusSeeOther)
}

func (m *module) altArtRemove(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id := r.PathValue("id")
	fail := func(res *result) {
		m.auditForm(r, c, id, "players.altart.remove", res)
		res.failed = "altart-remove"
		m.sheet(w, r, c, id, "units", res.status, res)
	}
	unitID, ok := altArtUnit(r)
	if !ok {
		fail(invalidForm(r, c, tr.N("Alternate artwork: pick a unit.")))
		return
	}
	if _, err := m.svc.RemoveAltArt(r.Context(), actor(c), id, unitID, reason(r)); err != nil {
		fail(m.fail(r, c, err))
		return
	}
	http.Redirect(w, r, "/players/"+url.PathEscape(id)+"/units?ok=altart-removed"+m.entryQuery(r, c, id, "altart-removed"), http.StatusSeeOther)
}

func (m *module) unitDelete(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, uid, ok := m.unitRef(w, r, c)
	if !ok {
		return
	}
	o := admincore.UnitDelete{FromSquads: r.PostFormValue("squads") == "1", Confirm: r.PostFormValue("confirmation"),
		EndSession: r.PostFormValue("session") == "1", Reason: reason(r)}
	out, err := m.svc.DeleteUnit(r.Context(), actor(c), id, uid, o)
	if err != nil {
		res := m.fail(r, c, err)
		res.failed = "delete"
		m.unitPage(w, r, c, res.status, res)
		return
	}
	code := "unit-deleted"
	if out.SessionEnded {
		code = "unit-deleted-session"
	}
	http.Redirect(w, r, "/players/"+url.PathEscape(id)+"/units?ok="+code+m.entryQuery(r, c, id, code), http.StatusSeeOther)
}

// ---- Unit page ------------------------------------------------------------------------

// statRow is a stat of the unit.
type statRow struct {
	Label                        string
	Base, Add, Imps, Over, Total int64
	ImpCap                       int64
	ImpName                      string // form field
}

// unitPageView is the page of a unit (the player's sheet at the top).
type unitPageView struct {
	*sheetView
	U                       admincore.PlayerUnit
	R                       admincore.UnitRules
	UName, UElement, UThumb string
	URarity                 int
	// UFull, UAltFull: the ordinary and the alternate artwork ("" missing); UHasAltArt: the
	// species has an alternate artwork.
	UFull, UAltFull  string
	UHasAltArt       bool
	UType            i18n.Msg
	Sphere1, Sphere2 string
	Span             int64 // EXP of the current tier
	Stats            []statRow
	Types            []struct {
		ID    int64
		Label i18n.Msg
	}
	ElgifValue int64 // the editable skill
}

// Sheet returns the player's sheet, for the parts of the template that expect it.
func (p *unitPageView) Sheet() *sheetView { return p.sheetView }

// Field returns the value of a field, sent back after a rejection, otherwise the current
// value.
func (p *unitPageView) Field(name string, cur int64) string {
	if p.Form != nil && p.Failed == "modifier" {
		return p.Form.Get(name)
	}
	return strconv.FormatInt(cur, 10)
}

// ArtChoice returns the artwork choice of the edit form ("alt" or "normal"), sent back after
// a rejection, otherwise the current one.
func (p *unitPageView) ArtChoice() string {
	if p.Form != nil && p.Failed == "modifier" && p.Form.Get("art") != "" {
		return p.Form.Get("art")
	}
	if p.U.ImgType == gme.UnitImgTypeAlt {
		return "alt"
	}
	return "normal"
}

// Checked returns a checkbox sent back after a rejection, otherwise the current state.
func (p *unitPageView) Checked(name string, cur bool) bool {
	if p.Form != nil && p.Failed == "modifier" {
		return p.Form.Get(name) == "1"
	}
	return cur
}

func (m *module) itemLabel(id int64) string {
	if id == 0 {
		return ""
	}
	s := "#" + strconv.FormatInt(id, 10)
	if snap := m.snapshot(); snap != nil {
		if it, ok := snap.Item(int32(id)); ok && it.Name != "" {
			s = it.Name + " (" + strconv.FormatInt(id, 10) + ")"
		}
	}
	return s
}

func (m *module) unitPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, res *result) {
	id, uid, ok := m.unitRef(w, r, c)
	if !ok {
		return
	}
	ctx := r.Context()
	sheet, err := m.svc.GetPlayerSheet(ctx, id)
	if err != nil {
		if e := admincore.AsError(err); e != nil && e.Status == admincore.StatusNotFound {
			m.notFound(w, r, c, c.T("No player has the id \"%s\".", id))
			return
		}
		m.log.Error("players: unit", "player", id, "error", err)
		p := m.page(r, c, c.T("Player"), nil, id)
		p.Lead = c.T("Search for the player by name, id, Friend ID or username.")
		p.Problem = c.T("The sheet is unavailable (see the server log).")
		m.mux.Render(w, r, http.StatusInternalServerError, "players/not-found", p)
		return
	}
	u, err := m.svc.PlayerUnit(ctx, id, uid)
	if err != nil {
		if e := admincore.AsError(err); e != nil && e.Status == admincore.StatusNotFound {
			m.notFound(w, r, c, c.T("Player \"%s\" has no unit %d: it may have been fused, sold or deleted.", id, uid))
			return
		}
		m.log.Error("players: unit", "player", id, "unit", uid, "error", err)
		p := m.page(r, c, c.T("Player"), nil, id)
		p.Lead = c.T("Search for the player by name, id, Friend ID or username.")
		p.Problem = c.T("The unit is unavailable (see the server log).")
		m.mux.Render(w, r, http.StatusInternalServerError, "players/not-found", p)
		return
	}
	t, _ := findTab("units")
	v := &unitPageView{sheetView: m.newSheet(c, sheet, t), U: u, R: admincore.UnitRulesFor(&u, u.Omni), Types: unitTypes,
		UType: typeLabel(u.Type), Sphere1: m.itemLabel(u.Sphere1), Sphere2: m.itemLabel(u.Sphere2), ElgifValue: elgifOf(&u)}
	row := m.unitRow(u, v.Base)
	v.UName, v.UElement, v.UThumb, v.URarity = row.Name, row.Element, row.Thumb, row.Rarity
	v.UFull, v.UAltFull, v.UHasAltArt = row.Full, row.AltFull, row.HasAltArt
	if v.R.Known && v.R.ExpTable {
		v.Span = v.R.LevelSpan(u.Level)
	}
	for i, name := range [4]string{"HP", "ATK", "DEF", "REC"} {
		v.Stats = append(v.Stats, statRow{Label: name, Base: u.Base[i], Add: u.Add[i], Imps: u.Imps[i], Over: u.LimitOver[i],
			Total: u.Stat(i), ImpCap: v.R.ImpCaps[i], ImpName: "imp_" + strings.ToLower(name)})
	}
	crumbs := []web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Players"), Href: "/players"},
		{Label: displayName(sheet) + " (" + sheet.ID + ")", Href: v.Base}, {Label: c.T("Units"), Href: v.Base + "/units"},
		{Label: v.UName + " (" + strconv.FormatInt(uid, 10) + ")"}}
	p := m.mux.NewPage(r, c, v.Name+" · "+v.UName, crumbs...)
	if msg, ok := notices[r.URL.Query().Get("ok")]; ok {
		p.Notice = c.Text(msg)
	}
	if res != nil {
		p.Problem = res.problem
	}
	m.dress(r, c, v.sheetView, p)
	if res != nil {
		v.Form, v.Failed, v.Problem = res.form, res.failed, res.problem
	}
	p.Data = v
	m.mux.Render(w, r, status, "players/unit", p)
}
