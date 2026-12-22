package diag

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/gme"
	"bfserver/internal/overlay"
)

// The tests' rotation: gates 3000 and 4000, one a week.
func TestRailBoard(t *testing.T) {
	e := newFixture(t)
	b, err := e.s.RailBoard(ctx, now, 4)
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Weeks) != 4 || b.Every != 2 || len(b.Issues) != 0 || b.Weeks[0].Gates[0].Tile != 21 {
		t.Fatalf("board: %+v", b)
	}
	first, second := b.Weeks[0].Gates[0], b.Weeks[1].Gates[0]
	if first.Gate.ID == second.Gate.ID || b.Weeks[2].Gates[0].Gate.ID != first.Gate.ID || !strings.HasPrefix(first.Picture.Path, "gacha/") || first.Picture.Kind != PictureTile {
		t.Errorf("weeks: %+v", b.Weeks)
	}
	// Without its image: told once, with the picture that is left.
	e.files["gacha/fire.png"], e.files["gacha/water.png"] = false, false
	if b, err = e.s.RailBoard(ctx, now, 4); err != nil || len(b.Issues) != 2 || b.Issues[0].Code != RailNoImage || b.Issues[0].Severity != Urgent {
		t.Errorf("no image: %+v %v", b.Issues, err)
	}
	if !slices.Contains(b.Weeks[3].Gates[0].Issues, RailNoImage) {
		t.Error("every week shows its problem")
	}
	// A single gate: the same every week. No gate: the rotation stops.
	write(t, e.root+"/"+overlay.PathRotation, strings.Replace(image["archive/summon_rotation.json"], `,{"gate":4000,"art":"water.png"}`, "", 1))
	if b, _ = e.s.RailBoard(ctx, now, 4); !slices.ContainsFunc(b.Issues, func(f Finding) bool { return f.Code == RailRepeat }) {
		t.Errorf("repeat: %+v", b.Issues)
	}
	write(t, e.root+"/"+overlay.PathRotation, `{"about":"","first_week":"2026-10-26","grace_seconds":0,"default_art":"def.png","after_tile":3,"slot_tiles":[21],"pool":[]}`)
	if b, _ = e.s.RailBoard(ctx, now, 4); len(b.Issues) != 1 || b.Issues[0].Code != RailStopped {
		t.Errorf("stopped: %+v", b.Issues)
	}
}

func TestRotationPlan(t *testing.T) {
	e := newFixture(t)
	week := gme.GameWeekAt(now.Unix())
	plan := func(a RotationAsk) RotationPlan {
		t.Helper()
		p, err := e.s.RotationPlan(ctx, a, now)
		if err != nil {
			t.Fatalf("%+v: %v", a, err)
		}
		return p
	}
	swap := plan(RotationAsk{Change: RotationSwapGates, Gate: 3000, With: 4000})
	if !swap.ThisWeek || len(swap.Weeks) != 52 || swap.Every != 2 || swap.Rotation.Pool[0].Gate != 4000 || swap.Rotation.Pool[0].Art != "water.png" ||
		!strings.Contains(swap.Text, "every 2 weeks") {
		t.Errorf("swap: %+v", swap.Text)
	}
	if w := plan(RotationAsk{Change: RotationSwapWeeks, Week: week, To: week + 1}); !slices.Equal(w.Rotation.Pool, swap.Rotation.Pool) {
		t.Errorf("weeks: %+v", w.Rotation.Pool)
	}
	// A newcomer takes a place: the other one leaves.
	in := plan(RotationAsk{Change: RotationReplace, Gate: 3000, With: 1000, Image: "t1.png"})
	if len(in.In) != 1 || in.In[0].ID != "1000" || len(in.Out) != 1 || in.Out[0].ID != "3000" || in.Rotation.Pool[0] != (overlay.RotationGate{Gate: 1000, Art: "t1.png"}) {
		t.Errorf("replace: %+v", in)
	}
	// For one week: only that week changes, then the rotation goes back.
	featured := in.Weeks[0].Week
	once := plan(RotationAsk{Change: RotationReplace, Gate: 3000, With: 1000, Once: true})
	if len(once.Weeks) != 1 || once.Weeks[0].Week != featured || int64(once.Back) != gme.GameWeekStart(featured+1) || len(once.Before.Pool) != 2 {
		t.Errorf("once: %+v", once)
	}
	if img := plan(RotationAsk{Change: RotationImage, Gate: 3000, Image: "t1.png"}); len(img.Weeks) != 0 || img.Rotation.Pool[0].Art != "t1.png" {
		t.Errorf("image: %+v", img)
	}
	for name, a := range map[string]RotationAsk{
		"same gate":   {Change: RotationSwapGates, Gate: 3000, With: 3000},
		"not in it":   {Change: RotationSwapGates, Gate: 3000, With: 1000},
		"past":        {Change: RotationSwapWeeks, Week: week - 1, To: week},
		"common gate": {Change: RotationSwapWeeks, Week: week, To: week + 2},
		"unknown":     {Change: RotationReplace, Gate: 3000, With: 77},
		"same image":  {Change: RotationImage, Gate: 3000, Image: "fire.png"},
		"wrong week":  {Change: RotationReplace, Gate: 3000, With: 1000, Once: true, Week: featured + 1},
		"nothing":     {},
	} {
		if _, err := e.s.RotationPlan(ctx, a, now); !errors.Is(err, ErrInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTicketsAndPictures(t *testing.T) {
	e := newFixture(t)
	e.files["summon_ticket_v2/spring.png"] = true
	write(t, e.root+"/"+overlay.PathSummonTickets, `{"format":1,"table":"summon_ticket_v2_mst.json","rows":[{"b0D2iq2d":"7","7Ffmi96v":"777","s35idar9":"Lost","b38adb8i":""}]}`)
	e.exec("INSERT INTO user_summon_tickets_v2 (user_id, ticket_id, count) VALUES ('P1', 7, 3), ('P2', 7, 1), ('P3', 1, 0);")
	e.exec("UPDATE user_info SET summon_tickets = 4 WHERE id = 'P1';")
	v, err := e.s.Tickets(ctx, now)
	if err != nil || len(v.Tickets) != 2 {
		t.Fatalf("tickets: %+v %v", v, err)
	}
	spring, lost := v.Tickets[0], v.Tickets[1]
	if spring.Gate.Name != "Rare" || spring.Icon != "summon_ticket_v2/spring.png" || !spring.OnRail || spring.Owned != 0 || len(spring.Issues) != 0 {
		t.Errorf("spring: %+v", spring)
	}
	if lost.Owned != 2 || lost.Held != 4 || !slices.Equal(lost.Issues, []string{TicketNoGate, TicketNoIcon}) || v.Universal != 4 || v.UniversalPlayers != 1 {
		t.Errorf("lost: %+v %d", lost, v.Universal)
	}
	if td := e.s.Todo(ctx, now, TodoOptions{}); !slices.ContainsFunc(td.Items, func(f Finding) bool { return f.Code == TicketNoGate && f.Facts.Count == 2 }) {
		t.Error("the queue does not name the ticket")
	}
	// The picture of a gate: its tile, its banner, the default tile, its unit.
	picture := func(id int32) GatePicture {
		t.Helper()
		p, err := e.s.GatePictures(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return p[id]
	}
	if p := picture(3000); p != (GatePicture{"gacha/fire.png", PictureTile}) {
		t.Errorf("tile: %+v", p)
	}
	e.files["gacha/fire.png"] = false
	if p := picture(3000); p != (GatePicture{}) {
		t.Errorf("none: %+v", p)
	}
	e.files["unit/img/unit_ills_thum_30.png"] = true
	if p := picture(3000); p.Kind != PictureUnit {
		t.Errorf("unit: %+v", p)
	}
}

// A gate that is not written yet has its checklist.
func TestGateReview(t *testing.T) {
	e := newFixture(t)
	gates, err := e.cfg.Overlay().SummonGates()
	if err != nil {
		t.Fatal(err)
	}
	g, _ := gates.Gate(3000)
	rec, row := g.Record, g.Row.Clone()
	rec.ID = 6000
	r, err := e.s.GateReview(ctx, GateProposal{Record: rec, Row: row, Tile: "1", Image: "t1.png"}, now)
	if err != nil || r.ID != 6000 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, c := range r.Checks {
		if (c.Code == PointRail || c.Code == PointImage || c.Code == PointName) && c.State != CheckOK {
			t.Errorf("%s: %s", c.Code, c.Text)
		}
	}
	if _, err := e.s.GateCheck(ctx, 6000, now); !errors.Is(err, ErrNotFound) {
		t.Error("the proposal was kept")
	}
}
