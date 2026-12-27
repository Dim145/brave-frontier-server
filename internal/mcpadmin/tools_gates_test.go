package mcpadmin

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bfserver/internal/overlay"
)

// gatesFixture is a server with more gates than one answer holds: 300 gates (ids 3000 to 3299), the
// first with 5,000 units and the others with 1 to 3, a rotation of 60, 1,200 rows without a pool,
// and a gate in each of the other states. The clock is in the first week of the rotation.
func gatesFixture(t *testing.T) func(args map[string]any) (map[string]any, string) {
	t.Helper()
	dir := t.TempDir()
	row := func(id int, name, gems, honor string) string {
		return fmt.Sprintf(`{"7Ffmi96v":"%d","4N27mkt1":"%s","S1oz60Hc":"2","03UGMHxF":"%s","J3stQ7jd":"%s","3sdHQb69":"<center>[<color=255:0:0>%s</color>]"}`, id, name, gems, honor, name)
	}
	pool := func(n int) string {
		units := make([]string, n)
		for i := range units {
			units[i] = fmt.Sprintf(`{"unit_id":%d,"weight":%d,"name":"Summoned Unit %d"}`, 10000+i, 1+i%2, i)
		}
		return "[" + strings.Join(units, ",") + "]"
	}
	rows := []string{row(1000, "Honor Summon", "0", "200"), row(2000, "Tutorial", "5", "0"), row(2500, "Free Summon", "0", "0")}
	records := []string{`{"id":1000,"priority":1,"pool":` + pool(2) + `}`, `{"id":2000,"priority":1,"pool":` + pool(1) + `}`,
		`{"id":2500,"priority":1,"pool":[]}`, `{"id":9000,"priority":1,"pool":` + pool(1) + `}`}
	var rotation []string
	for i := range 300 {
		id := 3000 + i
		rows = append(rows, row(id, fmt.Sprintf("Limited Gate: Élite Pickup %d", i), "5", "0"))
		units := 1 + i%3
		if i == 0 {
			units = 5000
		}
		records = append(records, fmt.Sprintf(`{"id":%d,"priority":1,"caption_msg":"<center>[<b>Collab Summon: Grand Heroes %d</b>]<br>Now","pool":%s}`, id, i, pool(units)))
		if i < 60 {
			rotation = append(rotation, fmt.Sprintf(`{"gate":%d,"art":""}`, id))
		}
	}
	for i := range 1200 {
		rows = append(rows, row(20000+i, fmt.Sprintf("Old Summon %d", i), "3", "0"))
	}
	for name, text := range map[string]string{
		"mst/gacha_mst.json":                `{"5Y4GJeo3":[` + strings.Join(rows, ",") + `]}`,
		"mst/gacha_category_mst.json":       `{"IBs49NiH":[{"vx9uyQVQ":"3","In7lGGLn":"t3.png","2r4EoNt4":2,"3rCmq58M":"1000,3001,3100","qA7M9EjP":0,"SzV0Nps7":2147483647}]}`,
		"mst/summon_ticket_v2_mst.json":     `{"hE1d083b":[{"b0D2iq2d":"8","7Ffmi96v":"3100","s35idar9":"Spring Ticket","b38adb8i":"s.png"}]}`,
		"archive/gacha.json":                `[` + strings.Join(records, ",") + `]`,
		"archive/summon_rotation.json":      `{"about":"The order is the calendar","first_week":"2026-10-26","grace_seconds":900,"default_art":"d.png","after_tile":3,"slot_tiles":[21,22,23],"pool":[` + strings.Join(rotation, ",") + `]}`,
		"balance/server/mst/gacha_mst.json": `{"rows":[` + row(3200, "Changed", "7", "0") + `],"delete":["9999"]}`,
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e := newEnv(t, func(cfg *Config) {
		ov := overlay.New(overlay.Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
			DB: cfg.DB, Log: quiet})
		cfg.Overlay = func() *overlay.Service { return ov }
		cfg.Now = func() time.Time { return time.Date(2026, 10, 28, 12, 0, 0, 0, time.UTC) }
	}, false)
	_, secret := e.key("game.read")
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	return func(args map[string]any) (map[string]any, string) {
		t.Helper()
		return callTool(t, cs, "gates", args)
	}
}

// size is the length of an answer, as a model reads it.
func size(t *testing.T, out map[string]any) int {
	t.Helper()
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return len(b)
}

// decode reads an answer into v.
func decode(t *testing.T, out map[string]any, v any) {
	t.Helper()
	b, _ := json.Marshal(out)
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func TestGatesShort(t *testing.T) {
	call := gatesFixture(t)
	out, refused := call(nil)
	if refused != "" {
		t.Fatal(refused)
	}
	if n := size(t, out); n > 10_000 {
		t.Errorf("the short answer has %d characters", n)
	}
	var first gatesAnswer
	decode(t, out, &first)
	if first.Total != 304 || first.Shown != linesDefault || len(first.Gates) != linesDefault || first.NextOffset != linesDefault ||
		first.Note != "254 more gates: repeat the call with offset=50" || first.NoPool != 1200 || first.GatesError != "" || len(first.Problems) != 0 {
		t.Errorf("page: %+v, %d rows without pool, %v %s", first.listPage, first.NoPool, first.Problems, first.GatesError)
	}
	if strings.Contains(fmt.Sprint(out), "Summoned Unit") {
		t.Error("the short answer lists units")
	}
	r := first.Rotation
	if r == nil || len(r.Weeks) != gatesWeeks || r.Gates != 60 || r.Problem != "" || r.Weeks[0].From != "2026-10-26" || r.Weeks[1].From != "2026-11-02" ||
		len(r.Weeks[1].Gates) != 3 || r.Weeks[1].Gates[0] != (gateRef{3003, "Limited Gate: Élite Pickup 3", "Collab Summon: Grand Heroes 3"}) {
		t.Fatalf("rotation: %+v", r)
	}

	// Page after page, every gate once.
	lines := map[uint32]gateLine{}
	for offset, calls := 0, 0; ; calls++ {
		out, refused := call(map[string]any{"offset": offset, "limit": 100})
		if refused != "" || calls > 4 {
			t.Fatalf("offset %d: %s", offset, refused)
		}
		var p gatesAnswer
		decode(t, out, &p)
		if p.Offset != offset || (offset > 0) != (p.Rotation == nil) {
			t.Errorf("offset %d: %+v, rotation %v", offset, p.listPage, p.Rotation)
		}
		for _, l := range p.Gates {
			if _, twice := lines[l.ID]; twice {
				t.Errorf("gate %d twice", l.ID)
			}
			lines[l.ID] = l
		}
		if offset = p.NextOffset; offset == 0 {
			break
		}
	}
	if len(lines) != 304 {
		t.Errorf("%d gates in all", len(lines))
	}
	for id, want := range map[uint32]string{
		1000: "200 honor, 2 units, on_rail", 2000: "5 gems, 1 units, tutorial", 2500: "free, 0 units, off_rail", 9000: ", 1 units, no_row",
		3000: "5 gems, 5000 units, featured", 3002: "5 gems, 3 units, featured",
		3001: "5 gems, 2 units, featured", 3059: "5 gems, 3 units, in_rotation", // 3001 is on a fixed tile too: the rail leaves it out
		3100: "5 gems, 2 units, on_rail", 3200: "7 gems, 3 units, off_rail",
	} {
		if l := lines[id]; fmt.Sprintf("%s, %d units, %s", l.Price, l.Units, l.State) != want {
			t.Errorf("gate %d: %+v, want %s", id, l, want)
		}
	}
	if l := lines[3100]; len(l.Tickets) != 1 || l.Tickets[0] != (ticketRef{"8", "Spring Ticket"}) || l.Overlay || !lines[3200].Overlay {
		t.Errorf("tickets, overlay: %+v %+v", l, lines[3200])
	}
	// A limit out of bounds, an offset past the end.
	out, _ = call(map[string]any{"limit": 100_000})
	decode(t, out, &first)
	if first.Shown != linesMax {
		t.Errorf("limit: %+v", first.listPage)
	}
	if out, _ = call(map[string]any{"offset": 5000}); !strings.Contains(fmt.Sprint(out["note"]), "304 gates in all") || out["shown"] != 0.0 {
		t.Errorf("past the end: %v", out)
	}
}

func TestGatesDetail(t *testing.T) {
	call := gatesFixture(t)
	// The pool of 5,000 units, page after page, each one bounded.
	seen, percent := map[uint32]bool{}, 0.0
	for offset, calls := 0, 0; ; calls++ {
		args := map[string]any{"id": 3000, "offset": offset}
		if offset > 0 {
			args["limit"] = 100_000
		}
		out, refused := call(args)
		if refused != "" || calls > 30 {
			t.Fatalf("offset %d: %s", offset, refused)
		}
		n, bound := size(t, out), 10_000
		if offset > 0 {
			bound = 18_000
		}
		if n > bound {
			t.Errorf("offset %d: %d characters", offset, n)
		}
		var g gateDetail
		decode(t, out, &g)
		if g.Units != 5000 || g.Pool.Total != 5000 || g.TotalWeight != 7500 {
			t.Fatalf("offset %d: %d units, %+v, weight %d", offset, g.Units, g.Pool.listPage, g.TotalWeight)
		}
		for _, u := range g.Pool.Units {
			seen[u.Unit] = true
			percent += u.Percent
		}
		if offset = g.Pool.NextOffset; offset == 0 {
			break
		}
	}
	if len(seen) != 5000 || math.Abs(percent-100) > 0.5 {
		t.Errorf("%d units, %f %%", len(seen), percent)
	}

	// A small gate: everything in one answer.
	out, refused := call(map[string]any{"id": 3005})
	if refused != "" {
		t.Fatal(refused)
	}
	var g gateDetail
	decode(t, out, &g)
	if g.Name != "Limited Gate: Élite Pickup 5" || g.Title != "Collab Summon: Grand Heroes 5" || g.State != gateInRotation || !g.PlainTickets ||
		g.Record == nil || g.Record.From != "image" || g.Record.Caption == nil || g.RowFrom != "image" || g.Row.Text(overlay.ColGachaGems) != "5" {
		t.Errorf("detail: %+v", g)
	}
	if len(g.Pool.Units) != 3 || g.Pool.NextOffset != 0 || g.Pool.Units[1] != (gateUnit{10001, "Summoned Unit 1", 2, 50}) {
		t.Errorf("pool: %+v", g.Pool)
	}
	if r := g.Rotation; r == nil || r.Place != 6 || r.Image != "d.png" || len(r.Weeks) != gatesWeeks || r.Weeks[0] != "2026-11-02" || r.Weeks[1] != "2027-03-22" {
		t.Errorf("place: %+v", r)
	}
	// Changed by the overlay, with the digest of the file.
	g = gateDetail{}
	out, _ = call(map[string]any{"id": 3200})
	decode(t, out, &g)
	if g.Name != "Changed" || g.RowFrom != "overlay, instead of the image" || g.Digests[overlay.PathGachaMst] == "" || g.Digests[overlay.PathGacha] != "" || g.Rotation != nil {
		t.Errorf("overlay: %+v", g)
	}
	// A row without a pool, a gate without a row.
	g = gateDetail{}
	out, _ = call(map[string]any{"id": 20007})
	decode(t, out, &g)
	if g.State != gateNoPool || g.Name != "Old Summon 7" || g.Record != nil || g.Row == nil || g.PlainTickets || !strings.Contains(g.Pool.Note, "no pool") {
		t.Errorf("without a pool: %+v", g)
	}
	g = gateDetail{}
	out, _ = call(map[string]any{"id": 9000})
	decode(t, out, &g)
	if g.State != gateNoRow || g.Row != nil || g.RowFrom != "" || len(g.Pool.Units) != 1 {
		t.Errorf("without a row: %+v", g)
	}
}

func TestGatesLists(t *testing.T) {
	call := gatesFixture(t)
	for _, c := range []struct {
		args  map[string]any
		total int
		want  string
	}{
		{map[string]any{"query": "grand heroes 29"}, 13, `"id":3029`},            // 29, 129, 229, 290 to 299: by the title
		{map[string]any{"query": "elite pickup 7"}, 57, `"id":3007`},             // by the name, accents ignored
		{map[string]any{"query": "3123"}, 1, `"id":3123`},                        // by the id
		{map[string]any{"query": "old summon 119"}, 0, `"rows_without_pool":12`}, // 119, 1119, 1190 to 1199
		{map[string]any{"query": "nowhere"}, 0, `"note":"no gates found"`},
		{map[string]any{"query": "élite", "limit": 10, "offset": 10}, 299, `"next_offset":20`},
		{map[string]any{"list": "gates"}, 304, `"id":1000`},
		{map[string]any{"list": "rotation"}, 60, `"next_offset":50`},
		{map[string]any{"list": "rotation", "query": "heroes 59"}, 1, `"place":60`},
		{map[string]any{"list": "rotation", "offset": 50}, 60, `"about":"The order is the calendar"`},
		{map[string]any{"list": "no_pool"}, 1200, `"rows":[{"id":20000,"name":"Old Summon 0","price":"3 gems"}`},
		{map[string]any{"list": "no_pool", "offset": 1190}, 1200, `"id":21199`},
	} {
		out, refused := call(c.args)
		var page listPage
		if refused == "" {
			decode(t, out, &page)
		}
		b, _ := json.Marshal(out)
		if refused != "" || page.Total != c.total || !strings.Contains(string(b), c.want) || len(b) > 10_000 {
			t.Errorf("%v: %s, %+v, %d characters: %.600s", c.args, refused, page, len(b), b)
		}
	}
	// With id, the query keeps units.
	out, refused := call(map[string]any{"id": 3000, "query": "unit 499"})
	var g gateDetail
	decode(t, out, &g)
	if refused != "" || g.Units != 5000 || g.Pool.Total != 15 || g.Pool.Units[0].Unit != 10499 || g.TotalWeight != 7500 {
		t.Errorf("units by name: %s %+v", refused, g.Pool)
	}

	for want, args := range map[string]map[string]any{
		"no gate 777":           {"id": 777},
		"id of a gate expected": {"id": -1},
		"not both":              {"id": 3000, "list": "rotation"},
		"unknown list":          {"list": "units"},
	} {
		if out, refused := call(args); out != nil || !strings.Contains(refused, want) {
			t.Errorf("%v: %v %q", args, out, refused)
		}
	}
}

// Without the files of the game, the list says so; a gate asked for by its id is refused.
func TestGatesWithoutFiles(t *testing.T) {
	e := newEnv(t, nil, false)
	_, secret := e.key("game.read")
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	out, refused := callTool(t, cs, "gates", nil)
	if refused != "" || out["gates_error"] == nil || out["rotation_error"] == nil {
		t.Errorf("list: %v %q", out, refused)
	}
	for _, args := range []map[string]any{{"id": 3000}, {"list": "rotation"}, {"list": "no_pool"}} {
		if _, refused := callTool(t, cs, "gates", args); refused == "" || strings.Contains(refused, "internal error") {
			t.Errorf("%v: %q", args, refused)
		}
	}
}
