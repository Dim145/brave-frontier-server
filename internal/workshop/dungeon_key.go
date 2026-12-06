package workshop

// The optional key of a workshop dungeon (dungeon_key_mst; docs/web/workshop.md § "Key of a
// dungeon"), built from a proof on the emulator (2026-11-23:
// key 9000 written by hand for dungeon 100660).
//
// What the client and the server do with a key:
//   - Initialize sends dungeon_key_mst: no client table to publish; the row names its dungeon
//     (MHx05sXt); a four-digit id works;
//   - the cache takes the dungeon out of the permanent Vortex permits and keeps its missions out
//     of the permits (KeyGatedMissions); PermitPlace always emits the dungeon row, with the
//     countdown when a window is open, and permits the missions of the bought tier while it is;
//     server/vortex.json (X6) rejects the days of a key dungeon;
//   - the client lists the dungeon only if state (j0Uszek2) is 1: closed, at the end of the list
//     with close_img (9unNZ6b0); open, at the top with open_img (VX0j1fni) and "Remaining";
//     tapped, the key prompt shows the name of the key (BM29ZgnK) and of the tier, one button per
//     tier;
//   - the tier buttons are images (metal_btn_use_1_label, _3_, _5_): a new key takes those of the
//     Metal Key ("Metal Parade" drawn in them, known limitation); hence tiers of 1, 3 or 5 keys,
//     three at most;
//   - "Time limit is 30 mins" is a fixed text: the duration stays 1800 s; the name "Imp Key" has
//     a separate branch in the client: rejected.
//
// The key of a workshop dungeon: under the id derived from the dungeon (keyIDOf: 9000 to 9989),
// its dungeon; name, tiers ("keys:name:missions" separated by "/"), icons (large and small, under
// content/dungeon_key/) and images of the open and closed parade (banners under content/dungeon/),
// from the game, copied or uploaded; the other columns are those of the game's keys (keyFixed).
// The template key ("cles" picker) offers its files and the active_type of its tiers. Published by
// merge by key into server/mst/dungeon_key_mst.json (key 16KMNJLb named in the file: the forge
// does not know it).

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// Table and columns of dungeon_key_mst (packets.DungeonKeyMst).
const (
	keyTable       = "dungeon_key_mst.json"
	colKeyID       = "16KMNJLb"
	colKeyName     = "BM29ZgnK"
	colKeyDungeon  = "MHx05sXt"
	colKeyThumbs   = "M2cv6dum"
	colKeyOpenImg  = "VX0j1fni"
	colKeyCloseImg = "9unNZ6b0"
	colKeyUsage    = "CR6aKWg8"

	keySection = "key"
	keyDir     = "dungeon_key/"
	// maxKeyTiers is the number of tiers of a key (the game has 3; a button drawn for 1, 3 and 5
	// keys).
	maxKeyTiers = 3
	// keyIDLo is the key id of the first workshop dungeon (970000).
	keyIDLo = 9000
	// impKeyName is the name the client compares as is (the Imps' key, a separate branch).
	impKeyName = "Imp Key"
)

// keyFixed holds the columns of a workshop key that are not chosen, those of the game's three
// keys: 1800 s open (the client prompt says "30 mins", fixed text), 50 keys at most, distributed
// every day (1 to 7), 3 per distribution, zfdw7Ry1 8, state 1 (otherwise the client does not list
// the dungeon).
var keyFixed = map[string]string{"i9sBW8uD": "1800", "N7I9vYZb": "50", "EK5I6MQ9": "1", "fK15a73g": "1,2,3,4,5,6,7",
	"zfdw7Ry1": "8", "j0Uszek2": "1", "khsb74Nq": "3"}

// keyTierCounts holds the key counts of a tier that the client can show (a drawn button for each:
// metal_btn_use_1_label, _3_, _5_).
var keyTierCounts = map[int]bool{1: true, 3: true, 5: true}

// keyIDOf returns the key id of workshop dungeon d, 9000 + (d − 970000) / 10 (9000 to 9989); ""
// outside the range of workshop dungeons.
func keyIDOf(dungeon string) string {
	n, ok := placeID(dungeon)
	if !ok || n < dungeonLo || n > dungeonHi {
		return ""
	}
	return strconv.FormatInt(keyIDLo+(n-dungeonLo)/10, 10)
}

// keySections returns the "key" part of a dungeon's form.
func keySections() []Section {
	return []Section{{ID: keySection, Title: tr.N("Dungeon key (optional)"),
		Hint: tr.N("A key opens the dungeon for 30 minutes, tier by tier: the player spends 1, 3 or 5 keys, the missions of the tier open. Closed, the dungeon is at the end of the list with the closed image; open, at the top with the open image. The keys are handed out every day (3, 50 at most, like those of the game) and given as gifts. A key dungeon has no Vortex days. Leave \"Template key\" empty for a dungeon without a key; a published key can no longer be withdrawn. Limit: the buttons of the tiers are those of the Metal Key (\"Metal Parade\" drawn in them).")}}
}

// keyFields returns the fields of the key.
func keyFields() []Field {
	return []Field{
		{Name: "key_template", Label: tr.N("Template key"), Type: FieldPick, Pick: "keys", Max: 10, Section: keySection,
			Hint: tr.N("A key of the game (Metal Key: 1, Jewel Key: 2): its images fill the empty fields below, its tiers give their type. Empty: no key.")},
		{Name: "key_name", Label: tr.N("Key name"), Type: FieldText, Max: 64, Section: keySection,
			Hint: tr.N("In plain text, in ASCII (the client's prompt: \"You can use <name>(s) to enter\"). Not \"Imp Key\", which the client handles apart. The id of the key is derived from that of the dungeon: 9000 + (id − 970000) / 10.")},
		{Name: "key_tiers", Label: tr.N("Tiers"), Type: FieldText, Max: 400, Section: keySection,
			Hint: tr.N("\"keys:name:missions\" separated by \"/\" (1:Atelier Parade:970000,970001 / 3:Super Atelier Parade:970002): 1, 3 or 5 keys spent (the client has a button for each), the name of the tier (in the prompt), the missions of this dungeon it opens. Three tiers at most; each mission of the dungeon must be in a tier.")},
		{Name: "key_icon", Label: tr.N("Key icon"), Type: FieldText, Max: maxIconName, Section: keySection, Images: "dungeon_key",
			Upload: "workshop_key_", Hint: tr.N("A PNG under content/dungeon_key/ (102 × 102 for the game's keys), in the key bar: the template's, another one from the game, or sent.")},
		{Name: "key_icon_small", Label: tr.N("Small key icon"), Type: FieldText, Max: maxIconName, Section: keySection, Images: "dungeon_key",
			Upload: "workshop_key_small_", Hint: tr.N("A PNG under content/dungeon_key/ (40 × 40 for the game's keys): the template's, another one from the game, or sent.")},
		{Name: "key_open", Label: tr.N("Open parade image"), Type: FieldText, Max: maxIconName, Section: keySection, Images: "dungeon",
			Upload: "sp_quest_banner_key_", Hint: tr.N("A 640 × 224 PNG under content/dungeon/, shown instead of the banner when the dungeon is open: the template's, another one from the game, or sent.")},
		{Name: "key_closed", Label: tr.N("Closed parade image"), Type: FieldText, Max: maxIconName, Section: keySection, Images: "dungeon",
			Upload: "sp_quest_banner_key_seal_", Hint: tr.N("A 640 × 224 PNG under content/dungeon/ (the seal), shown when the dungeon is closed: the template's, another one from the game, or sent.")},
	}
}

// keyFileFields lists the file fields of the key, their directory, the slot, the label, the
// template column (and for the icons, the position in "large,small") and the required dimensions.
var keyFileFields = []struct {
	field, dir, slot string
	label            i18n.Msg
	col              string
	part, w, h       int
}{
	{"key_icon", keyDir, "key-icon-", tr.N("Key icon"), colKeyThumbs, 0, 0, 0},
	{"key_icon_small", keyDir, "key-icon-small-", tr.N("Small key icon"), colKeyThumbs, 1, 0, 0},
	{"key_open", dungeonDir, "key-open-", tr.N("Open parade image"), colKeyOpenImg, 0, bannerW, bannerH},
	{"key_closed", dungeonDir, "key-closed-", tr.N("Closed parade image"), colKeyCloseImg, 0, bannerW, bannerH},
}

// modelFile returns the file the template key gives the field (part: the position in
// "large,small").
func modelFile(model map[string]string, col string, part int) string {
	parts := strings.Split(model[col], ",")
	if part >= len(parts) {
		return ""
	}
	return strings.TrimSpace(parts[part])
}

// hasKey reports whether the dungeon has a key (a template key chosen).
func hasKey(f Form) bool { return f.Get("key_template") != "" }

// keyTier is a tier of a key.
type keyTier struct {
	keys     int
	name     string
	missions []string
}

// parseKeyTiers parses the tiers of the field ("keys:name:missions" separated by "/"); why:
// rejection.
func parseKeyTiers(text string) (tiers []keyTier, why i18n.Msg) {
	if strings.TrimSpace(text) == "" {
		return nil, tr.N("A key has at least one tier: \"keys:name:missions\" (1:Atelier Parade:970000).")
	}
	seenKeys := map[int]bool{}
	for _, part := range strings.Split(text, "/") {
		fields := strings.SplitN(part, ":", 3)
		if len(fields) != 3 {
			return nil, tr.M("\"%s\": a tier is written \"keys:name:missions\".", strings.TrimSpace(part))
		}
		n, err := strconv.Atoi(strings.TrimSpace(fields[0]))
		if err != nil || !keyTierCounts[n] {
			return nil, tr.M("\"%s\": a tier requires 1, 3 or 5 keys (the client has a button only for those).", strings.TrimSpace(part))
		}
		if seenKeys[n] {
			return nil, tr.M("Two tiers require %d key(s): the server would only take the first one.", n)
		}
		seenKeys[n] = true
		t := keyTier{keys: n, name: strings.TrimSpace(fields[1])}
		if t.name == "" || !displayable(t.name) || strings.HasPrefix(t.name, "MST_") {
			return nil, tr.M("\"%s\": the name of the tier, in plain text and in ASCII.", strings.TrimSpace(part))
		}
		for _, m := range strings.Split(fields[2], ",") {
			m = strings.TrimSpace(m)
			if _, ok := placeID(m); !ok {
				return nil, tr.M("\"%s\": the missions are ids separated by commas.", strings.TrimSpace(part))
			}
			if slices.Contains(t.missions, m) {
				return nil, tr.M("\"%s\": the mission %s is given twice.", strings.TrimSpace(part), m)
			}
			t.missions = append(t.missions, m)
		}
		tiers = append(tiers, t)
	}
	if len(tiers) > maxKeyTiers {
		return nil, tr.M("A key has %d tiers at most.", maxKeyTiers)
	}
	return tiers, i18n.Msg{}
}

// keyModel returns the row of the template key in dungeon_key_mst at next startup (nil: absent).
func keyModel(env *Env, model string) (map[string]string, error) {
	t, err := env.Table(keyTable, colKeyID)
	if err != nil {
		return nil, err
	}
	r, ok := t.Row(model)
	if !ok {
		return nil, nil
	}
	out := map[string]string{}
	for col := range r {
		out[col] = r.Text(col)
	}
	return out, nil
}

// dungeonMissions returns the missions of dungeon id: the workshop ones that name it, and those of
// mission_mst at next startup that carry it.
func (e *Env) dungeonMissions(id string) map[string]bool {
	out := map[string]bool{}
	for m, d := range e.placeDrafts(missionKindID) {
		if d.Form.Get("dungeon") == id {
			out[m] = true
		}
	}
	if rows, err := e.missionRows(); err == nil {
		for m, r := range rows {
			if r.Text(colDungeonID) == id {
				out[m] = true
			}
		}
	}
	return out
}

// keyCheck runs the checks of the key (on save). The missions of a tier are those of the dungeon's
// block (d to d + 9, a future mission included) or of mission_mst that carry it; whether they
// exist is decided at validation (JudgeProblems).
func (dungeonKind) keyCheck(env *Env, f Form) []FieldError {
	if !hasKey(f) {
		return nil
	}
	var errs []FieldError
	model, err := keyModel(env, f.Get("key_template"))
	switch {
	case err != nil:
		return []FieldError{{"key_template", tr.M("dungeon_key_mst cannot be read: %v", err)}}
	case model == nil:
		errs = append(errs, FieldError{"key_template", tr.M("The template key %s is not in dungeon_key_mst.", f.Get("key_template"))})
	}
	if f.Get("days") != "" {
		errs = append(errs, FieldError{"days", tr.N("A key dungeon opens with its key: it has no Vortex days (the server would reject them). Empty this field.")})
	}
	for _, req := range []struct {
		name  string
		label i18n.Msg
	}{{"key_name", tr.N("The key name")}, {"key_tiers", tr.N("The tiers")},
		{"key_icon", tr.N("The icon")}, {"key_icon_small", tr.N("The small icon")}, {"key_open", tr.N("The open image")}, {"key_closed", tr.N("The closed image")}} {
		if f.Get(req.name) == "" {
			errs = append(errs, FieldError{req.name, tr.M("%s: required for a key.", req.label)})
		}
	}
	switch name := f.Get("key_name"); {
	case !placeTextProblem(name).IsZero():
		errs = append(errs, FieldError{"key_name", placeTextProblem(name)})
	case name == impKeyName:
		errs = append(errs, FieldError{"key_name", tr.N("\"Imp Key\" is the name the client handles apart (the key of the Imps): choose another one.")})
	case name != "" && !displayable(name):
		errs = append(errs, FieldError{"key_name", tr.N("The name has only ASCII characters (without accents) and not \"???\".")})
	}
	// The key id, derived from the dungeon's, free in dungeon_key_mst (or already this dungeon's).
	if kid := keyIDOf(f.Get("id")); kid != "" {
		if t, err := env.Table(keyTable, colKeyID); err == nil {
			if r, ok := t.Row(kid); ok && r.Text(colKeyDungeon) != f.Get("id") {
				errs = append(errs, FieldError{"key_template", tr.M("The id of the key of this dungeon, %s, is already that of a key of dungeon_key_mst (to the dungeon %s, an override made by hand?): remove it first (Overlay page).",
					kid, r.Text(colKeyDungeon))})
			}
		}
	}
	for _, ff := range keyFileFields {
		if v := f.Get(ff.field); v != "" {
			if why := env.fileProblem(ff.dir, v, ".png"); !why.IsZero() {
				errs = append(errs, FieldError{ff.field, why})
			}
		}
	}
	if v := f.Get("key_tiers"); v != "" {
		tiers, why := parseKeyTiers(v)
		if !why.IsZero() {
			errs = append(errs, FieldError{"key_tiers", why})
		}
		id, idOK := placeID(f.Get("id"))
		own := env.dungeonMissions(f.Get("id"))
		for _, t := range tiers {
			for _, m := range t.missions {
				n, _ := placeID(m)
				if !own[m] && !(idOK && n >= id && n <= id+9) {
					errs = append(errs, FieldError{"key_tiers", tr.M("The mission %s is not a mission of this dungeon (%s to %s, or of mission_mst in this dungeon).",
						m, f.Get("id"), itoa(id+9))})
				}
			}
		}
	}
	return errs
}

// keyJudge checks, at validation, that the missions of the tiers exist, and that every mission of
// the dungeon is in a tier (otherwise it would never open).
func (dungeonKind) keyJudge(env *Env, f Form) []i18n.Msg {
	if !hasKey(f) {
		return nil
	}
	tiers, why := parseKeyTiers(f.Get("key_tiers"))
	if !why.IsZero() {
		return nil // rejected on save
	}
	own := env.dungeonMissions(f.Get("id"))
	listed := map[string]bool{}
	// problem: a mission that does not exist yet (missing, with its tier) or that no tier lists;
	// sorted by mission, the unlisted one first, then by tier.
	type problem struct {
		mission string
		missing bool
		tier    string
		msg     i18n.Msg
	}
	var found []problem
	for _, t := range tiers {
		for _, m := range t.missions {
			listed[m] = true
			if !own[m] {
				found = append(found, problem{m, true, t.name,
					tr.M("Key: the mission %s of the tier \"%s\" does not exist yet in this dungeon (create it, or remove it from the tier).", m, t.name)})
			}
		}
	}
	for m := range own {
		if !listed[m] {
			found = append(found, problem{m, false, "", tr.M("Key: the mission %s of this dungeon is in no tier: it would never open.", m)})
		}
	}
	sort.Slice(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if a.mission != b.mission {
			return a.mission < b.mission
		}
		if a.missing != b.missing {
			return !a.missing
		}
		return a.tier < b.tier
	})
	var out []i18n.Msg
	for _, p := range found {
		out = append(out, p.msg)
	}
	return out
}

// JudgeProblems (JudgeChecker) checks the key of a dungeon, at validation.
func (k dungeonKind) JudgeProblems(env *Env, f Form) []i18n.Msg { return k.keyJudge(env, f) }

// JudgeProblems (JudgeChecker) checks that a mission of a workshop key dungeon is in one of its
// tiers (as the dungeon carries them now: published with it if it is awaiting publication).
func (missionKind) JudgeProblems(env *Env, f Form) []i18n.Msg {
	dg := f.Get("dungeon")
	d, ok := env.placeDrafts(dungeonKindID)[dg]
	if !ok || !hasKey(d.Form) {
		return nil
	}
	tiers, why := parseKeyTiers(d.Form.Get("key_tiers"))
	if !why.IsZero() {
		return nil
	}
	for _, t := range tiers {
		if slices.Contains(t.missions, f.Get("id")) {
			return nil
		}
	}
	return []i18n.Msg{tr.M("The dungeon %s opens with a key, and the mission %s is in none of its tiers: it would never open. Add it to the tiers, on the dungeon's page.",
		dg, f.Get("id"))}
}

// keyRow returns the dungeon_key_mst row of the dungeon's key: the template key, its columns
// changed (keyFixed included). A tier is written "keys:active_type:name:missions:", active_type
// being that of the template tier of the same rank (the last one beyond; 1 without a tier), the
// last field empty (6 and 7 name the events of the game's parades, with no effect for another key).
func keyRow(model map[string]string, f Form) map[string]string {
	row := make(map[string]string, len(model)+len(keyFixed))
	for col, v := range model {
		row[col] = v
	}
	for col, v := range keyFixed {
		row[col] = v
	}
	var actives []string
	for _, part := range strings.Split(model[colKeyUsage], "/") {
		if fields := strings.SplitN(part, ":", 5); part != "" && len(fields) > 1 {
			actives = append(actives, fields[1])
		}
	}
	tiers, _ := parseKeyTiers(f.Get("key_tiers"))
	var usage []string
	for i, t := range tiers {
		active := "1"
		if len(actives) > 0 {
			active = actives[min(i, len(actives)-1)]
		}
		usage = append(usage, strconv.Itoa(t.keys)+":"+active+":"+t.name+":"+strings.Join(t.missions, ",")+":")
	}
	id := f.Get("id")
	for col, v := range map[string]string{colKeyID: keyIDOf(id), colKeyName: f.Get("key_name"), colKeyDungeon: id,
		colKeyThumbs: f.Get("key_icon") + "," + f.Get("key_icon_small"), colKeyOpenImg: f.Get("key_open"),
		colKeyCloseImg: f.Get("key_closed"), colKeyUsage: strings.Join(usage, "/")} {
		row[col] = v
	}
	return row
}

// keySlots returns the icons and the images of the parade (game files, published, copied or
// uploaded; the copy starts from the file of the template key).
func (dungeonKind) keySlots(env *Env, f Form) []Slot {
	if !hasKey(f) {
		return nil
	}
	model, _ := keyModel(env, f.Get("key_template"))
	var out []Slot
	for _, ff := range keyFileFields {
		out = append(out, env.fileSlot(ff.slot, ff.dir, ff.label, f.Get(ff.field), modelFile(model, ff.col, ff.part), SlotPNG, ff.w, ff.h)...)
	}
	return out
}

// PrepareForm (FormPreparer): a chosen (or changed) template key fills the key fields left empty:
// the dungeon name followed by "Key", its icons and its images, a one-key tier for the dungeon's
// missions. The Vortex days are not cleared: the check asks for it.
func (dungeonKind) PrepareForm(env *Env, f, prev Form) {
	if !hasKey(f) || (prev != nil && prev.Get("key_template") == f.Get("key_template")) {
		return
	}
	model, err := keyModel(env, f.Get("key_template"))
	if err != nil || model == nil {
		return
	}
	fill := func(name, v string) {
		if f.Get(name) == "" {
			f[name] = v
		}
	}
	fill("key_name", strings.TrimSpace(f.Get("name")+" Key"))
	for _, ff := range keyFileFields {
		fill(ff.field, modelFile(model, ff.col, ff.part))
	}
	if f.Get("key_tiers") == "" && f.Get("name") != "" {
		var own []string
		for m := range env.dungeonMissions(f.Get("id")) {
			own = append(own, m)
		}
		slices.SortFunc(own, byNumericID)
		if len(own) > 0 {
			f["key_tiers"] = "1:" + f.Get("name") + ":" + strings.Join(own, ",")
		}
	}
}

// stringRow returns a table row with text values.
func stringRow(m map[string]string) overlay.Row {
	out := make(overlay.Row, len(m))
	for col, v := range m {
		out[col] = v
	}
	return out
}
