package bounty

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	actor = Actor{ID: 7, Login: "admin", IP: "203.0.113.9"}
)

func init() { audit.SetLogger(quiet) }

func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return 1_800_000_000 },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	return d
}

// clock returns a clock that advances one second on each read.
func clock() func() time.Time {
	at := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)
	return func() time.Time {
		at = at.Add(time.Second)
		return at
	}
}

func notice(code, category, state string) Notice {
	return Notice{Code: code, Category: category, State: state, Priority: PriorityMedium, EN: Text{Title: "Notice " + code, What: "What " + code}}
}

func codes(notices []Notice) string {
	var out []string
	for _, n := range notices {
		out = append(out, n.Code)
	}
	return strings.Join(out, " ")
}

// auditRows returns the log lines, "action target summary", in order.
func auditRows(t *testing.T, d *db.DB) []string {
	t.Helper()
	res, err := d.Exec(ctx, "SELECT action, target_kind, target_id, actor_kind, actor_name, ip, result, summary, before_json, after_json FROM admin_audit_log ORDER BY id;")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, row := range res.Rows() {
		if row.String("target_kind") != "bounty" || row.String("result") != audit.ResultOK {
			t.Errorf("audit log row: %s %s %s", row.String("action"), row.String("target_kind"), row.String("result"))
		}
		out = append(out, row.String("action")+" "+row.String("target_id")+" "+row.String("actor_kind")+":"+row.String("actor_name")+"@"+row.String("ip"))
	}
	return out
}

func TestNormalizeAndCheck(t *testing.T) {
	n := Notice{Code: "  combat-1 ", Category: " battles", State: "wanted", Priority: "high",
		EN:    Text{Title: "  Original   battles\r\n", What: "A\r\nB  "},
		List:  "\r\n\nfirst  \r\nsecond\t\n\n",
		Links: []Link{{Label: "  A   repo ", URL: " https://example.org/x "}, {}, {Label: "", URL: ""}}}
	n.Normalize()
	if n.Code != "COMBAT-1" || n.Category != "battles" || n.EN.Title != "Original battles" || n.EN.What != "A\nB" || n.List != "first\nsecond" ||
		len(n.Links) != 1 || n.Links[0].Label != "A repo" || n.Links[0].URL != "https://example.org/x" {
		t.Fatalf("normalization: %+v", n)
	}
	if p := n.Check(); len(p) != 0 {
		t.Fatalf("valid bounty rejected: %v", p)
	}
	if n.Anchor() != "combat-1" || n.ListLines() != 2 {
		t.Errorf("anchor %q, %d lines", n.Anchor(), n.ListLines())
	}
	long := strings.Repeat("x", MaxField+1)
	for _, c := range []struct {
		name  string
		edit  func(*Notice)
		field string
		msg   string
	}{
		{"empty id", func(n *Notice) { n.Code = "" }, "code", "a prefix in capitals"},
		{"id without a number", func(n *Notice) { n.Code = "COMBAT" }, "code", "a prefix in capitals"},
		{"lowercase id", func(n *Notice) { n.Code = "combat-1" }, "code", "a prefix in capitals"},
		{"id starting with a digit", func(n *Notice) { n.Code = "1A-1" }, "code", "a prefix in capitals"},
		{"id with a space", func(n *Notice) { n.Code = "COM BAT-1" }, "code", "a prefix in capitals"},
		{"id of the automatic list", func(n *Notice) { n.Code = "AUTO-FILES" }, "code", "a prefix in capitals"},
		{"unknown category", func(n *Notice) { n.Category = "combats" }, "section", "Unknown category"},
		{"unknown state", func(n *Notice) { n.State = "trouvé" }, "state", "Unknown state"},
		{"unknown priority", func(n *Notice) { n.Priority = "urgent" }, "priority", "Unknown priority"},
		{"no title", func(n *Notice) { n.EN.Title = "" }, "title-en", "a title"},
		{"French text without a title", func(n *Notice) { n.FR.What = "Quoi" }, "title-fr", "texts need a title"},
		{"title too long", func(n *Notice) { n.FR.Title = strings.Repeat("é", MaxTitle+1) }, "title-fr", "160 characters"},
		{"field too long", func(n *Notice) { n.EN.Look = long }, "seek-en", "4000 characters"},
		{"French field too long", func(n *Notice) { n.FR.Title, n.FR.Found = "Titre", long }, "found-fr", "4000 characters"},
		{"list too heavy", func(n *Notice) { n.List = strings.Repeat(strings.Repeat("a", 99)+"\n", 6000) }, "list", "512 KiB"},
		{"list too long", func(n *Notice) { n.List = strings.Repeat("a\n", MaxListLines+1) }, "list", "20000 lines"},
		{"line too long", func(n *Notice) { n.List = "ok\n" + strings.Repeat("a", MaxListLine+1) }, "list", "Line 2"},
		{"control character", func(n *Notice) { n.List = "a\x00b" }, "list", "control character"},
		{"too many links", func(n *Notice) {
			for i := 0; i < MaxLinks+1; i++ {
				n.Links = append(n.Links, Link{URL: "https://example.org/" + strconv.Itoa(i)})
			}
		}, "links", "Twelve links"},
		{"link without an address", func(n *Notice) { n.Links = []Link{{Label: "Repository"}} }, "link-url-1", "has no address"},
		{"javascript link", func(n *Notice) { n.Links = []Link{{URL: "javascript:alert(1)"}} }, "link-url-1", "http or https"},
		{"relative link", func(n *Notice) { n.Links = []Link{{URL: "https://ok.example/"}, {URL: "/p/guide"}} }, "link-url-2", "http or https"},
		{"link with credentials", func(n *Notice) { n.Links = []Link{{URL: "https://user:secret@example.org/"}} }, "link-url-1", "login credentials"},
		{"link with a space", func(n *Notice) { n.Links = []Link{{URL: "https://example.org/a b"}} }, "link-url-1", "forbidden character"},
		{"link label too long", func(n *Notice) {
			n.Links = []Link{{Label: strings.Repeat("l", MaxLinkLabel+1), URL: "https://example.org/"}}
		}, "link-label-1", "120 characters"},
	} {
		bad := notice("COMBAT-1", "battles", StateWanted)
		c.edit(&bad)
		problems := bad.Check()
		found := false
		for _, p := range problems {
			if p.Field == c.field && strings.Contains(p.Msg.In("en"), c.msg) {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: %v", c.name, problems)
		}
	}
	// A bounty written in French only is valid; its texts serve both languages.
	fr := Notice{Code: "UNITE-1", Category: "units", State: StateFound, Priority: PriorityLow, FR: Text{Title: "Sprites"}}
	if p := fr.Check(); len(p) != 0 {
		t.Errorf("bounty in French only: %v", p)
	}
	if text, lang := fr.In("en"); text.Title != "Sprites" || lang != "fr" {
		t.Errorf("In(en) = %q (%s)", text.Title, lang)
	}
	if text, lang := n.In("fr"); text.Title != "Original battles" || lang != "en" {
		t.Errorf("In(fr) = %q (%s)", text.Title, lang)
	}
	for name, want := range map[string]bool{"combat-1": true, "ia-12": true, "a-9999": true, "COMBAT-1": false, "combat": false, "auto-files": false,
		"combat-12345": false, "-1": false, "combat-1.txt": false, "../x-1": false, "": false} {
		if ValidAnchor(name) != want {
			t.Errorf("ValidAnchor(%q) = %v", name, !want)
		}
	}
}

func TestStore(t *testing.T) {
	d := testDB(t)
	s := NewStore(d, clock())
	if list, err := s.List(ctx); err != nil || len(list) != 0 {
		t.Fatalf("fresh database: %v %v", list, err)
	}
	// Creation: at the end of the list, in category order; unique id.
	var ids []int64
	for _, n := range []Notice{notice("EFFET-1", "effects", StateWanted), notice("COMBAT-1", "battles", StateWanted), notice("COMBAT-2", "battles", StatePartial),
		notice("COMBAT-3", "battles", StateFound)} {
		id, err := s.Create(ctx, actor, n)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	list, _ := s.List(ctx)
	if codes(list) != "COMBAT-1 COMBAT-2 COMBAT-3 EFFET-1" {
		t.Fatalf("order: %s", codes(list))
	}
	var invalid *Invalid
	if _, err := s.Create(ctx, actor, notice("combat-2", "battles", StateWanted)); !errors.As(err, &invalid) || invalid.Problems[0].Field != "code" {
		t.Fatalf("duplicate id: %v", err)
	}
	if _, err := s.Create(ctx, actor, Notice{Code: "X-1"}); !errors.As(err, &invalid) {
		t.Fatalf("invalid bounty: %v", err)
	}
	// Edit: conflict check by version, unique id, rank kept.
	got, ok, err := s.Get(ctx, ids[1])
	if err != nil || !ok || got.Code != "COMBAT-1" || got.EN.What != "What COMBAT-1" || got.CreatedAt == 0 || got.UpdatedBy != 7 {
		t.Fatalf("read: %+v %v %v", got, ok, err)
	}
	edit := got
	edit.EN.Title, edit.FR, edit.List = "Battles of 2014", Text{Title: "Combats de 2014"}, "mission-565\nmission-666"
	edit.Links = []Link{{Label: "Repository", URL: "https://example.org/r"}}
	if err := s.Update(ctx, actor, edit, got.UpdatedAt+1); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale version: %v", err)
	}
	if err := s.Update(ctx, actor, edit, got.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	after, _, _ := s.Get(ctx, ids[1])
	if after.EN.Title != "Battles of 2014" || after.FR.Title != "Combats de 2014" || after.List != "mission-565\nmission-666" || len(after.Links) != 1 ||
		after.Order != got.Order || after.CreatedAt != got.CreatedAt || after.UpdatedAt <= got.UpdatedAt {
		t.Fatalf("after the edit: %+v", after)
	}
	clash := after
	clash.Code = "COMBAT-2"
	if err := s.Update(ctx, actor, clash, 0); !errors.As(err, &invalid) {
		t.Fatalf("id taken: %v", err)
	}
	if err := s.Update(ctx, actor, Notice{ID: 9999, Code: "X-1", Category: "other", State: StateWanted, Priority: PriorityLow, EN: Text{Title: "x"}}, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown bounty: %v", err)
	}
	// State: written once, nothing if the state is already that one.
	if changed, err := s.SetState(ctx, actor, ids[1], StateFound); err != nil || !changed {
		t.Fatalf("state: %v %v", changed, err)
	}
	if changed, err := s.SetState(ctx, actor, ids[1], StateFound); err != nil || changed {
		t.Fatalf("same state: %v %v", changed, err)
	}
	if _, err := s.SetState(ctx, actor, ids[1], "lost"); !errors.As(err, &invalid) {
		t.Fatalf("unknown state: %v", err)
	}
	if _, err := s.SetState(ctx, actor, 9999, StateFound); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown bounty: %v", err)
	}
	// Order: one rank at a time, within the category only.
	if moved, err := s.Move(ctx, actor, ids[3], true); err != nil || !moved {
		t.Fatalf("move up: %v %v", moved, err)
	}
	if list, _ = s.List(ctx); codes(list) != "COMBAT-1 COMBAT-3 COMBAT-2 EFFET-1" {
		t.Fatalf("after moving up: %s", codes(list))
	}
	if moved, _ := s.Move(ctx, actor, ids[1], true); moved {
		t.Error("the first of the category moved up")
	}
	if moved, _ := s.Move(ctx, actor, ids[2], false); moved {
		t.Error("the last of the category moved into the next one")
	}
	if moved, _ := s.Move(ctx, actor, ids[0], true); moved {
		t.Error("the only bounty of a category moved")
	}
	if moved, err := s.Move(ctx, actor, ids[1], false); err != nil || !moved {
		t.Fatalf("move down: %v %v", moved, err)
	}
	if list, _ = s.List(ctx); codes(list) != "COMBAT-3 COMBAT-1 COMBAT-2 EFFET-1" {
		t.Fatalf("after moving down: %s", codes(list))
	}
	for i, n := range list {
		if n.Order != i+1 {
			t.Errorf("rank of %s: %d", n.Code, n.Order)
		}
	}
	// Deletion.
	gone, err := s.Delete(ctx, actor, ids[2])
	if err != nil || gone.Code != "COMBAT-2" {
		t.Fatalf("deletion: %v %v", gone.Code, err)
	}
	if _, err := s.Delete(ctx, actor, ids[2]); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second deletion: %v", err)
	}
	if list, _ = s.List(ctx); codes(list) != "COMBAT-3 COMBAT-1 EFFET-1" {
		t.Fatalf("after deletion: %s", codes(list))
	}
	// The log: one line per successful write, none for a rejection; the actor and their address.
	rows := auditRows(t, d)
	want := []string{"bounties.create EFFET-1", "bounties.create COMBAT-1", "bounties.create COMBAT-2", "bounties.create COMBAT-3",
		"bounties.update COMBAT-1", "bounties.state COMBAT-1", "bounties.order COMBAT-3", "bounties.order COMBAT-1", "bounties.delete COMBAT-2"}
	if len(rows) != len(want) {
		t.Fatalf("log: %d lines\n%s", len(rows), strings.Join(rows, "\n"))
	}
	for i, w := range want {
		if rows[i] != w+" admin:admin@203.0.113.9" {
			t.Errorf("log, line %d: %q, expected %q", i+1, rows[i], w)
		}
	}
	// Before and after: the texts are there, the full list only by its hash.
	res, _ := d.Exec(ctx, "SELECT before_json, after_json FROM admin_audit_log WHERE action = 'bounties.update';")
	before, after2 := res.Front().String("before_json"), res.Front().String("after_json")
	if !strings.Contains(before, `"title":"Notice COMBAT-1"`) || !strings.Contains(after2, `"title":"Battles of 2014"`) ||
		!strings.Contains(after2, `"list_lines":2`) || !strings.Contains(after2, `"list_digest"`) || strings.Contains(after2, "mission-565") {
		t.Errorf("before %s\nafter %s", before, after2)
	}
	// Without a database: no bounty, no error.
	none := NewStore(nil, nil)
	if list, err := none.List(ctx); err != nil || list != nil || none.Enabled() {
		t.Errorf("without a database: %v %v", list, err)
	}
}

func TestExportParseRoundTrip(t *testing.T) {
	notices := []Notice{
		{Code: "COMBAT-1", Category: "battles", State: StateWanted, Priority: PriorityHigh,
			EN: Text{Title: "Battles <of> 2014 & more", What: "A **what**", Where: "W", Look: "L", Accept: "A", Found: "F"},
			FR: Text{Title: "Combats", What: "Quoi"}, List: "565\n666\n776", Links: []Link{{Label: "Repo", URL: "https://example.org/a?b=1&c=2"}}},
		{Code: "UNITE-1", Category: "units", State: StateFound, Priority: PriorityLow, FR: Text{Title: "Sprites"}},
	}
	data, err := Export(notices)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{`"format": "bf-bounties"`, `"version": 1`, `"code": "COMBAT-1"`, `"title": "Battles <of> 2014 & more"`,
		`"list": [`, `"565",`, `"url": "https://example.org/a?b=1&c=2"`} {
		if !strings.Contains(text, want) {
			t.Errorf("export without %s\n%s", want, text)
		}
	}
	if strings.Contains(text, `"en"`) && strings.Count(text, `"en"`) != 1 {
		t.Errorf("the empty language of a bounty is exported\n%s", text)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(back) != 2 || !sameContent(back[0], notices[0]) || !sameContent(back[1], notices[1]) || back[0].Order != 1 || back[1].Order != 2 {
		t.Fatalf("round trip: %+v", back)
	}
	again, _ := Export(back)
	if string(again) != text {
		t.Error("the export of an import is not the original export")
	}
	// Rejection: each line says what, and nothing is returned.
	for name, c := range map[string]struct{ doc, msg string }{
		"not JSON":          {`bounties`, "Unreadable JSON"},
		"other format":      {`{"format":"bf-web-export","version":1,"bounties":[]}`, "bf-bounties"},
		"other version":     {`{"format":"bf-bounties","version":2,"bounties":[]}`, "version"},
		"unknown field":     {`{"format":"bf-bounties","version":1,"bounties":[],"extra":1}`, "unknown field"},
		"bounty field":      {`{"format":"bf-bounties","version":1,"bounties":[{"code":"A-1","id":3}]}`, "unknown field"},
		"trailing text":     {`{"format":"bf-bounties","version":1,"bounties":[]} {}`, "after its JSON object"},
		"invalid bounty":    {`{"format":"bf-bounties","version":1,"bounties":[{"code":"A-1","category":"battles","state":"wanted","priority":"high"}]}`, "Bounty 1 (A-1): A bounty has a title"},
		"twice":             {`{"format":"bf-bounties","version":1,"bounties":[{"code":"A-1","category":"battles","state":"wanted","priority":"high","en":{"title":"a"}},{"code":"a-1","category":"units","state":"found","priority":"low","en":{"title":"b"}}]}`, "Bounty 2 (A-1): the id is already that of bounty 1"},
		"dangerous link":    {`{"format":"bf-bounties","version":1,"bounties":[{"code":"A-1","category":"battles","state":"wanted","priority":"high","en":{"title":"a"},"links":[{"url":"javascript:x"}]}]}`, "http or https"},
		"list as one block": {`{"format":"bf-bounties","version":1,"bounties":[{"code":"A-1","category":"battles","state":"wanted","priority":"high","en":{"title":"a"},"list":"a\nb"}]}`, "Unreadable JSON"},
		"missing category":  {`{"format":"bf-bounties","version":1,"bounties":[{"code":"A-1","state":"wanted","priority":"high","en":{"title":"a"}}]}`, "Unknown category"},
	} {
		got, err := Parse([]byte(c.doc))
		var bad *ParseError
		if !errors.As(err, &bad) || got != nil || !strings.Contains(strings.Join(bad.In("en"), "\n"), c.msg) {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	// An empty document is valid: it carries no bounty.
	if got, err := Parse([]byte(`{"format":"bf-bounties","version":1,"bounties":[]}`)); err != nil || len(got) != 0 {
		t.Errorf("empty document: %v %v", got, err)
	}
	// Many rejections: the first twenty, then their number.
	var many []docNotice
	for i := 0; i < 30; i++ {
		many = append(many, docNotice{Code: "bad"})
	}
	raw, _ := json.Marshal(document{Format: Format, Version: Version, Bounties: many})
	_, err = Parse(raw)
	var bad *ParseError
	if !errors.As(err, &bad) || len(bad.Lines) != maxParseLines+1 || !strings.Contains(bad.Lines[maxParseLines].In("en"), "other rejection(s)") {
		t.Errorf("bounded rejections: %v", err)
	}
}

func TestPlanAndImport(t *testing.T) {
	d := testDB(t)
	s := NewStore(d, clock())
	for _, n := range []Notice{notice("COMBAT-1", "battles", StateWanted), notice("COMBAT-2", "battles", StateWanted), notice("UNITE-1", "units", StateWanted)} {
		if _, err := s.Create(ctx, actor, n); err != nil {
			t.Fatal(err)
		}
	}
	before := len(auditRows(t, d))
	changed := notice("COMBAT-2", "battles", StateFound)
	changed.List = "a\nb"
	doc := []Notice{changed, notice("COMBAT-1", "battles", StateWanted), notice("EFFET-1", "effects", StatePartial)}

	// The plan does not touch the database.
	p, err := s.Plan(ctx, doc, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Created != 1 || p.Replaced != 1 || p.Same != 1 || p.Deleted != 0 || p.Kept != 1 || !p.Reordered || !p.Changes() {
		t.Fatalf("merge plan: %+v", p)
	}
	actions := map[string]string{}
	for _, r := range p.Rows {
		actions[r.Code] = r.Action
	}
	if actions["COMBAT-2"] != ActionReplace || actions["COMBAT-1"] != ActionSame || actions["EFFET-1"] != ActionCreate || actions["UNITE-1"] != ActionKeep {
		t.Fatalf("actions: %v", actions)
	}
	if !strings.Contains(p.Summary().In("fr"), "1 créé(s), 1 remplacé(s), 1 inchangé(s), 1 gardé(s) hors du document ; l'ordre de la page change") {
		t.Errorf("summary: %s", p.Summary().In("fr"))
	}
	if list, _ := s.List(ctx); codes(list) != "COMBAT-1 COMBAT-2 UNITE-1" || len(auditRows(t, d)) != before {
		t.Fatalf("the plan wrote: %s", codes(list))
	}
	pr, _ := s.Plan(ctx, doc, true)
	if pr.Deleted != 1 || pr.Kept != 0 || !strings.Contains(pr.Summary().In("fr"), "1 supprimé(s)") {
		t.Fatalf("replacement plan: %+v", pr)
	}

	// The merge: the document order within each category, the missing ones kept.
	if _, err := s.Import(ctx, actor, doc, false, ""); err != nil {
		t.Fatal(err)
	}
	list, _ := s.List(ctx)
	if codes(list) != "COMBAT-2 COMBAT-1 UNITE-1 EFFET-1" {
		t.Fatalf("after merge: %s", codes(list))
	}
	if list[0].State != StateFound || list[0].List != "a\nb" || list[3].State != StatePartial {
		t.Fatalf("content after merge: %+v", list[0])
	}
	for i, n := range list {
		if n.Order != i+1 {
			t.Errorf("rank of %s: %d", n.Code, n.Order)
		}
	}
	rows := auditRows(t, d)[before:]
	want := []string{"bounties.update COMBAT-2", "bounties.create EFFET-1", "bounties.import import"}
	if len(rows) != len(want) {
		t.Fatalf("log of the import:\n%s", strings.Join(rows, "\n"))
	}
	for i, w := range want {
		if !strings.HasPrefix(rows[i], w+" admin:admin@") {
			t.Errorf("log, line %d: %q", i+1, rows[i])
		}
	}
	// The same document a second time: nothing to write, nothing in the log.
	p2, err := s.Import(ctx, actor, doc, false, "")
	if err != nil || p2.Changes() || p2.Same != 3 || len(auditRows(t, d)) != before+3 {
		t.Fatalf("second import: %+v %v", p2, err)
	}
	// The export of the database, reimported: nothing changes.
	data, _ := Export(list)
	back, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if p3, _ := s.Plan(ctx, back, true); p3.Changes() {
		t.Fatalf("the re-imported export changes the database: %+v", p3)
	}
	// The replacement: those missing from the document are deleted.
	if _, err := s.Import(ctx, actor, doc[:1], true, ""); err != nil {
		t.Fatal(err)
	}
	if list, _ = s.List(ctx); codes(list) != "COMBAT-2" {
		t.Fatalf("after replacement: %s", codes(list))
	}
	if rows := auditRows(t, d); !strings.HasPrefix(rows[len(rows)-1], "bounties.import import ") || len(rows) != before+3+4 {
		t.Fatalf("log of the replacement: %d lines", len(rows)-before-3)
	}
	// All or nothing: an import in which a write fails leaves nothing.
	if _, err := d.Exec(ctx, "DELETE FROM web_bounties;"); err != nil {
		t.Fatal(err)
	}
	broken := []Notice{notice("A-1", "battles", StateWanted), notice("A-1", "battles", StateWanted)} // the unique index rejects the second one
	if _, err := s.Import(ctx, actor, broken, false, ""); err == nil {
		t.Fatal("a duplicate id was imported")
	}
	if list, _ = s.List(ctx); len(list) != 0 {
		t.Fatalf("half-written import: %s", codes(list))
	}
}

// The section of the full import and export: the given bounties are created or replaced,
// the others stay; the actor of the log lines is the server.
func TestRecordsSection(t *testing.T) {
	d := testDB(t)
	s := NewStore(d, clock())
	if _, err := s.Create(ctx, actor, notice("COMBAT-1", "battles", StateWanted)); err != nil {
		t.Fatal(err)
	}
	raw, err := ExportRecords(ctx, d)
	if err != nil || !strings.HasPrefix(string(raw), `[{"code":"COMBAT-1"`) {
		t.Fatalf("export: %s %v", raw, err)
	}
	in := json.RawMessage(`[{"code":"COMBAT-1","category":"battles","state":"found","priority":"low","en":{"title":"Now found"}},` +
		`{"code":"TABLE-1","category":"tables","state":"wanted","priority":"high","fr":{"title":"Une archive"}}]`)
	summary, err := CheckRecords(ctx, d, in)
	if err != nil || !strings.Contains(summary.In("en"), "1 created, 1 replaced, 0 unchanged") {
		t.Fatalf("check: %q %v", summary.In("en"), err)
	}
	if _, err := CheckRecords(ctx, d, json.RawMessage(`[{"code":"x"}]`)); err == nil {
		t.Error("invalid section accepted")
	}
	err = db.RunInTx(ctx, d, func(tx *db.Tx) error { return ApplyRecords(ctx, tx, in, 1_800_000_500) })
	if err != nil {
		t.Fatal(err)
	}
	list, _ := s.List(ctx)
	if codes(list) != "COMBAT-1 TABLE-1" || list[0].State != StateFound || list[1].UpdatedAt != 1_800_000_500 || list[1].UpdatedBy != 0 {
		t.Fatalf("after the full import: %+v", list)
	}
	rows := auditRows(t, d)
	if last := rows[len(rows)-1]; last != "bounties.import import system:full-import@" {
		t.Errorf("log: %q", last)
	}
}

// The example shipped with the server (docs/web/examples/bounties.json) imports as
// is: six to ten valid bounties, in both languages, and its export gives it back identically.
func TestDocsExample(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "web", "examples", "bounties.json")
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		t.Skip("example missing: " + path)
	}
	if err != nil {
		t.Fatal(err)
	}
	notices, err := Parse(data)
	if err != nil {
		t.Fatalf("the example does not import: %v", err)
	}
	if len(notices) < 6 || len(notices) > 10 {
		t.Errorf("%d bounties in the example (six to ten expected)", len(notices))
	}
	states := map[string]int{}
	for _, n := range notices {
		states[n.State]++
		if n.EN.Title == "" || n.FR.Title == "" || n.EN.What == "" || n.FR.What == "" {
			t.Errorf("%s: a title and \"what it is\" in both languages", n.Code)
		}
		for _, l := range n.Links {
			if !strings.HasPrefix(l.URL, "https://") || l.Label == "" {
				t.Errorf("%s: link %q", n.Code, l.URL)
			}
		}
	}
	for _, st := range States {
		if states[st] == 0 {
			t.Errorf("no bounty in state %s in the example", st)
		}
	}
	// The file is the one the export writes: an import followed by an export does not change it.
	again, err := Export(notices)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(data) {
		t.Error("the example is not shaped like an export: export it again")
	}
	// Imported into a fresh database, it creates all its bounties.
	s := NewStore(testDB(t), clock())
	p, err := s.Import(ctx, actor, notices, false, "")
	if err != nil || p.Created != len(notices) {
		t.Fatalf("import of the example: %+v %v", p, err)
	}
}
