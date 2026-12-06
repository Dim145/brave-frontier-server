package catalog

import (
	"testing"
	"time"

	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// TestDailyTasks checks that the daily tasks follow the game's rotation (order kept, code
// without a row dropped) and switch over at 08:00 UTC; without a table, no task.
func TestDailyTasks(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	s := Build(Sources{})
	rows := []packets.DailyTaskMst{
		{Key: "AV", Title: "Arena Victory", Desc: "Achieve 3 Victories in The Arena ", TaskCount: 3, TaskBravePts: 20},
		{Key: "QE", Title: "Quest Explorer", Desc: "Complete 3 Missions ", TaskCount: 3, TaskBravePts: 20},
		{Key: "VV", Title: "Vortex Venturer", Desc: "Complete 1 Mission within the Vortex ", TaskCount: 1, TaskBravePts: 25},
	}
	var asked []int64
	SetDailyTables(func() DailyTables {
		return DailyTables{Rows: rows, Bonus: 10, DayAt: func(unix int64) int64 { return gme.GameDayAt(unix) + 1 }, // stored offset of 1
			Rotation: func(day int64) []string {
				asked = append(asked, day)
				if day%2 == 0 {
					return []string{"VV", "ZZ", "AV"}
				}
				return []string{"QE"}
			}}
	})
	t.Cleanup(func() { SetDailyTables(nil) })

	before := time.Date(2026, 11, 11, 7, 59, 59, 0, time.UTC) // before the switchover of the 11th
	after := time.Date(2026, 11, 11, 8, 0, 0, 0, time.UTC)
	a, b := s.DailyTasks(before), s.DailyTasks(after)
	if a.Day+1 != b.Day || len(asked) != 2 || asked[0] != a.Day || asked[1] != b.Day {
		t.Fatalf("days: %d then %d, asked %v", a.Day, b.Day, asked)
	}
	if a.Day != gme.GameDayAt(before.Unix())+1 {
		t.Errorf("day of the tasks: %d", a.Day)
	}
	if a.Next != after.Unix() || b.Next != after.Unix()+86400 {
		t.Errorf("switches: %d and %d, want %d and the next day", a.Next, b.Next, after.Unix())
	}
	even, odd := a, b
	if a.Day%2 != 0 {
		even, odd = b, a
	}
	if len(even.Tasks) != 2 || even.Tasks[0].Key != "VV" || even.Tasks[1].Key != "AV" {
		t.Fatalf("even rotation: %+v", even.Tasks)
	}
	if v := even.Tasks[0]; v.Title != "Vortex Venturer" || v.Count != 1 || v.Points != 25 || v.Desc != "Complete 1 Mission within the Vortex " {
		t.Errorf("task: %+v", v)
	}
	if len(odd.Tasks) != 1 || odd.Tasks[0].Key != DailyTaskQuest || odd.Bonus != 10 {
		t.Fatalf("odd rotation: %+v", odd)
	}

	// Without a table or function: no task, the switchover stays known.
	SetDailyTables(func() DailyTables { return DailyTables{} })
	if d := s.DailyTasks(before); len(d.Tasks) != 0 || d.Next != after.Unix() {
		t.Errorf("no table: %+v", d)
	}
	// The server without a cache (tests): likewise, without a panic.
	SetDailyTables(nil)
	if d := s.DailyTasks(before); len(d.Tasks) != 0 || d.Next != after.Unix() {
		t.Errorf("no cache: %+v", d)
	}
}
