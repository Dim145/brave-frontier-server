package admincore

// Gift campaigns (batch W10, docs/web/gifts.md): a gift to several players or to all,
// right away or at a given time. Tables admin_gift_campaigns (the campaign, its state,
// its progress) and admin_gift_deliveries (per player served, the ids of the gifts
// created), migration 09112026_AdminWeb.
//
//   - Sending in batches of CampaignBatch players: a batch is ONE short transaction (game
//     write lock, gifts through gme.AddUserPresent, delivery rows, counter, audit row).
//     Between two batches the connection is released: the game never waits more than one
//     batch.
//   - No duplicates: a player is served only if they have no delivery row, a check redone
//     under the lock; the primary key (campaign_id, user_id) guarantees it as a last
//     resort. A shutdown in mid-batch rolls back that batch; the campaign stays "running"
//     and resumes at startup where it left off.
//   - Cancellation: only the gifts not yet claimed are withdrawn (those whose delivery
//     keeps the id); a claimed gift is paid, it stays.
//   - The targets are recomputed at each batch, relative to the start time ("active
//     since"); a player created after the start is not served: that is the role of the
//     starter pack.

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/push"
)

// States of a campaign (state column).
const (
	CampaignDraft     = "draft"     // draft: editable, nothing has gone out
	CampaignScheduled = "scheduled" // scheduled: the scheduler starts it at scheduled_at
	CampaignRunning   = "running"   // running: batches are going out
	CampaignDone      = "done"      // done: every targeted player is served
	CampaignCancelled = "cancelled" // cancelled: the unclaimed gifts are withdrawn
	CampaignFailed    = "failed"    // failed: an error stopped the sending (can be resumed)
)

const (
	// CampaignBatch is the number of players served per transaction.
	CampaignBatch = 200
	// MaxCampaignRewards is the number of gifts per player in a campaign.
	MaxCampaignRewards = 12
	// MaxCampaignIDs is the number of ids in a player list.
	MaxCampaignIDs = 5000
	// CampaignWithdrawing is the mark (error column) of a cancelled campaign whose withdrawal
	// of unclaimed gifts is not finished; the scheduler resumes it.
	CampaignWithdrawing = "withdrawing"
)

// Repetitions of a campaign (repeat_every column, extension X28): when an occurrence is done,
// the next one is scheduled, a campaign of its own (its own deliveries: a player is served
// once per occurrence).
const (
	CampaignOnce    = ""        // sent once
	CampaignWeekly  = "weekly"  // again 7 days later, at the same time
	CampaignMonthly = "monthly" // again the next month, the same day (1 to 28) at the same time
)

// CampaignRepeats lists the repetitions, in form order.
var CampaignRepeats = []string{CampaignOnce, CampaignWeekly, CampaignMonthly}

// CampaignRepeatLabel is the name of a repetition.
func CampaignRepeatLabel(repeat string) i18n.Msg {
	switch repeat {
	case CampaignWeekly:
		return tr.N("every week")
	case CampaignMonthly:
		return tr.N("every month")
	}
	return tr.N("once")
}

// NextOccurrence is the start time of the occurrence after the one that started at at
// (Unix seconds, server time zone), the first one after now; 0 for a campaign sent once.
// A monthly campaign keeps its day (1 to 28, CheckCampaign) and its time.
func NextOccurrence(at int64, repeat string, now int64) int64 {
	if at <= 0 {
		return 0
	}
	t := time.Unix(at, 0).In(gme.LocalZone())
	next := func() {
		switch repeat {
		case CampaignWeekly:
			t = t.AddDate(0, 0, 7)
		case CampaignMonthly:
			t = t.AddDate(0, 1, 0)
		}
	}
	switch repeat {
	case CampaignWeekly, CampaignMonthly:
	default:
		return 0
	}
	next()
	for t.Unix() <= now {
		next() // the server was off for a while: no catching up, the next date to come
	}
	return t.Unix()
}

// campaignPause is the respite between two batches, so that game requests get through.
var campaignPause = 10 * time.Millisecond

// campaignRun allows a single sending (or withdrawal) at a time in the process.
var campaignRun sync.Mutex

// campaignFault is nil outside tests; a fault injected in the middle of a batch, after a
// player's gifts and before their delivery row.
var campaignFault func(userID string) error

// campaignScan is nil outside tests; called at each reload of a campaign's remaining
// players (pendingPlayers).
var campaignScan func()

// CampaignReward is a gift of the campaign (rewards_json).
type CampaignReward struct {
	Type  string `json:"type"` // a name from GiftKinds
	ID    string `json:"id"`
	Count int64  `json:"count"`
}

// CampaignTarget is the targeted players (target_json). All: everyone; otherwise the
// filters, which combine.
type CampaignTarget struct {
	All              bool     `json:"all,omitempty"`
	IDs              []string `json:"ids,omitempty"`               // ids or Friend IDs
	MinLevel         int64    `json:"min_level,omitempty"`         // 0: no bound
	MaxLevel         int64    `json:"max_level,omitempty"`         // 0: no bound
	ActiveDays       int64    `json:"active_days,omitempty"`       // active within N days before the start
	RegisteredBefore int64    `json:"registered_before,omitempty"` // Unix seconds; 0: no bound
	RegisteredAfter  int64    `json:"registered_after,omitempty"`
	WithAccount      bool     `json:"with_username,omitempty"` // only the players who have a username account
	Sandbox          bool     `json:"sandbox,omitempty"`       // true: players in Sandbox mode too
}

// UnmarshalJSON reads a target, the key "with_pseudo" of the releases before 2026-12-06
// included: a content export written then (for good) and an MCP call of that time (for one
// release); the database holds "with_username" since 06122026_StoredValuesEnglish.
func (t *CampaignTarget) UnmarshalJSON(b []byte) error {
	type plain CampaignTarget
	var v struct {
		plain
		Legacy *bool `json:"with_pseudo,omitempty"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*t = CampaignTarget(v.plain)
	if v.Legacy != nil && *v.Legacy {
		t.WithAccount = true
	}
	return nil
}

// Mass reports whether the target is all players, or filters, rather than a list of named
// players. Such a start requires re-entering the password.
func (t CampaignTarget) Mass() bool { return t.All || len(t.IDs) == 0 }

// sameTarget reports whether two targets are identical.
func sameTarget(a, b CampaignTarget) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// CampaignInput is what a draft carries.
type CampaignInput struct {
	Title       string
	Description string // text shown in the Presents box; empty: DefaultGiftText
	Rewards     []CampaignReward
	Target      CampaignTarget
	ScheduledAt int64  // Unix seconds; 0: no time (sent by hand)
	Repeat      string // CampaignOnce, CampaignWeekly, CampaignMonthly (extension X28)
}

// Campaign is a campaign as read.
type Campaign struct {
	ID int64
	CampaignInput
	State      string
	Delivered  int64 // players served
	CreatedBy  int64
	CreatedAt  int64
	StartedAt  int64
	FinishedAt int64
	// Error is why the campaign failed, stored with i18n.Encode (shown with i18n.Decode), or
	// the CampaignWithdrawing mark.
	Error string
}

// campaignError returns the text of the error column of a failed campaign: the rejection,
// language-neutral (i18n.Decode shows it), or the text of another error, cut to 500 characters.
func campaignError(err error) string {
	if e := AsError(err); e != nil {
		return encode(e.Msg)
	}
	return truncate(err.Error(), 500)
}

// Withdrawing reports whether the campaign is cancelled with the withdrawal of unclaimed
// gifts in progress.
func (c Campaign) Withdrawing() bool {
	return c.State == CampaignCancelled && c.Error == CampaignWithdrawing
}

// Started reports whether gifts have gone out (or may have).
func (c Campaign) Started() bool { return c.StartedAt > 0 }

// StateLabel returns the state.
func (c Campaign) StateLabel() i18n.Msg { return CampaignStateLabel(c.State) }

// RepeatLabel is the name of the campaign's repetition (extension X28).
func (c Campaign) RepeatLabel() i18n.Msg { return CampaignRepeatLabel(c.Repeat) }

// CampaignStateLabel returns a state.
func CampaignStateLabel(state string) i18n.Msg {
	switch state {
	case CampaignDraft:
		return tr.N("draft")
	case CampaignScheduled:
		return tr.N("scheduled")
	case CampaignRunning:
		return tr.N("running")
	case CampaignDone:
		return tr.N("done")
	case CampaignCancelled:
		return tr.N("cancelled")
	case CampaignFailed:
		return tr.N("failed")
	}
	return Plain(state)
}

// FieldProblem is an input error, tied to its field.
type FieldProblem struct {
	Field string // title, description, reward-<n>, target, ids, min_level, max_level, active_days, registered, scheduled_at
	Msg   i18n.Msg
}

// Campaign rejections.
var (
	ErrNoCampaign    = &Error{StatusNotFound, "campaign_not_found", tr.N("unknown campaign")}
	ErrCampaignState = &Error{StatusConflict, "campaign_state", tr.N("the state of the campaign does not allow this action")}
	ErrNoTarget      = &Error{StatusConflict, "no_target", tr.N("no player matches these criteria: nothing to send")}
	// ErrNeedsReauth: a start towards all players or towards filters requires re-entering the
	// password (sensitive mode); the target is validated in the start's transaction.
	ErrNeedsReauth = &Error{StatusConflict, "needs_reauth", tr.N("a mass sending requires re-entering the password")}
)

// CheckCampaign returns the normalized input and its errors, field by field (none: the
// campaign can be saved). The gifts go through the checks of a gift to one player (type,
// bounds, unit from the archive, item from item_mst).
func CheckCampaign(in CampaignInput) (CampaignInput, []FieldProblem) {
	var problems []FieldProblem
	bad := func(field string, msg i18n.Msg) { problems = append(problems, FieldProblem{field, msg}) }
	out := in
	out.Title = strings.TrimSpace(in.Title)
	switch n := len([]rune(out.Title)); {
	case n == 0:
		bad("title", tr.N("Give the campaign a title."))
	case n > 80:
		bad("title", tr.N("The title is 80 characters at most."))
	}
	out.Description = strings.TrimSpace(in.Description)
	if len([]rune(out.Description)) > 200 {
		bad("description", tr.N("The gift text is 200 characters at most."))
	}
	if out.Description == "" {
		out.Description = DefaultGiftText
	}
	out.Rewards = nil
	for i, r := range in.Rewards {
		r.Type, r.ID = strings.TrimSpace(r.Type), strings.TrimSpace(r.ID)
		if r.Type == "" && r.ID == "" && r.Count == 0 {
			continue // empty line
		}
		n := r.Count
		if _, err := checkGift(GiftRequest{Type: r.Type, ID: r.ID, Count: &n}); err != nil {
			bad("reward-"+strconv.Itoa(i), tr.M("Gift %d: %s.", i+1, err))
		}
		out.Rewards = append(out.Rewards, r)
	}
	switch {
	case len(out.Rewards) == 0:
		bad("reward-0", tr.N("Add at least one gift."))
	case len(out.Rewards) > MaxCampaignRewards:
		bad("reward-0", tr.M("A campaign carries %d gifts at most.", MaxCampaignRewards))
	}
	t := in.Target
	var ids []string
	seen := map[string]bool{}
	for _, id := range t.IDs {
		id = strings.TrimSpace(id)
		// A Friend ID is often typed in groups of three digits: "271 828 182".
		if compact := strings.Join(strings.Fields(id), ""); compact != id && strings.Trim(compact, "0123456789") == "" {
			id = compact
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if !ValidPlayerID(id) {
			bad("ids", tr.M("Invalid id: %s.", truncate(id, 32)))
			continue
		}
		ids = append(ids, id)
	}
	t.IDs = ids
	if len(ids) > MaxCampaignIDs {
		bad("ids", tr.M("The list carries %d ids at most.", MaxCampaignIDs))
	}
	if t.MinLevel < 0 || t.MinLevel > 9999 {
		bad("min_level", tr.N("Minimum level: between 1 and 9,999, or empty."))
	}
	if t.MaxLevel < 0 || t.MaxLevel > 9999 {
		bad("max_level", tr.N("Maximum level: between 1 and 9,999, or empty."))
	}
	if t.MinLevel > 0 && t.MaxLevel > 0 && t.MinLevel > t.MaxLevel {
		bad("max_level", tr.N("The maximum level is below the minimum level."))
	}
	if t.ActiveDays < 0 || t.ActiveDays > 3650 {
		bad("active_days", tr.N("Active within: between 1 and 3,650 days, or empty."))
	}
	if t.RegisteredBefore < 0 || t.RegisteredAfter < 0 ||
		(t.RegisteredBefore > 0 && t.RegisteredAfter > 0 && t.RegisteredAfter >= t.RegisteredBefore) {
		bad("registered", tr.N("\"Registered after\" must come before \"registered before\"."))
	}
	filtered := len(t.IDs) > 0 || t.MinLevel > 0 || t.MaxLevel > 0 || t.ActiveDays > 0 ||
		t.RegisteredBefore > 0 || t.RegisteredAfter > 0 || t.WithAccount
	switch {
	case t.All:
		t = CampaignTarget{All: true, Sandbox: t.Sandbox} // "all" carries no filter
	case !filtered:
		bad("target", tr.N("Choose \"all players\" or at least one filter."))
	}
	out.Target = t
	if in.ScheduledAt < 0 {
		bad("scheduled_at", tr.N("Invalid start time."))
	}
	out.Repeat = strings.TrimSpace(in.Repeat)
	switch out.Repeat {
	case CampaignOnce:
	case CampaignWeekly, CampaignMonthly:
		switch {
		case in.ScheduledAt <= 0:
			bad("repeat", tr.N("A recurring campaign needs a start time."))
		case out.Repeat == CampaignMonthly && time.Unix(in.ScheduledAt, 0).In(gme.LocalZone()).Day() > 28:
			bad("repeat", tr.N("A monthly campaign starts on day 1 to 28, a day every month has."))
		}
	default:
		bad("repeat", tr.M("Unknown repetition: %s.", truncate(out.Repeat, 16)))
	}
	return out, problems
}

// ---- Reading -------------------------------------------------------------------------------

const campaignColumns = "id, title, description, rewards_json, target_json, scheduled_at, state, delivered," +
	" created_by, created_at, started_at, finished_at, error, repeat_every"

func readCampaign(row db.Row) Campaign {
	c := Campaign{ID: row.Int64("id"), State: row.String("state"), Delivered: row.Int64("delivered"),
		CreatedBy: row.Int64("created_by"), CreatedAt: row.Int64("created_at"), StartedAt: row.Int64("started_at"),
		FinishedAt: row.Int64("finished_at"), Error: row.String("error")}
	c.Title, c.Description, c.ScheduledAt = row.String("title"), row.String("description"), row.Int64("scheduled_at")
	c.Repeat = row.String("repeat_every")
	_ = json.Unmarshal([]byte(row.String("rewards_json")), &c.Rewards)
	_ = json.Unmarshal([]byte(row.String("target_json")), &c.Target)
	return c
}

// Campaign returns a campaign; ErrNoCampaign if it does not exist.
func (s *Service) Campaign(ctx context.Context, id int64) (c Campaign, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT "+campaignColumns+" FROM admin_gift_campaigns WHERE id = $1;", id)
	if err != nil {
		return Campaign{}, err
	}
	if rows.Empty() {
		return Campaign{}, ErrNoCampaign
	}
	return readCampaign(rows.At(0)), nil
}

// ListCampaigns returns the campaigns, most recent first, at most limit.
func (s *Service) ListCampaigns(ctx context.Context, limit int) (out []Campaign, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT "+campaignColumns+" FROM admin_gift_campaigns ORDER BY id DESC LIMIT $1;", limit)
	if err != nil {
		return nil, err
	}
	out = []Campaign{}
	for _, row := range rows.Rows() {
		out = append(out, readCampaign(row))
	}
	return out, nil
}

// ---- Targets -------------------------------------------------------------------------------

// CampaignPlayer is a targeted player.
type CampaignPlayer struct {
	ID          string
	GumiID      string
	Username    string
	FriendID    string
	AccountName string
	Level       int64
	SandboxAt   int64
	Last        int64 // last known activity (recorded login or request seen)
	CreatedAt   int64 // creation of the device account; 0: unknown (old account)
}

// CampaignPreview is the preview of the targeted players.
type CampaignPreview struct {
	Total   int
	Sample  []CampaignPlayer // the first ones, in id order
	Unknown []string         // ids from the list that nobody has
}

// campaignPlayers returns the players targeted by t, in id order. ref: the reference time
// for "active since"; startedAt > 0 excludes players created after the start.
func (s *Service) campaignPlayers(ctx context.Context, t CampaignTarget, ref, startedAt int64) (out []CampaignPlayer, unknown []string, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx,
		"SELECT u.id AS id, u.gumi_user_id AS gumi_user_id, u.username AS username, u.level AS level,"+
			" COALESCE(u.friend_id, '') AS friend_id, u.sandbox_at AS sandbox_at, COALESCE(a.username, '') AS account_name,"+
			" COALESCE(g.last_login_at, 0) AS last_login, COALESCE(g.created_at, 0) AS created_at"+
			" FROM user_info u LEFT JOIN player_accounts a ON a.user_id = u.id"+
			" LEFT JOIN gumi_live_users g ON g.id = u.gumi_user_id ORDER BY u.id;")
	if err != nil {
		return nil, nil, err
	}
	all := make([]CampaignPlayer, 0, rows.Len())
	byID, byFriend := map[string]int{}, map[string]int{}
	for _, r := range rows.Rows() {
		p := CampaignPlayer{ID: r.String("id"), GumiID: r.String("gumi_user_id"), Username: r.String("username"),
			FriendID: r.String("friend_id"), AccountName: r.String("account_name"), Level: r.Int64("level"),
			SandboxAt: r.Int64("sandbox_at"), Last: r.Int64("last_login"), CreatedAt: r.Int64("created_at")}
		if seen, ok := gme.LastActivity(p.ID); ok {
			p.Last = max(p.Last, seen.Last)
		}
		byID[p.ID] = len(all)
		if p.FriendID != "" {
			byFriend[p.FriendID] = len(all)
		}
		all = append(all, p)
	}
	var listed map[int]bool
	if !t.All && len(t.IDs) > 0 {
		listed = map[int]bool{}
		for _, id := range t.IDs {
			if i, ok := byID[id]; ok {
				listed[i] = true
			} else if i, ok := byFriend[strings.ReplaceAll(id, " ", "")]; ok {
				listed[i] = true
			} else {
				unknown = append(unknown, id)
			}
		}
	}
	out = []CampaignPlayer{}
	for i, p := range all {
		switch {
		case p.SandboxAt > 0 && !t.Sandbox,
			startedAt > 0 && p.CreatedAt > startedAt:
			continue
		}
		if !t.All {
			switch {
			case listed != nil && !listed[i],
				t.MinLevel > 0 && p.Level < t.MinLevel,
				t.MaxLevel > 0 && p.Level > t.MaxLevel,
				t.ActiveDays > 0 && p.Last < ref-t.ActiveDays*86400,
				t.WithAccount && p.AccountName == "",
				t.RegisteredBefore > 0 && p.CreatedAt >= t.RegisteredBefore,
				t.RegisteredAfter > 0 && p.CreatedAt < t.RegisteredAfter:
				continue
			}
		}
		out = append(out, p)
	}
	return out, unknown, nil
}

// PreviewCampaign returns how many players t targets now, the first sample of them, and
// the ids from the list that nobody has.
func (s *Service) PreviewCampaign(ctx context.Context, t CampaignTarget, sample int) (CampaignPreview, error) {
	players, unknown, err := s.campaignPlayers(ctx, t, s.now().Unix(), 0)
	if err != nil {
		return CampaignPreview{}, err
	}
	return CampaignPreview{Total: len(players), Sample: players[:min(len(players), sample)], Unknown: unknown}, nil
}

// pendingPlayers returns the players targeted by a started campaign and not yet served.
func (s *Service) pendingPlayers(ctx context.Context, c Campaign) (out []CampaignPlayer, err error) {
	defer db.Recover(&err)
	if campaignScan != nil {
		campaignScan()
	}
	players, _, err := s.campaignPlayers(ctx, c.Target, c.StartedAt, c.StartedAt)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Exec(ctx, "SELECT user_id FROM admin_gift_deliveries WHERE campaign_id = $1;", c.ID)
	if err != nil {
		return nil, err
	}
	served := make(map[string]bool, rows.Len())
	for _, r := range rows.Rows() {
		served[r.String("user_id")] = true
	}
	for _, p := range players {
		if !served[p.ID] {
			out = append(out, p)
		}
	}
	return out, nil
}

// CampaignProgress returns the progress of a started campaign (players served, players
// remaining).
func (s *Service) CampaignProgress(ctx context.Context, c Campaign) (served, remaining int64, err error) {
	if !c.Started() {
		return 0, 0, nil
	}
	if c.State != CampaignRunning {
		return c.Delivered, 0, nil
	}
	pending, err := s.pendingPlayers(ctx, c)
	if err != nil {
		return 0, 0, err
	}
	return c.Delivered, int64(len(pending)), nil
}

// ---- Writes --------------------------------------------------------------------------------

func campaignAfter(in CampaignInput) map[string]any {
	m := map[string]any{"title": in.Title, "description": in.Description, "rewards": in.Rewards,
		"target": in.Target, "scheduled_at": in.ScheduledAt}
	if in.Repeat != CampaignOnce {
		m["repeat"] = in.Repeat
	}
	return m
}

func campaignChange(actor Actor, action string, id int64) *change {
	return &change{actor: actor, action: action, kind: "campaign", target: itoa(id)}
}

// SaveCampaign creates a draft (id 0) or replaces an existing draft; audited
// (gifts.campaign.create, .modification). Only a draft can be modified.
func (s *Service) SaveCampaign(ctx context.Context, actor Actor, id int64, in CampaignInput) (Campaign, error) {
	c := campaignChange(actor, "gifts.campaign.create", id)
	if id != 0 {
		c.action = "gifts.campaign.update"
	}
	in, problems := CheckCampaign(in)
	c.summary = tr.M("campaign \"%s\"", in.Title)
	if len(problems) > 0 {
		err := invalid("bad_campaign", problems[0].Msg)
		s.refused(ctx, c, err)
		return Campaign{}, err
	}
	rewards, _ := json.Marshal(in.Rewards)
	target, _ := json.Marshal(in.Target)
	c.after = campaignAfter(in)
	createdBy, _ := strconv.ParseInt(actor.ID, 10, 64)
	err := s.write(ctx, c, func(tx *db.Tx) error {
		if id == 0 {
			if _, err := tx.Exec(ctx,
				"INSERT INTO admin_gift_campaigns (title, description, rewards_json, target_json, scheduled_at,"+
					" state, delivered, created_by, created_at, repeat_every) VALUES ($1, $2, $3, $4, $5, 'draft', 0, $6, $7, $8);",
				in.Title, in.Description, string(rewards), string(target), in.ScheduledAt, createdBy, s.now().Unix(),
				in.Repeat); err != nil {
				return err
			}
			last, err := tx.Exec(ctx, "SELECT MAX(id) AS id FROM admin_gift_campaigns;")
			if err != nil {
				return err
			}
			id = last.At(0).Int64("id")
			c.target = itoa(id)
			return nil
		}
		rows, err := tx.Exec(ctx, "SELECT "+campaignColumns+" FROM admin_gift_campaigns WHERE id = $1;", id)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return ErrNoCampaign
		}
		old := readCampaign(rows.At(0))
		if old.State != CampaignDraft {
			return ErrCampaignState
		}
		c.before = campaignAfter(old.CampaignInput)
		_, err = tx.Exec(ctx,
			"UPDATE admin_gift_campaigns SET title = $1, description = $2, rewards_json = $3, target_json = $4,"+
				" scheduled_at = $5, repeat_every = $6 WHERE id = $7 AND state = 'draft';",
			in.Title, in.Description, string(rewards), string(target), in.ScheduledAt, in.Repeat, id)
		return err
	})
	if err != nil {
		return Campaign{}, err
	}
	return s.Campaign(ctx, id)
}

// transition moves a campaign from one of the from states to the to state, in an audited
// transaction; fn (optional) judges the campaign read under the lock and completes the row.
func (s *Service) transition(ctx context.Context, c *change, id int64, to string, fn func(old Campaign) (startedAt, finishedAt int64, mark string, err error), from ...string) (Campaign, error) {
	var old Campaign
	err := s.write(ctx, c, func(tx *db.Tx) error {
		rows, err := tx.Exec(ctx, "SELECT "+campaignColumns+" FROM admin_gift_campaigns WHERE id = $1;", id)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return ErrNoCampaign
		}
		old = readCampaign(rows.At(0))
		allowed := false
		for _, st := range from {
			allowed = allowed || old.State == st
		}
		if !allowed {
			return ErrCampaignState
		}
		startedAt, finishedAt, mark, err := fn(old)
		if err != nil {
			return err
		}
		if c.summary.IsZero() {
			c.summary = tr.M("campaign \"%s\": %s", old.Title, CampaignStateLabel(to))
		}
		c.before = map[string]any{"state": old.State, "delivered": old.Delivered}
		c.after = map[string]any{"state": to, "delivered": old.Delivered}
		_, err = tx.Exec(ctx,
			"UPDATE admin_gift_campaigns SET state = $1, started_at = $2, finished_at = $3, error = $4 WHERE id = $5;",
			to, startedAt, finishedAt, mark, id)
		return err
	})
	if err != nil {
		return Campaign{}, err
	}
	return s.Campaign(ctx, id)
}

// checkRewards returns the gifts of a campaign, validated as at sending.
func checkRewards(c Campaign) ([]SentGift, error) {
	gifts := make([]SentGift, 0, len(c.Rewards))
	for _, r := range c.Rewards {
		n := r.Count
		g, err := checkGift(GiftRequest{Type: r.Type, ID: r.ID, Count: &n, Description: c.Description})
		if err != nil {
			return nil, err
		}
		gifts = append(gifts, g)
	}
	if len(gifts) == 0 {
		return nil, invalid("no_reward", tr.N("the campaign carries no gift"))
	}
	return gifts, nil
}

// needsReauth returns ErrNeedsReauth if the campaign, read now, is a mass target without a
// recent password re-entry. This first check, outside the transaction, writes nothing to
// the log; the one in the transaction is authoritative.
func (s *Service) needsReauth(ctx context.Context, id int64, fresh bool) error {
	if fresh {
		return nil
	}
	camp, err := s.Campaign(ctx, id)
	if err == nil && camp.Target.Mass() {
		return ErrNeedsReauth
	}
	return nil
}

// ScheduleCampaign turns a draft into "scheduled"; the scheduler starts it at its start
// time, which must be in the future (gifts.campaign.schedule). fresh: the account
// re-entered its password recently; without it, a mass target is rejected
// (ErrNeedsReauth), judged on the campaign read in the transaction.
func (s *Service) ScheduleCampaign(ctx context.Context, actor Actor, id int64, fresh bool) (Campaign, error) {
	if err := s.needsReauth(ctx, id, fresh); err != nil {
		return Campaign{}, err
	}
	now := s.now().Unix()
	return s.transition(ctx, campaignChange(actor, "gifts.campaign.schedule", id), id, CampaignScheduled,
		func(old Campaign) (int64, int64, string, error) {
			if !fresh && old.Target.Mass() {
				return 0, 0, "", ErrNeedsReauth
			}
			if old.ScheduledAt <= now {
				return 0, 0, "", invalid("past_schedule", tr.N("the start time is past or missing: choose a time to come, or send now"))
			}
			_, err := checkRewards(old)
			return 0, 0, "", err
		}, CampaignDraft)
}

// UnscheduleCampaign turns a scheduled campaign back into a draft
// (gifts.campaign.unschedule).
func (s *Service) UnscheduleCampaign(ctx context.Context, actor Actor, id int64) (Campaign, error) {
	return s.transition(ctx, campaignChange(actor, "gifts.campaign.unschedule", id), id, CampaignDraft,
		func(Campaign) (int64, int64, string, error) { return 0, 0, "", nil }, CampaignScheduled)
}

// LaunchCampaign starts a draft or a scheduled campaign right away
// (gifts.campaign.start): it becomes "running"; the batches go out through RunCampaign
// (the scheduler). A campaign that targets nobody is not started by hand. fresh: see
// ScheduleCampaign; the target judged and counted is the one in the transaction: if it
// changed since the player count, the start is rejected (ErrCampaignState, batch 128,
// review 5-03).
func (s *Service) LaunchCampaign(ctx context.Context, actor Actor, id int64, fresh bool) (Campaign, error) {
	c := campaignChange(actor, "gifts.campaign.start", id)
	camp, err := s.Campaign(ctx, id)
	if err != nil {
		s.refused(ctx, c, err)
		return Campaign{}, err
	}
	if !fresh && camp.Target.Mass() {
		return Campaign{}, ErrNeedsReauth
	}
	players, _, err := s.campaignPlayers(ctx, camp.Target, s.now().Unix(), 0)
	if err != nil {
		return Campaign{}, err
	}
	if len(players) == 0 && actor.Kind != audit.ActorSystem {
		c.summary = tr.M("campaign \"%s\": no player targeted", camp.Title)
		s.refused(ctx, c, ErrNoTarget)
		return Campaign{}, ErrNoTarget
	}
	now := s.now().Unix()
	c.summary = tr.M("campaign \"%s\" started: %d player(s) targeted", camp.Title, len(players))
	return s.transition(ctx, c, id, CampaignRunning, func(old Campaign) (int64, int64, string, error) {
		if !fresh && old.Target.Mass() {
			return 0, 0, "", ErrNeedsReauth
		}
		if !sameTarget(old.Target, camp.Target) {
			return 0, 0, "", ErrCampaignState
		}
		_, err := checkRewards(old)
		return now, 0, "", err
	}, CampaignDraft, CampaignScheduled)
}

// RetryCampaign resumes a failed campaign, without duplicates (gifts.campaign.resume).
// fresh: see ScheduleCampaign.
func (s *Service) RetryCampaign(ctx context.Context, actor Actor, id int64, fresh bool) (Campaign, error) {
	if err := s.needsReauth(ctx, id, fresh); err != nil {
		return Campaign{}, err
	}
	return s.transition(ctx, campaignChange(actor, "gifts.campaign.resume", id), id, CampaignRunning,
		func(old Campaign) (int64, int64, string, error) {
			if !fresh && old.Target.Mass() {
				return 0, 0, "", ErrNeedsReauth
			}
			_, err := checkRewards(old)
			return old.StartedAt, 0, "", err
		}, CampaignFailed)
}

// CancelCampaign cancels a campaign (gifts.campaign.cancel). A draft or a scheduled
// campaign stops there. A started campaign (running, done, failed) stops sending and
// carries the CampaignWithdrawing mark: WithdrawCampaign (the scheduler) then withdraws
// its gifts not yet claimed. Cancelling again a campaign whose withdrawal is not finished
// restarts it.
func (s *Service) CancelCampaign(ctx context.Context, actor Actor, id int64) (Campaign, error) {
	now := s.now().Unix()
	return s.transition(ctx, campaignChange(actor, "gifts.campaign.cancel", id), id, CampaignCancelled,
		func(old Campaign) (int64, int64, string, error) {
			switch {
			case old.State == CampaignCancelled && !old.Withdrawing():
				return 0, 0, "", ErrCampaignState
			case old.Started():
				finished := old.FinishedAt
				if finished == 0 {
					finished = now
				}
				return old.StartedAt, finished, CampaignWithdrawing, nil
			}
			return 0, now, "", nil
		}, CampaignDraft, CampaignScheduled, CampaignRunning, CampaignDone, CampaignFailed, CampaignCancelled)
}

// ---- Sending -------------------------------------------------------------------------------

// RunCampaign serves a "running" campaign, batch after batch, up to the last targeted
// player; it then becomes "done". An error makes it "failed" (RetryCampaign resumes it);
// a server shutdown (ctx cancelled) leaves it "running": it will resume at startup,
// without duplicates. No effect on a campaign that is not running.
func (s *Service) RunCampaign(ctx context.Context, id int64) error {
	campaignRun.Lock()
	defer campaignRun.Unlock()
	idle := 0
	var queue []CampaignPlayer // the remaining players, read once (deliverNext)
	for {
		served, more, rest, err := s.deliverNext(ctx, id, queue)
		if queue = rest; served == 0 {
			queue = nil // a batch that served nobody: the queue is reloaded
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			s.failCampaign(ctx, id, err)
			return err
		}
		if !more {
			return nil
		}
		if idle = idleBatches(idle, served); idle >= 3 {
			err := invalid("no_progress", tr.N("the sending no longer progresses: three batches in a row served nobody"))
			s.failCampaign(ctx, id, err)
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(campaignPause):
		}
	}
}

func idleBatches(idle, served int) int {
	if served > 0 {
		return 0
	}
	return idle + 1
}

// deliverBatch serves a batch of at most CampaignBatch players, in one transaction, the
// remaining players reloaded. more: players may remain (or the end is to be confirmed).
func (s *Service) deliverBatch(ctx context.Context, id int64) (served int, more bool, err error) {
	served, more, _, err = s.deliverNext(ctx, id, nil)
	return served, more, err
}

// deliverNext is deliverBatch on the queue of remaining players, read once by RunCampaign
// instead of reloading all players and all deliveries at each batch (batch 128, review
// 4-05). An empty queue is reloaded: the end is only confirmed on a reload. rest: the
// queue after this batch. Each player is still reloaded under the lock.
func (s *Service) deliverNext(ctx context.Context, id int64, queue []CampaignPlayer) (served int, more bool, rest []CampaignPlayer, err error) {
	defer db.Recover(&err)
	camp, err := s.Campaign(ctx, id)
	if err != nil {
		return 0, false, nil, err
	}
	if camp.State != CampaignRunning {
		return 0, false, nil, nil
	}
	gifts, err := checkRewards(camp)
	if err != nil {
		return 0, false, nil, err
	}
	if len(queue) == 0 {
		if queue, err = s.pendingPlayers(ctx, camp); err != nil {
			return 0, false, nil, err
		}
		if len(queue) == 0 {
			return 0, false, nil, s.finishCampaign(ctx, camp)
		}
	}
	batch := queue[:min(len(queue), CampaignBatch)]
	rest = queue[len(batch):]
	now := s.now().Unix()
	c := campaignChange(SystemActor(), "gifts.campaign.deliver", id)
	presents, stopped := 0, false
	err = s.inTx(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, gme.KTakeWriteLock); err != nil {
			return err
		}
		// The state reloaded under the lock: a cancellation that arrived meanwhile stops the
		// sending.
		st, err := tx.Exec(ctx, "SELECT state FROM admin_gift_campaigns WHERE id = $1;", id)
		if err != nil {
			return err
		}
		if st.Empty() || st.At(0).String("state") != CampaignRunning {
			stopped = true
			return nil
		}
		for _, p := range batch {
			// The player still exists and is not served: reloaded under the lock.
			row, err := tx.Exec(ctx,
				"SELECT u.gumi_user_id AS gumi_user_id, (SELECT COUNT(*) FROM admin_gift_deliveries d"+
					" WHERE d.campaign_id = $1 AND d.user_id = u.id) AS served FROM user_info u WHERE u.id = $2;", id, p.ID)
			if err != nil {
				return err
			}
			if row.Empty() || row.At(0).Int64("served") != 0 {
				continue
			}
			identity := gme.UserIdentity{GumiUserID: row.At(0).String("gumi_user_id"), UserID: p.ID}
			for _, g := range gifts {
				if err := gme.AddUserPresent(ctx, tx, identity, g.Kind.Code, g.ID, int32(g.Count), 0, g.Description, 0); err != nil {
					return err
				}
			}
			if campaignFault != nil {
				if err := campaignFault(p.ID); err != nil {
					return err
				}
			}
			last, err := tx.Exec(ctx, "SELECT present_id FROM user_presents WHERE user_id = $1 ORDER BY present_id DESC LIMIT $2;",
				p.ID, len(gifts))
			if err != nil {
				return err
			}
			ids := make([]string, last.Len())
			for i, r := range last.Rows() {
				ids[last.Len()-1-i] = itoa(r.Int64("present_id"))
			}
			if _, err := tx.Exec(ctx,
				"INSERT INTO admin_gift_deliveries (campaign_id, user_id, present_ids, delivered_at) VALUES ($1, $2, $3, $4);",
				id, p.ID, strings.Join(ids, ","), now); err != nil {
				return err
			}
			served++
			presents += len(ids)
		}
		if _, err := tx.Exec(ctx, "UPDATE admin_gift_campaigns SET delivered = delivered + $1 WHERE id = $2;", served, id); err != nil {
			return err
		}
		c.summary = tr.M("campaign \"%s\": batch of %d player(s), %d gift(s)", camp.Title, served, presents)
		c.after = map[string]any{"players": served, "gifts": presents, "delivered": camp.Delivered + int64(served),
			"remaining": len(queue) - len(batch)}
		_, err = audit.Write(ctx, tx, c.entry(audit.ResultOK, ""))
		return err
	})
	if err != nil {
		return 0, false, nil, err
	}
	return served, !stopped, rest, nil
}

// finishCampaign: nobody left to serve, the campaign is done (gifts.campaign.finish). A
// recurring campaign (extension X28) schedules its next occurrence in the same transaction:
// a copy in the scheduled state, at NextOccurrence.
func (s *Service) finishCampaign(ctx context.Context, camp Campaign) error {
	c := campaignChange(SystemActor(), "gifts.campaign.finish", camp.ID)
	c.summary = tr.M("campaign \"%s\" done: %d player(s) served", camp.Title, camp.Delivered)
	c.after = map[string]any{"state": CampaignDone, "delivered": camp.Delivered}
	now := s.now().Unix()
	err := s.write(ctx, c, func(tx *db.Tx) error {
		done, err := tx.Exec(ctx, "UPDATE admin_gift_campaigns SET state = 'done', finished_at = $1, error = ''"+
			" WHERE id = $2 AND state = 'running';", now, camp.ID)
		if err != nil || done.AffectedRows() == 0 {
			return err
		}
		at := NextOccurrence(camp.ScheduledAt, camp.Repeat, now)
		if at == 0 {
			return nil
		}
		rewards, _ := json.Marshal(camp.Rewards)
		target, _ := json.Marshal(camp.Target)
		if _, err := tx.Exec(ctx,
			"INSERT INTO admin_gift_campaigns (title, description, rewards_json, target_json, scheduled_at,"+
				" state, delivered, created_by, created_at, repeat_every) VALUES ($1, $2, $3, $4, $5, 'scheduled', 0, $6, $7, $8);",
			camp.Title, camp.Description, string(rewards), string(target), at, camp.CreatedBy, now, camp.Repeat); err != nil {
			return err
		}
		last, err := tx.Exec(ctx, "SELECT MAX(id) AS id FROM admin_gift_campaigns;")
		if err != nil {
			return err
		}
		next := last.At(0).Int64("id")
		c.summary = tr.M("campaign \"%s\" done: %d player(s) served; next occurrence: campaign %d", camp.Title,
			camp.Delivered, next)
		c.after = map[string]any{"state": CampaignDone, "delivered": camp.Delivered, "next": next, "next_at": at}
		return nil
	})
	if err == nil {
		// Go extension (push notifications, BF_PUSH): the players served are notified.
		push.NotifyCampaign(camp.ID, camp.Title)
	}
	return err
}

// failCampaign stops the sending on an error (gifts.campaign.fail); what went out
// stays, RetryCampaign resumes.
func (s *Service) failCampaign(ctx context.Context, id int64, cause error) {
	why := encode(errInternal)
	if e := AsError(cause); e != nil {
		why = encode(e.Msg)
	} else {
		s.log.Error("admincore: gift campaign stopped", "campaign", id, "error", cause)
	}
	ctx = context.WithoutCancel(ctx)
	err := s.inTx(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, gme.KTakeWriteLock); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, "UPDATE admin_gift_campaigns SET state = 'failed', finished_at = $1, error = $2"+
			" WHERE id = $3 AND state = 'running';", s.now().Unix(), why, id)
		if err != nil {
			return err
		}
		c := campaignChange(SystemActor(), "gifts.campaign.fail", id)
		c.summary = tr.N("campaign stopped by an error")
		_, err = audit.Write(ctx, tx, c.entry(audit.ResultError, why))
		return err
	})
	if err != nil {
		s.log.Error("admincore: gift campaign, failure not recorded", "campaign", id, "error", err)
	}
}

// ---- Withdrawal ----------------------------------------------------------------------------

// WithdrawCampaign withdraws the gifts NOT yet claimed of a cancelled campaign, in batches
// of CampaignBatch deliveries per transaction (gifts.campaign.withdraw). A claimed gift
// is paid: it stays. The delivery rows are kept (trace). Resumable: withdrawing twice
// withdraws nothing more. removed: gifts withdrawn by this call; kept: gifts that were not
// withdrawn (claimed, or already gone).
func (s *Service) WithdrawCampaign(ctx context.Context, actor Actor, id int64) (removed, kept int64, err error) {
	campaignRun.Lock()
	defer campaignRun.Unlock()
	defer db.Recover(&err)
	camp, err := s.Campaign(ctx, id)
	if err != nil {
		return 0, 0, err
	}
	if camp.State != CampaignCancelled {
		return 0, 0, ErrCampaignState
	}
	after := ""
	for {
		rows, err := s.db.Exec(ctx, "SELECT user_id, present_ids FROM admin_gift_deliveries"+
			" WHERE campaign_id = $1 AND user_id > $2 ORDER BY user_id LIMIT $3;", id, after, CampaignBatch)
		if err != nil {
			return removed, kept, err
		}
		last := rows.Empty()
		c := campaignChange(actor, "gifts.campaign.withdraw", id)
		var gone, stay int64
		err = s.write(ctx, c, func(tx *db.Tx) error {
			gone, stay = 0, 0
			for _, r := range rows.Rows() {
				user := r.String("user_id")
				for _, text := range strings.Split(r.String("present_ids"), ",") {
					pid, err := strconv.ParseInt(text, 10, 64)
					if err != nil {
						continue
					}
					res, err := tx.Exec(ctx, "DELETE FROM user_presents WHERE present_id = $1 AND user_id = $2 AND is_receipt = 0;", pid, user)
					if err != nil {
						return err
					}
					if res.AffectedRows() > 0 {
						gone++
					} else {
						stay++
					}
				}
			}
			if last {
				// Last pass: the withdrawal mark is cleared.
				c.summary = tr.M("campaign \"%s\": withdrawal done, %d unclaimed gift(s) withdrawn, %d kept (claimed)", camp.Title, removed, kept)
				c.after = map[string]any{"removed": removed, "kept": kept}
				_, err := tx.Exec(ctx, "UPDATE admin_gift_campaigns SET error = '' WHERE id = $1 AND state = 'cancelled';", id)
				return err
			}
			c.summary = tr.M("campaign \"%s\": %d unclaimed gift(s) withdrawn, %d kept", camp.Title, gone, stay)
			c.after = map[string]any{"removed": gone, "kept": stay, "players": rows.Len()}
			return nil
		})
		if err != nil {
			return removed, kept, err
		}
		removed, kept = removed+gone, kept+stay
		if last {
			return removed, kept, nil
		}
		after = rows.Back().String("user_id")
		select {
		case <-ctx.Done():
			return removed, kept, ctx.Err()
		case <-time.After(campaignPause):
		}
	}
}

// ---- Summary -------------------------------------------------------------------------------

// CampaignStats is what became of a campaign's gifts.
type CampaignStats struct {
	Players   int64 // players served (delivery rows)
	Presents  int64 // gifts created
	Claimed   int64 // claimed in game
	Unclaimed int64 // still in the box
	Gone      int64 // withdrawn (cancellation, manual withdrawal) or player deleted
}

// CampaignStats returns the summary of a campaign, read from the deliveries and the
// Presents box.
func (s *Service) CampaignStats(ctx context.Context, id int64) (st CampaignStats, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT present_ids FROM admin_gift_deliveries WHERE campaign_id = $1;", id)
	if err != nil {
		return st, err
	}
	ids := map[int64]bool{}
	var lo, hi int64
	for _, r := range rows.Rows() {
		st.Players++
		for _, text := range strings.Split(r.String("present_ids"), ",") {
			pid, err := strconv.ParseInt(text, 10, 64)
			if err != nil {
				continue
			}
			if len(ids) == 0 || pid < lo {
				lo = pid
			}
			hi = max(hi, pid)
			ids[pid] = true
		}
	}
	st.Presents = int64(len(ids))
	if st.Presents == 0 {
		return st, nil
	}
	found, err := s.db.Exec(ctx, "SELECT present_id, is_receipt FROM user_presents WHERE present_id >= $1 AND present_id <= $2;", lo, hi)
	if err != nil {
		return st, err
	}
	for _, r := range found.Rows() {
		if !ids[r.Int64("present_id")] {
			continue
		}
		if r.Int64("is_receipt") != 0 {
			st.Claimed++
		} else {
			st.Unclaimed++
		}
	}
	st.Gone = st.Presents - st.Claimed - st.Unclaimed
	return st, nil
}
