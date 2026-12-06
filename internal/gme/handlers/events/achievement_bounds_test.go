package events

// Review 127, findings 3-2, 3-3 and 3-4: giant lists sent to achievements held the single
// connection (repeated validations inside the transaction) or flooded the log. Tests
// ported from the review (l127_a_accept_test.go, l127_a_receive_test.go,
// l127_a_deliver_test.go), plus equivalence tests: a normal client list gives the same
// result as before (they also pass on the code from before the fix).

import (
	"context"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

// logCounter is what the log would write (info level, the BF_LOG_LEVEL default).
type logCounter struct{ bytes, lines atomic.Int64 }

func (w *logCounter) Write(p []byte) (int, error) {
	w.bytes.Add(int64(len(p)))
	w.lines.Add(1)
	return len(p), nil
}

// countLog returns the handlers' log, counted for the duration of the test.
func countLog(t *testing.T) *logCounter {
	t.Helper()
	logSink := &logCounter{}
	prev := handlers.Logger()
	handlers.SetLogger(slog.New(slog.NewTextHandler(logSink, nil)))
	t.Cleanup(func() { handlers.SetLogger(prev) })
	return logSink
}

// holdsConnection runs the request, then a neighbor request 300 ms later (another player);
// returns the request's duration, the neighbor's wait and its error.
func holdsConnection(t *testing.T, d *db.DB, request func()) (elapsed, wait time.Duration, err error) {
	t.Helper()
	done := make(chan time.Duration, 1)
	start := time.Now()
	go func() {
		request()
		done <- time.Since(start)
	}()
	time.Sleep(300 * time.Millisecond)
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	probeStart := time.Now()
	_, err = d.Exec(probeCtx, "SELECT 1;")
	wait = time.Since(probeStart)
	return <-done, wait, err
}

// idList returns "1,2,…,n".
func idList(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if i > 1 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(i))
	}
	return b.String()
}

// 3-2: AchievementAccept, category 2, 30,000 distinct ids. The log was built with
// "outcome +=" (quadratic cost) inside the transaction: 9 s of single connection held.
// Expected: under one second, the neighbor served, one bounded log line.
func TestAchievementAcceptLongList(t *testing.T) {
	d, _ := setup(t)
	logSink := countLog(t)
	ids := idList(30000)
	elapsed, wait, err := holdsConnection(t, d, func() {
		res, err := call(t, AchievementAccept, `,"1Q2pGAXE":[{"KT71m8Ae":"2","3rhygS9K":"0","M7SXoc31":"`+ids+`","mnZ5K4Ii":"1"}]`)
		if err != nil || res.IsError() {
			t.Errorf("AchievementAccept: %+v %v", res, err)
		}
	})
	t.Logf("30,000 ids (%d bytes): %v; neighbor: %v (%v); log %d bytes", len(ids), elapsed, wait, err, logSink.bytes.Load())
	if elapsed > time.Second || err != nil || logSink.bytes.Load() > 4096 {
		t.Fatalf("30,000 ids: AchievementAccept %v, neighbor %v (%v), log %d bytes", elapsed, wait, err, logSink.bytes.Load())
	}
}

// challengeSubjects sets up the canonical week of daily challenges (category 2), and Monday
// 2026-11-09, 09:00 UTC: the window offers 89008881 to 89008885.
func challengeSubjects(t *testing.T, c *cache.ServerCache) {
	t.Helper()
	var rows []packets.AchievementSubjectMst
	for id := int32(89008881); id <= 89008915; id++ {
		rows = append(rows, packets.AchievementSubjectMst{ID: packets.I32Str(id), Category: 2, DispOrder: 8500, CondParam: "2", Point: 400})
	}
	setField(t, c, "achievementSubjectMst", rows)
	c.InitializeResp().Defines.MaxAchievementChallengeAcceptCount = 3
	monday := time.Date(2026, time.November, 9, 9, 0, 0, 0, time.UTC)
	prev := gme.SystemClock
	gme.SystemClock = func() time.Time { return monday }
	t.Cleanup(func() { gme.SystemClock = prev })
}

// A Start All list with ids outside the challenges and duplicates: the same challenges
// start as before (in order, the limit of 3 stops the tail).
func TestAchievementAcceptSameChallenges(t *testing.T) {
	d, c := setup(t)
	challengeSubjects(t, c)
	ids := "1,89008882,25000,89008881,89008882,89008906,89008884,89008885,abc"
	res, err := call(t, AchievementAccept, `,"1Q2pGAXE":[{"KT71m8Ae":"2","3rhygS9K":"0","M7SXoc31":"`+ids+`","mnZ5K4Ii":"1"}]`)
	if err != nil || res.IsError() {
		t.Fatalf("AchievementAccept: %+v %v", res, err)
	}
	rows, err := d.Exec(ctx, "SELECT subject_id FROM user_daily_challenges WHERE user_id = 'u1' AND state = 1 ORDER BY subject_id;")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, row := range rows.Rows() {
		got = append(got, row.String("subject_id"))
	}
	if strings.Join(got, ",") != "89008881,89008882,89008884" {
		t.Fatalf("challenges started: %v; expected 89008881, 89008882, 89008884 (89008906 outside the window, 89008885 beyond the limit)", got)
	}
}

// 3-3: AchievementRewardReceive with the catalogue's 873 ids, 2,700 units in UnitMst
// and 1,500 finished missions. The counters were recomputed for each achievement: 2 s of
// single connection held. Expected: under 300 ms (13 ms measured; 1.1 s before the
// fix), the neighbor served.
func TestAchievementReceiveAllSubjects(t *testing.T) {
	d, c := setup(t)
	const subjects = 873
	catalogue := make([]packets.AchievementSubjectMst, subjects)
	var ids strings.Builder
	for i := range catalogue {
		catalogue[i].ID = packets.I32Str(1000 + i)
		catalogue[i].Category = 1
		if i > 0 {
			ids.WriteByte(',')
		}
		ids.WriteString(strconv.Itoa(1000 + i))
	}
	setField(t, c, "achievementSubjectMst", catalogue)
	units := make([]packets.UnitMst, 2700) // unit_mst.json: 2,622 rows
	for i := range units {
		units[i].ID = packets.I32Str(10000 + i)
		units[i].Cost = 10
	}
	setField(t, c, "unitMst", units)
	tx, err := d.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for m := 0; m < 1500; m++ {
		if _, err := tx.Exec(ctx, "INSERT INTO user_campaign_missions (user_id, mission_id, state, attain_percent, clear_count) VALUES ('u1', $1, 2, 100, 1);", strconv.Itoa(100000+m)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	elapsed, wait, err := holdsConnection(t, d, func() {
		res, err := call(t, AchievementRewardReceive, `,"1Q2pGAXE":[{"KT71m8Ae":"1","3rhygS9K":"0","M7SXoc31":"`+ids.String()+`"}]`)
		if err != nil || res.IsError() {
			t.Errorf("claim: %+v %v", res, err)
		}
	})
	t.Logf("%d distinct achievements: %v; neighbor: %v (%v)", subjects, elapsed, wait, err)
	// Under PostgreSQL (-tags bfpgtest), each query makes a network round trip: the two lock
	// queries of each unfinished achievement take ~0.4 s there, the earlier recomputation
	// would have taken several seconds there (about twenty queries per achievement).
	limit := 300 * time.Millisecond
	if _, notSQLite := d.Exec(ctx, "SELECT sqlite_version();"); notSQLite != nil {
		limit = 1500 * time.Millisecond
	}
	if elapsed > limit || wait > limit || err != nil {
		t.Fatalf("%d achievements validated: %v of a single connection held (neighbor %v, %v)", subjects, elapsed, wait, err)
	}
}

// The counters read once do not change the claims: an achievement paid in Merit Points
// finishes another one further on in the same list (band 7000, Merit Points earned), but
// not an achievement placed before it.
func TestAchievementReceiveMeritChain(t *testing.T) {
	d, c := setup(t)
	setField(t, c, "achievementSubjectMst", []packets.AchievementSubjectMst{
		{ID: 3001, Category: 1, CondParam: "1", Point: 400},  // level 1: finished, 400 points
		{ID: 7001, Category: 1, CondParam: "400", Point: 10}, // 400 points earned
	})
	receive := func(ids string) {
		t.Helper()
		if res, err := call(t, AchievementRewardReceive, `,"1Q2pGAXE":[{"KT71m8Ae":"1","3rhygS9K":"0","M7SXoc31":"`+ids+`"}]`); err != nil || res.IsError() {
			t.Fatalf("claim %s: %+v %v", ids, res, err)
		}
	}
	claimed := func() string {
		rows, err := d.Exec(ctx, "SELECT subject_id FROM user_achievement_subjects WHERE user_id = 'u1' AND reward_received = 1 ORDER BY subject_id;")
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, row := range rows.Rows() {
			out = append(out, row.String("subject_id"))
		}
		return strings.Join(out, ",")
	}

	receive("7001,3001") // 7001 validated before 3001 is paid: not finished
	if got := claimed(); got != "3001" {
		t.Fatalf("\"7001,3001\": claimed %q, expected 3001", got)
	}
	_, _ = d.Exec(ctx, "DELETE FROM user_achievement_subjects;")
	_, _ = d.Exec(ctx, "UPDATE user_info SET achieve_point = 0, achieve_point_total = 0 WHERE id = 'u1';")
	receive("3001,7001") // 3001 paid first: 7001 finished in the same request
	if got := claimed(); got != "3001,7001" {
		t.Fatalf("\"3001,7001\": claimed %q, expected 3001,7001", got)
	}
	if got := scalar(t, d, "SELECT achieve_point FROM user_info WHERE id = 'u1';"); got != 410 {
		t.Fatalf("Merit Points: %d, expected 410", got)
	}
}

// 3-4: AchievementDeliver, spheres flow, "1,1,1,…" (370,000 pieces, 740 KiB).
// Each piece made its query inside the transaction and a log line: 2.7 s and 51 MB.
// Expected: rejected in under one second, nothing taken, a log of a few lines.
func TestAchievementDeliverSphereListBounded(t *testing.T) {
	d, c := setup(t)
	c.InitializeResp().Defines.MaxAchievePointItemPerDay = 1000
	items := make([]packets.ItemMst, 1700) // item_mst.json: 1,672 rows
	for i := range items {
		items[i].ID = packets.I32Str(10000 + i)
	}
	setField(t, c, "itemMst", items)
	logSink := countLog(t)

	const n = 370000
	ids := strings.TrimSuffix(strings.Repeat("1,", n), ",")
	elapsed, wait, err := holdsConnection(t, d, func() {
		res, err := call(t, AchievementDeliver, `,"1Q2pGAXE":[{"KT71m8Ae":"3","3rhygS9K":"6","M7SXoc31":""}],`+
			`"dE79UwNE":[{"Rs7bCE3t":"0","idfCDG70":"5","edy7fq3L":"","n6E8iMf3":"`+ids+`"}]`)
		if err != nil || !res.IsError() {
			t.Errorf("delivery without sphere accepted: %+v %v", res, err)
		}
	})
	t.Logf("%d chunks: %v; neighbor: %v (%v); log %d lines, %d bytes",
		n, elapsed, wait, err, logSink.lines.Load(), logSink.bytes.Load())
	if elapsed > time.Second || err != nil || logSink.lines.Load() > 10 {
		t.Fatalf("%d chunks: %v (neighbor %v, %v), log %d lines", n, elapsed, wait, err, logSink.lines.Load())
	}
}

// A sphere delivery from the client with duplicates: an exact row named twice goes once;
// a repeated provisional id (INT_MAX - item) takes the next unseen row each time. Same
// result as before the fix: 3 copies, 6 points.
func TestAchievementDeliverSphereDuplicates(t *testing.T) {
	d, c := setup(t)
	c.InitializeResp().Defines.MaxAchievePointItemPerDay = 1000
	setField(t, c, "itemMst", []packets.ItemMst{{ID: 30001, Rarity: 3, MaxStack: 1}})
	setField(t, c, "achievementDeliverRateMst", []packets.AchievementDeliverRateMst{
		{Rarity: 3, GettingType: 5, Base: "2", Multiplier: "0"},
	})
	if _, err := d.Exec(ctx, "INSERT INTO user_items (user_id, item_id, item_num) VALUES ('u1', 30001, 3);"); err != nil {
		t.Fatal(err)
	}
	identity := gme.UserIdentity{GumiUserID: "g1", UserID: "u1"}
	if err := gme.SyncWarehouse(ctx, d, identity); err != nil {
		t.Fatal(err)
	}
	rows, err := d.Exec(ctx, "SELECT instance_id FROM user_warehouse_rows WHERE user_id = 'u1' ORDER BY instance_id;")
	if err != nil || rows.Len() != 3 {
		t.Fatalf("item storage rows: %d, %v", rows.Len(), err)
	}
	first := strconv.FormatInt(rows.At(0).Int64("instance_id"), 10)
	provisional := strconv.FormatInt(math.MaxInt32-30001, 10)
	ids := strings.Join([]string{first, first, provisional, provisional, provisional}, ",")

	res, err := call(t, AchievementDeliver, `,"1Q2pGAXE":[{"KT71m8Ae":"3","3rhygS9K":"6","M7SXoc31":""}],`+
		`"dE79UwNE":[{"Rs7bCE3t":"0","idfCDG70":"6","edy7fq3L":"","n6E8iMf3":"`+ids+`"}]`)
	if err != nil || res.IsError() {
		t.Fatalf("delivery: %+v %v", res, err)
	}
	if got := scalar(t, d, "SELECT points FROM user_achievement_deliver WHERE user_id = 'u1' AND kind = 6;"); got != 6 {
		t.Fatalf("points: %d, expected 6", got)
	}
	if got := scalar(t, d, "SELECT amount FROM user_achievement_deliver WHERE user_id = 'u1' AND kind = 6;"); got != 3 {
		t.Fatalf("copies delivered: %d, expected 3", got)
	}
	if got := scalar(t, d, "SELECT COUNT(*) FROM user_items WHERE user_id = 'u1' AND item_id = 30001;"); got != 0 {
		t.Fatalf("remaining stock: %d row(s)", got)
	}
}
