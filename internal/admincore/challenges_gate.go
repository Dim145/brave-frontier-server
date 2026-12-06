package admincore

// Frontier Gate as seen by the admin (batch W13, docs/web/challenges.md): the gates and their
// rewards (frontier_gate_mst, frontier_gate_reward_mst, read-only), a player's progress
// (user_frontier_gates: state, best score, rewards already paid; user_frontier_gate_run:
// the open run), and its audited reset.
//
// The Frontier Gate is always open (the server announces it from 2014 to 2037). A reward
// is paid once per player, as soon as the run reaches it: resetting a gate erases its
// best score and the list of paid rewards, which the player can therefore earn again.
// Nothing is taken back: what was paid stays paid.

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/gme/mission"
	"bfserver/internal/i18n"
)

// Conditions of a gate reward (frontier_gate_reward_mst.cond_type).
const (
	GateCondFloor = 1    // floors cleared
	GateCondScore = 2    // score of the run
	GateCondPlus  = 8001 // FG+: outside the gate's list, never paid by the server
)

// GateReward is a reward of a gate.
type GateReward struct {
	ID          int64
	Cond        int64 // GateCondFloor, GateCondScore, GateCondPlus
	Param       int64 // the floor or the score to reach
	PresentType int64
	TargetID    string
	Count       int64
	TargetParam string
}

// Paid reports whether the server pays this reward (floors and score; FG+ is left out).
func (r GateReward) Paid() bool { return r.Cond == GateCondFloor || r.Cond == GateCondScore }

// CondLabel returns the condition in plain words.
func (r GateReward) CondLabel() i18n.Msg {
	switch r.Cond {
	case GateCondFloor:
		return tr.M("floor %d", r.Param)
	case GateCondScore:
		return tr.M("score %d", r.Param)
	case GateCondPlus:
		return tr.M("FG+ %d", r.Param)
	}
	return tr.M("condition %d: %d", r.Cond, r.Param)
}

// GateInfo is a gate (frontier_gate_mst).
type GateInfo struct {
	ID        int64
	Name      string
	DungeonID int64
	// Missions is the missions of the gate's dungeon; Offered: the server offers it
	// (FrontierGateInfo leaves out a gate whose dungeon has no mission).
	Missions int
	Offered  bool
	Rewards  []GateReward
}

// PaidRewards returns the rewards the server pays (floors and score).
func (g GateInfo) PaidRewards() int {
	n := 0
	for _, r := range g.Rewards {
		if r.Paid() {
			n++
		}
	}
	return n
}

// FrontierGates returns the gates of frontier_gate_mst and their rewards, by threshold.
func FrontierGates() []GateInfo {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	rewards := map[int64][]GateReward{}
	for _, r := range c.FrontierGateRewardMst() {
		gate := int64(r.FrogateID)
		rewards[gate] = append(rewards[gate], GateReward{ID: int64(r.RewardID), Cond: int64(r.CondType), Param: int64(r.CondParam),
			PresentType: int64(r.PresentType), TargetID: r.TargetID, Count: max(int64(r.TargetCnt), 1), TargetParam: r.TargetParam})
	}
	var out []GateInfo
	for _, g := range c.FrontierGateMst() {
		info := GateInfo{ID: int64(g.ID), Name: g.Name, DungeonID: int64(g.DungeonID), Rewards: rewards[int64(g.ID)]}
		if missions, ok := c.MissionsByDungeon().Get(int32(g.DungeonID)); ok {
			info.Missions, info.Offered = len(missions), len(missions) > 0
		}
		sort.SliceStable(info.Rewards, func(i, j int) bool {
			a, b := info.Rewards[i], info.Rewards[j]
			if a.Cond != b.Cond {
				return a.Cond < b.Cond
			}
			if a.Param != b.Param {
				return a.Param < b.Param
			}
			return a.ID < b.ID
		})
		out = append(out, info)
	}
	return out
}

func gateName(id int64) string {
	if c := cache.Instance(); c != nil {
		for _, g := range c.FrontierGateMst() {
			if int64(g.ID) == id {
				return g.Name
			}
		}
	}
	return ""
}

// gatePaidRewards returns a gate's payable rewards (floors and score).
func gatePaidRewards(id int64) int {
	n := 0
	if c := cache.Instance(); c != nil {
		for _, r := range c.FrontierGateRewardMst() {
			if int64(r.FrogateID) == id && (r.CondType == GateCondFloor || r.CondType == GateCondScore) {
				n++
			}
		}
	}
	return n
}

// PlayerGate is a player's progress on a gate (user_frontier_gates).
type PlayerGate struct {
	GateID       int64
	Name         string
	State        int64
	Score        int64  // best score, written at the end of a run
	Grade        string // grade of the best score, "1" (D) to "7" (SSS)
	RewardsGot   []string
	RewardsTotal int // floor and score rewards of the gate
}

// PlayerGateRun is a player's open run (user_frontier_gate_run).
type PlayerGateRun struct {
	GateID        int64
	Name          string
	Num           int64 // run number
	MissionStatus int64
	SupportID     int64
	Score         int64
	Progress      int64 // floors cleared
	Paid          []string
}

// PlayerFrontierGate is a player's Frontier Gate.
type PlayerFrontierGate struct {
	Gates []PlayerGate
	Run   *PlayerGateRun
	// Orbs, OrbRest: the hunter orbs (one per open run) and the seconds before the next one,
	// derived like the game. OrbsKnown: the game cache is there.
	Orbs      int64
	OrbMax    int64
	OrbRest   int64
	OrbsKnown bool
	// OpenMission is the player's open battle (user_info.open_mission_id), 0 if none.
	OpenMission int64
}

// OrbRestText returns the time before the next hunter orb, readable.
func (p PlayerFrontierGate) OrbRestText() string { return minutes(p.OrbRest) }

var gradeLetters = map[string]string{"1": "D", "2": "C", "3": "B", "4": "A", "5": "S", "6": "SS", "7": "SSS"}

// GradeLetter returns the grade as a letter (D to SSS).
func (g PlayerGate) GradeLetter() string { return gradeLetters[g.Grade] }

func splitIDs(text string) []string {
	var out []string
	for _, id := range strings.Split(text, ",") {
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}

func playerFrontierGate(ctx context.Context, d db.Database, id string) (PlayerFrontierGate, error) {
	var p PlayerFrontierGate
	who, err := d.Exec(ctx, "SELECT COALESCE(open_mission_id, 0) AS open_mission FROM user_info WHERE id = $1;", id)
	if err != nil {
		return p, err
	}
	if who.Empty() {
		return p, ErrNoPlayer
	}
	p.OpenMission = who.At(0).Int64("open_mission")
	rows, err := d.Exec(ctx,
		"SELECT frogate_id, state, score, rewards_got FROM user_frontier_gates WHERE user_id = $1 ORDER BY frogate_id;", id)
	if err != nil {
		return p, err
	}
	for _, r := range rows.Rows() {
		g := PlayerGate{GateID: r.Int64("frogate_id"), State: r.Int64("state"), Score: r.Int64("score"),
			RewardsGot: splitIDs(r.String("rewards_got"))}
		g.Name, g.Grade, g.RewardsTotal = gateName(g.GateID), mission.FrontierGrade(g.Score), gatePaidRewards(g.GateID)
		p.Gates = append(p.Gates, g)
	}
	identity := gme.UserIdentity{UserID: id}
	run, open, err := mission.LoadFrontierRun(ctx, d, identity)
	if err != nil {
		return p, err
	}
	if open {
		extra, err := d.Exec(ctx, "SELECT frogate_num, mission_status FROM user_frontier_gate_run WHERE user_id = $1;", id)
		if err != nil {
			return p, err
		}
		p.Run = &PlayerGateRun{GateID: int64(run.GateID), Name: gateName(int64(run.GateID)), SupportID: int64(run.SupportID),
			Score: run.Score, Progress: int64(run.Progress), Paid: run.Paid}
		if !extra.Empty() {
			p.Run.Num, p.Run.MissionStatus = extra.At(0).Int64("frogate_num"), extra.At(0).Int64("mission_status")
		}
	}
	return p, nil
}

// PlayerFrontierGate returns a player's Frontier Gate progress and their open run;
// ErrNoPlayer if the player does not exist. Read-only.
func (s *Service) PlayerFrontierGate(ctx context.Context, id string) (p PlayerFrontierGate, err error) {
	defer db.Recover(&err)
	if p, err = playerFrontierGate(ctx, s.db, id); err != nil {
		return p, err
	}
	if cache.Instance() != nil {
		orbs, err := challenge.LoadHunterOrbRefresh(ctx, s.db, gme.UserIdentity{UserID: id})
		if err != nil {
			return p, err
		}
		p.Orbs, p.OrbRest, p.OrbMax, p.OrbsKnown = int64(orbs.Aube), int64(orbs.AubeRestTimer), int64(challenge.HunterOrbCap()), true
	}
	return p, nil
}

// Scopes of a Frontier Gate reset.
const (
	FrontierResetRun  = "run"  // close the open run, without paying anything more
	FrontierResetGate = "gate" // one gate: its score, its paid rewards, its run
	FrontierResetAll  = "all"  // all gates and the run
)

// FrontierReset is the requested reset.
type FrontierReset struct {
	Scope  string
	Gate   int64 // for FrontierResetGate
	Reason string
}

// FrontierResetReport is what the reset removed.
type FrontierResetReport struct {
	Gates     []int64 // the gates whose row is deleted
	RunClosed bool
	RunGate   int64
}

// ResetFrontierGate resets a player's Frontier Gate: the open run, one gate (best score,
// paid rewards, and its run if it is on that gate), or everything. Rejected when there is
// nothing to reset. Audit: players.frontier_gate.reset.
func (s *Service) ResetFrontierGate(ctx context.Context, actor Actor, id string, req FrontierReset) (rep FrontierResetReport, err error) {
	reason := truncate(strings.TrimSpace(req.Reason), 200)
	asked := map[string]any{"scope": req.Scope, "reason": reason}
	if req.Scope == FrontierResetGate {
		asked["gate"] = req.Gate
	}
	c := &change{actor: actor, action: "players.frontier_gate.reset", kind: "player", target: id,
		summary: tr.N("reset of the Frontier Gate"), after: asked}
	if !slices.Contains([]string{FrontierResetRun, FrontierResetGate, FrontierResetAll}, req.Scope) ||
		(req.Scope == FrontierResetGate && req.Gate <= 0) {
		err = invalid("bad_scope", tr.N("unknown scope: the run, a gate, or everything"))
		s.refused(ctx, c, err)
		return rep, err
	}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		cur, err := playerFrontierGate(ctx, tx, id)
		if err != nil {
			return err
		}
		before := map[string]any{}
		var gates []map[string]any
		for _, g := range cur.Gates {
			if req.Scope == FrontierResetAll || (req.Scope == FrontierResetGate && g.GateID == req.Gate) {
				rep.Gates = append(rep.Gates, g.GateID)
				gates = append(gates, map[string]any{"gate": g.GateID, "state": g.State, "score": g.Score, "rewards": g.RewardsGot})
			}
		}
		if len(gates) > 0 {
			before["gates"] = gates
		}
		if run := cur.Run; run != nil && (req.Scope != FrontierResetGate || run.GateID == req.Gate) {
			rep.RunClosed, rep.RunGate = true, run.GateID
			before["run"] = map[string]any{"gate": run.GateID, "number": run.Num, "floors": run.Progress, "score": run.Score,
				"rewards": run.Paid}
		}
		if cur.OpenMission != 0 {
			before["open_battle"] = cur.OpenMission
		}
		c.before = before
		switch {
		case req.Scope == FrontierResetRun && !rep.RunClosed:
			return &Error{StatusConflict, "no_run", tr.N("no Frontier Gate run is open")}
		case len(rep.Gates) == 0 && !rep.RunClosed:
			return &Error{StatusConflict, "nothing_to_reset", tr.N("nothing to reset: the player has neither progress nor a run on this gate")}
		}
		if rep.RunClosed {
			if _, err := tx.Exec(ctx, "DELETE FROM user_frontier_gate_run WHERE user_id = $1;", id); err != nil {
				return err
			}
		}
		switch req.Scope {
		case FrontierResetGate:
			if _, err := tx.Exec(ctx, "DELETE FROM user_frontier_gates WHERE user_id = $1 AND frogate_id = $2;", id, req.Gate); err != nil {
				return err
			}
		case FrontierResetAll:
			if _, err := tx.Exec(ctx, "DELETE FROM user_frontier_gates WHERE user_id = $1;", id); err != nil {
				return err
			}
		}
		c.after = map[string]any{"scope": req.Scope, "gates_reset": rep.Gates, "run_closed": rep.RunClosed, "reason": reason}
		c.summary = frontierResetSummary(req, rep)
		return nil
	})
	if err != nil {
		rep = FrontierResetReport{}
	}
	return rep, err
}

func frontierResetSummary(req FrontierReset, rep FrontierResetReport) i18n.Msg {
	var run any = ""
	if rep.RunClosed {
		run = tr.M("; run of gate %d closed", rep.RunGate)
	}
	switch req.Scope {
	case FrontierResetRun:
		return tr.M("Frontier Gate: run of gate %d closed", rep.RunGate)
	case FrontierResetGate:
		if len(rep.Gates) == 0 {
			return tr.M("Frontier Gate: gate %d without progress%s", req.Gate, run)
		}
		return tr.M("Frontier Gate: gate %d reset%s", req.Gate, run)
	}
	ids := make([]string, 0, len(rep.Gates))
	for _, g := range rep.Gates {
		ids = append(ids, strconv.FormatInt(g, 10))
	}
	return tr.M("Frontier Gate: %d gate(s) reset (%s)%s", len(rep.Gates), strings.Join(ids, ", "), run)
}

// FrontierGateStats is the players who have progress or a run at the Frontier Gate.
type FrontierGateStats struct {
	Players int64 // players with at least one gate
	Runs    int64 // open runs
}

// FrontierGateStats returns the Frontier Gate in figures.
func (s *Service) FrontierGateStats(ctx context.Context) (st FrontierGateStats, err error) {
	defer db.Recover(&err)
	players, err := s.db.Exec(ctx, "SELECT COUNT(DISTINCT user_id) AS n FROM user_frontier_gates;")
	if err != nil {
		return st, err
	}
	runs, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM user_frontier_gate_run;")
	if err != nil {
		return st, err
	}
	st.Players, st.Runs = players.At(0).Int64("n"), runs.At(0).Int64("n")
	return st, nil
}
