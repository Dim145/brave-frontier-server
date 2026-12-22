package missions

// Hand-built fights (server/missions/<id>.json, hot-reloaded by the game): the list of
// files and their state, the upload (file or pasted JSON) validated as a dry run by the
// mission override loader (MissionStart test included), the export (the hand-built file,
// or the archive fight as a template) and the removal.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const (
	// maxFight is what the loader reads of a hand-built fight (4 MiB).
	maxFight = 4 << 20
	// maxFightBody is the form body (the file, or the pasted and encoded text).
	maxFightBody = 10 << 20
)

// fightLine is a hand-built fight and its mission.
type fightLine struct {
	overlay.FileState
	ID    int32
	Name  string
	Known bool
	Shape overlay.FightShape
	// Workshop: the workshop content that owns the mission (batch AT7b); 0: none.
	Workshop int64
}

type fightsView struct {
	Tabs     []tab
	CanWrite bool
	Fights   []fightLine
	Stray    []overlay.FileState // misnamed files, which the server ignores
	// The form: the mission, the JSON kept from a check to the write, the fingerprint of
	// the replaced file and the mission for which it was taken.
	Mission  string
	Text     string
	Base     string
	Prepared string
	Exists   bool
	Target   *catalog.MissionState
	// InArchive: the archive has a battle for the target (the template to export); Reserved:
	// the loader never lets its battle be replaced (no wave editor).
	InArchive bool
	Reserved  bool
	Shape     overlay.FightShape
	Errors    []fieldErr
	Report    *overlay.Report
	// Workshop: the workshop content that owns the form's mission (batch AT7b); 0: none.
	Workshop int64
}

func (v fightsView) ErrFor(field string) string { return errFor(v.Errors, field) }

func errFor(errs []fieldErr, field string) string {
	for _, e := range errs {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

// fightsView returns the list of hand-built fights and the empty form.
func (m *module) fightsView(r *http.Request, c *webadmin.Ctx) (fightsView, error) {
	v := fightsView{Tabs: m.tabs("/missions/battles"), CanWrite: c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()}
	files, err := m.s.MissionFiles(r.Context())
	if err != nil {
		return v, err
	}
	owned, err := m.workshopMissions(r)
	if err != nil {
		return v, err
	}
	cat := m.catalog()
	for _, f := range files {
		if f.Spec.Kind.ID != overlay.KindMission {
			v.Stray = append(v.Stray, f)
			continue
		}
		line := fightLine{FileState: f, ID: int32(f.Spec.Mission), Workshop: owned[int32(f.Spec.Mission)]}
		if ms, ok := cat.Mission(line.ID); ok {
			line.Name, line.Known = ms.Name, true
		}
		if data, present, err := m.s.ReadFile(f.Spec.Path); err == nil && present {
			line.Shape = overlay.ParseFight(data)
		}
		v.Fights = append(v.Fights, line)
	}
	return v, nil
}

// workshopMissions returns the missions the workshop owns (batch AT7b), by id: the content
// number.
func (m *module) workshopMissions(r *http.Request) (map[int32]int64, error) {
	s := m.workshopSvc()
	if s == nil || !s.Enabled() {
		return map[int32]int64{}, nil
	}
	return s.MissionDrafts(r.Context())
}

// workshopOwnedText is the rejection of a write from this page on a workshop mission.
func workshopOwnedText(c *webadmin.Ctx, id int32) string {
	return c.T("Mission %d is workshop content: its battle is composed in its draft (wave editor in workshop mode) and goes with it at \"Publish\", which rewrites server/missions/%d.json. It is neither uploaded nor removed here.", id, id)
}

// target sets the mission targeted by the form, with its current state.
func (m *module) fightTarget(v *fightsView, id int32) {
	eval := m.catalog().MissionEval(m.live, m.now())
	if st, ok := eval.State(id); ok {
		v.Target = &st
		v.InArchive = m.live.InArchive != nil && m.live.InArchive(id)
		v.Reserved = reservedMission(id)
	}
}

func (m *module) fights(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	v, err := m.fightsView(r, c)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if id, ok := parseInt32(r.URL.Query().Get("mission")); ok && id > 0 {
		v.Mission = strconv.Itoa(int(id))
		owned, err := m.workshopMissions(r)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		if v.Workshop = owned[id]; v.Workshop != 0 {
			// Batch AT7b: nothing to replace here; the page says where the fight is
			// composed.
			m.fightTarget(&v, id)
			m.renderFights(w, r, c, http.StatusOK, v, "")
			return
		}
		if data, present, err := m.s.ReadFile(overlay.MissionPath(uint32(id))); err == nil && present {
			v.Text, v.Base, v.Prepared, v.Exists = string(data), overlay.SHA(data), v.Mission, true
			v.Shape = overlay.ParseFight(data)
		}
		m.fightTarget(&v, id)
	}
	m.renderFights(w, r, c, http.StatusOK, v, "")
}

func (m *module) renderFights(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v fightsView, problem string) {
	p := m.page(r, c, c.T("Handmade battles"), web.Crumb{Label: c.T("Handmade battles")})
	p.Lead = c.T("Battles written by hand, played instead of those of the game.")
	webadmin.Guide(p, c.T("The wave editor writes the battle for you: no file to prepare."), web.MoodNeutral)
	if problem != "" {
		p.Problem = problem
	} else if v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	p.Data = v
	m.render(w, r, status, "battles", p)
}

// readFight reads the uploaded file, otherwise the pasted text; line endings as LF.
func readFight(r *http.Request) ([]byte, error) {
	tooBig := tr.Errorf("the battle exceeds 4 MiB: the server would not read it")
	if f, _, err := r.FormFile("file"); err == nil {
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxFight+1))
		if err != nil {
			return nil, tr.Errorf("the file could not be read")
		}
		if len(data) > maxFight {
			return nil, tooBig
		}
		if len(bytes.TrimSpace(data)) > 0 {
			return bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")), nil
		}
	}
	text := strings.ReplaceAll(r.PostFormValue("text"), "\r\n", "\n")
	if len(text) > maxFight {
		return nil, tooBig
	}
	return []byte(text), nil
}

// fightID returns the form's mission id, otherwise the JSON's ("id").
func fightID(field string, data []byte) (int32, bool) {
	if field != "" {
		id, ok := parseInt32(field)
		return id, ok && id > 0
	}
	var probe struct {
		ID json.Number `json:"id"`
	}
	if json.Unmarshal(data, &probe) != nil {
		return 0, false
	}
	id, ok := parseInt32(probe.ID.String())
	return id, ok && id > 0
}

func (m *module) saveFight(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	v, err := m.fightsView(r, c)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Mission, v.Base = strings.TrimSpace(r.PostFormValue("mission")), r.PostFormValue("base")
	data, err := readFight(r)
	v.Text = string(data)
	var errs []fieldErr
	switch {
	case err != nil:
		errs = append(errs, fieldErr{Field: "battle-file", Msg: upperFirst(c.Localize(err)) + "."})
	case len(bytes.TrimSpace(data)) == 0:
		errs = append(errs, fieldErr{Field: "battle-file", Msg: c.T("Choose a file, or paste the JSON of the battle.")})
	}
	id, ok := fightID(v.Mission, data)
	if !ok && len(errs) == 0 {
		errs = append(errs, fieldErr{Field: "battle-mission", Msg: c.T("Give the id of the mission (a number), or a battle that carries its \"id\".")})
	}
	if len(errs) > 0 {
		v.Errors = errs
		m.renderFights(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	v.Mission = strconv.Itoa(int(id))
	m.fightTarget(&v, id)
	// Batch AT7b: the fight of a workshop mission is not uploaded here.
	owned, err := m.workshopMissions(r)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if v.Workshop = owned[id]; v.Workshop != 0 {
		v.Errors = []fieldErr{{Field: "battle-mission", Msg: workshopOwnedText(c, id)}}
		m.renderFights(w, r, c, http.StatusConflict, v, "")
		return
	}
	v.Shape = overlay.ParseFight(data)
	path := overlay.MissionPath(uint32(id))
	// The fingerprint of the replaced file is taken at the first check for this mission:
	// writing without having seen it never replaces a fight blindly.
	prepared := r.PostFormValue("prepared") == v.Mission
	if !prepared {
		v.Base = ""
		if cur, present, err := m.s.ReadFile(path); err == nil && present {
			v.Base = overlay.SHA(cur)
		}
	}
	_, present, _ := m.s.ReadFile(path)
	v.Exists, v.Prepared = present, v.Mission
	change := overlay.Change{Path: path, Content: data, BaseSHA: v.Base}
	rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Report = rep
	for _, f := range rep.Files {
		if f.Changed && f.Blocking {
			errs = append(errs, fieldErr{Field: "battle-text", Msg: f.After.Error, Forge: true})
		}
	}
	if len(errs) > 0 {
		v.Errors = errs
		m.renderFights(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	if r.PostFormValue("op") != "save" || !prepared {
		m.renderFights(w, r, c, http.StatusOK, v, "")
		return
	}
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.M("handmade battle of mission %d", id)),
		[]overlay.Change{change})
	if err != nil {
		if rep != nil {
			v.Report = rep
		}
		if msg := writeError(c, err); msg != "" {
			m.renderFights(w, r, c, http.StatusConflict, v, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "battle"
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, "/missions/battles?done="+code, http.StatusSeeOther)
}

func (m *module) removeFight(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	id, ok := parseInt32(r.PostFormValue("mission"))
	if !ok || id <= 0 {
		m.notFound(w, r, c, c.T("This handmade battle does not exist."))
		return
	}
	// Batch AT7b: the fight of a workshop mission is not removed here.
	owned, err := m.workshopMissions(r)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if draft := owned[id]; draft != 0 {
		m.message(w, r, c, http.StatusConflict, messageView{Tabs: m.tabs("/missions/battles"), Icon: "image",
			Title: c.T("Battle not removed"), Text: workshopOwnedText(c, id), Href: "/workshop/" + strconv.FormatInt(draft, 10),
			Link: c.T("Open the mission in the workshop")})
		return
	}
	change := overlay.Change{Path: overlay.MissionPath(uint32(id)), Delete: true, BaseSHA: r.PostFormValue("base")}
	if _, _, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.M("removal of the handmade battle of mission %d", id)),
		[]overlay.Change{change}); err != nil {
		if msg := writeError(c, err); msg != "" {
			m.message(w, r, c, http.StatusConflict, messageView{Tabs: m.tabs("/missions/battles"), Icon: "git-compare",
				Title: c.T("Battle not removed"), Text: msg, Href: "/missions/battles", Link: c.T("Back to the handmade battles")})
			return
		}
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, "/missions/battles?done=battle-removed", http.StatusSeeOther)
}

// exportFight sends the fight of ?mission= as a download: the hand-built file, or
// (?source=archive) the archive one in the same format, to start from it.
func (m *module) exportFight(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	id, ok := parseInt32(q.Get("mission"))
	if !ok || id <= 0 {
		m.notFound(w, r, c, c.T("This mission does not exist."))
		return
	}
	data, name, err := m.s.MissionExport(r.Context(), actorOf(c), uint32(id), q.Get("source") == "archive")
	if err != nil {
		m.notFound(w, r, c, c.T("No battle to export for this mission."))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	_, _ = w.Write(data)
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
