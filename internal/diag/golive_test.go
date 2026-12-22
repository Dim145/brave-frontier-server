package diag

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"bfserver/internal/backup"
	"bfserver/internal/overlay"
)

func codeList(list []Finding) string {
	var out []string
	for _, f := range list {
		out = append(out, f.Code)
	}
	return strings.Join(out, " ")
}

func TestGoingLive(t *testing.T) {
	e := newFixture(t)
	g, err := e.s.GoingLive(ctx, now)
	if err != nil || len(g.Changes) != 0 || !strings.Contains(codeList(g.Findings), "golive.nothing") || !strings.Contains(codeList(g.Findings), "golive.nobody_online") {
		t.Fatalf("nothing: %+v %v", g, err)
	}
	o := e.s.overlay()
	marie := overlay.Actor{ID: 2, Login: "marie"}
	if _, _, err := o.Write(ctx, marie, overlay.OriginAdmin, "new pool", []overlay.Change{{Path: "server/archive/boss_drops.json", AnyBase: true,
		Content: []byte(`{"chance_by_line_rarity": [0,1,2,3,4,5,6,7,8], "drop_merit_percent": 25}`)}}); err != nil {
		t.Fatal(err)
	}
	if _, err := o.RequestRestart(ctx, marie, "for tonight"); err != nil {
		t.Fatal(err)
	}
	if g, err = e.s.GoingLive(ctx, now); err != nil || len(g.Changes) != 1 || len(g.Requests) != 1 {
		t.Fatalf("one change: %+v %v", g, err)
	}
	c := g.Changes[0]
	if c.Effect.Effect != EffectRestart || c.Why != "new pool" || c.Changed != 1 || len(c.Records) != 1 ||
		!strings.Contains(c.Records[0], "Chance by line rarity 1 (nothing) -> 0") {
		t.Errorf("change: %+v", c)
	}
	// A record without a name takes the one of the catalog.
	spec, _ := overlay.Lookup("server/archive/gacha.json")
	ch := overlay.Readable(spec, []byte(`{"records":[{"id":1000,"priority":1}]}`), true, []byte(`{"records":[{"id":1000,"priority":2}]}`), true)
	if e.s.NameRecords(spec, &ch); recordText(ch.Records[0]) != `changed "Rare" (1000): Priority 1 -> 2` {
		t.Errorf("record: %s", recordText(ch.Records[0]))
	}
	if got := codeList(g.Findings); !strings.Contains(got, "overlay.restart_requested") || strings.Contains(got, "golive.nothing") {
		t.Errorf("findings: %s", got)
	}
	b, err := json.Marshal(g)
	if err != nil || strings.Contains(string(b), "BootSHA") {
		t.Errorf("JSON: %v %s", err, b)
	}
	// The queue shows the request to those who may answer it.
	if got := codeList(e.s.Todo(ctx, now, TodoOptions{}).Items); !strings.Contains(got, "overlay.restart_requested") {
		t.Errorf("todo: %s", got)
	}
	if got := codeList(e.s.Todo(ctx, now, TodoOptions{WithoutRequests: true}).Items); strings.Contains(got, "overlay.restart_requested") {
		t.Errorf("todo without the requests: %s", got)
	}
}

func TestBackupState(t *testing.T) {
	unix := now.Unix()
	good := backup.Snapshot{Read: true, Settings: backup.Settings{Enabled: true, DestKind: backup.DestLocal, DestPath: "x", HasRepoPassword: true, IntervalS: day, ItemDatabase: true, ItemOverlay: true},
		Agent:      backup.Agent{Seen: true, LastSeen: unix - 20},
		LastBackup: backup.Run{ID: 1, StartedAt: unix - 3700, FinishedAt: unix - 3600, Status: backup.StatusOK}}
	s := BackupStateOf(good, unix)
	if !s.Healthy || s.Verdict.Code != "backup.ok" || strings.Join(s.Contains, " ") != "database overlay" || strings.Join(s.Missing, " ") != "files" ||
		int64(s.Next) != unix-3700+day {
		t.Fatalf("good: %+v", s)
	}
	for code, change := range map[string]func(*backup.Snapshot){
		"backup.unknown":        func(b *backup.Snapshot) { b.Read = false },
		"backup.no_destination": func(b *backup.Snapshot) { b.Settings.DestKind = "" },
		"backup.disabled":       func(b *backup.Snapshot) { b.Settings.Enabled = false },
		"backup.agent_missing":  func(b *backup.Snapshot) { b.Agent = backup.Agent{} },
		"backup.agent_silent":   func(b *backup.Snapshot) { b.Agent.LastSeen = unix - 3600 },
		"backup.failed": func(b *backup.Snapshot) {
			b.LastBackupFailure = backup.Run{ID: 2, StartedAt: unix - 60, FinishedAt: unix - 50, Error: "no space"}
		},
		"backup.late":     func(b *backup.Snapshot) { b.LastBackup.FinishedAt = unix - 3*day },
		"backup.none_yet": func(b *backup.Snapshot) { b.LastBackup, b.Settings.UpdatedAt = backup.Run{}, unix-60 },
	} {
		b := good
		change(&b)
		s := BackupStateOf(b, unix)
		if s.Healthy || s.Verdict.Code != code || s.Verdict.Text == "" {
			t.Errorf("%s: %+v", code, s)
		}
		if quiet := code == "backup.agent_missing" || code == "backup.agent_silent" || code == "backup.disabled"; quiet && s.Next != 0 {
			t.Errorf("%s: next run %v, none will run", code, s.Next)
		}
		if code == "backup.failed" && int64(s.Next) != unix-60+backupRetry {
			t.Errorf("retry: %v", s.Next)
		}
		// The error of a run can name the destination: it stays on the "Backups" page.
		if raw, err := json.Marshal(s); err != nil || strings.Contains(string(raw), "no space") {
			t.Errorf("%s: the verdict carries the error text: %s (%v)", code, raw, err)
		}
	}
	e := newFixture(t)
	e.back = good
	if got := e.s.BackupState(now.Add(time.Minute)); got.Verdict.Code == "" {
		t.Error("no verdict")
	}
}
