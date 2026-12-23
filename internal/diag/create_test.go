package diag

import (
	"bytes"
	"errors"
	stdimage "image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"bfserver/internal/catalog"
	"bfserver/internal/packets"
	"bfserver/internal/workshop"
)

func pointStates(c ContentCheck) map[string]string {
	out := map[string]string{}
	for _, p := range c.Checks {
		out[p.Code] = p.State
	}
	return out
}

// TestContentCheck: the checklist of a token from an empty draft to its publication, always in
// step with the verdict of the workshop; the queue says what cannot go.
func TestContentCheck(t *testing.T) {
	e := newFixture(t)
	write(t, filepath.Join(e.dir, "mst", "event_token_mst.json"), `{"l234vdKs":[{"Slkc395l":"8112","s35idar9":"Rift Memorial"}]}`)
	var img bytes.Buffer
	if err := png.Encode(&img, stdimage.NewNRGBA(stdimage.Rect(0, 0, 98, 98))); err != nil {
		t.Fatal(err)
	}
	game := filepath.Join(e.dir, "game")
	for _, n := range []string{"event_token_8112_item_icon", "event_token_8112_small_icon", "event_token_8112_icon", "event_exchange_8112_label1", "event_exchange_8112_label2"} {
		write(t, filepath.Join(game, "content", "mytown_top", n+".png"), img.String())
	}
	w := workshop.New(workshop.Config{DB: e.d, Overlay: e.cfg.Overlay(), GameRoots: []string{game}, Log: quiet})
	e.cfg.Workshop = func() *workshop.Service { return w }
	e.cfg.Started = 1
	e.s = New(e.cfg)
	who := workshop.Actor{ID: 1, Login: "admin"}

	if _, err := e.s.ContentCheckByID(ctx, 1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no draft: %v", err)
	}
	d, err := w.Create(ctx, who, "token", workshop.Form{"id": "9001", "template": "8112", "name": "Snow token"})
	if err != nil {
		t.Fatal(err)
	}
	check := func() ContentCheck {
		t.Helper()
		c, err := e.s.ContentCheckByID(ctx, d.ID)
		if err != nil {
			t.Fatal(err)
		}
		cur, _ := w.Get(ctx, d.ID)
		j, err := w.Judge(ctx, cur)
		if err != nil {
			t.Fatal(err)
		}
		if c.Ready != (j.Status == workshop.VerdictReady) || (cur.Pending() && c.Ready != (len(c.Missing()) == 0)) {
			t.Fatalf("checklist %s, workshop %s: %+v", c.Summary, j.Status, c.Checks)
		}
		for _, p := range c.Checks {
			if p.Text == "" {
				t.Errorf("%s: no text", p.Code)
			}
		}
		return *c
	}
	c := check()
	want := map[string]string{"content.fields": CheckOK, "content.id": CheckOK, "content.references": CheckOK,
		"content.pictures": CheckFailed, "content.picture_fit": CheckUnknown, "content.accepted": CheckOK}
	for code, state := range want {
		if got := pointStates(c)[code]; got != state {
			t.Errorf("%s: %s, want %s", code, got, state)
		}
	}
	if c.State != ContentDraft || c.Summary != "4 of 6" || c.Ready || len(c.Missing()) != 2 {
		t.Fatalf("incomplete draft: %+v", c)
	}
	if list, err := e.s.ContentChecks(ctx); err != nil || len(list) != 1 || list[0].Summary != "4 of 6" {
		t.Fatalf("all drafts: %+v %v", list, err)
	}
	if _, err := w.CopyModelFiles(ctx, who, d.ID); err != nil {
		t.Fatal(err)
	}
	if c = check(); !c.Ready || c.Summary != "6 of 6" {
		t.Fatalf("complete draft: %+v", c)
	}
	if list, _ := e.s.ContentChecks(ctx); !list[0].Ready {
		t.Fatal("a sent file did not refresh the kept dry runs")
	}
	// They are kept as long as neither a draft nor an overlay file changes.
	at := e.s.contentAt
	if _, err := e.s.ContentChecks(ctx); err != nil || !e.s.contentAt.Equal(at) {
		t.Fatalf("the dry runs were not kept: %v", err)
	}
	loose := filepath.Join(e.root, "loose.json")
	write(t, loose, "{}")
	if _, err := e.s.ContentChecks(ctx); err != nil || e.s.contentAt.Equal(at) {
		t.Fatalf("an overlay file written outside the service did not refresh the kept dry runs: %v", err)
	}
	if err := os.Remove(loose); err != nil {
		t.Fatal(err)
	}
	if f := find(t, e.todo().Items, "workshop.ready"); f.Facts.Count != 1 {
		t.Fatalf("ready: %+v", f)
	}

	// The game takes the number meanwhile: the draft no longer passes.
	write(t, filepath.Join(e.dir, "mst", "event_token_mst.json"), `{"l234vdKs":[{"Slkc395l":"8112","s35idar9":"Rift Memorial"},{"Slkc395l":"9001","s35idar9":"Taken"}]}`)
	if c = check(); c.State != ContentFix || pointStates(c)["content.id"] != CheckFailed || pointStates(c)["content.accepted"] != CheckUnknown {
		t.Fatalf("taken number: %+v", c)
	}
	e.exec("UPDATE admin_workshop_drafts SET verdict = $1 WHERE id = $2;", workshop.VerdictRefused, d.ID)
	if f := find(t, e.todo().Items, "workshop.draft_problem"); f.Facts.Name != "Snow token" || f.Action.Path != "/workshop/"+itoa(d.ID) {
		t.Fatalf("queue: %+v", f)
	}
	write(t, filepath.Join(e.dir, "mst", "event_token_mst.json"), `{"l234vdKs":[{"Slkc395l":"8112","s35idar9":"Rift Memorial"}]}`)

	plan, err := w.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Publish(ctx, who, plan.Key); err != nil {
		t.Fatal(err)
	}
	if c = check(); c.State != ContentScheduled {
		t.Fatalf("published before the restart: %s", c.State)
	}
	if list, _ := e.s.ContentChecks(ctx); len(list) != 0 {
		t.Fatalf("nothing left to publish: %+v", list)
	}
	e.cfg.Started = 1 << 40
	if got, _ := New(e.cfg).ContentCheckByID(ctx, d.ID); got.State != ContentLive {
		t.Fatalf("after the restart: %s", got.State)
	}
	if _, known := e.s.ContentOwners(ctx, "token", "9001"); known {
		t.Error("the holders of a token are not counted")
	}
	e.exec("INSERT INTO user_items (user_id, item_id, item_num) VALUES ('P1', 900001, 2), ('P2', 900001, 1), ('P3', 900001, 0);")
	if n, known := e.s.ContentOwners(ctx, "item", "900001"); !known || n != 2 {
		t.Errorf("holders of an item: %d %t", n, known)
	}
}

// TestUnitStatsReference: the range of a rarity comes from its battle units alone.
func TestUnitStatsReference(t *testing.T) {
	e := newFixture(t)
	var units []packets.UnitMst
	for i := range packets.I32Str(11) {
		units = append(units, packets.UnitMst{ID: 100 + i, Rarity: 5, MaxLv: 80, MaxHp: 1000 + 100*i, MaxAtk: 10 * i, MaxDef: 5, MaxRec: 7})
	}
	units = append(units, packets.UnitMst{ID: 200, Rarity: 5, Kind: 1, MaxLv: 80, MaxHp: 99999}, packets.UnitMst{ID: 201, Rarity: 6, MaxLv: 80, MaxHp: 50})
	snap := catalog.Build(catalog.Sources{Units: units})
	e.cfg.Catalog = func() *catalog.Snapshot { return snap }
	r, err := New(e.cfg).UnitStatsReference(5)
	if err != nil || r.Units != 11 || r.HP != (StatRange{1100, 1500, 1900}) || r.ATK != (StatRange{10, 50, 90}) {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := New(e.cfg).UnitStatsReference(9); !errors.Is(err, ErrInput) {
		t.Errorf("rarity 9: %v", err)
	}
}
