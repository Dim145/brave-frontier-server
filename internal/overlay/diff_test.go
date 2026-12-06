package overlay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/i18n"
)

func lines(d Diff) []string {
	var out []string
	for _, l := range d.Lines {
		if l.Text != "" {
			out = append(out, l.Op+" "+i18n.Decode("fr", l.Text))
			continue
		}
		out = append(out, l.Op+" "+i18n.Decode("fr", l.Path)+" "+i18n.Decode("fr", l.Old)+" → "+i18n.Decode("fr", l.New))
	}
	return out
}

func TestDiffJSON(t *testing.T) {
	spec, _ := Lookup("server/archive/gacha.json")
	old := `{"format":1,"file":"gacha.json","records":[{"id":3000,"priority":1,"pool":[{"unit_id":1,"weight":5}]},{"id":3001,"priority":2}]}`
	nw := `{"format":1,"file":"gacha.json","records":[{"id":3000,"priority":4,"pool":[{"unit_id":1,"weight":5}]},{"id":3002,"priority":2}]}`
	d := DiffFiles(spec, []byte(old), true, []byte(nw), true)
	got := strings.Join(lines(d), "\n")
	for _, want := range []string{"~ records[id=3000].priority 1 → 4", "− records[id=3001]", "+ records[id=3002]"} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q in:\n%s", want, got)
		}
	}
	if d.Added != 1 || d.Removed != 1 || d.Changed != 1 || d.Mode != "json" {
		t.Errorf("accounts: %+v", d)
	}
	// Same JSON, different formatting: identical.
	if d := DiffFiles(spec, []byte(old), true, []byte(strings.ReplaceAll(old, ",", ", ")), true); !d.Empty() {
		t.Errorf("formatting: %+v", d)
	}
	// Order of a pool: it matters.
	rot, _ := Lookup("server/archive/summon_rotation.json")
	d = DiffFiles(rot, []byte(`{"pool":[{"gate":1},{"gate":2}]}`), true, []byte(`{"pool":[{"gate":2},{"gate":1}]}`), true)
	if d.Changed != 1 || !strings.Contains(strings.Join(lines(d), "\n"), "pool (ordre)") {
		t.Errorf("order: %v", lines(d))
	}
	// Rows of an MST table by their key.
	mst, _ := Lookup("server/mst/gacha_mst.json")
	d = DiffFiles(mst, []byte(`{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"3000","n":"A"}]}`), true,
		[]byte(`{"format":1,"table":"gacha_mst.json","rows":[{"7Ffmi96v":"3000","n":"B"}]}`), true)
	if got := strings.Join(lines(d), "\n"); !strings.Contains(got, `rows[7Ffmi96v="3000"].n "A" → "B"`) {
		t.Errorf("table MST: %s", got)
	}
	// Creation, deletion, text that is not JSON.
	if d := DiffFiles(spec, nil, false, []byte("{}"), true); d.Mode != "new" {
		t.Errorf("creation: %+v", d)
	}
	if d := DiffFiles(spec, []byte("{}"), true, nil, false); d.Mode != "delete" {
		t.Errorf("deletion: %+v", d)
	}
	d = DiffFiles(spec, []byte("a\nb\nc\nd\ne\nf\ng\nh\ni\n{"), true, []byte("a\nb\nc\nd\ne\nX\ng\nh\ni\n{"), true)
	if d.Mode != "text" || d.Added != 1 || d.Removed != 1 {
		t.Errorf("text: %+v", d)
	}
}

func TestMyers(t *testing.T) {
	a := strings.Split("a b c a b b a", " ")
	b := strings.Split("c b a b a c", " ")
	ops, ok := myers(a, b, 100)
	if !ok {
		t.Fatal("no path")
	}
	// Replaying the operations gives b.
	var got []string
	dels := 0
	for _, op := range ops {
		switch op.kind {
		case editKeep:
			if a[op.a] != b[op.b] {
				t.Fatalf("kept different: %v", op)
			}
			got = append(got, a[op.a])
		case editAdd:
			got = append(got, b[op.b])
		case editDel:
			dels++
		}
	}
	if strings.Join(got, " ") != strings.Join(b, " ") {
		t.Fatalf("replayed: %v", got)
	}
	// Minimum distance of the Myers example: 5.
	adds := len(ops) - dels - (len(a) - dels)
	if dels+adds != 5 {
		t.Errorf("distance %d", dels+adds)
	}
	if _, ok := myers(strings.Split("a b c d e f", " "), strings.Split("u v w x y z", " "), 3); ok {
		t.Error("bound ignored")
	}
}

func TestImageDiffAndExternal(t *testing.T) {
	f := newFixture(t, map[string]string{
		"server/archive/boss_drops.json": `{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 10}`,
		"server/tuning.json":             `{}`,
	})
	write(t, filepath.Join(filepath.Dir(f.root), "archive", "boss_drops.json"),
		`{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 25}`)
	d, ok := f.s.ImageDiff("server/archive/boss_drops.json")
	if !ok || d.Changed != 1 || !strings.Contains(d.Lines[0].Path, "drop_merit_percent") {
		t.Fatalf("image: %+v %v", d, ok)
	}
	if _, ok := f.s.ImageDiff("server/tuning.json"); ok {
		t.Fatal("difference with the image for a file that has none")
	}
	// Record of the files changed outside the admin: one version each, once.
	got, err := f.s.RecordExternal(ctx)
	if err != nil || len(got) != 2 {
		t.Fatalf("recorded: %v %v", got, err)
	}
	if again, _ := f.s.RecordExternal(ctx); len(again) != 0 {
		t.Fatalf("recorded twice: %v", again)
	}
	st, _ := f.s.State(ctx, "server/tuning.json")
	if !st.External || st.Last == nil || st.Last.Origin != OriginExternal {
		t.Fatalf("state: %+v", st)
	}
	// Deleted by hand: a deletion version.
	if err := os.Remove(filepath.Join(f.root, "server/tuning.json")); err != nil {
		t.Fatal(err)
	}
	if got, _ := f.s.RecordExternal(ctx); len(got) != 1 || got[0] != "server/tuning.json" {
		t.Fatalf("deletion recorded: %v", got)
	}
	vs, _ := f.s.Versions(ctx, "server/tuning.json", 0)
	if len(vs) != 2 || !vs[0].Deleted() || vs[0].Origin != OriginExternal {
		t.Fatalf("versions: %+v", vs)
	}
}
