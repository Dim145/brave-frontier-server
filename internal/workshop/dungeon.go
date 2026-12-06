package workshop

// The "dungeon" kind (batch AT7b): a Vortex dungeon, a dungeon_mst row copied from a template
// Vortex dungeon, of which the administrator changes the area (from the game or the
// workshop), the name and the description (plain text: seen on the emulator, the client
// shows the column when its dictionary lacks the key), the Vortex banner (PNG 640 × 224),
// the fight background (JPEG 640 × 440) and the Vortex days; the rest is the template's.
//
// Published by merge by key into server/mst/dungeon_mst.json, and to the client by X20
// (server/client_places.json: F_DUNGEON_MST). The days go through X6 (server/vortex.json):
// an entry for the dungeon (its days, or always open when its banner would carry a C++
// day), rather than the banner's name.
//
// An optional key (dungeon_key_mst, donjon_cle.go), prepared on 2026-11-23 without proof on
// the emulator.

import (
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// Range of the workshop dungeons: 970000 to 979890, in steps of 10 (the missions of a
// workshop dungeon d are d to d + 9; 979900 to 979999 are kept for hand-made tests, proof
// of AT6).
const dungeonLo, dungeonHi = 970000, 979890

// dungeonModelDefault is the suggested template dungeon ("Guardians of Lore", Enhancement
// area: the one of the AT6 proof).
const dungeonModelDefault = "100660"

type dungeonKind struct{}

func (dungeonKind) Info() KindInfo {
	return KindInfo{ID: dungeonKindID, Label: tr.N("Vortex dungeon"), Plural: tr.N("Vortex dungeons"), Icon: "castle", Lo: dungeonLo, Hi: dungeonHi,
		Noun: tr.N("Vortex dungeon##noun"), ModelField: "template", ModelFromWorkshop: true, Sections: keySections(),
		Fields: append([]Field{
			{Name: "id", Label: tr.N("Id"), Type: FieldID,
				Hint: tr.N("From 970000 to 979890, in steps of 10: its missions take the ten ids that follow (970000 to 970009). A published content keeps its id.")},
			{Name: "template", Label: tr.N("Template dungeon"), Type: FieldPick, Pick: "dungeons:99", Max: 10, Required: true,
				Hint: tr.N("A Vortex dungeon: its type, its thumbnail, its scenarios and the columns the form does not show stay its own.")},
			{Name: "zone", Label: tr.N("Area"), Type: FieldPick, Pick: "zones:99", Max: 10, Required: true,
				Hint: tr.N("A Vortex area of the game (Enhancement: 100001) or an area of the workshop; not a category. Fixed once published (its missions depend on it).")},
			{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: 64, Required: true,
				Hint: tr.N("In plain text, shown by the client (ASCII letters, without accents: otherwise the server hides the tile of its area).")},
			{Name: "description", Label: tr.N("Description"), Type: FieldLong, Max: 400, Hint: tr.N("In plain text; a single line.")},
			{Name: "banner", Label: tr.N("Vortex banner"), Type: FieldText, Max: maxIconName, Required: true, Images: "dungeon",
				Upload: "sp_quest_banner_workshop_",
				Hint:   tr.N("A 640 × 224 PNG under content/dungeon/, the title drawn in it: keep the template's, choose another one from the game or send one. Two tiles with the same banners: the server hides one of them.")},
			{Name: "background", Label: tr.N("Battle background"), Type: FieldText, Max: maxIconName, Required: true, Images: "dungeon",
				Upload: "dungeon_battle_workshop_", FileType: SlotJPG,
				Hint: tr.N("A 640 × 440 JPEG under content/dungeon/: keep the template's, choose another one from the game (dungeon_battle_…) or send one.")},
			{Name: "days", Label: tr.N("Vortex days"), Type: FieldText, Max: 40,
				Hint: tr.N("Empty: every day. Otherwise days among mon, tue, wed, thu, fri, sat, sun, separated by commas (\"sat,sun\"). Written in server/vortex.json (extension X6), not taken from the name of the banner. Empty for a key dungeon.")},
		}, keyFields()...),
		Help: tr.N("dungeon_mst: published to the client by X20 (server/client_places.json: F_DUNGEON_MST downloaded again by each player, about 0.7 MB). It appears in the Vortex at the restart, as soon as one of its missions has a battle.")}
}

// dungeonModel returns the template dungeon's row (nil: missing).
func dungeonModel(env *Env, model string) (overlay.Row, error) {
	g, err := env.geography()
	if err != nil {
		return nil, err
	}
	return g.dByID[model], nil
}

// clearText returns a text of the template row reused in the form, except a dictionary key
// ("MST_DUNGEONS_…"): it would display the template's text.
func clearText(v string) string {
	if strings.HasPrefix(v, "MST_") {
		return ""
	}
	return v
}

func (k dungeonKind) New(env *Env, model string) (Form, error) {
	g, err := env.geography()
	if err != nil {
		return nil, err
	}
	if model == "" {
		if g.vortexDungeon(dungeonModelDefault) {
			model = dungeonModelDefault
		} else {
			for _, r := range g.dungeons.Rows {
				if id := r.Text(colDungeonID); g.vortexDungeon(id) {
					model = id
					break
				}
			}
		}
	}
	f := Form{"template": model}
	if r := g.dByID[model]; r != nil {
		f["zone"], f["name"], f["description"] = r.Text(colAreaID), clearText(r.Text(colDungeonNm)), clearText(r.Text(colPlaceDesc))
		f["banner"], f["background"] = r.Text(colBanner), r.Text(colBattleBg)
		f["days"] = ""
	}
	return f, nil
}

// Seed: the area given by the page ("New dungeon in this area").
func (dungeonKind) Seed(_ *Env, f Form, preset Form) {
	if z := strings.TrimSpace(preset.Get("zone")); z != "" {
		f["zone"] = z
	}
}

// SuggestID returns the first free id in steps of 10 whose ten mission ids are free too.
func (dungeonKind) SuggestID(env *Env, _ Form, free func(int64) bool) (int64, bool) {
	missions := missionTaken(env)
	for n := int64(dungeonLo); n <= dungeonHi; n += 10 {
		if !free(n) {
			continue
		}
		clear := true
		for m := n; m < n+10; m++ {
			clear = clear && !missions[m]
		}
		if clear {
			return n, true
		}
	}
	return 0, false
}

// Requires: the dungeon's workshop area.
func (dungeonKind) Requires(env *Env, f Form) []Ref {
	if _, ok := env.placeDrafts(zoneKindID)[f.Get("zone")]; ok {
		return []Ref{{zoneKindID, f.Get("zone")}}
	}
	return nil
}

// parseDays returns the Vortex days of a field ("sat,sun"); nil: every day; why: rejection.
func parseDays(text string) (days []string, why i18n.Msg) {
	if strings.TrimSpace(text) == "" {
		return nil, i18n.Msg{}
	}
	for _, d := range strings.Split(text, ",") {
		d = strings.TrimSpace(d)
		if !slices.Contains(forge.VortexDayTokens[:], d) {
			return nil, tr.M("\"%s\" is not a day: mon, tue, wed, thu, fri, sat, sun, separated by commas (empty: every day).", d)
		}
		if slices.Contains(days, d) {
			return nil, tr.M("\"%s\" is given twice.", d)
		}
		days = append(days, d)
	}
	// In weekday order, like the Vortex page.
	slices.SortFunc(days, func(a, b string) int {
		return slices.Index(forge.VortexDayTokens[:], a) - slices.Index(forge.VortexDayTokens[:], b)
	})
	return days, i18n.Msg{}
}

// bannerDay reports whether the banner carries a C++ day (sp_quest_banner_monday…).
func bannerDay(banner string) bool {
	rest, ok := strings.CutPrefix(banner, "sp_quest_banner_")
	if !ok {
		return false
	}
	for _, d := range []string{"monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday", "weekend"} {
		if strings.HasPrefix(rest, d) {
			return true
		}
	}
	return false
}

// placeTextProblem says why a name or a description of a place is not valid (zero Msg: it is).
func placeTextProblem(v string) i18n.Msg {
	if strings.HasPrefix(v, "MST_") {
		return tr.N("In plain text: a dictionary key (MST_…) would show the text of another place.")
	}
	return i18n.Msg{}
}

func (k dungeonKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	id := f.Get("id")
	if n, ok := placeID(id); ok && n%10 != 0 {
		errs = append(errs, FieldError{"id", tr.N("The id of a dungeon goes in steps of 10 (970000, 970010…): its missions take the ten ids that follow.")})
	}
	g, err := env.geography()
	if err != nil {
		return append(errs, FieldError{"template", tr.M("dungeon_mst cannot be read: %v", err)})
	}
	if m := f.Get("template"); m != "" && !g.vortexDungeon(m) {
		errs = append(errs, FieldError{"template", tr.M("The template dungeon %s is not a Vortex dungeon of dungeon_mst (land 99, Vortex area).", m)})
	}
	if z := f.Get("zone"); z != "" {
		if _, _, why, ok := env.zonePlace(z); !ok {
			errs = append(errs, FieldError{"zone", tr.M("The area %s is neither in area_mst nor an area of the workshop.", z)})
		} else if !why.IsZero() {
			errs = append(errs, FieldError{"zone", why})
		}
	}
	for _, name := range []string{"name", "description"} {
		if why := placeTextProblem(f.Get(name)); !why.IsZero() {
			errs = append(errs, FieldError{name, why})
		}
	}
	if name := f.Get("name"); name != "" && !displayable(name) {
		errs = append(errs, FieldError{"name", tr.N("The name has only ASCII characters (without accents) and not \"???\": otherwise the server hides the tile of its area.")})
	}
	if b := f.Get("banner"); b != "" {
		if why := env.fileProblem(dungeonDir, b, ".png"); !why.IsZero() {
			errs = append(errs, FieldError{"banner", why})
		} else if z := f.Get("zone"); z != "" {
			if other := env.bannerClash(z, id, b); !other.IsZero() {
				errs = append(errs, FieldError{"banner", tr.M("The area %s would have the same banners as the tile %s: the server hides one of the two Vortex tiles. Choose another banner (or send one).",
					z, other)})
			}
		}
	}
	if bg := f.Get("background"); bg != "" {
		if why := env.fileProblem(dungeonDir, bg, ".jpg"); !why.IsZero() {
			errs = append(errs, FieldError{"background", why})
		}
	}
	if _, why := parseDays(f.Get("days")); !why.IsZero() {
		errs = append(errs, FieldError{"days", why})
	}
	return append(errs, k.keyCheck(env, f)...)
}

// CheckChange: a published dungeon keeps its area (its published missions carry it), and its
// key (players may hold it).
func (dungeonKind) CheckChange(_ *Env, f, published Form) []FieldError {
	var errs []FieldError
	if f.Get("zone") != published.Get("zone") {
		errs = append(errs, FieldError{"zone", tr.M("A published dungeon keeps its area (%s): its published missions carry it.", published.Get("zone"))})
	}
	if hasKey(published) && !hasKey(f) {
		errs = append(errs, FieldError{"key_template", tr.N("A dungeon published with a key keeps it: players may hold it. It can be modified, not withdrawn.")})
	}
	return errs
}

func (k dungeonKind) Slots(env *Env, f Form) []Slot {
	var banner, bg string
	if r, err := dungeonModel(env, f.Get("template")); err == nil && r != nil {
		banner, bg = r.Text(colBanner), r.Text(colBattleBg)
	}
	out := env.fileSlot("banner-", dungeonDir, tr.N("Vortex banner"), f.Get("banner"), banner, SlotPNG, bannerW, bannerH)
	out = append(out, env.fileSlot("background-", dungeonDir, tr.N("Battle background"), f.Get("background"), bg, SlotJPG, battleW, battleH)...)
	return append(out, k.keySlots(env, f)...)
}

func (k dungeonKind) Contribute(env *Env, f Form, b *Build) error {
	model, err := dungeonModel(env, f.Get("template"))
	if err != nil {
		return err
	}
	if model == nil {
		return errNoModel(tr.N("the dungeon"), f.Get("template"), "dungeon_mst")
	}
	land, _, _, ok := env.zonePlace(f.Get("zone"))
	if !ok {
		land = vortexLand
	}
	id := f.Get("id")
	row := allTextRow(model)
	for _, s := range []struct{ col, value string }{{colDungeonID, id}, {colDungeonNm, f.Get("name")}, {colPlaceDesc, f.Get("description")},
		{colAreaID, f.Get("zone")}, {colLandID, land}, {colBanner, f.Get("banner")}, {colBattleBg, f.Get("background")}} {
		row[s.col] = s.value
	}
	b.UpsertRow(dungeonTable, colDungeonID, row)
	b.ClientDungeon(id)
	if hasKey(f) {
		// The key: its dungeon_key_mst row; no Vortex days (X6 rejects them).
		km, err := keyModel(env, f.Get("key_template"))
		if err != nil {
			return err
		}
		if km == nil {
			return errNoModel(tr.N("the key"), f.Get("key_template"), "dungeon_key_mst")
		}
		b.UpsertRow(keyTable, colKeyID, stringRow(keyRow(km, f)))
		b.VortexDays(id, nil, false)
		return nil
	}
	// The days: X6 rather than the banner's name.
	days, _ := parseDays(f.Get("days"))
	b.VortexDays(id, days, len(days) == 0 && bannerDay(f.Get("banner")))
	return nil
}

// Used: dungeon_mst of the next startup and the client's F_DUNGEON_MST.
func (dungeonKind) Used(env *Env) (map[int64]bool, error) {
	g, err := env.geography()
	if err != nil {
		return nil, err
	}
	out := map[int64]bool{}
	for id := range g.dByID {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			out[n] = true
		}
	}
	for id := range env.clientTableKeys(dungeonTable) {
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			out[n] = true
		}
	}
	return out, nil
}
