package admincore

// Daily tasks and challenges as seen by the admin (batch W13, docs/web/challenges.md),
// read-only: the daily task rotation (three codes drawn from the day, switching at
// 08:00 UTC) and the Brave Points prizes; the daily challenge window (one day, two for
// the weekend); and a player's state.
//
// A player's tasks come from the game (events.FillDailyTaskTables, which only reads). Their
// challenges are read directly: events.LoadDailyChallengeRows marks expired challenges
// along the way (fail_notified) and so is not used for a display.

import (
	"context"
	"regexp"
	"sort"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// DailyTask is a daily task (daily_task_mst), and for a player their progress.
type DailyTask struct {
	Key    string
	Title  string
	Desc   string
	Needed int64
	Points int64 // Brave Points paid when it is finished
	Done   int64 // for a player: times counted today
}

// Finished reports whether the task is finished for the player.
func (t DailyTask) Finished() bool { return t.Needed > 0 && t.Done >= t.Needed }

// DailyPrize is a Brave Points prize (daily_task_prize_mst).
type DailyPrize struct {
	ID          int64
	Title       string
	PresentType int64
	TargetID    int64
	Count       int64
	Cost        int64 // Brave Points spent, or a tier's threshold
	Milestone   bool  // tier: waits for total_brave_points, spends nothing
	MaxClaims   int64
	Claimed     int64 // for a player
}

// noClaimLimit is the max_claim_count of the bundles a player can claim without limit
// (4294967295, the largest unsigned 32-bit number, in the client's table).
const noClaimLimit = 1<<32 - 1

// Unlimited reports whether the bundle can be claimed without limit: the admin then shows
// "no limit" rather than the number.
func (p DailyPrize) Unlimited() bool { return p.MaxClaims >= noClaimLimit }

// DailyChallenge is a daily challenge (achievement_subject_mst, category 2).
type DailyChallenge struct {
	ID     int64
	Name   string
	Desc   string
	Target int64 // 0: a condition this server cannot count, the challenge is not offered
	// For a player.
	State    int64 // 0 not started, 1 in progress, 2 completed
	Progress int64
	Rewarded bool
	// Leftover: completed in an earlier window, reward not yet claimed.
	Leftover bool
}

// StateLabel returns the state in plain words.
func (c DailyChallenge) StateLabel() i18n.Msg {
	switch {
	case c.Target <= 0:
		return tr.N("not offered")
	case c.State == 2 && c.Rewarded:
		return tr.N("completed, reward taken")
	case c.State == 2:
		return tr.N("completed, reward to claim")
	case c.State == 1:
		return tr.N("in progress")
	}
	return tr.N("not started")
}

// DailyOverview is the daily tasks and challenges.
type DailyOverview struct {
	Day       int64  // the day of the tasks (game day)
	DayKey    string // "YYYY-MM-DD"
	NextReset int64  // next switch, midnight in the server's time zone
	Tasks     []DailyTask
	Others    []DailyTask // the tasks the table describes, outside the day's rotation
	Prizes    []DailyPrize
	Bonus     int64 // extra Brave Points when all of the day's tasks are finished
	// Challenges: the open window and its challenges.
	WindowEnds int64
	Challenges []DailyChallenge
	// Figures of the day.
	TaskPlayers      int64 // players who counted at least one task today
	ChallengePlayers int64 // players who started a challenge of the open window
}

func dailyTaskOf(row packets.DailyTaskMst) DailyTask {
	return DailyTask{Key: row.Key, Title: row.Title, Desc: row.Desc, Needed: int64(row.TaskCount), Points: int64(row.TaskBravePts),
		Done: int64(row.TimesCompleted)}
}

func dailyPrizeOf(row packets.DailyTaskPrizeMst) DailyPrize {
	return DailyPrize{ID: int64(row.ID), Title: row.Title, PresentType: int64(row.PresentType), TargetID: int64(row.RewardID),
		Count: int64(row.RewardCount), Cost: int64(row.BravePointsCost), Milestone: bool(row.MilestonePrize),
		MaxClaims: int64(row.MaxClaimCount), Claimed: int64(row.CurrentClaimCount)}
}

// dailyChallenge returns challenge id from the table, nil if it is not there.
func dailyChallenge(id int64) *DailyChallenge {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	table := c.AchievementSubjectMst()
	for i := range table {
		if int64(table[i].ID) == id && int32(table[i].Category) == events.ChallengeCategory {
			return &DailyChallenge{ID: id, Name: oneLine(table[i].Name), Desc: oneLine(table[i].Description),
				Target: events.Challenge.ConditionOf(&table[i]).Target}
		}
	}
	return nil
}

// brTag is the line break of the client's texts ("<br>", sometimes "<br/>" or "<br />").
var brTag = regexp.MustCompile(`(?i)<br\s*/?>`)

// oneLine returns a client text on one line: its line breaks become spaces. The admin escapes
// what it shows, so a "<br>" would otherwise appear as is.
func oneLine(s string) string {
	return strings.Join(strings.Fields(brTag.ReplaceAllString(s, " ")), " ")
}

// nextGameDay returns the next game day switch (midnight in the server's time zone).
func nextGameDay(now int64) int64 { return gme.NextGameDayStart(now) }

// DailyOverview returns the daily task rotation, the prizes, the challenge window and the
// figures of the day.
func (s *Service) DailyOverview(ctx context.Context) (o DailyOverview, err error) {
	defer db.Recover(&err)
	now := gme.UnixNow()
	o.Day = events.DailyTaskToday()
	o.DayKey, o.NextReset = gme.DayKey(o.Day), nextGameDay(now)
	window := events.Challenge.WindowAt(int64(gme.GameClock.NowSeconds()))
	o.WindowEnds = window.EndsAt
	if c := cache.Instance(); c != nil {
		init := c.InitializeResp()
		o.Bonus = int64(init.DailyTaskBonuses.BonusBravePoints)
		today := map[string]bool{}
		for _, code := range events.DailyTaskRotation(o.Day) {
			today[code] = true
			for _, row := range init.DailyTasks {
				if row.Key == code {
					t := dailyTaskOf(row)
					t.Done = 0
					o.Tasks = append(o.Tasks, t)
				}
			}
		}
		for _, row := range init.DailyTasks {
			if !today[row.Key] {
				t := dailyTaskOf(row)
				t.Done = 0
				o.Others = append(o.Others, t)
			}
		}
		for _, row := range init.DailyTaskPrizes {
			p := dailyPrizeOf(row)
			p.Claimed = 0
			o.Prizes = append(o.Prizes, p)
		}
		for _, id := range window.SubjectIDs {
			if ch := dailyChallenge(int64(id)); ch != nil {
				o.Challenges = append(o.Challenges, *ch)
			}
		}
	}
	tasks, err := s.db.Exec(ctx, "SELECT COUNT(DISTINCT user_id) AS n FROM user_daily_tasks WHERE utc_day = $1 AND times_completed > 0;", o.Day)
	if err != nil {
		return o, err
	}
	challenges, err := s.db.Exec(ctx, "SELECT COUNT(DISTINCT user_id) AS n FROM user_daily_challenges WHERE window_day = $1;", window.StartDay)
	if err != nil {
		return o, err
	}
	o.TaskPlayers, o.ChallengePlayers = tasks.At(0).Int64("n"), challenges.At(0).Int64("n")
	return o, nil
}

// PlayerDaily is a player's daily tasks and challenges.
type PlayerDaily struct {
	Day         int64
	DayKey      string
	Points      int64 // Brave Points available
	PointsTotal int64 // Brave Points earned in total (tiers)
	Tasks       []DailyTask
	Prizes      []DailyPrize // the prizes they have already claimed at least once
	WindowEnds  int64
	Challenges  []DailyChallenge
}

// PlayerDaily returns a player's daily tasks (as the game serves them), their Brave
// Points, their claims and their challenges; ErrNoPlayer if the player does not exist.
func (s *Service) PlayerDaily(ctx context.Context, id string) (p PlayerDaily, err error) {
	defer db.Recover(&err)
	info, err := s.db.Exec(ctx, "SELECT total_brave_points, avail_brave_points FROM user_info WHERE id = $1;", id)
	if err != nil {
		return p, err
	}
	if info.Empty() {
		return p, ErrNoPlayer
	}
	p.Day = events.DailyTaskToday()
	p.DayKey = gme.DayKey(p.Day)
	p.PointsTotal, p.Points = info.At(0).Int64("total_brave_points"), info.At(0).Int64("avail_brave_points")
	if cache.Instance() != nil {
		var tasks []packets.DailyTaskMst
		var prizes []packets.DailyTaskPrizeMst
		if err := events.FillDailyTaskTables(ctx, s.db, gme.UserIdentity{UserID: id}, &tasks, &prizes); err != nil {
			return p, err
		}
		for _, row := range tasks {
			p.Tasks = append(p.Tasks, dailyTaskOf(row))
		}
		for _, row := range prizes {
			if row.CurrentClaimCount > 0 {
				p.Prizes = append(p.Prizes, dailyPrizeOf(row))
			}
		}
	}
	// The challenges: the open window, and the finished challenges of an earlier window
	// whose reward is waiting (the game's boardOf, without marking anything).
	window := events.Challenge.WindowAt(int64(gme.GameClock.NowSeconds()))
	p.WindowEnds = window.EndsAt
	rows, err := s.db.Exec(ctx,
		"SELECT window_day, subject_id, state, progress, reward_received FROM user_daily_challenges WHERE user_id = $1"+
			" ORDER BY window_day, subject_id;", id)
	if err != nil {
		return p, err
	}
	open := map[int64]db.Row{}
	leftover := map[int64]bool{}
	for _, r := range rows.Rows() {
		day, subject := r.Int64("window_day"), r.Int64("subject_id")
		switch {
		case day == window.StartDay:
			open[subject] = r
		case day < window.StartDay && r.Int64("state") == 2 && r.Int64("reward_received") == 0 && !leftover[subject]:
			leftover[subject] = true
			if ch := dailyChallenge(subject); ch != nil {
				ch.State, ch.Progress, ch.Leftover = 2, r.Int64("progress"), true
				p.Challenges = append(p.Challenges, *ch)
			}
		}
	}
	for _, id := range window.SubjectIDs {
		ch := dailyChallenge(int64(id))
		if ch == nil || leftover[int64(id)] {
			continue
		}
		if r, ok := open[int64(id)]; ok {
			ch.State, ch.Progress, ch.Rewarded = r.Int64("state"), r.Int64("progress"), r.Int64("reward_received") != 0
		}
		p.Challenges = append(p.Challenges, *ch)
	}
	sort.SliceStable(p.Challenges, func(i, j int) bool { return p.Challenges[i].Leftover && !p.Challenges[j].Leftover })
	return p, nil
}
