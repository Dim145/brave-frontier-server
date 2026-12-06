package workshop

// The "raid_quest" kind (batch AT8b): a raid quest copied from a game quest: its row of
// raid_mission_mst (name, description, target, class, map, limit, players, gains, prerequisites;
// its images, its music, its scenarios stay the template's) and its child rows, copied from the
// template under the ids Q × 100 + k: boss placements (raid_mission_boss_mst, a game or
// workshop boss per placement), routes of these bosses (raid_boss_route_mst), victory conditions
// (raid_mission_clear_cnd_mst, taken from the "victory" field), gathering points
// (raid_mission_point_mst) and routes (raid_user_route_mst, their walking cost changed or not).
// Never raid_battle_group_mst (proof P4: useless to the client as to the server).
//
// Its route fights are written in its entry of server/raids.json (X8): copied from the
// template's entry if it has one, otherwise from the waves the code serves (CodeRouteGroups);
// the figures of the workshop bosses it places too (raid_boss). The workshop owns this entry:
// the "Raids: content" page (AT8a) rejects it. Published to the client through X21
// (server/client_raids.json: the quest's F_RAID_* tables). It appears last in the list of its
// class (the order of the client table). The element lock of a template (quests 87100 to
// 87124) is not copied.

import (
	"encoding/json"
	"strconv"
	"strings"

	"bfserver/internal/cache"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// Range of the workshop quests: 89000 to 89890, in steps of 10 (89900 to 89990 are left to
// tests, proof of AT8b); their child rows take Q × 100 + k (8 900 000 to 8 989 999), free in
// all the raid tables.
const raidQuestLo, raidQuestHi = 89000, 89890

// raidQuestModelDefault is the template quest offered (Fire Eater, class 1, proof P1).
const raidQuestModelDefault = "2000"

// maxRaidConditions is the maximum number of victory conditions of a quest (the game has 4 at
// most); those of an old form beyond it leave the table.
const maxRaidConditions = 10

type raidQuestKind struct{}

func (raidQuestKind) Info() KindInfo {
	classes := make([]Option, 0, 7)
	for c := 1; c <= 7; c++ {
		classes = append(classes, Option{strconv.Itoa(c), tr.M("Class %d", c)})
	}
	return KindInfo{ID: raidQuestKindID, Label: tr.N("Raid quest"), Plural: tr.N("Raid quests"), Icon: "flag", Lo: raidQuestLo, Hi: raidQuestHi,
		Noun: tr.N("raid quest"), ModelField: "template", Feminine: true, ModelFromWorkshop: true,
		Fields: []Field{
			{Name: "id", Label: tr.N("Id"), Type: FieldID,
				Hint: tr.N("From 89000 to 89890, in steps of 10 (89900 to 89990 are kept for tests); its child rows take id × 100 + 0, + 1… A published content keeps its id.")},
			{Name: "template", Label: tr.N("Template quest"), Type: FieldPick, Pick: "raid_quests", Max: 10, Required: true,
				Hint: tr.N("Its boss placements, its routes, its harvest points and its route battles (raids.json) are copied; its images, its music and its scenarios stay its own. Fixed once published.")},
			{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: 100, Required: true, Hint: tr.N("In plain text: the list of the class, the sheet, the victory.")},
			{Name: "description", Label: tr.N("Description"), Type: FieldLong, Max: 800, Hint: tr.N("In plain text, on the quest sheet; \"<br>\" starts a new line.")},
			{Name: "target", Label: tr.N("\"Target:\" line"), Type: FieldText, Max: 200,
				Hint: tr.N("Under the name, in the list and the sheet (<color=242:215:145>Target:</color> Edelma).")},
			{Name: "class", Label: tr.N("Class"), Type: FieldChoice, Max: 1, Required: true, Options: classes,
				Hint: tr.N("The quest appears in the list of this class, for the players of this class or above.")},
			{Name: "map", Label: tr.N("Map"), Type: FieldPick, Pick: "raid_maps", Max: 10, Required: true,
				Hint: tr.N("A raid map of the game or of the workshop; it must have the points that the routes, the bosses and the harvest of the template name.")},
			{Name: "boss", Label: tr.N("Bosses"), Type: FieldText, Max: 200,
				Hint: tr.N("One boss per placement of the template, in their order, separated by commas (10000; 10000,890000): from the game or from the workshop.")},
			{Name: "victory", Label: tr.N("Victory conditions"), Type: FieldText, Max: 400, Required: true,
				Hint: tr.N("The conditions separated by \";\", each of targets separated by commas: \"boss:N\" (the Nth placed boss is down) or \"monster:<id>:<number>\" (as many of this monster defeated; 0: any enemy).")},
			{Name: "cost", Label: tr.N("Walking cost"), Type: FieldInt, Max: 1,
				Hint: tr.N("From 0 to 4, for each route of the map; empty: that of each route of the template.")},
			{Name: "limit", Label: tr.N("Time limit (seconds)"), Type: FieldInt, Max: 4, Required: true, Hint: tr.N("From 300 to 7200 (1800 for most quests).")},
			{Name: "players", Label: tr.N("Players at most"), Type: FieldChoice, Max: 1, Required: true,
				Options: []Option{{"1", plain("1")}, {"2", plain("2")}, {"3", plain("3")}, {"4", plain("4")}}},
			{Name: "zel", Label: tr.N("Zel"), Type: FieldInt, Max: 9, Required: true, Hint: tr.N("From 0 to 100,000,000, paid at the end of the run.")},
			{Name: "karma", Label: tr.N("Karma"), Type: FieldInt, Max: 9, Required: true, Hint: tr.N("From 0 to 100,000,000.")},
			{Name: "medals", Label: tr.N("Brave Medals"), Type: FieldInt, Max: 2, Required: true, Hint: tr.N("From 0 to 99.")},
			{Name: "prerequisite", Label: tr.N("Prerequisites"), Type: FieldText, Max: 200,
				Hint: tr.N("Empty: none; otherwise raid quest ids separated by commas (the client shows them; the server does not check them).")},
			{Name: "route", Label: tr.N("Route battles"), Type: FieldLong, Max: 1 << 20, Hidden: true,
				Hint: tr.N("The route groups of raids.json, in JSON, copied from the template; empty: the waves the code serves.")},
		},
		Help: tr.N("raid_mission_mst and its child rows, its battles in raids.json (X8): published to the client by X21 (server/client_raids.json: the F_RAID_* tables of the quest, about 0.9 MB per player and per version). Playable at the restart that follows its publication.")}
}

// raidQuest is the template quest and its child rows, from the next startup.
type raidQuest struct {
	row                                             overlay.Row
	placements, clears, harvests, routes, bossRoute []overlay.Row
}

func loadRaidQuest(env *Env, id string) (*raidQuest, error) {
	quests, err := env.raidTable(raidMissionTable, colRaidQuest)
	if err != nil {
		return nil, err
	}
	r := raidRow(quests, id)
	if r == nil {
		return nil, nil
	}
	q := &raidQuest{row: r}
	for _, c := range []struct {
		table, key string
		dst        *[]overlay.Row
	}{{raidPlacementTable, colRaidPlacement, &q.placements}, {raidClearTable, colRaidClear, &q.clears},
		{raidHarvestTable, colRaidHarvest, &q.harvests}, {raidRouteTable, colRaidRoute, &q.routes}} {
		t, err := env.raidTable(c.table, c.key)
		if err != nil {
			return nil, err
		}
		*c.dst = raidRowsOf(t, colRaidQuest, id)
	}
	t, err := env.raidTable(raidBossRouteTable, colRaidBossRoute)
	if err != nil {
		return nil, err
	}
	for _, pl := range q.placements {
		q.bossRoute = append(q.bossRoute, raidRowsOf(t, colRaidPlacement, pl.Text(colRaidPlacement))...)
	}
	return q, nil
}

// victoryText returns the template's conditions in the form's format.
func (q *raidQuest) victoryText() string {
	ordinal := map[string]int{}
	for i, pl := range q.placements {
		ordinal[pl.Text(colRaidPlacement)] = i + 1
	}
	var conds []string
	for _, c := range q.clears {
		var targets []string
		for _, t := range strings.Split(c.Text(colRaidTargets), ",") {
			f := strings.Split(t, ":")
			switch {
			case len(f) == 3 && f[0] == "1" && ordinal[f[1]] > 0:
				targets = append(targets, "boss:"+strconv.Itoa(ordinal[f[1]]))
			case len(f) == 3 && f[0] == "2":
				targets = append(targets, "monster:"+f[1]+":"+f[2])
			}
		}
		if len(targets) > 0 {
			conds = append(conds, strings.Join(targets, ","))
		}
	}
	return strings.Join(conds, ";")
}

// parseVictory returns the form's conditions, as targets of raid_mission_clear_cnd_mst;
// placements: the ids of the quest's placements, in order. The error text, otherwise the zero Msg.
func parseVictory(text string, placements []string) ([]string, i18n.Msg) {
	if strings.TrimSpace(text) == "" {
		return nil, tr.N("At least one condition: otherwise the run would never be won.")
	}
	var out []string
	for _, cond := range strings.Split(text, ";") {
		var targets []string
		for _, t := range strings.Split(cond, ",") {
			f := strings.Split(strings.TrimSpace(t), ":")
			switch {
			case len(f) == 2 && f[0] == "boss":
				n, err := strconv.Atoi(f[1])
				if err != nil || n < 1 || n > len(placements) || strconv.Itoa(n) != f[1] {
					return nil, tr.M("\"%s\": the quest places %d boss(es) (boss:1 to boss:%d).", strings.TrimSpace(t), len(placements), len(placements))
				}
				targets = append(targets, "1:"+placements[n-1]+":0")
			case len(f) == 3 && (f[0] == "monster" || f[0] == "monstre"): // "monstre": drafts saved before 2026-12-06
				if _, ok := placeID(f[1]); !ok {
					return nil, tr.M("\"%s\": the id of the monster is a number (0: any enemy).", strings.TrimSpace(t))
				}
				if n, ok := placeID(f[2]); !ok || n < 1 || n > 999 {
					return nil, tr.M("\"%s\": the number ranges from 1 to 999.", strings.TrimSpace(t))
				}
				targets = append(targets, "2:"+f[1]+":"+f[2])
			default:
				return nil, tr.M("\"%s\" is neither \"boss:N\" nor \"monster:<id>:<number>\".", strings.TrimSpace(t))
			}
		}
		out = append(out, strings.Join(targets, ","))
	}
	if len(out) > maxRaidConditions {
		return nil, tr.N("Ten conditions at most.")
	}
	return out, i18n.Msg{}
}

// raidModelRoute returns the template's route groups: its raids.json entry, otherwise what the
// code serves (the server in service); "": none (the code's waves apply).
func raidModelRoute(env *Env, model string) string {
	n, err := strconv.ParseInt(model, 10, 32)
	if err != nil {
		return ""
	}
	if f := env.raidsFile(); f != nil {
		if doc, ok, err := f.Quest(int32(n)); ok && err == nil && len(doc.Route) > 0 {
			return jsonText(doc.Route)
		}
	}
	if cache.Instance() == nil {
		return ""
	}
	var groups []overlay.RaidsGroupDoc
	for _, g := range gmeraid.CodeRouteGroups(int32(n)) {
		groups = append(groups, overlay.RaidsGroupOf(g))
	}
	return jsonText(groups)
}

func (k raidQuestKind) New(env *Env, model string) (Form, error) {
	if model == "" {
		model = raidQuestModelDefault
	}
	f := Form{"template": model, "route": ""}
	q, err := loadRaidQuest(env, model)
	if err != nil {
		return nil, err
	}
	if q != nil {
		r := q.row
		f["name"], f["description"], f["target"] = clearText(r.Text(colRaidQuestName)), clearText(r.Text(colRaidDesc)), r.Text(colRaidTarget)
		f["class"], f["map"], f["limit"], f["players"] = r.Text(colRaidClass), r.Text(colRaidMap), r.Text(colRaidTime), r.Text(colRaidPlayers)
		f["zel"], f["karma"], f["prerequisite"] = r.Text(colRaidZel), r.Text(colRaidKarma), r.Text(colRaidRequires)
		f["medals"] = "0"
		if m := strings.Split(r.Text(colRaidMedals), ":"); len(m) == 2 {
			f["medals"] = m[1]
		}
		var bosses []string
		for _, pl := range q.placements {
			bosses = append(bosses, pl.Text(colRaidBoss))
		}
		f["boss"], f["victory"], f["cost"] = strings.Join(bosses, ","), q.victoryText(), ""
		f["route"] = raidModelRoute(env, model)
	}
	return f, nil
}

// SuggestID returns the first free id in steps of 10.
func (raidQuestKind) SuggestID(_ *Env, _ Form, free func(int64) bool) (int64, bool) {
	for n := int64(raidQuestLo); n <= raidQuestHi; n += 10 {
		if free(n) {
			return n, true
		}
	}
	return 0, false
}

// PrepareForm keeps the route fights from one save to the next (the page does not send them);
// another template takes them from itself.
func (raidQuestKind) PrepareForm(env *Env, f, prev Form) {
	switch {
	case prev != nil && f.Get("template") != prev.Get("template"):
		f["route"] = raidModelRoute(env, f.Get("template"))
	case f.Get("route") == "" && prev != nil:
		f["route"] = prev.Get("route")
	}
}

// Requires returns the map and the workshop bosses of the quest.
func (raidQuestKind) Requires(env *Env, f Form) []Ref {
	var out []Ref
	if _, ok := env.placeDrafts(raidMapKindID)[f.Get("map")]; ok {
		out = append(out, Ref{raidMapKindID, f.Get("map")})
	}
	seen := map[string]bool{}
	for _, b := range raidBossList(f.Get("boss")) {
		if _, ok := env.placeDrafts(bossRaidKindID)[b]; ok && !seen[b] {
			seen[b] = true
			out = append(out, Ref{bossRaidKindID, b})
		}
	}
	return out
}

// raidBossList returns the bosses of the form.
func raidBossList(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var out []string
	for _, b := range strings.Split(text, ",") {
		out = append(out, strings.TrimSpace(b))
	}
	return out
}

func (k raidQuestKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	if n, ok := placeID(f.Get("id")); ok && n%10 != 0 {
		errs = append(errs, FieldError{"id", tr.N("The id of a quest goes in steps of 10 (89000, 89010…).")})
	}
	q, err := loadRaidQuest(env, f.Get("template"))
	if err != nil {
		return append(errs, FieldError{"template", tr.M("The raid tables cannot be read: %v", err)})
	}
	if f.Get("template") != "" && q == nil {
		return append(errs, FieldError{"template", tr.M("The template quest %s is not in raid_mission_mst.", f.Get("template"))})
	}
	for _, name := range []string{"name", "description", "target"} {
		if why := raidTextProblem(f.Get(name)); !why.IsZero() {
			errs = append(errs, FieldError{name, why})
		}
	}
	for _, fe := range []*FieldError{boundedInt(f, "class", tr.N("The class"), 1, 7), boundedInt(f, "cost", tr.N("The walking cost"), 0, 4),
		boundedInt(f, "limit", tr.N("The time limit"), 300, 7200), boundedInt(f, "players", tr.N("The players"), 1, 4),
		boundedInt(f, "zel", tr.N("The zel"), 0, maxMissionReward), boundedInt(f, "karma", tr.N("The karma"), 0, maxMissionReward),
		boundedInt(f, "medals", tr.N("The Brave Medals"), 0, 99)} {
		if fe != nil {
			errs = append(errs, *fe)
		}
	}
	if q == nil {
		return errs
	}
	// The map: of the game or of the workshop, with the points that the quest names.
	points, ok := env.mapPoints(f.Get("map"))
	switch {
	case f.Get("map") == "":
	case !ok:
		errs = append(errs, FieldError{"map", tr.M("The map %s is neither in raid_map_mst nor a map of the workshop.", f.Get("map"))})
	default:
		var missing []string
		need := func(p string) {
			if !points[p] && !contains(missing, p) {
				missing = append(missing, p)
			}
		}
		for _, pl := range q.placements {
			need(pl.Text(colRaidInit))
			need(pl.Text(colRaidRest))
		}
		for _, r := range append(append([]overlay.Row(nil), q.routes...), q.bossRoute...) {
			need(r.Text(colRaidFrom))
			need(r.Text(colRaidTo))
		}
		for _, h := range q.harvests {
			need(h.Text(colRaidPoint))
		}
		if len(missing) > 0 {
			errs = append(errs, FieldError{"map", tr.M("The map %s does not have the points %s that the template quest names (routes, bosses, harvest): take its map, or a copy of it.",
				f.Get("map"), strings.Join(missing, ", "))})
		}
	}
	// The bosses: one per placement, of the game or of the workshop.
	bosses := raidBossList(f.Get("boss"))
	if len(bosses) != len(q.placements) {
		errs = append(errs, FieldError{"boss", tr.M("The template quest places %d boss(es): give as many, separated by commas (%d given).",
			len(q.placements), len(bosses))})
	} else {
		for _, b := range bosses {
			if _, ok := env.raidBossKnown(b); !ok {
				errs = append(errs, FieldError{"boss", tr.M("The boss %s is neither in raid_boss_mst nor a boss of the workshop.", b)})
				break
			}
		}
	}
	placements := make([]string, len(q.placements))
	base, _ := placeID(f.Get("id"))
	for i := range placements {
		placements[i] = strconv.FormatInt(base*100+int64(i), 10)
	}
	if _, why := parseVictory(f.Get("victory"), placements); !why.IsZero() {
		errs = append(errs, FieldError{"victory", why})
	}
	errs = append(errs, k.checkRequires(env, f)...)
	if c := f.Get("route"); c != "" {
		var groups []overlay.RaidsGroupDoc
		if err := json.Unmarshal([]byte(c), &groups); err != nil {
			errs = append(errs, FieldError{"template", tr.M("The saved route battles cannot be read (%v): start again from the template.", err)})
		}
	}
	return errs
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// checkRequires checks the prerequisites, quests of raid_mission_mst or of the workshop.
func (raidQuestKind) checkRequires(env *Env, f Form) []FieldError {
	v := f.Get("prerequisite")
	if v == "" || v == "0" {
		return nil
	}
	quests, err := env.raidTable(raidMissionTable, colRaidQuest)
	if err != nil {
		return []FieldError{{"prerequisite", tr.M("raid_mission_mst cannot be read: %v", err)}}
	}
	drafts := env.placeDrafts(raidQuestKindID)
	seen := map[string]bool{}
	for _, id := range strings.Split(v, ",") {
		switch _, ok := placeID(id); {
		case !ok || id == "0":
			return []FieldError{{"prerequisite", tr.N("The prerequisites are raid quest ids separated by commas, without spaces (empty: none).")}}
		case id == f.Get("id"):
			return []FieldError{{"prerequisite", tr.N("A quest does not require itself.")}}
		case seen[id]:
			return []FieldError{{"prerequisite", tr.M("The quest %s is given twice.", id)}}
		case raidRow(quests, id) == nil && drafts[id] == nil:
			return []FieldError{{"prerequisite", tr.M("The quest %s is neither in raid_mission_mst nor a quest of the workshop.", id)}}
		}
		seen[id] = true
	}
	return nil
}

// CheckChange checks that a published quest keeps its template (its child rows come from it).
func (raidQuestKind) CheckChange(_ *Env, f, published Form) []FieldError {
	if f.Get("template") != published.Get("template") {
		return []FieldError{{"template", tr.M("A published quest keeps its template quest (%s): its placements, its routes and its harvest come from it.", published.Get("template"))}}
	}
	return nil
}

// Slots returns no file (images, music and scenarios of the template).
func (raidQuestKind) Slots(*Env, Form) []Slot { return nil }

func (k raidQuestKind) Contribute(env *Env, f Form, b *Build) error {
	q, err := loadRaidQuest(env, f.Get("template"))
	if err != nil {
		return err
	}
	if q == nil {
		return errNoModel(tr.N("the quest"), f.Get("template"), "raid_mission_mst")
	}
	id := f.Get("id")
	base, ok := placeID(id)
	if !ok {
		return errNoModel(tr.N("the quest"), id, tr.N("the range"))
	}
	child := func(k int) string { return strconv.FormatInt(base*100+int64(k), 10) }

	row := allTextRow(q.row)
	for _, s := range []struct{ col, value string }{{colRaidQuest, id}, {colRaidQuestName, f.Get("name")}, {colRaidDesc, f.Get("description")},
		{colRaidTarget, f.Get("target")}, {colRaidClass, f.Get("class")}, {colRaidMap, f.Get("map")}, {colRaidTime, f.Get("limit")},
		{colRaidPlayers, f.Get("players")}, {colRaidZel, f.Get("zel")}, {colRaidKarma, f.Get("karma")},
		{colRaidMedals, "1:" + f.Get("medals")}, {colRaidRequires, f.Get("prerequisite")}} {
		row[s.col] = s.value
	}
	b.UpsertRow(raidMissionTable, colRaidQuest, row)

	// The placements and the routes of their bosses.
	bosses := raidBossList(f.Get("boss"))
	newPlacement := map[string]string{}
	var placements []string
	var placed []int32
	for i, pl := range q.placements {
		r := allTextRow(pl)
		r[colRaidPlacement], r[colRaidQuest] = child(i), id
		if i < len(bosses) {
			r[colRaidBoss] = bosses[i]
		}
		newPlacement[pl.Text(colRaidPlacement)] = child(i)
		placements = append(placements, child(i))
		if n, err := strconv.ParseInt(r.Text(colRaidBoss), 10, 32); err == nil {
			placed = append(placed, int32(n))
		}
		b.UpsertRow(raidPlacementTable, colRaidPlacement, r)
	}
	for i, br := range q.bossRoute {
		r := allTextRow(br)
		r[colRaidBossRoute], r[colRaidPlacement] = child(i), newPlacement[br.Text(colRaidPlacement)]
		b.UpsertRow(raidBossRouteTable, colRaidBossRoute, r)
	}
	// The victory conditions; those of an old form beyond it leave the table.
	conds, why := parseVictory(f.Get("victory"), placements)
	if !why.IsZero() {
		return tr.Errorf("victory conditions: %s", why)
	}
	for i, targets := range conds {
		template := map[string]string{colRaidClearKind: "1"}
		if len(q.clears) > 0 {
			template = rowTexts(q.clears[min(i, len(q.clears)-1)])
		}
		r := raidTextRow(template)
		r[colRaidClear], r[colRaidQuest], r[colRaidClearOrder], r[colRaidTargets] = child(i), id, strconv.Itoa(i+1), targets
		b.UpsertRow(raidClearTable, colRaidClear, r)
	}
	for i := len(conds); i < maxRaidConditions; i++ {
		b.RemoveRow(raidClearTable, colRaidClear, child(i))
	}
	for i, h := range q.harvests {
		r := allTextRow(h)
		r[colRaidHarvest], r[colRaidQuest] = child(i), id
		b.UpsertRow(raidHarvestTable, colRaidHarvest, r)
	}
	for i, rt := range q.routes {
		r := allTextRow(rt)
		r[colRaidRoute], r[colRaidQuest] = child(i), id
		if c := f.Get("cost"); c != "" {
			r[colRaidRouteCost] = c
		}
		b.UpsertRow(raidRouteTable, colRaidRoute, r)
	}
	b.ClientRaidQuest(id)

	// raids.json: its route groups, and the workshop bosses it places.
	var groups []overlay.RaidsGroupDoc
	if text := f.Get("route"); text != "" {
		if err := json.Unmarshal([]byte(text), &groups); err != nil {
			return err
		}
	}
	b.RaidQuest(overlay.RaidsQuestDoc{MissionID: int32(base), Name: clipRaidName(f.Get("name")), Route: groups}, placed)
	return nil
}

// Used returns raid_mission_mst of the next startup and F_RAID_MISSION_MST of the client.
func (raidQuestKind) Used(env *Env) (map[int64]bool, error) {
	return env.raidIDs(raidMissionTable, colRaidQuest)
}
