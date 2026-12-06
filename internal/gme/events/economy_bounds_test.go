package events

// Review 127, findings 3-5, 3-8 and 3-10: the Music House (LzKDI2i7 list of a TownUpdate)
// and the all-tasks daily bonus. Tests ported from the review
// (l127_a_sound_flood_test.go, l127_a_economie_test.go).

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// soundLog records what the gme log would write, for the duration of the test.
type soundLog struct{ bytes, lines atomic.Int64 }

func (w *soundLog) Write(p []byte) (int, error) {
	w.bytes.Add(int64(len(p)))
	w.lines.Add(1)
	return len(p), nil
}

// 3-5: 370,000 unknown ids ("1,1,1,…") wrote 370,000 WARN lines (45 MB) per TownUpdate,
// replayable endlessly. Expected: one line, nothing bought.
func TestMusicHouseUnknownIdsOneLine(t *testing.T) {
	c := cache.New()
	initResp(c).Sound = []packets.SoundMst{{ID: 7, Name: "Ishgria", Amount: 1000}}
	useCache(t, c)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")

	logSink := &soundLog{}
	prev := gme.Logger()
	gme.SetLogger(slog.New(slog.NewTextHandler(logSink, nil)))
	t.Cleanup(func() { gme.SetLogger(prev) })

	ids := make([]int32, 370000)
	for i := range ids {
		ids[i] = int32(1 + i%1000) // absent from SoundMst
	}
	start := time.Now()
	granted, err := RecordBoughtSounds(ctx, d, id, ids)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("370,000 unknown ids: %v, log %d lines, %d bytes", time.Since(start), logSink.lines.Load(), logSink.bytes.Load())
	if granted != 0 || logSink.lines.Load() > 2 || time.Since(start) > time.Second {
		t.Fatalf("%d granted, %d log lines (%d bytes) for a single request",
			granted, logSink.lines.Load(), logSink.bytes.Load())
	}
}

// 3-8: a song whose required mission is not finished is no longer sold; it is once the
// mission is finished, and a Sandbox account keeps the whole catalogue. A client list
// (duplicates included) buys as before, from cheapest to most expensive.
func TestMusicHouseRequiredMission(t *testing.T) {
	c := cache.New()
	initResp(c).Sound = []packets.SoundMst{
		{ID: 7, Name: "Ishgria", NeedMissionID: 1577, Amount: 1000},
		{ID: 8, Name: "Title", Amount: 500},
	}
	useCache(t, c)
	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	exec(t, d, "UPDATE user_info SET zel = 5000 WHERE id = 'u1';")
	owned := func() string {
		var out []string
		for _, row := range exec(t, d, "SELECT sound_id FROM user_sounds WHERE user_id = 'u1' ORDER BY sound_id;").Rows() {
			out = append(out, row.String("sound_id"))
		}
		return strings.Join(out, ",")
	}

	// Mission 1577 was never finished: 7 rejected, 8 bought (once).
	if granted := noErr(RecordBoughtSounds(ctx, d, id, []int32{7, 8, 8, 7})); granted != 1 || owned() != "8" {
		t.Fatalf("without mission 1577: %d granted, owned %q; expected 1, \"8\"", granted, owned())
	}
	if zel := queryInt(t, d, "SELECT zel FROM user_info WHERE id = 'u1';"); zel != 4500 {
		t.Fatalf("zel: %d, expected 4500", zel)
	}

	// Mission finished: 7 bought.
	exec(t, d, "INSERT INTO user_campaign_missions (user_id, mission_id, state) VALUES ('u1', '1577', 2);")
	if granted := noErr(RecordBoughtSounds(ctx, d, id, []int32{7})); granted != 1 || owned() != "7,8" {
		t.Fatalf("mission 1577 finished: %d granted, owned %q", granted, owned())
	}

	// A Sandbox account buys without the mission.
	sandbox := insertUser(t, d, "u2")
	exec(t, d, "UPDATE user_info SET zel = 5000, sandbox_at = 1 WHERE id = 'u2';")
	if granted := noErr(RecordBoughtSounds(ctx, d, sandbox, []int32{7})); granted != 1 {
		t.Fatalf("Sandbox account: %d granted, expected 1", granted)
	}
}

// interleaver is a db.Database that delegates to the database and runs between right after
// the first query whose text contains after (only once). This is the order that the single
// connection gives two simultaneous requests when one chains its SQL queries outside a
// transaction. Begin (a transaction opened by the callee) runs between in a goroutine,
// which waits for the connection: wait waits for it.
type interleaver struct {
	db.Database
	after   string
	between func()
	done    bool
	wg      sync.WaitGroup
}

func (w *interleaver) Exec(ctx context.Context, q string, args ...any) (db.Result, error) {
	res, err := w.Database.Exec(ctx, q, args...)
	if err == nil && !w.done && strings.Contains(q, w.after) {
		w.done = true
		w.between()
	}
	return res, err
}

func (w *interleaver) Begin(ctx context.Context) (*db.Tx, error) {
	tx, err := w.Database.Begin(ctx)
	if err == nil && !w.done {
		w.done = true
		w.wg.Add(1)
		go func() {
			defer w.wg.Done()
			w.between()
		}()
	}
	return tx, err
}

// 3-10: the "all daily tasks" bonus is paid only once.
//
// AdvanceDailyTask(AV) called outside a transaction: another request finishing the last
// other task of the day slipped in between AV's "rewarded = 1" lock and its COUNT, and both
// saw all the tasks paid. Before: 70 BP (bonus paid twice).
func TestDailyTaskBonusPaidOnce(t *testing.T) {
	useCache(t, taskCache(t))                        // 20 BP per task, bonus of 15
	base := unixAt(2025, time.November, 7, 12, 0, 0) // game day 20399
	day := int64(20399)
	for !slices.Contains(DailyTaskRotation(day), "AV") {
		day++
	}
	freezeClock(t, base+(day-20399)*86400)
	rotation := DailyTaskRotation(day)

	d := newTestDB(t)
	id := insertUser(t, d, "u1")
	bp := func() int64 {
		return queryInt(t, d, "SELECT total_brave_points FROM user_info WHERE id = 'u1';")
	}

	// AV and another task one step from the end (2/3), the third finished.
	other := ""
	for _, code := range rotation {
		amount := int32(3)
		if code == "AV" || other == "" {
			amount = 2
			if code != "AV" {
				other = code
			}
		}
		if err := AdvanceDailyTask(ctx, d, id, code, amount, nil); err != nil {
			t.Fatal(err)
		}
	}
	if other == "" {
		t.Fatalf("rotation %v without a second task", rotation)
	}
	before := bp()

	arena := &interleaver{Database: d, after: "SET rewarded = 1", between: func() {
		tx, err := gme.NewTransaction(ctx, d)
		if err != nil {
			t.Error(err)
			return
		}
		if err := AdvanceDailyTask(ctx, tx, id, other, 1, nil); err != nil {
			t.Error(err)
		}
		if err := tx.Commit(); err != nil {
			t.Error(err)
		}
	}}
	if err := AdvanceDailyTask(ctx, arena, id, "AV", 1, nil); err != nil {
		t.Fatal(err)
	}
	arena.wg.Wait()
	if !arena.done {
		t.Fatal("the other request was not started")
	}

	// Two tasks (2 × 20) and ONE bonus (15).
	if gained := bp() - before; gained != 55 {
		t.Fatalf("rotation %v: %d BP earned, 55 expected (all-tasks bonus paid %d times)",
			rotation, gained, (gained-40)/15)
	}
}
