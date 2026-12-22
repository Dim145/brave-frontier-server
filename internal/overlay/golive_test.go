package overlay

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/i18n"
)

const gachaTable = "server/mst/gacha_category_mst.json"

func rowsFile(rows string) []byte { return []byte(`{"format":1,"rows":[` + rows + `]}`) }

func TestReadable(t *testing.T) {
	spec, _ := Lookup(gachaTable)
	old := rowsFile(`{"vx9uyQVQ":"1","In7lGGLn":"a.png","qA7M9EjP":1800000000},{"vx9uyQVQ":"2","In7lGGLn":"b.png"}`)
	nw := rowsFile(`{"vx9uyQVQ":"1","In7lGGLn":"c.png","qA7M9EjP":1800086400},{"vx9uyQVQ":"3","In7lGGLn":"d.png"}`)
	c := Readable(spec, old, true, nw, true)
	if c.Added != 1 || c.Removed != 1 || c.Changed != 1 || c.Total() != 3 || c.More != 0 || c.Opaque {
		t.Fatalf("counts: %+v", c)
	}
	r := c.Records[0]
	if r.ID != "1" || r.Op != OpMod || len(r.Fields) != 2 {
		t.Fatalf("record: %+v", r)
	}
	// The coded columns take their name, a string loses its quotes, a date is a date.
	if f := r.Fields[0]; inEN(f.Name) != "Image" || f.Old != "a.png" || f.New != "c.png" || f.OldAt != 0 {
		t.Errorf("image: %+v", f)
	}
	if f := r.Fields[1]; inEN(f.Name) != "Start" || f.OldAt != 1800000000 || f.NewAt != 1800086400 {
		t.Errorf("date: %+v", f)
	}

	// Words of a nested field, name of a record, order of a list.
	spec, _ = Lookup("server/archive/gacha.json")
	c = Readable(spec, []byte(`{"format":1,"records":[{"id":7,"name":"Fire","pool":[{"unit_id":1,"weight":2}]},{"id":8}]}`), true,
		[]byte(`{"format":1,"records":[{"id":8},{"id":7,"name":"Fire","pool":[{"unit_id":1,"weight":5}]}]}`), true)
	if len(c.Records) != 2 || c.Records[0].Name != "Fire" || inEN(c.Records[0].Fields[0].Name) != "Pool 1, Weight in the draw" {
		t.Fatalf("nested: %+v", c)
	}
	if inEN(c.Records[1].Fields[0].Name) != "Records, Order" && inEN(c.Records[1].Fields[0].Name) != "Order" {
		t.Errorf("order: %+v", c.Records[1])
	}

	c = Readable(Spec{}, []byte(`{"chance":[1,2]}`), true, []byte(`{"chance":[1,3]}`), true)
	if len(c.Records) != 1 || inEN(c.Records[0].Fields[0].Name) != "Chance 2" {
		t.Errorf("rank: %+v", c)
	}

	// Created, deleted, unreadable, identical; more records than shown.
	if c = Readable(spec, nil, false, []byte(`{"format":1,"records":[{"id":7},{"id":8}]}`), true); c.Added != 2 || c.Records[0].Op != OpAdd {
		t.Errorf("created: %+v", c)
	}
	if c = Readable(spec, []byte(`{"format":1,"records":[{"id":7}]}`), true, nil, false); c.Removed != 1 {
		t.Errorf("deleted: %+v", c)
	}
	if c = Readable(spec, []byte(`{`), true, nil, false); !c.Opaque {
		t.Errorf("unreadable: %+v", c)
	}
	if c = Readable(spec, nil, false, nil, false); c.Total() != 0 {
		t.Errorf("absent: %+v", c)
	}
	var many []string
	for i := range maxRecordChanges + 5 {
		many = append(many, `{"id":`+itoa64(int64(i+1))+`}`)
	}
	if c = Readable(spec, nil, false, []byte(`{"records":[`+strings.Join(many, ",")+`]}`), true); c.More != 5 || c.Added != maxRecordChanges+5 || len(c.Records) != maxRecordChanges {
		t.Errorf("many: %d shown, %+v", len(c.Records), c.More)
	}
}

// Two clicks at the same moment make one request.
func TestRestartRequestOnce(t *testing.T) {
	const path = "server/archive/boss_drops.json"
	f := newFixture(t, nil)
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: path, AnyBase: true,
		Content: []byte(`{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 10}`)}}); err != nil {
		t.Fatal(err)
	}
	// The clock is read between the check and the row: a second click arrives there.
	second, now := make(chan error, 1), f.s.cfg.Now
	var once sync.Once
	f.s.cfg.Now = func() time.Time {
		once.Do(func() {
			done := make(chan struct{})
			go func() {
				_, err := f.s.RequestRestart(ctx, Actor{ID: 2, Login: "marie"}, "")
				second <- err
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(300 * time.Millisecond): // it waits for the first one
			}
		})
		if now == nil {
			return time.Now()
		}
		return now()
	}
	_, first := f.s.RequestRestart(ctx, Actor{ID: 2, Login: "marie"}, "")
	if err := <-second; (first == nil) == (err == nil) {
		t.Errorf("one of the two must be refused: %v, %v", first, err)
	}
	if open, err := f.s.RestartRequests(ctx); err != nil || len(open) != 1 {
		t.Errorf("%d waiting, %v", len(open), err)
	}
}

func TestScheduleFailureHidesTheStorage(t *testing.T) {
	if got := scheduleFailure(errors.New(`writing x: Put "https://s3.internal/bucket": refused`)).String(); strings.Contains(got, "s3.internal") {
		t.Error(got)
	}
}

func TestPendingChangesAndRequests(t *testing.T) {
	const path = "server/archive/boss_drops.json"
	first := `{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 10}`
	f := newFixture(t, map[string]string{path: first})
	marie := Actor{ID: 2, Login: "marie"}
	if _, err := f.s.RequestRestart(ctx, marie, ""); !errors.Is(err, ErrRequestEmpty) {
		t.Fatalf("nothing waits: %v", err)
	}
	// The content read at startup enters the versions at the first write: the difference is known.
	next := strings.Replace(first, ": 10}", ": 25}", 1)
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, i18n.Encode(tr.N("deleted")), []Change{{Path: path, Content: []byte(next), AnyBase: true}}); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.PendingChanges(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("pending: %+v %v", list, err)
	}
	p := list[0]
	if p.By != "admin" || !p.BeforeKnown || p.Changes.Changed != 1 || len(p.Writes) != 1 || i18n.Decode("en", p.Why) != "deleted" {
		t.Fatalf("change: %+v", p)
	}
	if fd := p.Changes.Records[0].Fields[0]; fd.Old != "10" || fd.New != "25" || inEN(fd.Name) != "Drop merit percent" {
		t.Errorf("field: %+v", fd)
	}

	// One request per account, a bounded note, told to its author once answered.
	if _, err := f.s.RequestRestart(ctx, marie, strings.Repeat("é", RequestNoteMax+1)); err == nil {
		t.Fatal("note too long accepted")
	}
	id, err := f.s.RequestRestart(ctx, marie, "  For tonight ")
	if err != nil || id == 0 {
		t.Fatalf("request: %d %v", id, err)
	}
	if _, err := f.s.RequestRestart(ctx, marie, ""); !errors.Is(err, ErrRequestOpen) {
		t.Fatalf("second request: %v", err)
	}
	open, _ := f.s.RestartRequests(ctx)
	if len(open) != 1 || open[0].By != "marie" || open[0].Note != "For tonight" {
		t.Fatalf("open: %+v", open)
	}
	if err := f.s.WithdrawRestart(ctx, f.actor, id); !errors.Is(err, ErrRequestState) {
		t.Fatalf("withdrawn by another account: %v", err)
	}
	if err := f.s.DeclineRestart(ctx, f.actor, id, "Tomorrow"); err != nil {
		t.Fatal(err)
	}
	if err := f.s.DeclineRestart(ctx, f.actor, id, ""); !errors.Is(err, ErrRequestState) {
		t.Fatalf("declined twice: %v", err)
	}
	if a, _ := f.s.AnsweredRequest(ctx, 2); a == nil || a.State != RequestDeclined || a.Reason != "Tomorrow" || a.DecidedBy != "admin" {
		t.Fatalf("answer: %+v", a)
	}
	id, _ = f.s.RequestRestart(ctx, marie, "")
	if err := f.s.WithdrawRestart(ctx, marie, id); err != nil {
		t.Fatal(err)
	}
	// A restart answers every request that waits.
	if _, err = f.s.RequestRestart(ctx, marie, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.s.Restart(ctx, f.actor, []string{path}); err != nil || f.restarts != 1 {
		t.Fatalf("restart: %v", err)
	}
	if a, _ := f.s.AnsweredRequest(ctx, 2); a == nil || a.State != RequestDone {
		t.Fatalf("after the restart: %+v", a)
	}
	for action, want := range map[string]int64{"server.restart.request": 3, "server.restart.decline": 1, "server.restart.withdraw": 1} {
		if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = $1;", action); n != want {
			t.Errorf("%s: %d in the log, want %d", action, n, want)
		}
	}
}
