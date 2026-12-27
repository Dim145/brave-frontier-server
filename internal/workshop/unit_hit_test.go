package workshop

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/overlay"
)

// hitRow returns a row of unit_mst with these effect and hits columns.
func hitRow(t *testing.T, effect, hits string) overlay.Row {
	t.Helper()
	b, err := json.Marshal(map[string]string{colHitEffect: effect, colHits: hits})
	if err != nil {
		t.Fatal(err)
	}
	var row overlay.Row
	if err := json.Unmarshal(b, &row); err != nil {
		t.Fatal(err)
	}
	return row
}

// TestHitEffect checks the effect column of a unit: the template's as it is, none, an effect of
// the game on the template's hits (the long ones spaced out), and that of another unit moved onto
// the first hit.
func TestHitEffect(t *testing.T) {
	model := hitRow(t, "0:9400065:1\r\n", "35:24:2:3,62:10:2:2,65:6:3:2,68:6:1:2,71:6:2:2,74:6:3:2,77:6:1:4,80:6:2:4,83:6:3:4,86:6:1:4,89:8:2:4,92:10:3:4\r\n")
	slash := hitRow(t, "20:121:1,24:-1:-1\r\n", "26:50:2:2,44:50:2:2")
	for _, c := range []struct {
		name  string
		form  Form
		other overlay.Row
		want  string
	}{
		{"template", Form{}, nil, "0:9400065:1\r\n"},
		{"none", Form{hitField: hitNone}, nil, "0"},
		{"every hit", Form{hitField: "126"}, nil,
			"35:126:1,62:126:1,65:126:1,68:126:1,71:126:1,74:126:1,77:126:1,80:126:1,83:126:1,86:126:1,89:126:1,92:126:1"},
		{"sparks", Form{hitField: "600220"}, nil,
			"35:600220:1,62:600220:1,68:600220:1,74:600220:1,80:600220:1,86:600220:1,92:600220:1"},
		{"small spell", Form{hitField: "360"}, nil, "35:360:1,62:360:1,74:360:1,86:360:1"},
		{"large spell", Form{hitField: "370"}, nil, "35:370:1,62:370:1,86:370:1"},
		{"another unit, later", Form{hitField: hitOther}, slash, "29:121:1,33:-1:-1"},
	} {
		if got := hitEffect(model, c.other, c.form); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// Earlier, never before the start; without hits, the template's start, or 0.
	if got := hitEffect(slash, model, Form{hitField: hitOther}); got != "0:9400065:1" {
		t.Errorf("another unit, earlier: %q", got)
	}
	if got := hitEffect(hitRow(t, "14:121:1", ""), nil, Form{hitField: "120"}); got != "14:120:1" {
		t.Errorf("no hit: %q", got)
	}
	if got := hitEffect(hitRow(t, "", ""), nil, Form{hitField: "120"}); got != "0:120:1" {
		t.Errorf("no hit, no effect: %q", got)
	}
}

// TestHitChoices checks the list: every group once, under the title of its element.
func TestHitChoices(t *testing.T) {
	f := hitFields()[0]
	seen := map[string]bool{}
	var titles []string
	for _, o := range f.Options {
		if seen[o.Value] || o.Value == "" || o.Label.IsZero() {
			t.Errorf("choice %q: twice, or empty", o.Value)
		}
		seen[o.Value] = true
		g := f.Groups[o.Value].String()
		if len(titles) == 0 || titles[len(titles)-1] != g {
			if slices.Contains(titles, g) {
				t.Errorf("the choices under %q are not together", g)
			}
			titles = append(titles, g)
		}
	}
	if len(f.Options) != 40 || len(titles) != 8 || titles[0] != "" || titles[7] != "Dark (purple)" {
		t.Errorf("%d choices, titles %q", len(f.Options), titles)
	}
}

// TestUnitHitEffect checks the two fields in a unit: the refusals, the agreement between them,
// and what is published (unit_mst for the server and the client, the archive record).
func TestUnitHitEffect(t *testing.T) {
	f := unitFixture(t)
	form, err := f.s.NewForm(ctx, "unit", "10011")
	if err != nil || form.Get(hitField) != "" {
		t.Fatalf("new unit: %q %v", form.Get(hitField), err)
	}
	for _, c := range []struct {
		effect, unit, want string
	}{
		{"99999", "", "hit_effect: Effect played on the enemy: a value among none, unit, 120"},
		{hitOther, "", "hit_effect_unit: Effect on the enemy: choose the unit whose effect is taken"},
		{hitOther, "77", "hit_effect_unit: Effect on the enemy: the unit 77 is not in unit_mst"},
		{hitOther, "910031", "hit_effect_unit: Effect on the enemy: choose another unit than this one"},
	} {
		in := form.Clone()
		in[hitField], in[hitUnitField] = c.effect, c.unit
		_, err := f.s.Create(ctx, f.actor, "unit", in)
		if got := fieldErrors(err); !strings.Contains(got, c.want) {
			t.Fatalf("%s %s: %q, want %q", c.effect, c.unit, got, c.want)
		}
	}
	published := func(d *Draft, want string) {
		t.Helper()
		file := workshopFile(t, f)
		if u := rowsOf(t, file, "unit_mst.json"); len(u) != 1 || u[0][colHitEffect] != want || u[0][colHits] != "26:50:2:2" {
			t.Fatalf("%s: unit_mst %v, want the effect %q", d.Ident, u, want)
		}
		if rec := string(file["archive"]); !strings.Contains(rec, `"effect_frame": "`+strings.TrimSpace(want)+`"`) {
			t.Fatalf("archive record: %s, want the effect %q", rec, want)
		}
	}
	d, err := f.s.Create(ctx, f.actor, "unit", form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	published(d, "20:121:1\r\n")
	save := func(effect, unit string) *Draft {
		t.Helper()
		in := d.Form.Clone()
		in[hitField], in[hitUnitField] = effect, unit
		if d, err = f.s.Save(ctx, f.actor, d.ID, d.Revision, in); err != nil {
			t.Fatal(fieldErrors(err), err)
		}
		return d
	}
	published(save("126", ""), "26:126:1")
	// A unit named without touching the choice is the choice; another choice forgets it.
	if d = save("126", "20011"); d.Form.Get(hitField) != hitOther || d.Form.Get(hitUnitField) != "20011" {
		t.Fatalf("a unit named: %q %q", d.Form.Get(hitField), d.Form.Get(hitUnitField))
	}
	published(d, "20:121:1")
	if d = save(hitNone, "20011"); d.Form.Get(hitField) != hitNone || d.Form.Get(hitUnitField) != "" {
		t.Fatalf("another choice: %q %q", d.Form.Get(hitField), d.Form.Get(hitUnitField))
	}
	published(d, "0")
	published(save("", ""), "20:121:1\r\n")
}
