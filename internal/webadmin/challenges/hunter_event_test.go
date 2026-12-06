package challenges

// Frontier Hunter event in service (extension X7, server/frontier_hunter.json): the list, the
// dry-run validation, the write through the overlay, the rejections of the server's reader
// next to the field, the return to the original event, the roles and the CSRF token.

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
)

const eventPage = "/challenges/frontier-hunter/event"

// hunterEventTables writes five events in the cache. 93 has no dungeon, 94 no quest, the
// quest of 95 has no battle in the archive; 96 is complete; 97, the last row, is the
// original event. Each dungeon has its missions (the Frontier Hunter permits).
func hunterEventTables(c *cache.ServerCache) {
	byDungeon := c.MissionsByDungeon()
	byDungeon.Set(894, []int32{5094})
	byDungeon.Set(895, []int32{5009})
	byDungeon.Set(900, []int32{5001, 5002})
	byDungeon.Set(901, []int32{5001, 5002})
	init := c.InitializeResp()
	init.Challenge = []packets.ChallengeMst{
		{ID: 93, Description: "No dungeon hunt"},
		{ID: 94, DungeonID: 894, Description: "No quest hunt"},
		{ID: 95, DungeonID: 895, Description: "Broken hunt"},
		{ID: 96, DungeonID: 900, Description: "Old hunt"},
		{ID: 97, DungeonID: 901, Description: "Hunt of the Gods"},
	}
	init.ChallengeMis = append(init.ChallengeMis, packets.ChallengeMisMst{ID: 93, MissionID: 5001}, packets.ChallengeMisMst{ID: 95, MissionID: 5009},
		packets.ChallengeMisMst{ID: 96, MissionID: 5002}, packets.ChallengeMisMst{ID: 96, MissionID: 5001})
}

func newHunterEventEnv(t *testing.T, overlayOn bool) *env {
	t.Helper()
	e := newEnvWith(t, overlayOn)
	hunterEventTables(e.cache)
	return e
}

// restart is a server restart, as the page sees it. The forge reloads the file as at
// startup, a new cache puts in service the event it keeps (otherwise the last row), and the
// overlay records its fingerprints again.
func (e *env) restart() {
	e.t.Helper()
	dir := filepath.Dir(e.root)
	prevRoot := forge.BalanceRoot()
	forge.SetBalanceRoot(e.root)
	e.t.Cleanup(func() {
		forge.SetBalanceRoot(prevRoot)
		forge.LoadHunterEventAtBoot(forge.HunterEventSource{})
	})
	c := cache.New()
	fillCache(e.t, c)
	hunterEventTables(c)
	init := c.InitializeResp()
	active := int32(init.Challenge[len(init.Challenge)-1].ID)
	if id, ok := forge.CacheHooks().HunterEvent(cache.HunterEventTables{Events: init.Challenge, ArchiveDir: filepath.Join(dir, "archive"),
		Quests: func() ([]packets.ChallengeMisMst, error) { return init.ChallengeMis, nil },
		Missions: func() ([]packets.MissionMst, error) {
			var rows []packets.MissionMst
			byDungeon := c.MissionsByDungeon()
			for _, dungeon := range byDungeon.Keys() {
				ids, _ := byDungeon.Get(dungeon)
				for _, id := range ids {
					rows = append(rows, packets.MissionMst{ID: packets.I32Str(id), DungeonID: packets.I32Str(dungeon)})
				}
			}
			return rows, nil
		}}); ok {
		active = id
	}
	setCacheField(e.t, c, "activeChallengeID", active)
	cache.SetInstance(c)
	e.cache = c
	e.svc = overlay.New(overlay.Config{Root: e.root, MstRoot: filepath.Join(dir, "mst"), ArchiveRoot: filepath.Join(dir, "archive"),
		DB: e.db, Log: quiet, Now: e.clock.now})
}

func TestHunterEventPage(t *testing.T) {
	e := newHunterEventEnv(t, true)
	b := e.owner()

	r := b.get(eventPage)
	checkPage(t, "list", r, 200, "Event in service", `no. <span class="mono">97</span>`, "original event", "Hunt of the Gods", "Old hunt",
		"No dungeon hunt", "Events of challenge_mst (5)", "Heaven&#39;s Trial", `href="/missions/5002"`, "3 row(s)", "1 row(s)", "4 MVP board(s)",
		"Event 93 has no dungeon.", "Event 94 has no quest in chlng_mission_mst.", "Quest mission 5009 of event 95 has no battle in the mission archive.",
		"Monday just after midnight (server time)", "takes effect at the restart", "Validate as a dry run", "Write",
		`href="/challenges/frontier-hunter/event?event=96#choice"`, `href="/challenges/frontier-hunter/event?event=97#choice"`, `name="event" type="number" min="1" inputmode="numeric" required value=""`)
	absent(t, "list", r, "ending restart", "Back to the original event", "chosen by the file", `?event=93#choice`, `?event=95#choice`)
	checkPage(t, "Frontier Hunter", b.get("/challenges/frontier-hunter"), 200, `href="/challenges/frontier-hunter/event"`, "the last of the 5 row(s) of challenge_mst")
	// A row's "Choose" link fills the form; an unknown id does not fill it.
	checkPage(t, "Choose link", b.get(eventPage+"?event=96"), 200, `required value="96"`)
	checkPage(t, "link to an unknown id", b.get(eventPage+"?event=59"), 200, `required value=""`)

	post := func(br *browser, op, id string) resp {
		return br.post(eventPage, eventPage, url.Values{"op": {op}, "event": {id}})
	}
	// Dry-run validation: the preview and its effect, nothing written.
	r = post(b, "check", "96")
	checkPage(t, "preview", r, 200, "Preview", "The server would take this change at the next startup", `required value="96"`,
		"Frontier Hunter event in service at the next startup: event 97 \"Hunt of the Gods\", the last row of challenge_mst → event 96 \"Old hunt\", chosen by the file.")
	if e.read(overlay.PathHunterEvent) != "" {
		t.Fatal("a dry-run validation wrote")
	}
	// Rejections: an input that is not an id (validated by the form), then the rejections of
	// the server's reader, each next to the field. Nothing is written.
	for _, c := range []struct{ id, want string }{
		{"", "The event is its id in challenge_mst"},
		{"abc", "The event is its id in challenge_mst"},
		{"0", "The event is its id in challenge_mst"},
		{"-96", "The event is its id in challenge_mst"},
		{"59", "Event 59 is not in challenge_mst."},
		{"93", "Event 93 has no dungeon."},
		{"94", "Event 94 has no quest in chlng_mission_mst."},
		{"95", "Quest mission 5009 of event 95 has no battle in the mission archive."},
	} {
		for _, op := range []string{"check", "save"} {
			r = post(b, op, c.id)
			checkPage(t, "rejection of \""+c.id+"\" ("+op+")", r, http.StatusUnprocessableEntity, `<p class="field-error" id="event-err">`, c.want,
				`aria-describedby="event-help event-err" aria-invalid="true"`, `<a href="#event">`)
		}
	}
	checkPage(t, "rejection in the preview", post(b, "check", "95"), http.StatusUnprocessableEntity, "The server would reject this change", "blocks the write")
	if e.read(overlay.PathHunterEvent) != "" {
		t.Fatal("a rejection wrote")
	}
	// Without a CSRF token, or with a fake token: rejected before the form.
	for _, form := range []url.Values{{"op": {"save"}, "event": {"96"}}, {"op": {"save"}, "event": {"96"}, "csrf": {"wrong"}}} {
		req, _ := http.NewRequest(http.MethodPost, e.srv.URL+eventPage, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if r = b.send(req); r.code != http.StatusForbidden || !strings.Contains(r.body, "Form expired") {
			t.Fatalf("without CSRF token: %d\n%s", r.code, r.body)
		}
	}
	if a := e.lastAudit("auth.csrf.reject"); a.TargetID != "POST "+eventPage || e.read(overlay.PathHunterEvent) != "" {
		t.Fatalf("without CSRF token: audit %+v, file %q", a, e.read(overlay.PathHunterEvent))
	}

	// Writing: the strict file, a version, an audit line, the pending banner.
	r = post(b, "save", "96")
	if r.code != 303 || r.loc != eventPage+"?done=event" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	got := e.read(overlay.PathHunterEvent)
	if got != "{\n  \"format\": 1,\n  \"event\": 96\n}\n" || forge.ParseHunterEvent([]byte(got)).Event != 96 {
		t.Fatalf("file:\n%s", got)
	}
	a := e.lastAudit("overlay.write")
	if a.Result != audit.ResultOK || a.TargetID != overlay.PathHunterEvent || a.ActorName != "admin" || !strings.Contains(a.Summary, "96") {
		t.Fatalf("audit: %+v", a)
	}
	if n := e.one("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE path = $1;", overlay.PathHunterEvent).Int64("n"); n != 1 {
		t.Fatalf("%d version(s)", n)
	}
	r = b.get(r.loc)
	checkPage(t, "after the write", r, 200, "Saved in the overlay", "Pending restart.", "pending restart", "at the next startup",
		`no. <span class="mono">97</span>`, "original event", "Back to the original event (no. 97)", `required value="96"`)
	absent(t, "after the write", r, "chosen by the file")
	checkPage(t, "overlay", b.get("/challenges/frontier-hunter"), 200, "the last of the 5 row(s)")
	// The same event again: nothing to write.
	if r = post(b, "save", "96"); r.code != 303 || r.loc != eventPage+"?done=unchanged" {
		t.Fatalf("identical write: %d %s", r.code, r.loc)
	}
	// A form prepared on an outdated version: conflict, nothing written.
	r = b.post(eventPage, eventPage, url.Values{"op": {"save"}, "event": {"97"}, "base": {"0000"}})
	checkPage(t, "conflict", r, http.StatusConflict, "Conflict")
	if e.read(overlay.PathHunterEvent) != got {
		t.Fatal("a conflict wrote")
	}

	// The roles: the manager writes, the reader reads without a form and does not write.
	g := e.manager()
	if r = post(g, "save", "97"); r.code != 303 || r.loc != eventPage+"?done=event" || !strings.Contains(e.read(overlay.PathHunterEvent), `"event": 97`) {
		t.Fatalf("write by the manager: %d %s\n%s", r.code, r.loc, e.read(overlay.PathHunterEvent))
	}
	if a = e.lastAudit("overlay.write"); a.ActorName != "manager" {
		t.Fatalf("audit of the manager: %+v", a)
	}
	v := e.viewer()
	r = v.get(eventPage + "?event=96")
	checkPage(t, "viewer", r, 200, "Old hunt", "Hunt of the Gods", "Event 93 has no dungeon.")
	absent(t, "viewer", r, "Validate as a dry run", `name="event"`, "#choice", "Back to the original event")
	for _, op := range []string{"check", "save", "origin"} {
		if r = post(v, op, "96"); r.code != http.StatusForbidden {
			t.Errorf("%s by the viewer: %d", op, r.code)
		}
	}
	if !strings.Contains(e.read(overlay.PathHunterEvent), `"event": 97`) {
		t.Fatal("the viewer wrote")
	}

	// Going back to the original event: the file is deleted, the deletion audited.
	if r = post(b, "origin", ""); r.code != 303 || r.loc != eventPage+"?done=origin" {
		t.Fatalf("back to the origin: %d %s\n%s", r.code, r.loc, r.body)
	}
	if got = e.read(overlay.PathHunterEvent); got != "" {
		t.Fatalf("the file should have been deleted:\n%s", got)
	}
	if a = e.lastAudit("overlay.delete"); a.Result != audit.ResultOK || a.TargetID != overlay.PathHunterEvent {
		t.Fatalf("audit of the deletion: %+v", a)
	}
	r = b.get(r.loc)
	checkPage(t, "after the return", r, 200, "The file is deleted", `required value=""`)
	absent(t, "after the return", r, "ending restart", "Back to the original event")
	checkPage(t, "return without a file", post(b, "origin", ""), http.StatusUnprocessableEntity, "No file chooses the event")
}

// After a restart, the page says what the startup kept: the file's event in service, or
// the file rejected and the last row in service.
func TestHunterEventPageAfterRestart(t *testing.T) {
	e := newHunterEventEnv(t, true)
	b := e.owner()
	if r := b.post(eventPage, eventPage, url.Values{"op": {"save"}, "event": {"96"}}); r.code != 303 {
		t.Fatalf("write: %d\n%s", r.code, r.body)
	}
	e.restart()
	if st := forge.GetHunterEventStatus(); !st.Applied || st.Event != 96 {
		t.Fatalf("startup report: %+v", st)
	}
	r := b.get(eventPage)
	checkPage(t, "chosen event in service", r, 200, `no. <span class="mono">96</span>`, "chosen by the file", "applied", "in service", "original",
		"Old hunt", "Back to the original event (no. 97)", `required value="96"`, "unchanged")
	absent(t, "chosen event in service", r, "ending restart", "at the next startup")
	checkPage(t, "Frontier Hunter", b.get("/challenges/frontier-hunter"), 200, "chosen by server/frontier_hunter.json among the 5 row(s) of challenge_mst",
		`no. <span class="mono">96</span>`)

	// A file placed outside the admin and rejected at startup: the last row.
	path := filepath.Join(e.root, filepath.FromSlash(overlay.PathHunterEvent))
	if err := os.WriteFile(path, []byte(`{"format": 1, "event": 95}`), 0o644); err != nil {
		t.Fatal(err)
	}
	r = b.get(eventPage)
	checkPage(t, "file changed, to be rejected", r, 200, "Pending restart.", "would be rejected at the next startup",
		"Quest mission 5009 of event 95 has no battle in the mission archive.", `no. <span class="mono">96</span>`)
	e.restart()
	if st := forge.GetHunterEventStatus(); st.Applied || !st.Present || st.Event != 0 {
		t.Fatalf("startup report: %+v", st)
	}
	r = b.get(eventPage)
	checkPage(t, "file rejected at startup", r, 200, "Rejected at startup: Quest mission 5009 of event 95 has no battle in the mission archive.",
		"The last row of challenge_mst is in service.", `no. <span class="mono">97</span>`, "original event", "rejected", `required value="95"`)
	absent(t, "file rejected at startup", r, "chosen by the file", "Pending restart.")
	// The form replaces the rejected file with an event the server accepts.
	if r = b.post(eventPage, eventPage, url.Values{"op": {"save"}, "event": {"96"}}); r.code != 303 {
		t.Fatalf("replacement of the rejected file: %d\n%s", r.code, r.body)
	}
	if v := e.svc.VerdictNow(overlay.PathHunterEvent); v.Refused() || !strings.Contains(v.Summary.In("en"), "event 96") {
		t.Fatalf("dry-run verdict: %+v", v)
	}
}

func TestHunterEventPageWithoutOverlay(t *testing.T) {
	e := newHunterEventEnv(t, false)
	b := e.owner()
	r := b.get(eventPage)
	checkPage(t, "overlay disabled", r, 200, "The overlay is disabled", "Hunt of the Gods", "Old hunt", `no. <span class="mono">97</span>`,
		"Events of challenge_mst (5)", "Heaven&#39;s Trial")
	absent(t, "overlay disabled", r, "Validate as a dry run", `name="event"`, "#choice", "cannot be chosen")
	r = b.post(eventPage, eventPage, url.Values{"op": {"save"}, "event": {"96"}})
	checkPage(t, "write without overlay", r, http.StatusConflict, "Overlay disabled")
}

// The list is in pages of hunterEventsPerPage events; without a requested page, the one of
// the form's event, otherwise the one of the next startup's event.
func TestHunterEventPages(t *testing.T) {
	e := newHunterEventEnv(t, true)
	init := e.cache.InitializeResp()
	var rows []packets.ChallengeMst
	for id := 1; id <= 30; id++ {
		rows = append(rows, packets.ChallengeMst{ID: packets.I32Str(id), DungeonID: 900, Description: "Hunt"})
		init.ChallengeMis = append(init.ChallengeMis, packets.ChallengeMisMst{ID: packets.I32Str(id), MissionID: 5001})
	}
	init.Challenge = append(rows, init.Challenge...)
	b := e.owner()
	const cell = `class="num mono">`
	r := b.get(eventPage)
	checkPage(t, "page of the original event", r, 200, "Events of challenge_mst (35)", "Page 4 of 4 · 35 result(s)", cell+"97<", cell+"93<")
	absent(t, "page of the original event", r, cell+"30<")
	r = b.get(eventPage + "?page=1")
	checkPage(t, "page 1", r, 200, "Page 1 of 4", cell+"1<", cell+"10<", `href="/challenges/frontier-hunter/event?page=2#title-events"`)
	absent(t, "page 1", r, cell+"11<")
	if n := strings.Count(r.body, cell); n != hunterEventsPerPage {
		t.Errorf("page 1: %d row(s)", n)
	}
	checkPage(t, "page of the event of the form", b.get(eventPage+"?event=14"), 200, "Page 2 of 4", cell+"14<", `required value="14"`)
	checkPage(t, "requested page", b.get(eventPage+"?event=14&page=1"), 200, "Page 1 of 4", `required value="14"`)
	checkPage(t, "page out of bounds", b.get(eventPage+"?page=9"), 200, "Page 4 of 4")
}

// The "In service" panel says what the game serves, from the tables loaded at startup; the
// list is that of the next startup. An image (or a pending override) that removes the served
// event and changes another one's quests does not change the panel: event 97 stays shown,
// with its quests, and its disappearance is announced.
func TestHunterEventServedFromLoadedTables(t *testing.T) {
	e := newHunterEventEnv(t, true)
	b := e.owner()
	dir := filepath.Dir(e.root)
	events := []packets.ChallengeMst{{ID: 95, DungeonID: 895, Description: "Broken hunt"}, {ID: 96, DungeonID: 900, Description: "Next hunt"}}
	quests := []packets.ChallengeMisMst{{ID: 96, MissionID: 5002}}
	var a, q []string
	for i := range events {
		a = append(a, string(packets.Marshal(&events[i])))
	}
	for i := range quests {
		q = append(q, string(packets.Marshal(&quests[i])))
	}
	for name, text := range map[string]string{"challenge_mst.json": `{"mQC4s5ka":[` + strings.Join(a, ",") + `]}`,
		"chlng_mission_mst.json": `{"5M8jI4cP":[` + strings.Join(q, ",") + `]}`} {
		if err := os.WriteFile(filepath.Join(dir, "mst", name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := b.get(eventPage)
	checkPage(t, "served event removed from the table of the next startup", r, 200,
		`no. <span class="mono">97</span> · Hunt of the Gods`, "removed at the next startup", "the game serves it until the restart",
		"Heaven&#39;s Trial", `href="/missions/5001"`, "Events of challenge_mst (2)", "Next hunt",
		`At the next startup</dt><dd>no. <span class="mono">96</span>`, "pending restart")
	absent(t, "served event removed from the table of the next startup", r, "no event", "challenge_mst is empty", "challenge_mst was empty",
		"Old hunt")
	// The quests shown under "In service" are those the game serves (5001 and 5002),
	// not those of the next startup's table.
	served := r.body[strings.Index(r.body, `id="title-service"`):strings.Index(r.body, `id="title-events"`)]
	if !strings.Contains(served, `href="/missions/5001"`) || !strings.Contains(served, `href="/missions/5002"`) {
		t.Errorf("quests of the served event:\n%s", served)
	}
}

// Something unreadable in place of server/frontier_hunter.json (here a directory) does not
// close the page: the list reads, the problem is stated next to the file, a write is
// rejected with its explanation, and "Go back to the original event" deletes it.
func TestHunterEventUnreadableFile(t *testing.T) {
	e := newHunterEventEnv(t, true)
	b := e.owner()
	path := filepath.Join(e.root, filepath.FromSlash(overlay.PathHunterEvent))
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	r := b.get(eventPage)
	checkPage(t, "unreadable file", r, 200, "does not read", "Back to the original event (no. 97)", "Deletes the unreadable file",
		`no. <span class="mono">97</span>`, "Events of challenge_mst (5)", "Old hunt")
	r = b.post(eventPage, eventPage, url.Values{"op": {"save"}, "event": {"96"}})
	checkPage(t, "write over an unreadable file", r, http.StatusConflict, "does not read: nothing can be written to it", `required value="96"`)
	// The reader deletes nothing.
	if r = e.viewer().post(eventPage, eventPage, url.Values{"op": {"origin"}}); r.code != http.StatusForbidden {
		t.Fatalf("back to the origin by the viewer: %d", r.code)
	}
	if r = b.post(eventPage, eventPage, url.Values{"op": {"origin"}}); r.code != 303 || r.loc != eventPage+"?done=origin" {
		t.Fatalf("back to the origin: %d %s\n%s", r.code, r.loc, r.body)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("the unreadable file is still there: %v", err)
	}
	if a := e.lastAudit("overlay.delete"); a.Result != audit.ResultOK || a.TargetID != overlay.PathHunterEvent || a.ActorName != "admin" {
		t.Fatalf("audit of the deletion: %+v", a)
	}
	r = b.get(r.loc)
	checkPage(t, "after the deletion", r, 200, "The file is deleted", `required value=""`)
	absent(t, "after the deletion", r, "does not read", "Back to the original event")
}
