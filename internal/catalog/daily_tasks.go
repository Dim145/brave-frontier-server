package catalog

// Daily tasks (batch W12, docs/web/public-site.md): the three tasks that the "Brave Points &
// Rewards" screen offers today, the same for everyone, and the time of their switchover
// (midnight in the server's time zone).
//
// The rotation is a function of the day (events.DailyTaskRotation) and the labels come from
// daily_task_mst, loaded at startup: nothing is read from the database, nothing is written,
// no game response changes. These tables are not in Sources (catalog.go is not modified):
// they are read at the time of the question, like those of the unit pages.

import (
	"sync/atomic"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/packets"
)

// DailyTaskQuest is the code of the "Quest Explorer" task, for which the game picks the two
// areas for each player (among those where they have already cleared a mission).
const DailyTaskQuest = "QE"

// DailyTask is a daily task.
type DailyTask struct {
	Key    string // AV, QE, VV, CM, UU, PU
	Title  string
	Desc   string // the game's sentence (English); for Quest Explorer, without its areas
	Count  int32  // times to do
	Points int32  // Brave Points paid when it is done
}

// DailyTasks is the tasks of a game day.
type DailyTasks struct {
	Day   int64       // the day of the tasks (clock DayClockDailyTasks)
	Tasks []DailyTask // in the order of the game screen
	Bonus int32       // extra Brave Points when all are done
	Next  int64       // the next switchover, midnight in the server's time zone
}

// DailyTables is what the daily tasks read from the server.
type DailyTables struct {
	Rows  []packets.DailyTaskMst // daily_task_mst
	Bonus int32                  // daily_task_bonus_mst
	// Rotation: the codes offered on a day (events.DailyTaskRotation); DayAt: the task day at
	// an instant (gme.DayOf, task clock). nil: no task.
	Rotation func(day int64) []string
	DayAt    func(unix int64) int64
}

// ServerDailyTables returns the tables and functions of the server in service.
func ServerDailyTables() DailyTables {
	c := cache.Instance()
	if c == nil {
		return DailyTables{}
	}
	init := c.InitializeResp()
	return DailyTables{Rows: init.DailyTasks, Bonus: int32(init.DailyTaskBonuses.BonusBravePoints),
		Rotation: events.DailyTaskRotation,
		DayAt:    func(unix int64) int64 { return gme.DayOf(gme.DayClockDailyTasks, unix) }}
}

var dailyTablesFunc atomic.Pointer[func() DailyTables]

// SetDailyTables sets where the daily tasks come from (nil: ServerDailyTables).
func SetDailyTables(f func() DailyTables) {
	if f == nil {
		dailyTablesFunc.Store(nil)
		return
	}
	dailyTablesFunc.Store(&f)
}

func dailyTables() DailyTables {
	if f := dailyTablesFunc.Load(); f != nil {
		return (*f)()
	}
	return ServerDailyTables()
}

// DailyTasks returns the daily tasks at instant t. Without a table (empty daily_task_mst,
// server without a cache): no task, only the switchover.
func (s *Snapshot) DailyTasks(t time.Time) DailyTasks {
	now := t.Unix()
	d := DailyTasks{Next: gme.NextGameDayStart(now)}
	tables := dailyTables()
	if tables.Rotation == nil || tables.DayAt == nil {
		return d
	}
	d.Day, d.Bonus = tables.DayAt(now), tables.Bonus
	for _, code := range tables.Rotation(d.Day) {
		for i := range tables.Rows {
			if row := &tables.Rows[i]; row.Key == code {
				d.Tasks = append(d.Tasks, DailyTask{Key: row.Key, Title: row.Title, Desc: row.Desc,
					Count: int32(row.TaskCount), Points: int32(row.TaskBravePts)})
				break
			}
		}
	}
	return d
}
