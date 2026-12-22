package challenges

// Frontier Hunter: the week and its rankings, the claims, a player's Frontier Hunter, and
// the rank rewards editor (overlay, dry-run validation, audit).

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/overlay"
)

// score writes a user_frohun_scores row of event 97.
func (e *env) score(user string, cycle, mission, best, service, runs, sparks, at int64) {
	e.t.Helper()
	e.exec("INSERT INTO user_frohun_scores (user_id, cycle, mission_id, event_id, best_score, service, runs, clears, sparks,"+
		" updated_at, best_at, service_at, runs_at, sparks_at) VALUES ($1, $2, $3, 97, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13);",
		user, cycle, mission, best, service, runs, runs, sparks, at, at, at, at, at)
}

func before(t *testing.T, label, body, first, second string) {
	t.Helper()
	i, j := strings.Index(body, first), strings.Index(body, second)
	if i < 0 || j < 0 || i > j {
		t.Errorf("%s: \"%s\" should come before \"%s\" (%d, %d)", label, first, second, i, j)
	}
}

func TestFrontierHunterPages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	cycle := admincore.HunterCycleNow()

	r := b.get("/challenges/frontier-hunter")
	checkPage(t, "empty week", r, 200, "Frontier Hunter", "Investigation week", `no. <span class="mono">97</span>`, "Hunt of the Gods", "Heaven&#39;s Trial", "2.5",
		"Nobody is ranked", "MVP Heaven Sword", "never counted", "3 row(s) in service", "No claim", "See the Sandbox pool")
	absent(t, "empty week", r, "Next week")

	// Alice and Bob tied on service: Bob reached it first. Cara is in Sandbox.
	e.exec("UPDATE user_info SET sandbox_at = 1 WHERE id = 'P3';")
	e.score("P1", cycle, 5001, 80000, 300, 2, 40, t0-100)
	e.score("P1", cycle, 5002, 20000, 200, 1, 5, t0-90)
	e.score("P2", cycle, 5001, 90000, 500, 4, 10, t0-500)
	e.score("P3", cycle, 5001, 99000, 900, 9, 99, t0-10)
	e.score("P2", cycle-1, 5001, 60000, 700, 2, 1, t0-700000)
	e.exec("INSERT INTO user_frohun_claims (user_id, cycle, event_id, final_rank, service, hr_before, hr_after, claimed_at)"+
		" VALUES ('P1', $1, 97, 2, 450, 1, 3, $2);", cycle-2, t0-3600)

	r = b.get("/challenges/frontier-hunter")
	checkPage(t, "week", r, 200, "Bob", "Alice", "1,000", "1 finished week(s) still wait", "1 → 3", `href="/challenges/players/P1/frontier-hunter"`,
		"Previous week", "2 ranked")
	absent(t, "week", r, "Cara")
	before(t, "total ranking", r.body, ">Bob<", ">Alice<")
	r = b.get("/challenges/frontier-hunter?pool=sandbox")
	checkPage(t, "Sandbox pool", r, 200, "Cara", "Sandbox pool", "See the normal pool")
	absent(t, "Sandbox pool", r, ">Bob<")
	r = b.get("/challenges/frontier-hunter?week=" + itoa(cycle-1))
	checkPage(t, "previous week", r, 200, "Bob", "Next week", "Current week", "Week over", "700", "out of 1 ranked")
	// A future or unreadable week: the current week.
	checkPage(t, "upcoming week", b.get("/challenges/frontier-hunter?week="+itoa(cycle+5)), 200, "no. "+itoa(cycle))
	checkPage(t, "overview", b.get("/challenges"), 200, `href="/challenges/frontier-hunter"`, "2 hunters ranked", "is open. This week ends on")

	// A player's Frontier Hunter: Bob's lobby waits for a claim.
	r = b.get("/challenges/players/P2/frontier-hunter")
	checkPage(t, "Bob's tab", r, 200, "Hunter Rank", "rewards to claim", "Finished weeks waiting for their claim",
		"Heaven&#39;s Trial", "90,000", "The rankings as they see them", "Friends", "this player", "No claim")
	r = b.get("/challenges/players/P1/frontier-hunter")
	checkPage(t, "Alice's tab", r, 200, "investigation in progress", "1 → 3", "MVP Spark Geyser", "Ranking of the week")
	before(t, "total seen by Alice", r.body[strings.Index(r.body, "The rankings as they see them"):], ">Bob<", ">Alice<")
	checkPage(t, "tab with nothing", b.get("/challenges/players/P3/frontier-hunter"), 200, "Sandbox")
	v := e.viewer()
	checkPage(t, "viewer", v.get("/challenges/frontier-hunter"), 200, "Bob")
	checkPage(t, "tab (viewer)", v.get("/challenges/players/P1/frontier-hunter"), 200, "Hunter Rank")
}

func TestRankRewardsEditor(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const page = "/challenges/frontier-hunter/rewards"

	r := b.get(page)
	checkPage(t, "rows", r, 200, "Rank rewards", "7001", "7002", "7003", "Hunter Rank &#43;2", "3 × Potion (item 21000)",
		"1 × Heaven Sword (sphere 36700)", "places 1 to 10", "place 1", "MVP Heaven Sword (101)", "Add a reward", "Wow, you&#39;re the best!")
	absent(t, "rows", r, "6001", "pending restart", `name="op"`)
	checkPage(t, "form", b.get(page+"?line=7002"), 200, "Row 7002", `name="quantity" type="number" min="0" inputmode="numeric" value="3"`,
		"row of the image", "Validate as a dry run")
	checkPage(t, "row of another event", b.get(page+"?line=6001"), 404, "Row not found")
	checkPage(t, "unknown row", b.get(page+"?line=1"), 404, "Row not found")

	form := func(id, board, min, max, typ, target, count string) url.Values {
		return url.Values{"id": {id}, "ranking": {board}, "place_min": {min}, "place_max": {max}, "type": {typ}, "target_id": {target},
			"quantity": {count}, "param": {" "}, "quote": {"Wow, you're the best!"}}
	}
	// Dry-run validation: the preview, the effects, nothing written.
	f := form("7002", "1", "1", "10", "4", "21000", "5")
	f.Set("op", "check")
	r = b.post(page+"?line=7002", page, f)
	checkPage(t, "preview", r, 200, "Preview", "The server would take this change at the next startup",
		"Rank reward 7002 (event 97, total ranking, places 1 to 10)", "3 × type 4, target 21000 → 5 × type 4, target 21000")
	if e.read(overlay.PathRankRewardMst) != "" {
		t.Fatal("a dry-run validation wrote")
	}
	// Rejection: places reversed, a type the Presents box does not pay, unknown ranking.
	f = form("7002", "1", "10", "5", "4", "21000", "5")
	f.Set("op", "save")
	checkPage(t, "places reversed", b.post(page+"?line=7002", page, f), http.StatusUnprocessableEntity, "The last place cannot come before the first")
	f = form("7002", "1", "1", "10", "99", "21000", "5")
	f.Set("op", "save")
	checkPage(t, "unpayable type", b.post(page+"?line=7002", page, f), http.StatusUnprocessableEntity, "the present box cannot pay reward type 99")
	f = form("7002", "555", "1", "10", "4", "21000", "5")
	f.Set("op", "save")
	checkPage(t, "unknown ranking", b.post(page+"?line=7002", page, f), http.StatusUnprocessableEntity, "Choose the ranking")
	f = form("7002", "1", "1", "10", "4", "21000", "0")
	f.Set("op", "save")
	checkPage(t, "zero quantity", b.post(page+"?line=7002", page, f), http.StatusUnprocessableEntity, "the amount must be at least 1")
	if e.read(overlay.PathRankRewardMst) != "" {
		t.Fatal("a rejection wrote")
	}

	// Writing: the file declares its key, a version is kept, the write is audited.
	f = form("7002", "1", "1", "10", "4", "21000", "5")
	f.Set("op", "save")
	r = b.post(page+"?line=7002", page, f)
	if r.code != 303 || r.loc != page+"?done=saved" {
		t.Fatalf("write: %d %s\n%s", r.code, r.loc, r.body)
	}
	got := e.read(overlay.PathRankRewardMst)
	if !strings.Contains(got, `"key": [`) || !strings.Contains(got, `"wJsB35iH": "5"`) || !strings.Contains(got, `"37moriMq": " "`) || strings.Contains(got, "7001") {
		t.Fatalf("file:\n%s", got)
	}
	a := e.lastAudit("overlay.write")
	if a.Result != audit.ResultOK || a.TargetID != overlay.PathRankRewardMst || a.ActorName != "admin" {
		t.Fatalf("audit: %+v", a)
	}
	if n := e.one("SELECT COUNT(*) AS n FROM admin_overlay_versions WHERE path = $1;", overlay.PathRankRewardMst).Int64("n"); n != 1 {
		t.Fatalf("%d version(s)", n)
	}
	r = b.get(r.loc)
	checkPage(t, "after the write", r, 200, "Saved in the overlay", "changed", "5 × Potion (item 21000)", "the game serves: Total ranking, places 1 to 10: 3 × Potion")

	// A new row: the next id of the table.
	checkPage(t, "new row", b.get(page+"?line=new"), 200, "New row", "to add")
	f = form("", "1", "11", "0", "10", "0", "1")
	f.Set("quote", "Keep going!")
	f.Set("op", "save")
	r = b.post(page+"?line=new", page, f)
	if r.code != 303 {
		t.Fatalf("new row: %d\n%s", r.code, r.body)
	}
	if got = e.read(overlay.PathRankRewardMst); !strings.Contains(got, `"N1b6SUW4": "7004"`) || !strings.Contains(got, "Keep going!") {
		t.Fatalf("file:\n%s", got)
	}
	checkPage(t, "row added", b.get(page), 200, "7004", "added", "places 11 and beyond", "not served yet", "Hunter Rank &#43;1")

	// A form prepared on an outdated version: conflict, nothing written.
	f = form("7001", "1", "1", "10", "10", "0", "4")
	f.Set("op", "save")
	f.Set("base", "0000")
	checkPage(t, "conflict", b.post(page, page, f), http.StatusConflict, "Conflict")
	if e.read(overlay.PathRankRewardMst) != got {
		t.Fatal("a conflict wrote")
	}

	// Set 7002 back to the image, remove 7003 (a row of the image) then restore it, remove 7004
	// (added): the file holds nothing any more, it is deleted.
	f = form("7002", "1", "1", "10", "4", "21000", "5")
	f.Set("op", "image")
	if r = b.post(page+"?line=7002", page, f); r.code != 303 || r.loc != page+"?done=image" {
		t.Fatalf("back to the image: %d %s\n%s", r.code, r.loc, r.body)
	}
	if got = e.read(overlay.PathRankRewardMst); strings.Contains(got, "7002") {
		t.Fatalf("7002 still in the file:\n%s", got)
	}
	if r = b.post(page+"?line=7003", page, url.Values{"id": {"7003"}, "op": {"remove"}}); r.code != 303 {
		t.Fatalf("removal: %d\n%s", r.code, r.body)
	}
	if got = e.read(overlay.PathRankRewardMst); !strings.Contains(got, `"delete": [`) || !strings.Contains(got, `"7003"`) {
		t.Fatalf("delete absent :\n%s", got)
	}
	r = b.get(page)
	checkPage(t, "row removed", r, 200, "Rows of the image removed by the override (1)", "Restore")
	absent(t, "row removed", r, "MVP Heaven Sword (101)")
	if r = b.post(page, page, url.Values{"id": {"7003"}, "op": {"restore"}}); r.code != 303 || r.loc != page+"?done=image" {
		t.Fatalf("restore: %d %s\n%s", r.code, r.loc, r.body)
	}
	if r = b.post(page+"?line=7004", page, url.Values{"id": {"7004"}, "op": {"remove"}}); r.code != 303 {
		t.Fatalf("removal of the added row: %d\n%s", r.code, r.body)
	}
	if got = e.read(overlay.PathRankRewardMst); got != "" {
		t.Fatalf("the file should have been deleted:\n%s", got)
	}
	checkPage(t, "back to the image", b.get(page), 200, "MVP Heaven Sword (101)", "3 × Potion (item 21000)")
	checkPage(t, "restore a row not removed", b.post(page, page, url.Values{"id": {"7001"}, "op": {"restore"}}),
		http.StatusUnprocessableEntity, "This row is not removed by the override")

	// A reader reads, without a form; they do not write.
	v := e.viewer()
	r = v.get(page + "?line=7002")
	checkPage(t, "viewer", r, 200, "7002")
	absent(t, "viewer", r, "Validate as a dry run", "New row")
	if r := v.post(page, page, form("7002", "1", "1", "10", "4", "21000", "9")); r.code != http.StatusForbidden {
		t.Errorf("write by the viewer: %d", r.code)
	}
}

// The rank rewards list is in pages of rankRowsPerPage rows; an open row shows its page.
func TestRankRewardsPages(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const page = "/challenges/frontier-hunter/rewards"
	absent(t, "a single page", b.get(page), "Page 1 of")
	// Eleven more rows (7004 to 7014): fourteen in all.
	for i := 0; i < 11; i++ {
		f := url.Values{"id": {""}, "ranking": {"1"}, "place_min": {strconv.Itoa(100 + i)}, "place_max": {strconv.Itoa(100 + i)}, "type": {"10"},
			"target_id": {"0"}, "quantity": {"1"}, "param": {"0"}, "quote": {"Lucky place"}, "op": {"save"}}
		if r := b.post(page+"?line=new", page, f); r.code != 303 {
			t.Fatalf("row %d: %d\n%s", i, r.code, r.body)
		}
	}
	const cell = `class="num mono">`
	r := b.get(page)
	checkPage(t, "page 1", r, 200, "Change or remove a reward (14 rows)", "Page 1 of 2 · 14 result(s)", cell+"7001<", cell+"7012<",
		`href="/challenges/frontier-hunter/rewards?page=2#title-lines"`)
	absent(t, "page 1", r, cell+"7013<")
	if n := strings.Count(r.body, cell); n != rankRowsPerPage {
		t.Errorf("page 1: %d row(s)", n)
	}
	r = b.get(page + "?page=2")
	checkPage(t, "page 2", r, 200, "Page 2 of 2", cell+"7013<", cell+"7014<", "place 110")
	absent(t, "page 2", r, cell+"7001<")
	// The open row brings its page; a requested page wins.
	r = b.get(page + "?line=7014")
	checkPage(t, "open row", r, 200, "Row 7014", "Page 2 of 2", cell+"7013<")
	absent(t, "open row", r, cell+"7001<")
	checkPage(t, "open row, requested page", b.get(page+"?line=7014&page=1"), 200, "Row 7014", "Page 1 of 2", cell+"7001<")
	checkPage(t, "page out of bounds", b.get(page+"?page=9"), 200, "Page 2 of 2")
}

func TestRankRewardsWithoutOverlay(t *testing.T) {
	e := newEnvWith(t, false)
	b := e.owner()
	const page = "/challenges/frontier-hunter/rewards"
	r := b.get(page)
	checkPage(t, "overlay disabled", r, 200, "The overlay is disabled", "7001", "Hunter Rank &#43;2", "3 × Potion (item 21000)")
	absent(t, "overlay disabled", r, "New row", "Edit")
	r = b.post(page, page, url.Values{"id": {"7001"}, "op": {"save"}})
	checkPage(t, "write without overlay", r, http.StatusConflict, "Overlay disabled")
	checkPage(t, "Frontier Hunter without overlay", b.get("/challenges/frontier-hunter"), 200, "see")
}
