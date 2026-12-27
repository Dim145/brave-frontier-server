package workshop

// The effect the game plays on the enemy at the hits of the ordinary attack ("eyUo6a8c" of
// unit_mst: "frame:effect group:kind,…"): the light and the sound of the hit. It is the
// template's unless the administrator chooses another one: an effect of the game, that of another
// unit, or none (docs/web/workshop.md, "The effect on the enemy").
//
// An effect group is a row of the client's F_EFFECT_GROUP_MST: particles and sounds that the
// client holds already. The groups offered are the simple ones, which the game itself gives to
// hundreds of units, one family per way of striking, one group per element. The Brave Bursts have
// their own (skill_mst), which stay those of the skill.

import (
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

const (
	colHitEffect = "eyUo6a8c"
	colHits      = "6Aou5M9r"

	hitField     = "hit_effect"
	hitUnitField = "hit_effect_unit"
	hitSectionID = "hit"

	hitNone  = "none" // no effect, no sound
	hitOther = "unit" // that of the unit named by hit_effect_unit

	// noHitEffect is what the client reads as "no effect" (BattleUnit::playBattleEffect).
	noHitEffect = "0"
)

// hitFamily is a kind of effect: its groups, by element ("" first: without an element), and the
// least number of frames between two of them. The game plays the short ones on every hit; it spaces
// out the long ones, which would otherwise pile up (measured on its 2,622 units).
type hitFamily struct {
	noun   i18n.Msg
	groups [7]string // element 0 (none) to 6
	space  int
}

var hitFamilies = []hitFamily{
	{tr.N("slash"), [7]string{"120", "121", "122", "123", "124", "125", "126"}, 0},
	{tr.N("blow"), [7]string{"130", "131", "132", "133", "134", "135", "136"}, 0},
	{tr.N("shot"), [7]string{"", "110", "111", "112", "113", "114", "115"}, 0},
	{tr.N("sparks"), [7]string{"", "100081", "200140", "300120", "400130", "500170", "600220"}, 6},
	{tr.N("small spell"), [7]string{"", "140", "180", "230", "280", "320", "360"}, 12},
	{tr.N("large spell"), [7]string{"", "150", "190", "240", "290", "330", "370"}, 24},
}

// hitElements are the elements of the effects, with the color their light has.
var hitElements = [7]struct{ name, group i18n.Msg }{
	{tr.N("No element"), tr.N("No element (white)")},
	{tr.N("Fire"), tr.N("Fire (orange)")},
	{tr.N("Water"), tr.N("Water (blue)")},
	{tr.N("Earth"), tr.N("Earth (green)")},
	{tr.N("Thunder"), tr.N("Thunder (yellow)")},
	{tr.N("Light"), tr.N("Light (pale blue)")},
	{tr.N("Dark"), tr.N("Dark (purple)")},
}

// hitFields returns the fields of the section.
func hitFields() []Field {
	options := []Option{{hitNone, tr.N("None: no light, no sound")}, {hitOther, tr.N("That of another unit")}}
	groups := map[string]i18n.Msg{}
	for e, el := range hitElements {
		for _, fam := range hitFamilies {
			if fam.groups[e] != "" {
				options = append(options, Option{fam.groups[e], tr.M("%s: %s", el.name, fam.noun)})
				groups[fam.groups[e]] = el.group
			}
		}
	}
	return []Field{
		{Name: hitField, Label: tr.N("Effect played on the enemy"), Type: FieldChoice, Max: 10, Section: hitSectionID, Options: options, Groups: groups,
			Empty: tr.N("The template's"),
			Hint:  tr.N("An effect of the game is played at the template's hits; that of another unit keeps its own rhythm, from the first hit.")},
		{Name: hitUnitField, Label: tr.N("Unit whose effect is taken"), Type: FieldPick, Pick: "units", Max: 10, Section: hitSectionID,
			Fold: tr.N("The other unit"), FoldOpen: hitField + "=" + hitOther,
			Hint: tr.N("Only its ordinary attack counts: the effect is the one seen on the enemy when it attacks.")},
	}
}

// hitSection is the part of the form the fields are in.
func hitSection() Section {
	return Section{ID: hitSectionID, Title: tr.N("Effect on the enemy"),
		Hint: tr.N("The light and the sound the game adds on the enemy at each hit of the ordinary attack. The effects drawn in the unit's own animation are set with its pictures; a Brave Burst has its own effect, that of its skill.")}
}

// hitPrepare keeps the two fields in agreement: a unit just named is a choice, any other choice
// forgets the unit.
func hitPrepare(f, prev Form) {
	if f.Get(hitUnitField) != "" && f.Get(hitUnitField) != prev.Get(hitUnitField) && f.Get(hitField) == prev.Get(hitField) {
		f[hitField] = hitOther
	}
	if f.Get(hitField) != hitOther && f.Get(hitUnitField) != "" {
		f[hitUnitField] = ""
	}
}

// hitCheck returns the refusals of the two fields.
func hitCheck(env *Env, f Form) []FieldError {
	if f.Get(hitField) != hitOther {
		return nil
	}
	id := f.Get(hitUnitField)
	if id == "" {
		return []FieldError{{hitUnitField, tr.N("Effect on the enemy: choose the unit whose effect is taken.")}}
	}
	if id == f.Get("id") {
		return []FieldError{{hitUnitField, tr.N("Effect on the enemy: choose another unit than this one.")}}
	}
	row, err := unitModel(env, id)
	switch {
	case err != nil:
		return []FieldError{{hitUnitField, tr.M("unit_mst cannot be read: %v", err)}}
	case row == nil:
		return []FieldError{{hitUnitField, tr.M("Effect on the enemy: the unit %s is not in unit_mst (nor in an imported batch).", id)}}
	}
	return nil
}

// hitEffect returns the effect column of the unit: the template's as it is, or the one chosen, on
// the template's hits (which the unit keeps). other is the row of hit_effect_unit.
func hitEffect(model, other overlay.Row, f Form) string {
	hits := hitFrames(model.Text(colHits))
	switch choice := f.Get(hitField); choice {
	case "":
	case hitNone:
		return noHitEffect
	case hitOther:
		if other != nil {
			return shiftHitEffect(other.Text(colHitEffect), hitFrames(other.Text(colHits)), hits)
		}
	default:
		for _, fam := range hitFamilies {
			if !slices.Contains(fam.groups[:], choice) {
				continue
			}
			var out []string
			last := 0
			for _, h := range hits {
				if len(out) == 0 || h-last >= max(fam.space, 1) {
					out, last = append(out, strconv.Itoa(h)+":"+choice+":1"), h
				}
			}
			if len(out) == 0 { // no hit to follow: where the template's effect starts
				first, _, _ := strings.Cut(strings.TrimSpace(model.Text(colHitEffect)), ":")
				if n, err := strconv.Atoi(first); err != nil || n < 0 {
					first = "0"
				}
				return first + ":" + choice + ":1"
			}
			return strings.Join(out, ",")
		}
	}
	return model.Text(colHitEffect)
}

// shiftHitEffect returns effect, made for the hits from, moved so that its first hit is the first
// of to.
func shiftHitEffect(effect string, from, to []int) string {
	effect = strings.TrimSpace(effect)
	if len(from) == 0 || len(to) == 0 || from[0] == to[0] {
		return effect
	}
	parts := strings.Split(effect, ",")
	for i, part := range parts {
		first, rest, ok := strings.Cut(strings.TrimSpace(part), ":")
		n, err := strconv.Atoi(first)
		if !ok || err != nil {
			continue
		}
		parts[i] = strconv.Itoa(max(n+to[0]-from[0], 0)) + ":" + rest
	}
	return strings.Join(parts, ",")
}
