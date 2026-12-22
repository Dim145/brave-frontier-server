package admincore

// Reads for the diagnostics (internal/diag, docs/web/diagnostics.md): what the queue "what
// needs an action now", the diagnosis of a player and the review of a campaign ask of the
// database. Nothing here writes.

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// OpenCampaigns returns the campaigns that are neither done nor cancelled (drafts, scheduled,
// running, failed), the most recent first, at most 200.
func (s *Service) OpenCampaigns(ctx context.Context) ([]Campaign, error) {
	return s.campaignsWhere(ctx, "state IN ('draft', 'scheduled', 'running', 'failed') ORDER BY id DESC LIMIT 200")
}

// SentCampaigns returns the last n campaigns whose sending is done, the most recent first.
func (s *Service) SentCampaigns(ctx context.Context, n int) ([]Campaign, error) {
	return s.campaignsWhere(ctx, "state = 'done' ORDER BY finished_at DESC, id DESC LIMIT "+strconv.Itoa(n))
}

func (s *Service) campaignsWhere(ctx context.Context, where string) (out []Campaign, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT "+campaignColumns+" FROM admin_gift_campaigns WHERE "+where+";")
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Rows() {
		out = append(out, readCampaign(r))
	}
	return out, nil
}

// CampaignPending returns the number of targeted players whose gifts have not gone out, for a
// failed or running campaign (CampaignProgress says 0 for a failed one).
func (s *Service) CampaignPending(ctx context.Context, c Campaign) (int64, error) {
	if !c.Started() {
		p, err := s.PreviewCampaign(ctx, c.Target, 0)
		return int64(p.Total), err
	}
	pending, err := s.pendingPlayers(ctx, c)
	return int64(len(pending)), err
}

// CampaignLastDelivery returns when the campaign last served a player (0: never).
func (s *Service) CampaignLastDelivery(ctx context.Context, id int64) (at int64, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT COALESCE(MAX(delivered_at), 0) AS at FROM admin_gift_deliveries WHERE campaign_id = $1;", id)
	if err != nil {
		return 0, err
	}
	return rows.At(0).Int64("at"), nil
}

// Why a campaign does not target a player (CampaignMiss); "": it does.
const (
	MissNone        = ""
	MissNotListed   = "not_listed"    // the campaign names players, not this one
	MissSandbox     = "sandbox"       // the player is in Sandbox mode, the campaign leaves them out
	MissCreatedLate = "created_after" // the player was created after the start
	MissLevel       = "level"         // outside the level bounds
	MissInactive    = "inactive"      // not active within the campaign's days
	MissNoAccount   = "no_account"    // no username account
	MissRegistered  = "registered"    // outside the registration dates
	MissNotAway     = "not_away"      // seen, or registered, within the campaign's days of absence
	MissNotNew      = "not_new"       // registered before the campaign's days
)

// CampaignMiss returns why target t leaves player p out, with the rules of campaignPlayers;
// ref and startedAt as there.
func CampaignMiss(p CampaignPlayer, t CampaignTarget, ref, startedAt int64) string {
	switch {
	case p.SandboxAt > 0 && !t.Sandbox:
		return MissSandbox
	case startedAt > 0 && p.CreatedAt > startedAt:
		return MissCreatedLate
	case t.All:
		return MissNone
	}
	if len(t.IDs) > 0 {
		listed := false
		for _, id := range t.IDs {
			listed = listed || id == p.ID || (p.FriendID != "" && strings.ReplaceAll(id, " ", "") == p.FriendID)
		}
		if !listed {
			return MissNotListed
		}
	}
	switch {
	case t.MinLevel > 0 && p.Level < t.MinLevel, t.MaxLevel > 0 && p.Level > t.MaxLevel:
		return MissLevel
	case t.ActiveDays > 0 && p.Last < ref-t.ActiveDays*86400:
		return MissInactive
	case t.InactiveDays > 0 && !away(p, ref, t.InactiveDays):
		return MissNotAway
	case t.NewDays > 0 && p.CreatedAt < ref-t.NewDays*86400:
		return MissNotNew
	case t.WithAccount && p.AccountName == "":
		return MissNoAccount
	case t.RegisteredBefore > 0 && p.CreatedAt >= t.RegisteredBefore, t.RegisteredAfter > 0 && p.CreatedAt < t.RegisteredAfter:
		return MissRegistered
	}
	return MissNone
}

// PlayerCampaign is a campaign seen from one player.
type PlayerCampaign struct {
	Campaign
	// Miss: why the campaign does not target the player now (Miss…); "": it targets them.
	Miss string
	// Served: the gifts were put in the box, at DeliveredAt. Then Claimed, Unclaimed and Gone
	// count its presents (Gone: withdrawn since).
	Served                   bool
	DeliveredAt, ClaimedAt   int64
	Claimed, Unclaimed, Gone int64
}

// PlayerCampaigns returns the last n campaigns other than drafts, the most recent first, with
// what became of each for the player; ErrNoPlayer if the player does not exist.
func (s *Service) PlayerCampaigns(ctx context.Context, id string, n int) (out []PlayerCampaign, err error) {
	defer db.Recover(&err)
	found, _, err := s.campaignPlayers(ctx, CampaignTarget{IDs: []string{id}, Sandbox: true}, 0, 0)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrNoPlayer
	}
	p := found[0]
	list, err := s.campaignsWhere(ctx, "state <> 'draft' ORDER BY id DESC LIMIT "+strconv.Itoa(n))
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Exec(ctx, "SELECT campaign_id, present_ids, delivered_at FROM admin_gift_deliveries WHERE user_id = $1;", id)
	if err != nil {
		return nil, err
	}
	type delivery struct {
		at  int64
		ids []string
	}
	served := map[int64]delivery{}
	for _, r := range rows.Rows() {
		d := delivery{at: r.Int64("delivered_at")}
		for _, x := range strings.Split(r.String("present_ids"), ",") {
			if x != "" {
				d.ids = append(d.ids, x)
			}
		}
		served[r.Int64("campaign_id")] = d
	}
	presents, err := s.db.Exec(ctx, "SELECT present_id, is_receipt, receipt_date FROM user_presents WHERE user_id = $1;", id)
	if err != nil {
		return nil, err
	}
	claimed := map[string]int64{} // present_id: 0 waiting, otherwise when it was claimed
	for _, r := range presents.Rows() {
		at := int64(0)
		if r.Int64("is_receipt") != 0 {
			at = max(r.Int64("receipt_date"), 1)
		}
		claimed[strconv.FormatInt(r.Int64("present_id"), 10)] = at
	}
	now := s.now().Unix()
	for _, c := range list {
		ref := c.StartedAt
		if ref == 0 {
			ref = max(c.ScheduledAt, now)
		}
		pc := PlayerCampaign{Campaign: c, Miss: CampaignMiss(p, c.Target, ref, c.StartedAt)}
		if d, ok := served[c.ID]; ok {
			pc.Served, pc.DeliveredAt, pc.Miss = true, d.at, MissNone
			for _, x := range d.ids {
				switch at, ok := claimed[x]; {
				case !ok:
					pc.Gone++
				case at > 0:
					pc.Claimed++
					pc.ClaimedAt = max(pc.ClaimedAt, at)
				default:
					pc.Unclaimed++
				}
			}
		}
		out = append(out, pc)
	}
	return out, nil
}

// WaitingGifts returns the unclaimed gifts of a player's Presents box: how many, the oldest,
// and how many of them are units.
func (s *Service) WaitingGifts(ctx context.Context, id string) (n, units, oldest int64, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n, COALESCE(MIN(present_date), 0) AS oldest,"+
		" COALESCE(SUM(CASE WHEN present_type = 6 THEN 1 ELSE 0 END), 0) AS units"+
		" FROM user_presents WHERE user_id = $1 AND is_receipt = 0;", id)
	if err != nil {
		return 0, 0, 0, err
	}
	r := rows.At(0)
	return r.Int64("n"), r.Int64("units"), r.Int64("oldest"), nil
}

// OpenFight is the battle a player has not finished.
type OpenFight struct {
	Mission   int64 // 0: none
	StartedAt int64 // 0: unknown
}

// PlayerOpenFight returns the battle in progress of a player; ErrNoPlayer if they do not exist.
func (s *Service) PlayerOpenFight(ctx context.Context, id string) (f OpenFight, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT COALESCE(open_mission_id, 0) AS mission FROM user_info WHERE id = $1;", id)
	if err != nil {
		return f, err
	}
	if rows.Empty() {
		return f, ErrNoPlayer
	}
	if f.Mission = rows.At(0).Int64("mission"); f.Mission == 0 {
		return f, nil
	}
	runs, err := s.db.Exec(ctx, "SELECT COALESCE(MAX(started_at), 0) AS at FROM user_mission_runs WHERE user_id = $1 AND mission_id = $2;", id, f.Mission)
	if err != nil {
		return f, err
	}
	f.StartedAt = runs.At(0).Int64("at")
	return f, nil
}

// UnitTrace is a unit a player no longer has, for the two losses the server keeps a trace of.
type UnitTrace struct {
	Source     string // "admin" (deleted from the admin) or "shop" (paid to the shop)
	At         int64
	UserUnitID int64
	UnitID     int64
	Level      int64
	Reason     string // written by the administrator (admin)
	Purchase   int64  // the purchase (shop)
}

// UnitTraces returns the units a player lost through the admin or the shop, the most recent of
// each first. Sales, fusions, evolutions and the other losses inside the game leave no trace.
func (s *Service) UnitTraces(ctx context.Context, id string) (out []UnitTrace, err error) {
	defer db.Recover(&err)
	log, err := audit.List(ctx, s.db, audit.Filter{Action: "players.unit.delete", TargetKind: "player", TargetID: id, Result: audit.ResultOK, Limit: 200})
	if err != nil {
		return nil, err
	}
	for _, r := range log {
		var before struct {
			Unit   int64 `json:"unit"`
			UnitID int64 `json:"unit_id"`
			Level  int64 `json:"level"`
		}
		var after struct {
			Reason string `json:"reason"`
		}
		if json.Unmarshal([]byte(r.BeforeJSON), &before) != nil {
			continue
		}
		_ = json.Unmarshal([]byte(r.AfterJSON), &after)
		out = append(out, UnitTrace{Source: "admin", At: r.CreatedAt, UserUnitID: before.Unit, UnitID: before.UnitID, Level: before.Level, Reason: after.Reason})
	}
	rows, err := s.db.Exec(ctx, "SELECT id, consumed_units, created_at FROM shop_purchases WHERE user_id = $1 AND consumed_units <> '' ORDER BY id DESC LIMIT 200;", id)
	if err != nil {
		return nil, err
	}
	for _, r := range rows.Rows() {
		var units []struct {
			UserUnitID int64 `json:"user_unit_id"`
			UnitID     int64 `json:"unit_id"`
			Level      int64 `json:"level"`
		}
		if json.Unmarshal([]byte(r.String("consumed_units")), &units) != nil {
			continue
		}
		for _, u := range units {
			out = append(out, UnitTrace{Source: "shop", At: r.Int64("created_at"), UserUnitID: u.UserUnitID, UnitID: u.UnitID, Level: u.Level, Purchase: r.Int64("id")})
		}
	}
	return out, nil
}

// UnitOwnership returns how many copies of a species a player has, and whether the player has
// ever had one (unit dictionary).
func (s *Service) UnitOwnership(ctx context.Context, id string, unit int64) (owned int64, ever bool, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM user_units WHERE user_id = $1 AND unit_id = $2;", id, unit)
	if err != nil {
		return 0, false, err
	}
	known, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM user_unit_dictionary WHERE user_id = $1 AND unit_id = $2;", id, unit)
	if err != nil {
		return 0, false, err
	}
	owned = rows.At(0).Int64("n")
	return owned, owned > 0 || known.At(0).Int64("n") > 0, nil
}

// UnitCount returns the number of units of a player and their unit slots.
func (s *Service) UnitCount(ctx context.Context, id string) (units, slots int64, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT max_unit_count AS bought, (SELECT COUNT(*) FROM user_units WHERE user_id = $1) AS n FROM user_info WHERE id = $1;", id)
	if err != nil {
		return 0, 0, err
	}
	if rows.Empty() {
		return 0, 0, ErrNoPlayer
	}
	return rows.At(0).Int64("n"), int64(gme.KBaseUnitBoxSlots) + rows.At(0).Int64("bought"), nil
}

// DungeonKeyHolders returns the number of players who hold dungeon key key, or whose key has
// the dungeon open at now.
func (s *Service) DungeonKeyHolders(ctx context.Context, key, now int64) (n int64, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM user_dungeon_keys WHERE dungeon_key_id = $1 AND (possession > 0 OR active_until > $2);", key, now)
	if err != nil {
		return 0, err
	}
	return rows.At(0).Int64("n"), nil
}

// SummonTicketHolders returns the number of players who hold summon ticket ticket (v2).
func (s *Service) SummonTicketHolders(ctx context.Context, ticket int64) (n int64, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM user_summon_tickets_v2 WHERE ticket_id = $1 AND count > 0;", ticket)
	if err != nil {
		return 0, err
	}
	return rows.At(0).Int64("n"), nil
}
