package gifts

// Server settings: bounded and explained editors for five overlay files.
//
//	/gifts/settings  server/tuning.json   fusion, duplicate evolution, capture floor, boss (hot)
//	/gifts/capture   server/capture.json  capture per unit and per mission (hot)
//	/gifts/starter    server/starter.json  end-of-tutorial pack (hot, 10 items, 10 units at most)
//	/gifts/comeback  server/comeback_gift.json  gifts of a return after an absence (hot, X29)
//	/gifts/boss      server/archive/boss_drops.json  policy for capturable bosses (at startup)
//
// Each form bounds its input and explains it; the verdict remains the server's: dry-run
// validation, differences, atomic write, version and audit by internal/overlay. A file
// reset to defaults leaves the overlay.

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// sOption is a choice in a list.
type sOption struct {
	Value, Label string
}

// sField is a field of a settings form.
type sField struct {
	ID      string // field id and name (a picker: <ID>_text visible, <ID> hidden)
	Label   string
	Value   string
	Hint    string
	Kind    string // number, text, select, picker
	Min     string
	Max     string
	Step    string
	Options []sOption
	Picker  string // /search/units, /search/items, /search/missions
	List    string // name of the picker's list ("Units")
	Err     string
	Name    string // name of the content chosen (its id is the value)
	Src     string // its picture
	Off     bool   // read only: the account does not write
}

// Field returns the id of the visible field (the one that carries the error).
func (f sField) Field() string {
	if f.Kind == "picker" {
		return f.ID + "_text"
	}
	return f.ID
}

// sRow is a repeated row (an item of the pack, a capture rule).
type sRow struct {
	Legend string
	Fields []sField
}

// sGroup is a section of the form.
type sGroup struct {
	ID     string
	Title  string
	Icon   string
	Help   []string
	Fields []sField
	Rows   []sRow // rows shown
	More   []sRow // folded rows (empty)
	Hidden map[string]string
	Fold   bool // the fields in a fold
	Open   bool // fold open (a written value or an error does not stay hidden)
}

// settingForm is the input of a setting, as typed.
type settingForm interface {
	groups(m *module, c *webadmin.Ctx, errs errList) []sGroup
	change(s *overlay.Service, base string) (overlay.Change, error)
}

// editor is a settings editor, its tab and its route.
type editor struct {
	Href    string
	Tab     i18n.Msg
	Icon    string
	Path    string
	Title   i18n.Msg
	Lead    i18n.Msg // what the setting is for
	Tech    i18n.Msg // the file, in the technical details
	Guide   i18n.Msg
	Effect  string // when players see it (c-effect)
	Note    i18n.Msg
	Hot     bool     // hot-reloaded; otherwise read at startup
	Default i18n.Msg // what "reset to defaults" restores
	load    func(m *module) (form settingForm, base string, present bool, err error)
	parse   func(m *module, r *http.Request, c *webadmin.Ctx) (settingForm, errList, error)
}

// editors lists the editors, in tab order.
var editors = []editor{
	{Href: "/gifts/settings", Tab: tr.N("Settings"), Icon: "settings", Path: overlay.PathTuning, Hot: true,
		Title:   tr.N("Fusion and capture settings"),
		Lead:    tr.N("How often a fusion teaches something, whether a duplicate can evolve a unit, and how easily units are captured."),
		Tech:    tr.N("server/tuning.json: percentages the server reloads as soon as the file changes, without a restart. An empty field keeps the server's default value; a file without any value leaves the overlay."),
		Guide:   tr.N("Leave a field empty to keep the server's own value. Change one at a time: you will know what did what."),
		Effect:  "now",
		Default: tr.N("the server goes back to all its default values"),
		load: func(m *module) (settingForm, string, bool, error) {
			f, base, err := m.svc().Tuning()
			if err != nil {
				return nil, base, base != "", err
			}
			return tuningOf(f), base, base != "", nil
		},
		parse: parseTuning},
	{Href: "/gifts/capture", Tab: tr.N("Capture"), Icon: "star", Path: overlay.PathCapture, Hot: true,
		Title:   tr.N("Capture by unit and by mission"),
		Lead:    tr.N("Which units players can capture in battle, and how often, everywhere or in one mission."),
		Tech:    tr.N("server/capture.json: which units can be captured, and how often. MissionStart applies these rules to the battle it serves, after the draws and the capture floor; missions 1 and 2 of the tutorial are left alone. Reloaded as soon as the file changes."),
		Guide:   tr.N("A rule for one mission wins over the rule for the unit everywhere."),
		Effect:  "now",
		Note:    tr.N("for the next battle started"),
		Default: tr.N("each unit goes back to the archive's chance"),
		load: func(m *module) (settingForm, string, bool, error) {
			f, base, err := m.svc().Capture()
			if err != nil {
				return nil, base, base != "", err
			}
			return captureOf(f), base, base != "", nil
		},
		parse: parseCapture},
	{Href: "/gifts/starter", Tab: tr.N("Starter pack"), Icon: "gift", Path: overlay.PathStarter, Hot: true,
		Title:   tr.N("Starter pack"),
		Lead:    tr.N("What a new player finds in the Presents box after the tutorial."),
		Tech:    tr.N("server/starter.json: what the player finds in the Presents box on finishing the tutorial, on top of what account creation gives everyone. Reloaded at the next end of tutorial. A gift campaign does not reach the players created after its start: this pack serves them."),
		Guide:   tr.N("This pack is the first present of your server. The gift campaigns already gone do not reach the players who arrive later."),
		Effect:  "now",
		Note:    tr.N("for players who finish the tutorial from now on"),
		Default: tr.N("the server's pack comes back: 5 gems, 10,000 zel and three items 20000"),
		load: func(m *module) (settingForm, string, bool, error) {
			f, base, present, err := m.svc().Starter()
			if err != nil {
				return nil, base, present, err
			}
			return starterOf(f), base, present, nil
		},
		parse: parseStarter},
	comebackEditor, // extension X29, comeback.go
	{Href: "/gifts/boss", Tab: tr.N("Bosses"), Icon: "crown", Path: overlay.PathBossDrops,
		Title:   tr.N("Boss captures"),
		Lead:    tr.N("How often a boss lets itself be captured, by the rarity of its evolution line."),
		Tech:    tr.N("server/archive/boss_drops.json: the chance that a boss drops the base form of its evolution line, by the highest rarity of that line. The file replaces the image's one entirely and is read at startup: the game serves it after a server restart."),
		Guide:   tr.N("These chances wait for the next restart. For a change right away, the Settings tab has the same ones."),
		Effect:  "restart",
		Default: tr.N("the image's policy comes back at the next startup"),
		load: func(m *module) (settingForm, string, bool, error) {
			f, base, present, err := m.svc().BossDrops()
			if err != nil {
				return nil, base, present, err
			}
			return bossOf(f), base, present, nil
		},
		parse: parseBoss},
}

func (m *module) svc() *overlay.Service {
	if m.cfg.Overlay == nil {
		return nil
	}
	return m.cfg.Overlay()
}

// ---- Pages ---------------------------------------------------------------------------------

// fileView is the file's state, its path split into directory and name.
type fileView struct {
	overlay.FileState
	Dir, Name string
}

type settingView struct {
	Tabs     []tab
	E        editor
	File     *fileView
	Pending  bool
	Groups   []sGroup
	Base     string
	Present  bool
	Errors   errList
	Problem  string
	Report   *overlay.Report
	CanWrite bool
	Receipt  string // after a write
	Undo     bool   // the previous version can come back
}

// disabled reports whether the overlay is disabled (BF_BALANCE_ROOT empty): nothing can be
// written.
func (m *module) disabled(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) bool {
	if m.svc().Enabled() {
		return false
	}
	m.message(w, r, c, http.StatusOK, messageView{Icon: "layers", Title: c.T("Overlay disabled"),
		Text: c.T("BF_BALANCE_ROOT is empty: the balance overlay is disabled, the server reads no setting and the admin writes none. Set BF_BALANCE_ROOT (for example ./balance) and restart the server.")})
	return true
}

func (m *module) renderSetting(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, e editor, v settingView) {
	v.Tabs, v.E, v.CanWrite = tabs(e.Href), e, c.Account.Can(adminauth.PermContentWrite)
	if st, err := m.svc().State(r.Context(), e.Path); err == nil {
		i := strings.LastIndex(e.Path, "/") + 1
		v.File = &fileView{FileState: st, Dir: e.Path[:i], Name: e.Path[i:]}
		v.Pending = st.State == overlay.StatePending
	}
	if !v.CanWrite {
		readOnly(v.Groups)
	}
	p := m.page(r, c, c.Text(e.Title), web.Crumb{Label: c.Text(e.Tab)})
	p.Path, p.Lead = section+"/settings", c.Text(e.Lead)
	webadmin.Guide(p, c.Text(e.Guide), web.MoodNeutral)
	if v.Problem != "" {
		p.Problem = v.Problem
	} else if len(v.Errors) > 0 {
		p.Problem = c.T("Nothing is written: %d error(s) to fix.", len(v.Errors))
	}
	p.Data = v
	m.render(w, r, status, "setting", p)
}

func (m *module) setting(e editor) webadmin.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		if m.disabled(w, r, c) {
			return
		}
		form, base, present, err := e.load(m)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v := settingView{Groups: form.groups(m, c, nil), Base: base, Present: present}
		if msg, ok := receipts[r.URL.Query().Get("done")]; ok {
			v.Receipt = c.Text(msg)
			v.Undo = r.URL.Query().Get("done") != "undone" && c.Account.Can(adminauth.PermContentWrite)
		}
		m.renderSetting(w, r, c, http.StatusOK, e, v)
	}
}

// receipts holds what a setting page says after a write (?done=<code>).
var receipts = map[string]i18n.Msg{
	"saved":   tr.N("Your settings are saved."),
	"default": tr.N("The server is back to its own values."),
	"undone":  tr.N("The previous settings are back."),
}

// readOnly closes the fields of a form for an account that does not write.
func readOnly(groups []sGroup) {
	for i := range groups {
		for j := range groups[i].Fields {
			groups[i].Fields[j].Off = true
		}
		for _, rows := range [][]sRow{groups[i].Rows, groups[i].More} {
			for _, row := range rows {
				for j := range row.Fields {
					row.Fields[j].Off = true
				}
			}
		}
		groups[i].More = nil // empty rows to fill in: nothing to read
	}
}

var staleMsg = tr.N("Conflict: the file changed since this page was opened (another tab, another account, an external tool). Nothing was written: review the differences with the current content, then reload the page.")

func (m *module) saveSetting(e editor) webadmin.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		if m.disabled(w, r, c) {
			return
		}
		s, op, base := m.svc(), r.PostFormValue("op"), r.PostFormValue("base")
		_, _, present, _ := e.load(m)
		if op == "default" || op == "undo" {
			// Reset to defaults: the file leaves the overlay. Undo: its previous version.
			change, origin := overlay.Change{Path: e.Path, Delete: true, BaseSHA: base}, overlay.OriginAdmin
			summary, code := tr.M("%s: reset to defaults", e.Title), "default"
			var rep *overlay.Report
			var err error
			if op == "undo" {
				summary, code, origin = tr.M("%s: last change undone", e.Title), "undone", overlay.OriginRollback
				change, err = s.UndoChange(r.Context(), e.Path, base)
			}
			if err == nil {
				_, rep, err = s.Write(r.Context(), actorOverlay(c), origin, i18n.Encode(summary), []overlay.Change{change})
			}
			if err != nil {
				msg := writeError(c, err)
				if msg == "" {
					m.fail(w, r, c, err)
					return
				}
				form, cur, _, lerr := e.load(m)
				if lerr != nil {
					m.fail(w, r, c, lerr)
					return
				}
				m.renderSetting(w, r, c, http.StatusConflict, e, settingView{Groups: form.groups(m, c, nil), Base: cur, Present: present, Problem: msg, Report: rep})
				return
			}
			http.Redirect(w, r, e.Href+"?done="+code, http.StatusSeeOther)
			return
		}
		form, errs, err := e.parse(m, r, c)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v := settingView{Groups: form.groups(m, c, errs), Base: base, Present: present, Errors: errs}
		if len(errs) > 0 {
			m.renderSetting(w, r, c, http.StatusUnprocessableEntity, e, v)
			return
		}
		change, err := form.change(s, base)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		changes := []overlay.Change{change}
		if op != "save" {
			if v.Report, err = s.Validate(r.Context(), changes); err != nil {
				m.fail(w, r, c, err)
				return
			}
			m.renderSetting(w, r, c, http.StatusOK, e, v)
			return
		}
		results, rep, err := s.Write(r.Context(), actorOverlay(c), overlay.OriginAdmin, i18n.Encode(e.Title), changes)
		if err != nil {
			if v.Problem = writeError(c, err); v.Problem == "" {
				m.fail(w, r, c, err)
				return
			}
			v.Report = rep
			m.renderSetting(w, r, c, http.StatusConflict, e, v)
			return
		}
		code := "saved"
		if len(results) == 0 {
			code = "unchanged"
		}
		http.Redirect(w, r, e.Href+"?done="+code, http.StatusSeeOther)
	}
}

func actorOverlay(c *webadmin.Ctx) overlay.Actor {
	return overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}
}

// writeError returns the message of a rejected write, in the language of the request ("":
// internal error).
func writeError(c *webadmin.Ctx, err error) string {
	var conflict *overlay.ConflictError
	var refused *overlay.RefusedError
	switch {
	case errors.As(err, &conflict):
		return c.Text(staleMsg)
	case errors.As(err, &refused):
		return c.T("Rejected by the dry-run validation: nothing was written. The details are below.")
	}
	return ""
}

// ---- Input ---------------------------------------------------------------------------------

func field(r *http.Request, name string) string { return strings.TrimSpace(r.PostFormValue(name)) }

// percent parses a typed percentage (comma or point); whole: integer.
func percent(text string, whole bool) (float64, bool) {
	n, err := strconv.ParseFloat(strings.ReplaceAll(text, ",", "."), 64)
	if err != nil || !(n >= 0 && n <= 100) {
		return 0, false
	}
	if whole && n != float64(int64(n)) {
		return 0, false
	}
	return n, true
}

// bounded parses an integer from lo to hi.
func bounded(text string, lo, hi int64) (int64, bool) {
	n, ok := wholeNumber(text)
	return n, ok && text != "" && n >= lo && n <= hi
}

// nameField writes under a field the name and the picture of the content it holds.
func (m *module) nameField(f *sField, kind string) {
	if kind == "mission" { // no picture of its own
		f.Name = m.nameOf(kind, f.Value)
		return
	}
	if f.Name = m.rewardName(kind, f.Value); f.Name != "" {
		f.Src, _ = m.rewardArt(kind, f.Value)
	}
}

func errOf(errs errList, f *sField) {
	f.Err = errs.For(f.Field())
}

// ---- tuning.json ---------------------------------------------------------------------------

type tuningForm struct {
	vals map[string]string
}

func tuningOf(f *overlay.TuningFile) *tuningForm {
	t := &tuningForm{vals: map[string]string{}}
	for key, v := range f.Values {
		t.vals[key] = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return t
}

func parseTuning(m *module, r *http.Request, c *webadmin.Ctx) (settingForm, errList, error) {
	t := &tuningForm{vals: map[string]string{}}
	var errs errList
	for _, k := range overlay.TuningKeys {
		text := field(r, k.Key)
		t.vals[k.Key] = text
		if text == "" {
			continue
		}
		n, ok := percent(text, k.Whole || k.Flag)
		label := c.Text(tuningLabels[k.Key].Label)
		switch {
		case k.Flag && (!ok || n > 1):
			errs.add(k.Key, c.T("%s: pick a value from the list.", label))
		case !ok && k.Whole:
			errs.add(k.Key, c.T("%s: a whole number from 0 to 100.", label))
		case !ok:
			errs.add(k.Key, c.T("%s: a number from 0 to 100.", label))
		}
	}
	return t, errs, nil
}

// tuningLabels holds the label and the explanation of each key.
var tuningLabels = map[string]struct{ Label, Hint i18n.Msg }{
	"fusion_sp_chance_pct":          {tr.N("SP chance on fusion (%)"), tr.N("The chance that a fused \"SPUP!?\" unit gives 1 SP.")},
	"fusion_sp_chance_per_star_pct": {tr.N("Bonus per star (%)"), tr.N("Added to this chance for each star of the fused unit above 1★.")},
	"dup_evo_enabled":               {tr.N("Evolution by duplicate"), tr.N("Evolve a unit by consuming a copy of itself, instead of the materials.")},
	"dup_evo_zel_pct":               {tr.N("Zel of the evolution by duplicate (%)"), tr.N("The zel asked, as a percentage of the normal recipe. 0: free.")},
	"dup_evo_karma_pct":             {tr.N("Karma of the evolution by duplicate (%)"), tr.N("The karma asked, as a percentage of the normal recipe. 0: free.")},
	"capture_floor_pct":             {tr.N("Capture floor (%)"), tr.N("No capturable unit of a battle falls below this chance. The rules of the Capture tab still win over it.")},
	"boss_drop_merit_pct":           {tr.N("Value of a captured copy (%)"), tr.N("What a captured boss copy is worth, as a percentage of a summoned unit (merit).")},
}

func (t *tuningForm) groups(m *module, c *webadmin.Ctx, errs errList) []sGroup {
	one := func(key string) sField {
		var spec overlay.TuningKey
		for _, k := range overlay.TuningKeys {
			if k.Key == key {
				spec = k
			}
		}
		l := tuningLabels[key]
		f := sField{ID: key, Label: c.Text(l.Label), Value: t.vals[key], Kind: "number", Min: "0", Max: "100", Step: "any"}
		if spec.Whole {
			f.Step = "1"
		}
		switch {
		case spec.Flag:
			f.Kind = "select"
			f.Options = []sOption{{"", c.T("default (allowed)")}, {"1", c.T("allowed")}, {"0", c.T("forbidden")}}
			f.Hint = c.Text(l.Hint)
		case spec.Default != "":
			f.Hint = c.T("%s From 0 to 100; empty: %s.", c.Text(l.Hint), spec.Default)
		default:
			f.Hint = c.T("%s From 0 to 100; empty: the value of the Bosses tab.", c.Text(l.Hint))
		}
		errOf(errs, &f)
		return f
	}
	boss := sGroup{ID: "boss", Title: c.T("Boss captures, without a restart"), Icon: "crown",
		Help: []string{c.T("The chance that a boss drops the base form of its evolution line, by the highest rarity of that line. A value written here wins at once over the one of the Bosses tab, which waits for a restart."),
			c.T("Whole numbers from 0 to 100; an empty field leaves the value of the Bosses tab.")}}
	for rarity := 1; rarity <= 8; rarity++ {
		key := "boss_drop_pct_r" + strconv.Itoa(rarity)
		f := sField{ID: key, Label: rarityLabel(c, rarity) + " (%)", Value: t.vals[key], Kind: "number", Min: "0", Max: "100", Step: "1"}
		errOf(errs, &f)
		boss.Fields = append(boss.Fields, f)
	}
	boss.Fields = append(boss.Fields, one("boss_drop_merit_pct"))
	boss.Fold = true
	for _, f := range boss.Fields {
		boss.Open = boss.Open || f.Value != "" || f.Err != ""
	}
	return []sGroup{
		{ID: "fusion", Title: c.T("Fusion"), Icon: "sparkles", Fields: []sField{one("fusion_sp_chance_pct"), one("fusion_sp_chance_per_star_pct")},
			Help: []string{c.T("Example: %d%% and %d%% per star give %d%% for a 5★ unit.", 20, 1, 24)}},
		{ID: "duplicate", Title: c.T("Evolution by duplicate"), Icon: "refresh-cw",
			Fields: []sField{one("dup_evo_enabled"), one("dup_evo_zel_pct"), one("dup_evo_karma_pct")}},
		{ID: "capture", Title: c.T("Capture"), Icon: "star", Fields: []sField{one("capture_floor_pct")}},
		boss,
	}
}

func rarityLabel(c *webadmin.Ctx, rarity int) string {
	if rarity == 8 {
		return c.T("Omni line (8)")
	}
	return c.T("%d★ line", rarity)
}

func (t *tuningForm) change(s *overlay.Service, base string) (overlay.Change, error) {
	// Unknown keys of the current file are kept.
	f, _, err := s.Tuning()
	if err != nil {
		return overlay.Change{}, err
	}
	f.Values = map[string]float64{}
	for _, k := range overlay.TuningKeys {
		if text := t.vals[k.Key]; text != "" {
			n, _ := percent(text, false)
			f.Values[k.Key] = n
		}
	}
	return s.TuningChange(f, base)
}

// ---- boss_drops.json -----------------------------------------------------------------------

type bossForm struct {
	chances [9]string
	merit   string
	note    string
}

func bossOf(f *overlay.BossDropsFile) *bossForm {
	b := &bossForm{merit: strconv.FormatUint(uint64(f.DropMeritPercent), 10), note: f.Note}
	for i := 1; i < 9 && i < len(f.ChanceByLineRarity); i++ {
		b.chances[i] = strconv.FormatUint(uint64(f.ChanceByLineRarity[i]), 10)
	}
	return b
}

func parseBoss(m *module, r *http.Request, c *webadmin.Ctx) (settingForm, errList, error) {
	b := &bossForm{merit: field(r, "merit"), note: field(r, "note")}
	var errs errList
	for i := 1; i < 9; i++ {
		id := "chance" + strconv.Itoa(i)
		b.chances[i] = field(r, id)
		if _, ok := bounded(b.chances[i], 0, 100); !ok {
			errs.add(id, c.T("%s: a whole number from 0 to 100.", rarityLabel(c, i)))
		}
	}
	if _, ok := bounded(b.merit, 0, 100); !ok {
		errs.add("merit", c.T("%s: a whole number from 0 to 100.", c.T("Value of a captured copy")))
	}
	if len([]rune(b.note)) > 500 {
		errs.add("note", c.T("The note is 500 characters at most."))
	}
	return b, errs, nil
}

func (b *bossForm) groups(m *module, c *webadmin.Ctx, errs errList) []sGroup {
	g := sGroup{ID: "chances", Title: c.T("Capture chance by rarity of the evolution line"), Icon: "crown",
		Help: []string{c.T("A boss is a monster that carries at least half of the hit points of its wave. It can drop the least rare form of its evolution line; the chance is read at the highest rarity of that line."),
			c.T("Server defaults: %d%% up to 4★, %d%% at 5★, %d%% at 6★, %d%% at 7★, %d%% for an Omni line. A value written in the Settings tab wins over these.", 20, 15, 8, 4, 2),
			c.T("Whole numbers from 0 to 100; 0: never.")}}
	for i := 1; i < 9; i++ {
		f := sField{ID: "chance" + strconv.Itoa(i), Label: rarityLabel(c, i) + " (%)", Value: b.chances[i], Kind: "number", Min: "0", Max: "100", Step: "1"}
		errOf(errs, &f)
		g.Fields = append(g.Fields, f)
	}
	merit := sField{ID: "merit", Label: c.Text(tuningLabels["boss_drop_merit_pct"].Label), Value: b.merit, Kind: "number", Min: "0", Max: "100", Step: "1",
		Hint: c.T("What a captured copy is worth, as a percentage of a summoned unit (merit). Whole number from 0 to 100; server default: 25.")}
	note := sField{ID: "note", Label: c.T("Note (optional)"), Value: b.note, Kind: "text", Max: "500",
		Hint: c.T("For you and the other admins: players never see it.")}
	errOf(errs, &merit)
	errOf(errs, &note)
	return []sGroup{g, {ID: "value", Title: c.T("Value and note"), Icon: "gem", Fields: []sField{merit, note}}}
}

func (b *bossForm) change(s *overlay.Service, base string) (overlay.Change, error) {
	f := &overlay.BossDropsFile{ChanceByLineRarity: make([]uint32, 9), Note: b.note}
	for i := 1; i < 9; i++ {
		n, _ := bounded(b.chances[i], 0, 100)
		f.ChanceByLineRarity[i] = uint32(n)
	}
	n, _ := bounded(b.merit, 0, 100)
	f.DropMeritPercent = uint32(n)
	return s.BossDropsChange(f, base)
}

// ---- starter.json --------------------------------------------------------------------------

type starterLine struct{ id, count string }

type starterForm struct {
	gems, zel, karma string
	items            [overlay.StarterMaxItems]starterLine
	units            [overlay.StarterMaxUnits]string
}

func starterOf(f *overlay.StarterFile) *starterForm {
	s := &starterForm{gems: itoa(f.Gems), zel: itoa(f.Zel), karma: itoa(f.Karma)}
	for i, it := range f.Items {
		if i < len(s.items) {
			s.items[i] = starterLine{itoa(it.ID), itoa(it.Count)}
		}
	}
	for i, u := range f.Units {
		if i < len(s.units) {
			s.units[i] = itoa(u.ID)
		}
	}
	return s
}

func parseStarter(m *module, r *http.Request, c *webadmin.Ctx) (settingForm, errList, error) {
	s := &starterForm{gems: field(r, "gems"), zel: field(r, "zel"), karma: field(r, "karma")}
	var errs errList
	amount := func(id, label, text string, hi int64) int64 {
		n, ok := bounded(text, 0, hi)
		if !ok {
			errs.add(id, c.T("%s: a whole number from 0 to %s.", label, web.Number(c.Lang, hi)))
		}
		return n
	}
	total := amount("gems", c.T("Gems"), s.gems, overlay.StarterMaxGems) + amount("zel", "Zel", s.zel, overlay.StarterMaxCurrency) +
		amount("karma", "Karma", s.karma, overlay.StarterMaxCurrency)
	cat := m.catalog()
	seen := map[int64]bool{}
	for i := range s.items {
		p := "item" + strconv.Itoa(i)
		s.items[i] = starterLine{picked(r, p), field(r, p+"_n")}
		line := s.items[i]
		if line.id == "" && line.count == "" {
			continue
		}
		total++
		id, ok := bounded(line.id, 1, 2147483647)
		switch {
		case !ok:
			errs.add(p+"_text", c.T("Item %d: pick an item (or type its id).", i+1))
		case seen[id]:
			errs.add(p+"_text", c.T("Item %d: item %s is already in the pack; raise its quantity.", i+1, line.id))
		case cat != nil && len(cat.Items()) > 0 && !knownItem(cat, id):
			errs.add(p+"_text", c.T("Item %d: the game knows no item %s.", i+1, line.id))
		default:
			// Fix E41: an item the client does not know crashes its game.
			if err := admincore.CheckItemKnownToClient(id); err != nil {
				errs.add(p+"_text", c.T("Item %d: %s.", i+1, c.Localize(err)))
			}
		}
		seen[id] = true
		if _, ok := bounded(line.count, 1, overlay.StarterMaxItemCount); !ok {
			errs.add(p+"_n", c.T("%s: a whole number from 1 to %d.", c.T("Item %d quantity", i+1), overlay.StarterMaxItemCount))
		}
	}
	for i := range s.units {
		p := "unit" + strconv.Itoa(i)
		s.units[i] = picked(r, p)
		if s.units[i] == "" {
			continue
		}
		total++
		if _, ok := bounded(s.units[i], 1, 2147483647); !ok {
			errs.add(p+"_text", c.T("Unit %d: pick a unit (or type its id).", i+1))
		}
	}
	if total == 0 && len(errs) == 0 {
		errs.add("gems", c.T("The pack gives nothing: the last dialog of the tutorial promises gifts. To get the server's pack back, use \"Back to the server's values\"."))
	}
	return s, errs, nil
}

func knownItem(cat *catalog.Snapshot, id int64) bool {
	_, ok := cat.Item(int32(id))
	return ok
}

// fold shows the filled rows and one empty row, and folds the others.
func fold(rows []sRow, filled func(i int) bool) (shown, more []sRow) {
	blank := 0
	for i, row := range rows {
		switch {
		case filled(i):
			shown = append(shown, row)
		case blank < 1:
			blank++
			shown = append(shown, row)
		default:
			more = append(more, row)
		}
	}
	return shown, more
}

func (s *starterForm) groups(m *module, c *webadmin.Ctx, errs errList) []sGroup {
	amount := func(id, label, value string, hi int64, def string) sField {
		f := sField{ID: id, Label: label, Value: value, Kind: "number", Min: "0", Max: itoa(hi), Step: "1",
			Hint: c.T("From 0 to %s. Server pack: %s.", web.Number(c.Lang, hi), def)}
		errOf(errs, &f)
		return f
	}
	var items, units []sRow
	rowErr := false
	for i, line := range s.items {
		p := "item" + strconv.Itoa(i)
		pick := sField{ID: p, Label: c.T("Item %d", i+1), Value: line.id, Kind: "picker", Picker: "/search/items", List: c.T("Items"),
			Hint: c.T("Name or id; without script, type the id.")}
		m.nameField(&pick, "item")
		qty := sField{ID: p + "_n", Label: c.T("Quantity"), Value: line.count, Kind: "number", Min: "1", Max: strconv.Itoa(overlay.StarterMaxItemCount), Step: "1"}
		errOf(errs, &pick)
		errOf(errs, &qty)
		rowErr = rowErr || pick.Err != "" || qty.Err != ""
		items = append(items, sRow{Legend: c.T("Item %d", i+1), Fields: []sField{pick, qty}})
	}
	for i, id := range s.units {
		p := "unit" + strconv.Itoa(i)
		pick := sField{ID: p, Label: c.T("Unit %d", i+1), Value: id, Kind: "picker", Picker: "/search/units", List: c.T("Units"),
			Hint: c.T("Name or id; without script, type the id.")}
		m.nameField(&pick, "unit")
		errOf(errs, &pick)
		rowErr = rowErr || pick.Err != ""
		units = append(units, sRow{Legend: c.T("Unit %d", i+1), Fields: []sField{pick}})
	}
	gi := sGroup{ID: "items", Title: c.T("Items"), Icon: "gift",
		Help: []string{c.T("%d rows at most, 1 to %d copies each; an item appears only once.", overlay.StarterMaxItems, overlay.StarterMaxItemCount)}}
	gu := sGroup{ID: "units", Title: c.T("Units"), Icon: "users",
		Help: []string{c.T("%d units at most, each in the Presents box. The same unit can appear several times.", overlay.StarterMaxUnits)}}
	if rowErr {
		gi.Rows, gu.Rows = items, units // an error does not stay hidden in a fold
	} else {
		gi.Rows, gi.More = fold(items, func(i int) bool { return s.items[i] != starterLine{} })
		gu.Rows, gu.More = fold(units, func(i int) bool { return s.units[i] != "" })
	}
	return []sGroup{
		{ID: "currencies", Title: c.T("Currencies"), Icon: "gem", Fields: []sField{
			amount("gems", c.T("Gems"), s.gems, overlay.StarterMaxGems, "5"),
			amount("zel", "Zel", s.zel, overlay.StarterMaxCurrency, c.T("10,000")),
			amount("karma", "Karma", s.karma, overlay.StarterMaxCurrency, "0")}},
		gi, gu,
	}
}

func (s *starterForm) change(svc *overlay.Service, base string) (overlay.Change, error) {
	f := &overlay.StarterFile{Format: 1}
	f.Gems, _ = wholeNumber(s.gems)
	f.Zel, _ = wholeNumber(s.zel)
	f.Karma, _ = wholeNumber(s.karma)
	for _, line := range s.items {
		if line.id == "" {
			continue
		}
		id, _ := wholeNumber(line.id)
		n, _ := wholeNumber(line.count)
		f.Items = append(f.Items, overlay.StarterItem{ID: id, Count: n})
	}
	for _, text := range s.units {
		if text == "" {
			continue
		}
		id, _ := wholeNumber(text)
		f.Units = append(f.Units, overlay.StarterUnit{ID: id})
	}
	return svc.StarterChange(f, base)
}

// ---- capture.json --------------------------------------------------------------------------

// newCaptureRows is the number of empty rows offered for adding rules.
const newCaptureRows = 3

// maxCaptureRows is the number of rules a form carries.
const maxCaptureRows = 200

type captureLine struct {
	mission, unit, enabled, rate string
	first                        bool // certain until the player's first clear (X39)
}

type captureForm struct {
	lines []captureLine
}

func captureOf(f *overlay.CaptureFile) *captureForm {
	c := &captureForm{}
	for _, r := range f.Rules {
		line := captureLine{unit: strconv.FormatUint(uint64(r.Unit), 10)}
		if r.Mission != 0 {
			line.mission = strconv.FormatUint(uint64(r.Mission), 10)
		}
		if r.Enabled != nil {
			line.enabled = "0"
			if *r.Enabled {
				line.enabled = "1"
			}
		}
		if r.Rate != nil {
			line.rate = strconv.FormatUint(uint64(*r.Rate), 10)
		}
		line.first = r.FirstClear
		c.lines = append(c.lines, line)
	}
	for i := 0; i < newCaptureRows; i++ {
		c.lines = append(c.lines, captureLine{})
	}
	return c
}

func parseCapture(m *module, r *http.Request, c *webadmin.Ctx) (settingForm, errList, error) {
	cf := &captureForm{}
	var errs errList
	n, _ := strconv.Atoi(r.PostFormValue("rules"))
	n = min(max(n, 0), maxCaptureRows)
	seen := map[[2]int64]bool{}
	for i := 0; i < n; i++ {
		p := "rule" + strconv.Itoa(i)
		line := captureLine{mission: picked(r, p+"_mission"), unit: picked(r, p+"_unit"), enabled: field(r, p+"_enabled"), rate: field(r, p+"_rate"),
			first: r.PostFormValue(p+"_first") == "1"}
		if r.PostFormValue(p+"_remove") == "1" {
			line = captureLine{} // rule removed
		}
		cf.lines = append(cf.lines, line)
		if line == (captureLine{}) {
			continue
		}
		label := c.T("Rule %d", i+1)
		unit, ok := bounded(line.unit, 1, 4294967295)
		if !ok {
			errs.add(p+"_unit_text", c.T("%s: pick the unit (or type its id).", label))
		}
		var mission int64
		if line.mission != "" {
			if mission, ok = bounded(line.mission, 1, 4294967295); !ok {
				errs.add(p+"_mission_text", c.T("%s: the mission is a mission id, or empty for all.", label))
			}
		}
		if line.enabled != "" && line.enabled != "0" && line.enabled != "1" {
			errs.add(p+"_enabled", c.T("%s: pick a value from the list.", label))
		}
		if line.rate != "" {
			if _, ok := bounded(line.rate, 0, 100); !ok {
				errs.add(p+"_rate", c.T("%s: the rate is a whole number from 0 to 100, or empty.", label))
			}
		}
		if line.first && line.mission == "" {
			errs.add(p+"_mission_text", c.T("%s: a guaranteed first capture needs a mission.", label))
		}
		if line.enabled == "" && line.rate == "" && !line.first {
			errs.add(p+"_enabled", c.T("%s: say whether capture is allowed, or give a rate.", label))
		}
		if key := [2]int64{mission, unit}; unit > 0 && seen[key] {
			errs.add(p+"_unit_text", c.T("%s: this unit already has a rule for this mission.", label))
		} else {
			seen[key] = true
		}
	}
	return cf, errs, nil
}

func (cf *captureForm) groups(m *module, c *webadmin.Ctx, errs errList) []sGroup {
	g := sGroup{ID: "rules", Title: c.T("Capture rules"), Icon: "star",
		Help: []string{c.T("A rule without a mission applies to the unit everywhere; with a mission, it wins in that mission. A unit without a rule keeps the archive's chance (%d%% at least, the floor of the Settings tab).", 40),
			c.T("\"Forbidden\" removes the capture; a rate sets the chance from 0 to %d%%. To remove a rule, tick \"Remove\"; empty rows are ignored.", 100),
			c.T("\"Guaranteed until the first clear\" makes the capture certain as long as the player has not won the mission, even after a defeat. The rest of the rule applies afterwards: with a rate of 0, the unit is captured only once.")},
		Hidden: map[string]string{"rules": strconv.Itoa(len(cf.lines))}}
	var rows []sRow
	rowErr := false
	for i, line := range cf.lines {
		p := "rule" + strconv.Itoa(i)
		unit := sField{ID: p + "_unit", Label: c.T("Unit"), Value: line.unit, Kind: "picker", Picker: "/search/units", List: c.T("Units"),
			Hint: c.T("Name or id; without script, type the id.")}
		mission := sField{ID: p + "_mission", Label: c.T("Mission (optional)"), Value: line.mission, Kind: "picker", Picker: "/search/missions", List: c.T("Missions"),
			Hint: c.T("Empty: all missions.")}
		m.nameField(&unit, "unit")
		m.nameField(&mission, "mission")
		enabled := sField{ID: p + "_enabled", Label: c.T("Capture"), Value: line.enabled, Kind: "select",
			Options: []sOption{{"", c.T("not said (follows the rate)")}, {"1", c.T("allowed")}, {"0", c.T("forbidden")}}}
		rate := sField{ID: p + "_rate", Label: c.T("Rate (%)"), Value: line.rate, Kind: "number", Min: "0", Max: "100", Step: "1",
			Hint: c.T("Whole number from 0 to 100; empty: the archive's chance.")}
		for _, f := range []*sField{&unit, &mission, &enabled, &rate} {
			errOf(errs, f)
		}
		first := sField{ID: p + "_first", Label: c.T("Guaranteed until the first clear"), Kind: "check"}
		if line.first {
			first.Value = "1"
		}
		row := sRow{Legend: c.T("Rule %d", i+1), Fields: []sField{unit, mission, enabled, rate, first}}
		if line != (captureLine{}) {
			row.Fields = append(row.Fields, sField{ID: p + "_remove", Label: c.T("Remove this rule"), Kind: "check"})
		} else {
			row.Legend = c.T("New rule")
		}
		rows = append(rows, row)
		rowErr = rowErr || errs.For(p+"_unit_text") != "" || errs.For(p+"_mission_text") != "" || errs.For(p+"_enabled") != "" || errs.For(p+"_rate") != ""
	}
	if rowErr {
		g.Rows = rows // an error does not stay hidden in a fold
	} else {
		g.Rows, g.More = fold(rows, func(i int) bool { return cf.lines[i] != captureLine{} })
	}
	return []sGroup{g}
}

func (c *captureForm) change(s *overlay.Service, base string) (overlay.Change, error) {
	f := &overlay.CaptureFile{}
	for _, line := range c.lines {
		if line.unit == "" {
			continue
		}
		unit, _ := wholeNumber(line.unit)
		mission, _ := wholeNumber(line.mission)
		rule := overlay.CaptureRule{Mission: uint32(mission), Unit: uint32(unit), FirstClear: line.first}
		if line.enabled != "" {
			on := line.enabled == "1"
			rule.Enabled = &on
		}
		if line.rate != "" {
			n, _ := wholeNumber(line.rate)
			rate := uint32(n)
			rule.Rate = &rate
		}
		f.Rules = append(f.Rules, rule)
	}
	return s.CaptureChange(f, base)
}
