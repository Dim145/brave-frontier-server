package challenges

// Raids: content (batch AT8a, extension X8: docs/web/challenges.md, docs/intended-deviations.md).
// server/raids.json, read at startup and again within 2 s of a change (extension X23), is
// edited here through forms, quest by quest: the route enemy groups, the stats of each boss's
// parts, the drops of the parts. Each save replaces a single entry of the file (a quest, or a
// boss's drops) in the current file, has it validated as a dry run by the server's reader
// (forge.ValidateRaids and the dry run of the battles, through the overlay), shows the
// differences, then writes it through the overlay (optimistic concurrency, version, audit). A quest the file does not describe
// starts from the code's values, or from another quest. The raid tables (F_RAID_*) do not
// change: no new quest here (batch AT8b).

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/archive"
	"bfserver/internal/forge"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const (
	raidsContentPath = "/challenges/raids/content"
	// raidWireMax caps HP, ATK, DEF and AI, read as int32 by the client; raidIDMax caps a
	// monster id.
	raidWireMax uint64 = 2147483647
	raidIDMax   uint64 = 4294967295
	// raidSlots is the number of enemies in a group; raidDropSlots the empty drop lines offered
	// on top of the written ones; raidDropMax the reader's cap.
	raidSlots     = 6
	raidDropSlots = 2
	raidDropMax   = 16
	raidMaxSkills = 32
	raidMaxName   = 64
)

// raidsConflict is the problem of a page whose file changed since it was opened.
func raidsConflict(c *webadmin.Ctx) string {
	return c.T("Conflict: server/raids.json has changed since this page was opened (another tab, another account, an external tool, an import). Nothing was written: review the differences with the current content, then reload the page.")
}

// clientLacksUnit is the E24 fix (replaced by the tests).
var clientLacksUnit = forge.ClientLacksUnit

// raidElements are the elements of a boss part (1 to 6).
var raidElements = []i18n.Msg{tr.N("Fire"), tr.N("Water"), tr.N("Earth"), tr.N("Thunder"), tr.N("Light"), tr.N("Dark")}

// raidElementOptions returns the elements as the options of a list, in the language of c.
func raidElementOptions(c *webadmin.Ctx) []option {
	out := make([]option, len(raidElements))
	for i, e := range raidElements {
		out[i] = option{strconv.Itoa(i + 1), c.Text(e)}
	}
	return out
}

func raidElementName(c *webadmin.Ctx, e uint32) string {
	if e >= 1 && int(e) <= len(raidElements) {
		return c.Text(raidElements[e-1])
	}
	return ""
}

// raidErr is an error of a raids form; En: the text is the server reader's, in English.
type raidErr struct {
	Field, Msg string
	En         bool
}

type raidErrs []raidErr

func (l *raidErrs) add(field, msg string) { *l = append(*l, raidErr{Field: field, Msg: msg}) }

// For returns the field's error ("": none).
func (l raidErrs) For(field string) string {
	for _, e := range l {
		if e.Field == field {
			return e.Msg
		}
	}
	return ""
}

// Find returns the field's error, nil if it has none (templates).
func (l raidErrs) Find(field string) *raidErr {
	for i := range l {
		if l[i].Field == field {
			return &l[i]
		}
	}
	return nil
}

// Has reports whether an error concerns a field starting with prefix (an enemy, a part).
func (l raidErrs) Has(prefix string) bool {
	for _, e := range l {
		if strings.HasPrefix(e.Field, prefix) {
			return true
		}
	}
	return false
}

// ---- Views -----------------------------------------------------------------------------

type raidsMissionHead struct {
	ID      int32
	Name    string
	Class   int64
	MapName string
	Src     string // the picture of its map
}

// Href is the quest's page.
func (h raidsMissionHead) Href() string { return raidsContentPath + "/" + itoa(int64(h.ID)) }

// raidsPage is what every page of the raid content carries.
type raidsPage struct {
	Tabs     []tab
	Enabled  bool // the overlay is enabled
	CanWrite bool
	Files    []fileView
	Base     string
	Mission  raidsMissionHead
	Errors   raidErrs
	Report   *overlay.Report
}

type raidsListRow struct {
	raidsMissionHead
	Bosses     int
	FileGroups int
	FileBosses int
	FileDrops  int
	InFile     bool
	// What the last reading took: route groups, bosses with stats from the file, bosses with
	// drops.
	ServedGroups int
	ServedBosses int
	ServedDrops  int
}

// Changed: the file says something of the quest; Waiting: not all of it is served.
func (r raidsListRow) Changed() bool { return r.InFile || r.FileDrops > 0 }

func (r raidsListRow) Waiting() bool {
	return r.FileGroups != r.ServedGroups || r.FileBosses != r.ServedBosses || r.FileDrops != r.ServedDrops
}

type raidsListView struct {
	raidsPage
	Rows    []raidsListRow
	Touched int // quests the file changes
	Origin  admincore.RaidOrigin
	Problem string // the file cannot be read by the forms
	// Others are the bosses with drops in the file that no raid mission names.
	Others []int32
}

type raidsEnemyRow struct {
	Name string
	Hp   uint32
}

type raidsGroupRow struct {
	Index   int
	Name    string
	Enemies []raidsEnemyRow
}

type raidsPartRow struct {
	ID      uint32
	Body    bool
	Name    string
	Element string
	Hp      uint32
	Atk     uint32
	Def     uint32
	Ai      uint32
}

type raidsBossRow struct {
	ID          int32
	Name        string
	InFile      bool // stats written in the file
	Served      bool // stats of the file served (taken at the last reading)
	Parts       []raidsPartRow
	DropLines   int
	HasDrops    bool
	DropsServed bool
	Elsewhere   int32 // described by another mission's quest
}

type raidsQuestView struct {
	raidsPage
	InFile       bool
	QuestName    string
	Groups       []raidsGroupRow
	CodeGroups   []raidsGroupRow
	ServedGroups int
	Bosses       []raidsBossRow
	Sources      []option
	Source       string
}

// raidMonsterForm is a monster as entered (route enemy "e1", part "p1").
type raidMonsterForm struct {
	Prefix  string
	Legend  string
	Part    bool
	Body    bool
	Open    bool
	ID      string
	Name    string
	Unit    string
	Pos     string
	Element string
	Hp      string
	Atk     string
	Def     string
	Ai      string
	ActMin  string
	ActMax  string
	Skills  string
	Resists [6]string
	// UnitName and AiName are what the entered unit and AI refer to; AiUnknown: the AI is not
	// in service.
	UnitName  string
	AiName    string
	AiUnknown bool
}

// raidResists are the six resistances, in raids.json order.
var raidResists = []struct {
	Key   string
	Label i18n.Msg
}{
	{"poison", same("Poison")}, {"weak", tr.N("Weakness")}, {"sick", tr.N("Sickness")}, {"injury", tr.N("Injury")},
	{"curse", tr.N("Curse")}, {"paralysis", tr.N("Paralysis")},
}

type raidResistField struct {
	ID    string
	Label i18n.Msg
	Value string
}

// ResistFields returns the six resistance fields, for the template.
func (f raidMonsterForm) ResistFields() []raidResistField {
	out := make([]raidResistField, len(raidResists))
	for i, r := range raidResists {
		out[i] = raidResistField{ID: f.Prefix + "-res-" + r.Key, Label: r.Label, Value: f.Resists[i]}
	}
	return out
}

type raidsGroupView struct {
	raidsPage
	New       bool
	Index     int
	Name      string
	Slots     []raidMonsterForm
	Ais       []archive.AiName
	Elements  []option
	CodeFirst int // the quest has no route in the file: code groups replaced
	Model     string
}

type raidsBossView struct {
	raidsPage
	Boss     gmeraid.OriginBossInfo
	InFile   bool
	FromCode bool
	Parts    []raidMonsterForm
	Ais      []archive.AiName
	Elements []option
}

type raidDropForm struct {
	Prefix   string
	Item     string
	Count    string
	Rate     string
	ItemName string
	Src      string // the picture of the item
}

type raidPartDropsForm struct {
	Prefix     string
	Legend     string
	MonsterID  uint32
	Guaranteed []raidDropForm
	Random     []raidDropForm
}

type raidsDropsView struct {
	raidsPage
	Boss   gmeraid.OriginBossInfo
	InFile bool
	Served bool
	Parts  []raidPartDropsForm
}

// ---- Shared ----------------------------------------------------------------------------

// raidsMission returns the raid mission of the URL; false (page written)
// if it does not exist.
// raidsHead names a raid quest, with the picture of its map.
func (m *module) raidsHead(mi admincore.RaidMissionInfo) raidsMissionHead {
	return raidsMissionHead{ID: int32(mi.ID), Name: mi.Name, Class: mi.Class, MapName: mi.MapName,
		Src: m.picture(fmt.Sprintf("raid/raid_map/raid_map%03d_01.jpg", mi.MapID))}
}

func (m *module) raidsMission(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (raidsMissionHead, bool) {
	id, err := strconv.ParseInt(r.PathValue("mission"), 10, 32)
	if err == nil && id > 0 {
		for _, cl := range admincore.RaidClasses() {
			for _, mi := range cl.Missions {
				if mi.ID == id {
					head := m.raidsHead(mi)
					if draft := m.workshopRaidQuest(r, head.ID); draft != 0 {
						m.workshopOwned(w, r, c, head, draft)
						return raidsMissionHead{}, false
					}
					return head, true
				}
			}
		}
	}
	m.message(w, r, c, sectionChallenges, http.StatusNotFound, messageView{Icon: "swords", Title: c.T("Raid quest not found"),
		Text: c.T("No raid mission (raid_mission_mst) has this number. This form edits the existing quests; it does not create any."),
		Href: raidsContentPath, Link: c.T("All the raid quests")})
	return raidsMissionHead{}, false
}

// raidsBoss returns the boss of the URL, if it is a boss of the mission.
func (m *module) raidsBoss(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, head raidsMissionHead) (gmeraid.OriginBossInfo, bool) {
	id, err := strconv.ParseInt(r.PathValue("boss"), 10, 32)
	if err == nil {
		for _, b := range gmeraid.MissionBosses(head.ID) {
			if int64(b.ID) == id {
				return b, true
			}
		}
	}
	m.message(w, r, c, sectionChallenges, http.StatusNotFound, messageView{Icon: "swords", Title: c.T("Boss not found"),
		Text: c.T("This boss is not a boss of the quest (RaidMissionBossMst)."), Href: head.Href(), Link: c.T("Quest %s", head.Name)})
	return gmeraid.OriginBossInfo{}, false
}

// raidsPageOf returns a page's base; the overlay in service, nil if it is disabled.
func (m *module) raidsPageOf(r *http.Request, c *webadmin.Ctx, head raidsMissionHead) (raidsPage, *overlay.Service) {
	s := m.overlay()
	p := raidsPage{Tabs: tabs(sectionChallenges, "/challenges/raids"), Enabled: s != nil,
		CanWrite: s != nil && c.Account.Can(adminauth.PermContentWrite), Mission: head}
	if s != nil {
		p.Files, _ = m.fileViews(r, s, overlay.PathRaids)
	}
	return p, s
}

// raidsFile returns the overlay's file (empty if it is disabled).
func raidsFile(s *overlay.Service) (*overlay.RaidsFile, error) {
	if s == nil {
		return &overlay.RaidsFile{}, nil
	}
	return s.Raids()
}

func (m *module) renderRaids(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, name, title string, data any,
	report *overlay.Report, problem string, crumbs ...web.Crumb) {
	all := append([]web.Crumb{{Label: "Raids", Href: "/challenges/raids"}, {Label: c.T("Content"), Href: raidsContentPath}}, crumbs...)
	if len(crumbs) == 0 {
		all[1].Href = ""
	}
	p := m.page(r, c, sectionChallenges, title, all...)
	if problem != "" {
		p.Problem = problem
	} else if report != nil && report.Conflict {
		p.Problem = raidsConflict(c)
	}
	p.Data = data
	m.render(w, r, status, name, p)
}

func (m *module) raidsOff(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, back string) {
	m.message(w, r, c, sectionChallenges, http.StatusConflict, messageView{Icon: "layers", Title: c.T("Overlay disabled"),
		Text: c.T("BF_BALANCE_ROOT is empty: the balance overlay is disabled, the admin does not write server/raids.json. The raids are those of the server's code."),
		Href: back, Link: c.T("Back")})
}

// raidsCommit validates f as a dry run (prepared on the fingerprint base) and, for write,
// writes it. done: written (or nothing to write, unchanged), the caller redirects the page;
// otherwise status and problem tell the page to render, rep the preview.
func (m *module) raidsCommit(r *http.Request, c *webadmin.Ctx, s *overlay.Service, f *overlay.RaidsFile, base string, write bool,
	summary i18n.Msg) (rep *overlay.Report, done, unchanged bool, status int, problem string, err error) {
	change, err := s.RaidsChange(f, base)
	if err != nil {
		return nil, false, false, 0, "", err
	}
	rep, err = s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		return nil, false, false, 0, "", err
	}
	if rep.Blocked {
		return rep, false, false, http.StatusUnprocessableEntity, "", nil
	}
	if !write {
		return rep, false, false, http.StatusOK, "", nil
	}
	results, wrep, err := s.Write(r.Context(), overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}, overlay.OriginAdmin,
		i18n.Encode(summary), []overlay.Change{change})
	if err != nil {
		if wrep != nil {
			rep = wrep
		}
		var conflict *overlay.ConflictError
		var refused *overlay.RefusedError
		switch {
		case errors.As(err, &conflict):
			return rep, false, false, http.StatusConflict, raidsConflict(c), nil
		case errors.As(err, &refused):
			return rep, false, false, http.StatusUnprocessableEntity, dryRunRefused(c), nil
		}
		return nil, false, false, 0, "", err
	}
	return rep, true, len(results) == 0, 0, "", nil
}

// blockedErrs puts the reader's rejection on the field it designates (field returns the
// field of a message, "": the form's first field, first).
func blockedErrs(rep *overlay.Report, errs *raidErrs, first string, field func(msg string) string) {
	if rep == nil || !rep.Blocked {
		return
	}
	for _, f := range rep.Files {
		if !f.Blocking || f.After.Error == "" {
			continue
		}
		target := first
		if field != nil {
			if t := field(f.After.Error); t != "" {
				target = t
			}
		}
		*errs = append(*errs, raidErr{Field: target, Msg: f.After.Error, En: true})
	}
}

var raidMonsterRe = regexp.MustCompile(`Monster (\d+)`)

// monsterField returns the field that a reader's rejection targets in the entered monsters
// ("": none).
func monsterField(slots []raidMonsterForm) func(string) string {
	return func(msg string) string {
		match := raidMonsterRe.FindStringSubmatch(msg)
		if match == nil {
			if strings.Contains(msg, "dry run: ais") {
				return firstFilled(slots, "-ai")
			}
			if strings.Contains(msg, "dry run: monsters") {
				return firstFilled(slots, "-unit")
			}
			if strings.Contains(msg, "dry run: battle_skills") {
				return firstFilled(slots, "-skills")
			}
			return ""
		}
		for _, s := range slots {
			if strings.TrimSpace(s.ID) != match[1] {
				continue
			}
			for _, k := range []struct{ word, field string }{{"hp", "-hp"}, {"atk", "-atk"}, {"def", "-def"}, {"ai_id", "-ai"},
				{"act_", "-act-min"}, {"unit_id", "-unit"}, {"position", "-position"}, {"element", "-element"}, {"skill", "-skills"},
				{"ailment", "-res-poison"}, {"name", "-name"}} {
				if strings.Contains(msg, k.word) {
					if k.field == "-unit" && s.Part || k.field == "-position" && s.Part || k.field == "-element" && !s.Part {
						continue
					}
					return s.Prefix + k.field
				}
			}
			return s.Prefix + "-hp"
		}
		return ""
	}
}

// firstFilled returns the suffix field of the first entered monster ("": none; a boss part
// has no unit).
func firstFilled(slots []raidMonsterForm, suffix string) string {
	for _, s := range slots {
		if s.Open && !(s.Part && suffix == "-unit") {
			return s.Prefix + suffix
		}
	}
	return ""
}

// raidNumber parses an entered integer, from 0 to max; thousands spaces are allowed.
func raidNumber(text string, max uint64) (uint64, bool) {
	text = strings.NewReplacer(" ", "", " ", "", " ", "", " ", "").Replace(strings.TrimSpace(text))
	if text == "" {
		return 0, false
	}
	n, err := strconv.ParseUint(text, 10, 64)
	return n, err == nil && n <= max
}

func u32(n uint32) string { return strconv.FormatUint(uint64(n), 10) }

// partLegend returns "Body 9001", "Part 9002".
func partLegend(c *webadmin.Ctx, p gmeraid.OriginPartInfo) string {
	if p.Body {
		return c.T("Body %d", p.MonsterID)
	}
	return c.T("Part %d", p.MonsterID)
}

// skillsText returns a monster's skills, "2000:1, 6690" (:1: displayed name).
func skillsText(skills []overlay.RaidsSkillDoc) string {
	parts := make([]string, 0, len(skills))
	for _, s := range skills {
		t := u32(s.SkillID)
		if s.ShowName {
			t += ":1"
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, ", ")
}

// parseSkills reads "2000:1, 6690" (commas, semicolons, @ or spaces); false for a text that
// cannot be read.
func parseSkills(text string) ([]overlay.RaidsSkillDoc, bool) {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return r == ',' || r == ';' || r == '@' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	var out []overlay.RaidsSkillDoc
	for _, f := range fields {
		id, flag, hasFlag := strings.Cut(f, ":")
		n, ok := raidNumber(id, raidIDMax)
		if !ok || n == 0 || (hasFlag && flag != "0" && flag != "1") {
			return nil, false
		}
		out = append(out, overlay.RaidsSkillDoc{SkillID: uint32(n), ShowName: hasFlag && flag == "1"})
	}
	return out, len(out) <= raidMaxSkills
}

// aiIndex returns the AIs in service, by id.
func aiIndex() ([]archive.AiName, map[uint32]string) {
	list := archive.MissionArchiverInstance().AiNames()
	byID := make(map[uint32]string, len(list))
	for _, a := range list {
		byID[a.ID] = a.Name
	}
	return list, byID
}

// monsterFormOf turns a written monster into a form.
func (m *module) monsterFormOf(prefix, legend string, part bool, d overlay.RaidsMonsterDoc, ais map[uint32]string) raidMonsterForm {
	f := raidMonsterForm{Prefix: prefix, Legend: legend, Part: part, Open: true, ID: u32(d.ID), Name: d.Name, Hp: u32(d.Hp),
		Atk: u32(d.Atk), Def: u32(d.Def), Ai: u32(d.AiID), ActMin: u32(d.ActMin), ActMax: u32(d.ActMax), Skills: skillsText(d.Skills)}
	if part {
		f.Element = u32(d.Element)
	} else {
		f.Unit, f.Pos = u32(d.UnitID), d.Position
	}
	if r := d.Resists; r != nil {
		f.Resists = [6]string{u32(r.Poison), u32(r.Weak), u32(r.Sick), u32(r.Injury), u32(r.Curse), u32(r.Paralysis)}
	}
	m.monsterNames(&f, ais)
	return f
}

// monsterNames fills in the name of the entered unit and AI.
func (m *module) monsterNames(f *raidMonsterForm, ais map[uint32]string) {
	f.UnitName, f.AiName, f.AiUnknown = "", "", false
	if n, ok := raidNumber(f.Unit, raidIDMax); ok && n > 0 && n <= 1<<31-1 {
		if u, found := m.catalog().Unit(int32(n)); found {
			f.UnitName = u.Name
		}
	}
	if n, ok := raidNumber(f.Ai, raidIDMax); ok && n > 0 {
		name, found := ais[uint32(n)]
		f.AiName, f.AiUnknown = name, !found && len(ais) > 0
	}
}

// readMonster reads monster f.Prefix of the submitted form; false for a route enemy slot
// left empty. Errors go in errs, on their field.
func (m *module) readMonster(r *http.Request, c *webadmin.Ctx, f *raidMonsterForm, errs *raidErrs, ais map[uint32]string) (overlay.RaidsMonsterDoc, bool) {
	field := func(s string) string { return f.Prefix + "-" + s }
	get := func(s string) string { return strings.TrimSpace(r.PostFormValue(field(s))) }
	if !f.Part {
		f.ID = get("id")
	}
	f.Name, f.Hp, f.Atk, f.Def, f.Ai = get("name"), get("hp"), get("atk"), get("def"), get("ai")
	f.ActMin, f.ActMax, f.Skills = get("act-min"), get("act-max"), get("skills")
	if f.Part {
		f.Element = get("element")
	} else {
		f.Unit, f.Pos = get("unit"), get("position")
	}
	empty := true
	for i, rr := range raidResists {
		f.Resists[i] = get("res-" + rr.Key)
		empty = empty && f.Resists[i] == ""
	}
	if !f.Part && empty && f.ID == "" && f.Name == "" && f.Unit == "" && f.Pos == "" && f.Hp == "" && f.Atk == "" && f.Def == "" &&
		f.Ai == "" && f.ActMin == "" && f.ActMax == "" && f.Skills == "" {
		f.Open = false
		return overlay.RaidsMonsterDoc{}, false
	}
	f.Open = true
	m.monsterNames(f, ais)
	var d overlay.RaidsMonsterDoc
	if n, ok := raidNumber(f.ID, raidIDMax); ok && n > 0 {
		d.ID = uint32(n)
	} else {
		errs.add(field("id"), c.T("The monster id is a whole number from 1 to 4 294 967 295: it names its monster row in the battle."))
	}
	if f.Name == "" || len(f.Name) > raidMaxName {
		errs.add(field("name"), c.T("The name is 1 to 64 bytes long (a Japanese character counts as 3)."))
	}
	d.Name = f.Name
	if f.Part {
		if n, ok := raidNumber(f.Element, 6); ok && n >= 1 {
			d.Element = uint32(n)
		} else {
			errs.add(field("element"), c.T("Choose the element of the part."))
		}
	} else {
		if n, ok := raidNumber(f.Unit, raidWireMax); ok && n > 0 {
			d.UnitID = uint32(n)
			// E24 fix: a unit the client does not know.
			if clientLacksUnit(d.UnitID) {
				errs.add(field("unit"), c.T("Unit %s is unknown to the client: showing it in battle may crash its game (fix E24); import its bundle first (server/client_units.json) or publish it through the workshop.", f.Unit))
			}
		} else {
			errs.add(field("unit"), c.T("The unit is the id of a unit of the archive (unit.json): it draws the enemy and gives its element."))
		}
		if !raidPosition(f.Pos) {
			errs.add(field("position"), c.T("The position is written \"x:y\" in digits, like 180:302."))
		}
		d.Position = f.Pos
	}
	if n, ok := raidNumber(f.Hp, raidWireMax); ok && n >= 1 {
		d.Hp = uint32(n)
	} else {
		errs.add(field("hp"), c.T("The HP are a whole number from 1 to 2 147 483 647 (the client reads them as int32)."))
	}
	if n, ok := raidNumber(f.Atk, raidWireMax); ok {
		d.Atk = uint32(n)
	} else {
		errs.add(field("atk"), c.T("The ATK is a whole number from 0 to 2 147 483 647."))
	}
	if n, ok := raidNumber(f.Def, raidWireMax); ok {
		d.Def = uint32(n)
	} else {
		errs.add(field("def"), c.T("The DEF is a whole number from 0 to 2 147 483 647."))
	}
	if n, ok := raidNumber(f.Ai, raidWireMax); ok && n >= 1 {
		d.AiID = uint32(n)
	} else {
		errs.add(field("ai"), c.T("The AI is the id of an AI of ai.json in service, 1 or more."))
	}
	lo, okMin := raidNumber(f.ActMin, raidWireMax)
	hi, okMax := raidNumber(f.ActMax, raidWireMax)
	switch {
	case !okMin:
		errs.add(field("act-min"), c.T("The minimum number of actions is a whole number, 0 or more."))
	case !okMax || hi < 1:
		errs.add(field("act-max"), c.T("The maximum number of actions is a whole number, 1 or more."))
	case lo > hi:
		errs.add(field("act-min"), c.T("The minimum of actions does not exceed the maximum (%s).", f.ActMax))
	}
	d.ActMin, d.ActMax = uint32(lo), uint32(hi)
	if skills, ok := parseSkills(f.Skills); ok {
		d.Skills = skills
	} else {
		errs.add(field("skills"), c.T("The skills are ids of skill_mst separated by commas, 32 at most; \":1\" after an id shows its name in battle (example: 2000:1, 6690)."))
	}
	if !empty {
		var six [6]uint32
		ok := true
		for i, v := range f.Resists {
			n, valid := raidNumber(v, 100)
			ok = ok && valid
			six[i] = uint32(n)
		}
		if ok {
			d.Resists = &overlay.RaidsResistsDoc{Poison: six[0], Weak: six[1], Sick: six[2], Injury: six[3], Curse: six[4], Paralysis: six[5]}
		} else {
			errs.add(field("res-poison"), c.T("The resistances are six percentages from 0 to 100, all filled in or all empty."))
		}
	}
	return d, true
}

// raidPosition checks "x:y", the form the reader accepts.
func raidPosition(position string) bool {
	x, y, ok := strings.Cut(position, ":")
	digits := func(s string) bool {
		for _, c := range s {
			if c < '0' || c > '9' {
				return false
			}
		}
		return s != ""
	}
	return ok && digits(x) && digits(y) && len(position) <= 12
}

// ---- Quest list ------------------------------------------------------------------------

func (m *module) raidsContent(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	base, s := m.raidsPageOf(r, c, raidsMissionHead{})
	v := raidsListView{raidsPage: base, Origin: admincore.RaidOriginStatus()}
	f, err := raidsFile(s)
	if err != nil {
		var form *overlay.ErrForm
		if !errors.As(err, &form) {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
		v.Problem, f = c.Text(form.Why), &overlay.RaidsFile{}
	}
	v.Base = f.SHA
	quests := map[int32]overlay.RaidsSummary{}
	for _, q := range f.Quests() {
		quests[q.MissionID] = q
	}
	drops := map[int32]bool{}
	for _, b := range f.DropBosses() {
		drops[b] = true
	}
	named := map[int32]bool{}
	for _, cl := range admincore.RaidClasses() {
		for _, mi := range cl.Missions {
			row := raidsListRow{raidsMissionHead: m.raidsHead(mi),
				ServedGroups: mi.OriginRoute, ServedBosses: len(mi.OriginBosses), ServedDrops: len(mi.DropBosses)}
			bosses := gmeraid.MissionBosses(row.ID)
			row.Bosses = len(bosses)
			for _, b := range bosses {
				named[b.ID] = true
				if drops[b.ID] {
					row.FileDrops++
				}
			}
			if q, ok := quests[row.ID]; ok {
				row.InFile, row.FileGroups, row.FileBosses = true, q.Groups, len(q.Bosses)
			}
			if row.Changed() {
				v.Touched++
			}
			v.Rows = append(v.Rows, row)
		}
	}
	for _, b := range f.DropBosses() {
		if !named[b] {
			v.Others = append(v.Others, b)
		}
	}
	m.renderRaids(w, r, c, http.StatusOK, "raids-content", c.T("Raids: content"), v, nil, "")
}

// ---- One quest -------------------------------------------------------------------------

func groupRows(groups []overlay.RaidsGroupDoc) []raidsGroupRow {
	out := make([]raidsGroupRow, 0, len(groups))
	for i, g := range groups {
		row := raidsGroupRow{Index: i + 1, Name: g.Name}
		for _, e := range g.Monsters {
			row.Enemies = append(row.Enemies, raidsEnemyRow{Name: e.Name, Hp: e.Hp})
		}
		out = append(out, row)
	}
	return out
}

func codeGroupDocs(mission int32) []overlay.RaidsGroupDoc {
	var out []overlay.RaidsGroupDoc
	for _, g := range gmeraid.CodeRouteGroups(mission) {
		out = append(out, overlay.RaidsGroupOf(g))
	}
	return out
}

// questView builds the page of a quest, from the file f.
func (m *module) questView(r *http.Request, c *webadmin.Ctx, head raidsMissionHead, base raidsPage, f *overlay.RaidsFile) (raidsQuestView, error) {
	v := raidsQuestView{raidsPage: base}
	v.Base = f.SHA
	q, inFile, err := f.Quest(head.ID)
	if err != nil {
		return v, err
	}
	v.InFile, v.QuestName = inFile, q.Name
	v.Groups = groupRows(q.Route)
	code := codeGroupDocs(head.ID)
	if len(q.Route) == 0 {
		v.CodeGroups = groupRows(code)
	}
	applied := forge.RaidsApplied()
	if applied != nil {
		v.ServedGroups = len(applied.Routes[head.ID])
	}
	// Which boss is described by which quest of the file.
	describedBy := map[int32]int32{}
	for _, sum := range f.Quests() {
		for _, b := range sum.Bosses {
			describedBy[b] = sum.MissionID
		}
	}
	for _, b := range gmeraid.MissionBosses(head.ID) {
		row := raidsBossRow{ID: b.ID, Name: b.Name}
		parts := map[uint32]overlay.RaidsMonsterDoc{}
		if desc := q.Boss(b.ID); desc != nil {
			row.InFile = true
			for _, p := range desc.Parts {
				parts[p.ID] = p
			}
		} else {
			for _, p := range gmeraid.CodeBossParts(head.ID, b.ID) {
				parts[p.ID] = overlay.RaidsMonsterOf(p)
			}
			if other, ok := describedBy[b.ID]; ok && other != head.ID {
				row.Elsewhere = other
			}
		}
		for _, p := range b.Parts {
			d := parts[p.MonsterID]
			row.Parts = append(row.Parts, raidsPartRow{ID: p.MonsterID, Body: p.Body, Name: d.Name, Element: raidElementName(c, d.Element),
				Hp: d.Hp, Atk: d.Atk, Def: d.Def, Ai: d.AiID})
		}
		if applied != nil {
			row.Served = applied.Bosses[b.ID] != nil
			row.DropsServed = applied.Drops[b.ID] != nil
		}
		drops, has, err := f.Drops(b.ID)
		if err != nil {
			return v, err
		}
		row.HasDrops = has
		for _, p := range drops.Parts {
			row.DropLines += len(p.Guaranteed) + len(p.Random)
		}
		v.Bosses = append(v.Bosses, row)
	}
	v.Sources = []option{{"code", c.T("the code's values (%d archive wave(s))", len(code))}}
	for _, sum := range f.Quests() {
		if sum.MissionID != head.ID && sum.Groups > 0 {
			label := c.T("quest %d (%d group(s))", sum.MissionID, sum.Groups)
			if sum.Name != "" {
				label = c.T("quest %d \"%s\" (%d group(s))", sum.MissionID, sum.Name, sum.Groups)
			}
			v.Sources = append(v.Sources, option{itoa(int64(sum.MissionID)), label})
		}
	}
	v.Source = "code"
	return v, nil
}

func (m *module) raidsQuest(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	head, ok := m.raidsMission(w, r, c)
	if !ok {
		return
	}
	base, s := m.raidsPageOf(r, c, head)
	f, err := raidsFile(s)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	v, err := m.questView(r, c, head, base, f)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	m.renderRaids(w, r, c, http.StatusOK, "raids-quest", c.T("Raid quest: %s", head.Name), v, nil, "", web.Crumb{Label: head.Name})
}

// saveRaidsQuest saves a quest's whole route (filled with the code's values or another
// quest's, or given back to the code), or the quest removed from the file.
func (m *module) saveRaidsQuest(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	head, ok := m.raidsMission(w, r, c)
	if !ok {
		return
	}
	base, s := m.raidsPageOf(r, c, head)
	if s == nil {
		m.raidsOff(w, r, c, head.Href())
		return
	}
	f, err := s.Raids()
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	q, inFile, err := f.Quest(head.ID)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	if !inFile {
		q = overlay.RaidsQuestDoc{MissionID: head.ID, Name: clipBytes(head.Name, raidMaxName)}
	}
	what, op, source := r.PostFormValue("what"), r.PostFormValue("op"), strings.TrimSpace(r.PostFormValue("source"))
	sha := r.PostFormValue("base")
	var errs raidErrs
	render := func(status int, problem string, rep *overlay.Report, shown *overlay.RaidsFile) {
		v, err := m.questView(r, c, head, base, shown)
		if err != nil {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
		v.Base, v.Errors, v.Report = sha, errs, rep
		if source != "" {
			v.Source = source
		}
		m.renderRaids(w, r, c, status, "raids-quest", c.T("Raid quest: %s", head.Name), v, rep, problem, web.Crumb{Label: head.Name})
	}
	summary := tr.M("original raids: quest %d", head.ID)
	switch what {
	case "remove":
		if !inFile {
			errs.add("title-route", c.T("The file does not describe this quest: it already serves the code's values."))
			render(http.StatusUnprocessableEntity, "", nil, f)
			return
		}
		f.RemoveQuest(head.ID)
		summary = tr.M("original raids: quest %d removed (code values)", head.ID)
		op = "save"
	case "route-code":
		if len(q.Route) == 0 {
			errs.add("title-route", c.T("The route of this quest is not in the file: the game already serves the code's waves."))
			render(http.StatusUnprocessableEntity, "", nil, f)
			return
		}
		q.Route = nil
		summary = tr.M("original raids: quest %d, route given back to the code", head.ID)
		op = "save"
	default:
		var groups []overlay.RaidsGroupDoc
		if source == "code" {
			groups = codeGroupDocs(head.ID)
			summary = tr.M("original raids: quest %d, route: code values", head.ID)
		} else if id, ok := wholeNumber(source); ok && int32(id) != head.ID {
			other, found, err := f.Quest(int32(id))
			if err != nil {
				m.fail(w, r, c, sectionChallenges, err)
				return
			}
			if found {
				groups = other.Route
			}
			summary = tr.M("original raids: quest %d, route: copy of quest %d", head.ID, id)
		}
		if len(groups) == 0 {
			errs.add("source", c.T("Choose where the route comes from: the code's values, or another quest of the file that has groups."))
			render(http.StatusUnprocessableEntity, "", nil, f)
			return
		}
		q.Route = groups
	}
	current, err := s.Raids() // the page shows the current file, the preview the change
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	if what != "remove" {
		if err := f.SetQuest(q); err != nil {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
	}
	rep, done, unchanged, status, problem, err := m.raidsCommit(r, c, s, f, sha, op == "save", summary)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	if done {
		seeOther(w, r, head.Href()+"?"+url.Values{"done": {doneCode(unchanged)}}.Encode())
		return
	}
	blockedErrs(rep, &errs, "source", nil)
	render(status, problem, rep, current)
}

func doneCode(unchanged bool) string {
	if unchanged {
		return "unchanged"
	}
	return "raids"
}

// clipBytes returns a text held to n bytes, cut on a whole character.
func clipBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// ---- A route group ---------------------------------------------------------------------

// groupIndex returns the group of the URL (1 and up), 0 for "new"; false otherwise.
func groupIndex(r *http.Request, count int) (int, bool) {
	raw := r.PathValue("group")
	if raw == "new" {
		return 0, true
	}
	n, err := strconv.Atoi(raw)
	return n, err == nil && n >= 1 && n <= count
}

func (m *module) groupNotFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, head raidsMissionHead) {
	m.message(w, r, c, sectionChallenges, http.StatusNotFound, messageView{Icon: "swords", Title: c.T("Group not found"),
		Text: c.T("The route of this quest in server/raids.json has no group with this number."), Href: head.Href(), Link: c.T("Quest %s", head.Name)})
}

// groupSlots returns the six enemy slots, filled with the group's monsters.
func (m *module) groupSlots(c *webadmin.Ctx, g overlay.RaidsGroupDoc, ais map[uint32]string) []raidMonsterForm {
	slots := make([]raidMonsterForm, raidSlots)
	for i := range slots {
		prefix := "e" + strconv.Itoa(i+1)
		legend := c.T("Enemy %d", i+1)
		if i < len(g.Monsters) {
			slots[i] = m.monsterFormOf(prefix, legend, false, g.Monsters[i], ais)
		} else {
			slots[i] = raidMonsterForm{Prefix: prefix, Legend: legend}
		}
	}
	return slots
}

// groupModel returns the group a new group starts from (?template=code:N or file:M:N).
func groupModel(f *overlay.RaidsFile, mission int32, model string) (overlay.RaidsGroupDoc, bool) {
	parts := strings.Split(model, ":")
	switch {
	case len(parts) == 2 && parts[0] == "code":
		n, err := strconv.Atoi(parts[1])
		groups := codeGroupDocs(mission)
		if err == nil && n >= 1 && n <= len(groups) {
			return groups[n-1], true
		}
	case len(parts) == 3 && parts[0] == "file":
		id, err1 := strconv.ParseInt(parts[1], 10, 32)
		n, err2 := strconv.Atoi(parts[2])
		if err1 == nil && err2 == nil {
			if q, ok, err := f.Quest(int32(id)); err == nil && ok && n >= 1 && n <= len(q.Route) {
				return q.Route[n-1], true
			}
		}
	}
	return overlay.RaidsGroupDoc{}, false
}

func (m *module) raidsGroup(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	head, ok := m.raidsMission(w, r, c)
	if !ok {
		return
	}
	base, s := m.raidsPageOf(r, c, head)
	f, err := raidsFile(s)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	q, _, err := f.Quest(head.ID)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	idx, ok := groupIndex(r, len(q.Route))
	if !ok {
		m.groupNotFound(w, r, c, head)
		return
	}
	list, ais := aiIndex()
	v := raidsGroupView{raidsPage: base, New: idx == 0, Index: idx, Ais: list, Elements: raidElementOptions(c)}
	v.Base = f.SHA
	g := overlay.RaidsGroupDoc{}
	if idx > 0 {
		g = q.Route[idx-1]
	} else if model := r.URL.Query().Get("template"); model != "" {
		if from, found := groupModel(f, head.ID, model); found {
			g, v.Model = from, model
		}
	}
	if len(q.Route) == 0 {
		v.CodeFirst = len(codeGroupDocs(head.ID))
	}
	v.Name, v.Slots = g.Name, m.groupSlots(c, g, ais)
	m.renderGroup(w, r, c, http.StatusOK, v, nil, "")
}

func (m *module) renderGroup(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v raidsGroupView, rep *overlay.Report, problem string) {
	label, title := c.T("New group"), c.T("%s: new route group", v.Mission.Name)
	if !v.New {
		label, title = c.T("Group %d", v.Index), c.T("%s: route group %d", v.Mission.Name, v.Index)
	}
	v.Report = rep
	m.renderRaids(w, r, c, status, "raids-group", title, v, rep, problem,
		web.Crumb{Label: v.Mission.Name, Href: v.Mission.Href()}, web.Crumb{Label: label})
}

func (m *module) saveRaidsGroup(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	head, ok := m.raidsMission(w, r, c)
	if !ok {
		return
	}
	base, s := m.raidsPageOf(r, c, head)
	if s == nil {
		m.raidsOff(w, r, c, head.Href())
		return
	}
	f, err := s.Raids()
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	q, inFile, err := f.Quest(head.ID)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	idx, ok := groupIndex(r, len(q.Route))
	if !ok {
		m.groupNotFound(w, r, c, head)
		return
	}
	if !inFile {
		q = overlay.RaidsQuestDoc{MissionID: head.ID, Name: clipBytes(head.Name, raidMaxName)}
	}
	list, ais := aiIndex()
	op := r.PostFormValue("op")
	v := raidsGroupView{raidsPage: base, New: idx == 0, Index: idx, Ais: list, Elements: raidElementOptions(c)}
	v.Base = r.PostFormValue("base")
	if len(q.Route) == 0 {
		v.CodeFirst = len(codeGroupDocs(head.ID))
	}
	v.Name = strings.TrimSpace(r.PostFormValue("name"))
	v.Slots = m.groupSlots(c, overlay.RaidsGroupDoc{}, ais)
	summary := tr.M("original raids: quest %d, route group %d", head.ID, idx)
	if op == "remove" {
		if idx == 0 {
			v.Errors.add("name", c.T("This group is not written yet: there is nothing to remove."))
			m.renderGroup(w, r, c, http.StatusUnprocessableEntity, v, nil, "")
			return
		}
		q.Route = append(q.Route[:idx-1:idx-1], q.Route[idx:]...)
		summary = tr.M("original raids: quest %d, route group %d removed", head.ID, idx)
		op = "save"
	} else {
		group := overlay.RaidsGroupDoc{Name: v.Name}
		if len(v.Name) > raidMaxName {
			v.Errors.add("name", c.T("The name of the group is 64 bytes at most (a Japanese character counts as 3)."))
		}
		seen := map[string]int{} // id -> enemy number
		for i := range v.Slots {
			d, filled := m.readMonster(r, c, &v.Slots[i], &v.Errors, ais)
			if !filled {
				continue
			}
			if id := v.Slots[i].ID; id != "" {
				if other, dup := seen[id]; dup && v.Errors.For(v.Slots[i].Prefix+"-id") == "" {
					v.Errors.add(v.Slots[i].Prefix+"-id", c.T("Id %s is already that of enemy %d: two enemies of a group each have their own.", id, other))
				}
				seen[id] = i + 1
			}
			group.Monsters = append(group.Monsters, d)
		}
		if len(group.Monsters) == 0 {
			v.Errors.add("e1-id", c.T("A group has 1 to 6 enemies: fill in at least the first."))
		}
		if len(v.Errors) > 0 {
			m.renderGroup(w, r, c, http.StatusUnprocessableEntity, v, nil, "")
			return
		}
		if idx == 0 {
			if len(q.Route) >= 64 {
				v.Errors.add("name", c.T("The route already has 64 groups, the reader's cap."))
				m.renderGroup(w, r, c, http.StatusUnprocessableEntity, v, nil, "")
				return
			}
			q.Route = append(q.Route, group)
			summary = tr.M("original raids: quest %d, route group %d added", head.ID, len(q.Route))
		} else {
			q.Route[idx-1] = group
		}
	}
	if err := f.SetQuest(q); err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	rep, done, unchanged, status, problem, err := m.raidsCommit(r, c, s, f, v.Base, op == "save", summary)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	if done {
		seeOther(w, r, head.Href()+"?"+url.Values{"done": {doneCode(unchanged)}}.Encode()+"#title-route")
		return
	}
	blockedErrs(rep, &v.Errors, "name", monsterField(v.Slots))
	m.renderGroup(w, r, c, status, v, rep, problem)
}

// ---- A boss ----------------------------------------------------------------------------

// bossParts returns the boss parts as a form, filled from desc (nil: from the code's
// values).
func (m *module) bossParts(c *webadmin.Ctx, head raidsMissionHead, b gmeraid.OriginBossInfo, desc *overlay.RaidsBossDoc, ais map[uint32]string) []raidMonsterForm {
	byID := map[uint32]overlay.RaidsMonsterDoc{}
	if desc != nil {
		for _, p := range desc.Parts {
			byID[p.ID] = p
		}
	} else {
		for _, p := range gmeraid.CodeBossParts(head.ID, b.ID) {
			byID[p.ID] = overlay.RaidsMonsterOf(p)
		}
	}
	out := make([]raidMonsterForm, len(b.Parts))
	for i, p := range b.Parts {
		legend := partLegend(c, p)
		d, ok := byID[p.MonsterID]
		if !ok {
			d = overlay.RaidsMonsterDoc{ID: p.MonsterID}
		}
		out[i] = m.monsterFormOf("p"+strconv.Itoa(i+1), legend, true, d, ais)
		out[i].ID, out[i].Body = u32(p.MonsterID), p.Body
	}
	return out
}

func (m *module) raidsBossPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	head, ok := m.raidsMission(w, r, c)
	if !ok {
		return
	}
	b, ok := m.raidsBoss(w, r, c, head)
	if !ok {
		return
	}
	base, s := m.raidsPageOf(r, c, head)
	f, err := raidsFile(s)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	q, _, err := f.Quest(head.ID)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	list, ais := aiIndex()
	desc := q.Boss(b.ID)
	v := raidsBossView{raidsPage: base, Boss: b, InFile: desc != nil, FromCode: desc == nil, Ais: list, Elements: raidElementOptions(c),
		Parts: m.bossParts(c, head, b, desc, ais)}
	v.Base = f.SHA
	m.renderBoss(w, r, c, http.StatusOK, v, nil, "")
}

func (m *module) renderBoss(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v raidsBossView, rep *overlay.Report, problem string) {
	v.Report = rep
	m.renderRaids(w, r, c, status, "raids-boss", c.T("%s: boss %s", v.Mission.Name, v.Boss.Name), v, rep, problem,
		web.Crumb{Label: v.Mission.Name, Href: v.Mission.Href()}, web.Crumb{Label: "Boss " + v.Boss.Name})
}

func (m *module) saveRaidsBoss(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	head, ok := m.raidsMission(w, r, c)
	if !ok {
		return
	}
	b, ok := m.raidsBoss(w, r, c, head)
	if !ok {
		return
	}
	base, s := m.raidsPageOf(r, c, head)
	if s == nil {
		m.raidsOff(w, r, c, head.Href())
		return
	}
	f, err := s.Raids()
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	q, inFile, err := f.Quest(head.ID)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	if !inFile {
		q = overlay.RaidsQuestDoc{MissionID: head.ID, Name: clipBytes(head.Name, raidMaxName)}
	}
	list, ais := aiIndex()
	op := r.PostFormValue("op")
	desc := q.Boss(b.ID)
	v := raidsBossView{raidsPage: base, Boss: b, InFile: desc != nil, Ais: list, Elements: raidElementOptions(c),
		Parts: m.bossParts(c, head, b, nil, ais)}
	v.Base = r.PostFormValue("base")
	summary := tr.M("original raids: quest %d, boss %d", head.ID, b.ID)
	var kept []overlay.RaidsBossDoc
	for _, other := range q.Bosses {
		if other.BossID != b.ID {
			kept = append(kept, other)
		}
	}
	if op == "code" {
		if desc == nil {
			v.Errors.add("p1-hp", c.T("The file does not describe this boss: it already serves the code's values."))
			m.renderBoss(w, r, c, http.StatusUnprocessableEntity, v, nil, "")
			return
		}
		q.Bosses = kept
		summary = tr.M("original raids: quest %d, boss %d given back to the code", head.ID, b.ID)
		op = "save"
	} else {
		if len(b.Parts) == 0 {
			v.Errors.add("p1-hp", c.T("This boss has no part in RaidBossPartsMst: the server cannot describe it."))
		}
		boss := overlay.RaidsBossDoc{BossID: b.ID}
		for i := range v.Parts {
			if posted := strings.TrimSpace(r.PostFormValue(v.Parts[i].Prefix + "-id")); posted != v.Parts[i].ID {
				v.Errors.add(v.Parts[i].Prefix+"-hp", c.T("The boss's parts have changed since the page was opened: reload it."))
			}
			d, _ := m.readMonster(r, c, &v.Parts[i], &v.Errors, ais)
			d.ID = b.Parts[i].MonsterID
			boss.Parts = append(boss.Parts, d)
		}
		if len(v.Errors) > 0 {
			m.renderBoss(w, r, c, http.StatusUnprocessableEntity, v, nil, "")
			return
		}
		// The boss keeps its place in the quest; a new boss goes at the end.
		placed := false
		for i := range q.Bosses {
			if q.Bosses[i].BossID == b.ID {
				q.Bosses[i], placed = boss, true
			}
		}
		if !placed {
			q.Bosses = append(q.Bosses, boss)
		}
	}
	if err := f.SetQuest(q); err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	rep, done, unchanged, status, problem, err := m.raidsCommit(r, c, s, f, v.Base, op == "save", summary)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	if done {
		seeOther(w, r, head.Href()+"?"+url.Values{"done": {doneCode(unchanged)}}.Encode()+"#title-boss")
		return
	}
	blockedErrs(rep, &v.Errors, "p1-hp", monsterField(v.Parts))
	m.renderBoss(w, r, c, status, v, rep, problem)
}

// ---- A boss's drops --------------------------------------------------------------------

// dropForms returns the lines of one kind (guaranteed "g", random "r"), plus raidDropSlots
// empty lines, raidDropMax at most.
func (m *module) dropForms(prefix, kind string, lines []overlay.RaidsDropDoc, extra int) []raidDropForm {
	n := min(len(lines)+extra, raidDropMax)
	out := make([]raidDropForm, n)
	for i := range out {
		out[i].Prefix = prefix + "-" + kind + strconv.Itoa(i+1)
		if i < len(lines) {
			l := lines[i]
			out[i].Item, out[i].Count = strconv.Itoa(int(l.ItemID)), strconv.Itoa(int(l.Count))
			if kind == "r" {
				out[i].Rate = u32(l.Rate)
			}
		}
		m.itemName(&out[i])
	}
	return out
}

func (m *module) itemName(d *raidDropForm) {
	d.ItemName, d.Src = "", ""
	if n, ok := raidNumber(d.Item, raidWireMax); ok && n > 0 {
		if it, found := m.catalog().Item(int32(n)); found {
			d.ItemName, d.Src = it.Name, m.picture(it.Thumb())
		}
	}
}

func (m *module) dropParts(c *webadmin.Ctx, b gmeraid.OriginBossInfo, d overlay.RaidsDropsDoc, extra int) []raidPartDropsForm {
	out := make([]raidPartDropsForm, len(b.Parts))
	for i, p := range b.Parts {
		prefix := "p" + strconv.Itoa(i+1)
		legend := partLegend(c, p)
		var g, rnd []overlay.RaidsDropDoc
		if pd := d.Part(p.MonsterID); pd != nil {
			g, rnd = pd.Guaranteed, pd.Random
		}
		out[i] = raidPartDropsForm{Prefix: prefix, Legend: legend, MonsterID: p.MonsterID,
			Guaranteed: m.dropForms(prefix, "g", g, extra), Random: m.dropForms(prefix, "r", rnd, extra)}
	}
	return out
}

func (m *module) raidsDropsPage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	head, ok := m.raidsMission(w, r, c)
	if !ok {
		return
	}
	b, ok := m.raidsBoss(w, r, c, head)
	if !ok {
		return
	}
	base, s := m.raidsPageOf(r, c, head)
	f, err := raidsFile(s)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	d, has, err := f.Drops(b.ID)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	v := raidsDropsView{raidsPage: base, Boss: b, InFile: has, Parts: m.dropParts(c, b, d, raidDropSlots)}
	if applied := forge.RaidsApplied(); applied != nil {
		v.Served = applied.Drops[b.ID] != nil
	}
	v.Base = f.SHA
	m.renderDrops(w, r, c, http.StatusOK, v, nil, "")
}

func (m *module) renderDrops(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v raidsDropsView, rep *overlay.Report, problem string) {
	v.Report = rep
	m.renderRaids(w, r, c, status, "raids-drops", c.T("%s: drops of %s", v.Mission.Name, v.Boss.Name), v, rep, problem,
		web.Crumb{Label: v.Mission.Name, Href: v.Mission.Href()}, web.Crumb{Label: c.T("Drops of %s", v.Boss.Name)})
}

// readDrop reads an entered drop line; false for an empty line.
func (m *module) readDrop(r *http.Request, c *webadmin.Ctx, d *raidDropForm, random bool, errs *raidErrs) (overlay.RaidsDropDoc, bool) {
	d.Item = strings.TrimSpace(r.PostFormValue(d.Prefix + "-item"))
	d.Count = strings.TrimSpace(r.PostFormValue(d.Prefix + "-qty"))
	if random {
		d.Rate = strings.TrimSpace(r.PostFormValue(d.Prefix + "-rate"))
	}
	m.itemName(d)
	if d.Item == "" && d.Count == "" && d.Rate == "" {
		return overlay.RaidsDropDoc{}, false
	}
	var out overlay.RaidsDropDoc
	if n, ok := raidNumber(d.Item, raidWireMax); ok && n > 0 {
		out.ItemID = int32(n)
		// E41 fix: an item the client does not know crashes its Presents box.
		if err := admincore.CheckItemKnownToClient(int64(n)); err != nil {
			text := c.Localize(err)
			errs.add(d.Prefix+"-item", strings.ToUpper(text[:1])+text[1:]+".")
		}
	} else {
		errs.add(d.Prefix+"-item", c.T("The item is its id in item_mst, a whole number of 1 or more."))
	}
	if n, ok := raidNumber(d.Count, forge.KRaidDropMaxCount); ok && n >= 1 {
		out.Count = int32(n)
	} else {
		errs.add(d.Prefix+"-qty", c.T("The quantity is a whole number from 1 to 99."))
	}
	if random {
		if n, ok := raidNumber(d.Rate, forge.KRaidDropRateBase); ok && n >= 1 {
			out.Rate = uint32(n)
		} else {
			errs.add(d.Prefix+"-rate", c.T("The rate is a whole number from 1 to 10 000: 10 000 always drops, 2 500 once in four."))
		}
	}
	return out, true
}

func (m *module) saveRaidsDrops(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	head, ok := m.raidsMission(w, r, c)
	if !ok {
		return
	}
	b, ok := m.raidsBoss(w, r, c, head)
	if !ok {
		return
	}
	base, s := m.raidsPageOf(r, c, head)
	if s == nil {
		m.raidsOff(w, r, c, head.Href())
		return
	}
	f, err := s.Raids()
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	_, has, err := f.Drops(b.ID)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	op := r.PostFormValue("op")
	v := raidsDropsView{raidsPage: base, Boss: b, InFile: has}
	v.Base = r.PostFormValue("base")
	if applied := forge.RaidsApplied(); applied != nil {
		v.Served = applied.Drops[b.ID] != nil
	}
	summary := tr.M("original raids: drops of boss %d", b.ID)
	// The lines as submitted (as many as the form had: "pN-lines-g").
	drops := overlay.RaidsDropsDoc{BossID: b.ID}
	posted := make([]raidPartDropsForm, len(b.Parts))
	for i, p := range b.Parts {
		prefix := "p" + strconv.Itoa(i+1)
		legend := partLegend(c, p)
		posted[i] = raidPartDropsForm{Prefix: prefix, Legend: legend, MonsterID: p.MonsterID}
		pd := overlay.RaidsPartDropsDoc{MonsterID: p.MonsterID}
		for _, kind := range []string{"g", "r"} {
			n, _ := strconv.Atoi(r.PostFormValue(prefix + "-lines-" + kind))
			forms := m.dropForms(prefix, kind, nil, min(max(n, raidDropSlots), raidDropMax))
			for j := range forms {
				line, filled := m.readDrop(r, c, &forms[j], kind == "r", &v.Errors)
				switch {
				case !filled:
				case kind == "g":
					pd.Guaranteed = append(pd.Guaranteed, line)
				default:
					pd.Random = append(pd.Random, line)
				}
			}
			if kind == "g" {
				posted[i].Guaranteed = forms
			} else {
				posted[i].Random = forms
			}
		}
		if len(pd.Guaranteed)+len(pd.Random) > 0 {
			drops.Parts = append(drops.Parts, pd)
		}
	}
	// Without errors, the filled lines are packed together, empty lines follow.
	v.Parts = posted
	if len(v.Errors) == 0 {
		extra := raidDropSlots
		if op == "lines" {
			extra += raidDropSlots
		}
		v.Parts = m.dropParts(c, b, drops, extra)
	}
	switch {
	case op == "remove":
		if !has {
			v.Errors.add("p1-g1-item", c.T("The file has no drops for this boss: its parts already pay nothing."))
			m.renderDrops(w, r, c, http.StatusUnprocessableEntity, v, nil, "")
			return
		}
		f.RemoveDrops(b.ID)
		summary = tr.M("original raids: drops of boss %d removed", b.ID)
		op = "save"
	case op == "lines" && len(v.Errors) == 0:
		m.renderDrops(w, r, c, http.StatusOK, v, nil, "")
		return
	case len(v.Errors) > 0:
		m.renderDrops(w, r, c, http.StatusUnprocessableEntity, v, nil, "")
		return
	case len(drops.Parts) == 0 && !has:
		v.Errors.add("p1-g1-item", c.T("No line: fill in at least one drop, guaranteed or random."))
		m.renderDrops(w, r, c, http.StatusUnprocessableEntity, v, nil, "")
		return
	default:
		if len(drops.Parts) == 0 {
			summary = tr.M("original raids: drops of boss %d removed (no line)", b.ID)
		}
		if err := f.SetDrops(drops); err != nil {
			m.fail(w, r, c, sectionChallenges, err)
			return
		}
	}
	rep, done, unchanged, status, problem, err := m.raidsCommit(r, c, s, f, v.Base, op == "save", summary)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	if done {
		seeOther(w, r, head.Href()+"?"+url.Values{"done": {doneCode(unchanged)}}.Encode()+"#title-boss")
		return
	}
	blockedErrs(rep, &v.Errors, "p1-g1-item", func(msg string) string { return dropField(v.Parts, msg) })
	m.renderDrops(w, r, c, status, v, rep, problem)
}

var raidItemRe = regexp.MustCompile(`item (\d+)`)

// dropField returns the field that a reader's rejection targets in the drops ("": none).
func dropField(parts []raidPartDropsForm, msg string) string {
	match := raidItemRe.FindStringSubmatch(msg)
	if match == nil {
		return ""
	}
	for _, p := range parts {
		for _, lines := range [][]raidDropForm{p.Guaranteed, p.Random} {
			for _, l := range lines {
				if l.Item == match[1] {
					return l.Prefix + "-item"
				}
			}
		}
	}
	return ""
}

// ---- Workshop quests (batch AT8b) ------------------------------------------------------

// workshopRaidQuest returns the workshop content that owns quest mission (0: none, or no
// workshop).
func (m *module) workshopRaidQuest(r *http.Request, mission int32) int64 {
	if m.cfg.Workshop == nil {
		return 0
	}
	s := m.cfg.Workshop()
	if s == nil || !s.Enabled() {
		return 0
	}
	quests, _, err := s.RaidDrafts(r.Context())
	if err != nil {
		return 0
	}
	return quests[mission]
}

// workshopOwned renders the page of a workshop quest: its route battles, its bosses' stats
// and drops are written in its draft and go out with it on "Publish", which rewrites its
// entry of server/raids.json; they are not edited here.
func (m *module) workshopOwned(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, head raidsMissionHead, draft int64) {
	m.message(w, r, c, sectionChallenges, http.StatusConflict, messageView{Icon: "image", Title: c.T("Workshop quest"),
		Text: c.T("Quest %d (%s) is workshop content: its route battles, its bosses' stats and drops are made in the workshop and go out with it on \"Publish\", which rewrites its entry of %s. They are not edited here.",
			head.ID, head.Name, overlay.PathRaids),
		Href: "/workshop/" + strconv.FormatInt(draft, 10), Link: c.T("Open the quest in the workshop")})
}
