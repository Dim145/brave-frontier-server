package workshop

// The "raid_map" kind (batch AT8b): a raid map copied from a game map (or a workshop
// one): its raid_map_mst row and its points (raid_point_mst), points renamed. The map
// images, the position of the points, their backgrounds, their music and their route fights
// (8f4NYKxb) stay the template's (proof P3: map 8996, a copy of Moize Plains Lv. 1, seen and
// played with its new names). Published by merge by key into server/mst/raid_map_mst.json and
// raid_point_mst.json, and to the client by X21 (server/client_raids.json: F_RAID_MAP_MST and
// F_RAID_POINT_MST).

import (
	"strings"
	"unicode"

	"bfserver/internal/i18n"
)

// Range of the workshop maps: 8900 to 8989 (8990 to 8999 are kept for hand-made tests,
// proof of AT8b); the game's maps go up to 8710.
const raidMapLo, raidMapHi = 8900, 8989

// raidMapModelDefault is the suggested template map (Moize Plains Lv. 1, the Fire Eater map).
const raidMapModelDefault = "1"

// raidPointSep is the separator of the point names in the form.
const raidPointSep = " | "

type raidMapKind struct{}

func (raidMapKind) Info() KindInfo {
	return KindInfo{ID: raidMapKindID, Label: tr.N("Raid map"), Plural: tr.N("Raid maps"), Icon: "layers", Lo: raidMapLo, Hi: raidMapHi,
		Noun: tr.N("raid map"), ModelField: "template", Feminine: true, ModelFromWorkshop: true,
		Fields: []Field{
			{Name: "id", Label: tr.N("Id"), Type: FieldID,
				Hint: tr.N("From 8900 to 8989 (8990 to 8999 are kept for tests). A published content keeps its id.")},
			{Name: "template", Label: tr.N("Template map"), Type: FieldPick, Pick: "raid_maps", Max: 10, Required: true,
				Hint: tr.N("A raid map: its images, the place of its points, their backgrounds, their music and their route battles stay its own.")},
			{Name: "name", Label: tr.N("Name"), Type: FieldText, Max: 64, Required: true,
				Hint: tr.N("The name of the map, in plain text (\"Location\" on the sheet of a quest).")},
			{Name: "points", Label: tr.N("Point names"), Type: FieldLong, Max: 2000, Required: true,
				Hint: tr.N("One name per point of the template map, in the order of their numbers, separated by \"|\" (Camp | Gentle River Bank | …).")},
		},
		Help: tr.N("raid_map_mst and raid_point_mst: published to the client by X21 (server/client_raids.json: F_RAID_MAP_MST and F_RAID_POINT_MST, downloaded again by each player). A map only serves a raid quest that names it.")}
}

// raidMapModel returns the template map's row and its points in the order of their numbers
// (nil: missing).
func raidMapModel(env *Env, model string) (map[string]string, []map[string]string, error) {
	maps, err := env.raidTable(raidMapTable, colRaidMap)
	if err != nil {
		return nil, nil, err
	}
	r := raidRow(maps, model)
	if r == nil {
		return nil, nil, nil
	}
	points, err := env.TableCols(raidPointTable, raidPointCols)
	if err != nil {
		return nil, nil, err
	}
	var out []map[string]string
	for _, p := range numericOrder(raidRowsOf(points, colRaidMap, model), colRaidPoint) {
		out = append(out, rowTexts(p))
	}
	return rowTexts(r), out, nil
}

func (k raidMapKind) New(env *Env, model string) (Form, error) {
	if model == "" {
		model = raidMapModelDefault
	}
	f := Form{"template": model}
	m, points, err := raidMapModel(env, model)
	if err != nil {
		return nil, err
	}
	if m != nil {
		var names []string
		for _, p := range points {
			names = append(names, p[colRaidPointName])
		}
		f["name"], f["points"] = m[colRaidMapName], strings.Join(names, raidPointSep)
	}
	return f, nil
}

// SuggestID returns the first free id of the range.
func (raidMapKind) SuggestID(_ *Env, _ Form, free func(int64) bool) (int64, bool) {
	for n := int64(raidMapLo); n <= raidMapHi; n++ {
		if free(n) {
			return n, true
		}
	}
	return 0, false
}

// raidPointNames returns the point names of the form.
func raidPointNames(text string) []string {
	var out []string
	for _, n := range strings.Split(text, "|") {
		out = append(out, strings.TrimSpace(n))
	}
	return out
}

func (k raidMapKind) Check(env *Env, f Form) []FieldError {
	var errs []FieldError
	m, points, err := raidMapModel(env, f.Get("template"))
	if err != nil {
		return []FieldError{{"template", tr.M("raid_map_mst cannot be read: %v", err)}}
	}
	switch {
	case f.Get("template") != "" && m == nil:
		errs = append(errs, FieldError{"template", tr.M("The template map %s is not in raid_map_mst.", f.Get("template"))})
	case m != nil && len(points) == 0:
		errs = append(errs, FieldError{"template", tr.M("The template map %s has no point in raid_point_mst.", f.Get("template"))})
	}
	if why := raidTextProblem(f.Get("name")); !why.IsZero() {
		errs = append(errs, FieldError{"name", why})
	}
	if m != nil && f.Get("points") != "" {
		names := raidPointNames(f.Get("points"))
		switch {
		case len(names) != len(points):
			errs = append(errs, FieldError{"points", tr.M("The template map has %d point(s): give as many names, separated by \"|\" (%d given).",
				len(points), len(names))})
		default:
			for i, n := range names {
				if n == "" || len(n) > 64 {
					errs = append(errs, FieldError{"points", tr.M("The name of point %s must have from 1 to 64 bytes.", points[i][colRaidPoint])})
					break
				}
				if why := raidTextProblem(n); !why.IsZero() {
					errs = append(errs, FieldError{"points", tr.M("The point %s: %s", points[i][colRaidPoint], why)})
					break
				}
			}
		}
	}
	return errs
}

// raidTextProblem checks for a plain text the client can display (neither a dictionary key
// nor a control character).
func raidTextProblem(v string) i18n.Msg {
	if why := placeTextProblem(v); !why.IsZero() {
		return why
	}
	for _, c := range v {
		if !unicode.IsPrint(c) {
			return tr.N("No control character.")
		}
	}
	return i18n.Msg{}
}

// CheckChange: a published map keeps its template (its points are the template's).
func (raidMapKind) CheckChange(_ *Env, f, published Form) []FieldError {
	if f.Get("template") != published.Get("template") {
		return []FieldError{{"template", tr.M("A published map keeps its template map (%s): its points come from it.", published.Get("template"))}}
	}
	return nil
}

// Slots: no file (the images are the template map's).
func (raidMapKind) Slots(*Env, Form) []Slot { return nil }

func (k raidMapKind) Contribute(env *Env, f Form, b *Build) error {
	m, points, err := raidMapModel(env, f.Get("template"))
	if err != nil {
		return err
	}
	if m == nil {
		return errNoModel(tr.N("the map"), f.Get("template"), "raid_map_mst")
	}
	id := f.Get("id")
	row := raidTextRow(m)
	row[colRaidMap], row[colRaidMapName] = id, f.Get("name")
	b.UpsertRow(raidMapTable, colRaidMap, row)
	names := raidPointNames(f.Get("points"))
	for i, p := range points {
		pr := raidTextRow(p)
		pr[colRaidMap] = id
		if i < len(names) && names[i] != "" {
			pr[colRaidPointName] = names[i]
		}
		b.UpsertRowCols(raidPointTable, raidPointCols, pr)
	}
	b.ClientRaidMap(id)
	return nil
}

// Used: raid_map_mst of the next startup and the client's F_RAID_MAP_MST.
func (raidMapKind) Used(env *Env) (map[int64]bool, error) {
	return env.raidIDs(raidMapTable, colRaidMap)
}
