package admincore

// A player's sheet for the web admin (batch W4, docs/web/players.md): bounds of the
// writes, header, devices, progression, units (read-only), inventories, log.
// Read-only: no "read that writes" of the game (LoadWarehouseSnapshot,
// DungeonKeyState, LoadBraveMedals…) is called; the tables are read directly.

import (
	"context"
	"slices"
	"strconv"

	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// Limits holds the bounds of the writes on a player (plan, appendix D), read from the game
// tables when they are loaded.
type Limits struct {
	MaxLevel         uint32 // DefineMst.max_team_lv (999 by default), bounded by the level table
	LevelTable       bool   // level table loaded: without it, level and EXP cannot be changed
	Honor            int64  // honor (friend_points)
	SummonTickets    int64  // simple summon tickets (kMaxSummonTickets of PresentReceipt)
	ColosseumTickets int64  // DefineMst.max_colosseum_ticket
	UnitSlots        int64  // bought unit slots: DefineMst.max_unit_count minus the base 400
	WarehouseSlots   int64  // item storage slots: DefineMst.max_warehouse_count
	Items            int64  // quantity of an item (the cap of a gift)
	Medals           int64  // medals (KBraveSlotMedalCap)
	EventTokens      int64  // event tokens, per type
	TicketsV2        int64  // V2 summon tickets, per type
	Selectors        int64  // selector tickets, per type
	SummonerSP       int64  // Summoner SP (kMaxSummonerSp of PresentReceipt)
	AddExp           int64  // EXP added at once
}

// Limits returns the bounds in force.
func (s *Service) Limits() Limits {
	l := Limits{MaxLevel: 999, Honor: 999999, SummonTickets: 99, ColosseumTickets: 99,
		UnitSlots: 4000 - int64(gme.KBaseUnitBoxSlots), WarehouseSlots: 3200, Items: 9999, Medals: 9999,
		EventTokens: 999999, TicketsV2: 99, Selectors: 99, SummonerSP: 99999, AddExp: 999999999}
	c := cache.Instance()
	if c == nil {
		return l
	}
	init := c.InitializeResp()
	d := init.Defines
	if v := int64(int32(d.MaxTeamLv)); v > 0 {
		l.MaxLevel = uint32(v)
	}
	if n := len(init.Progression); n > 0 {
		l.LevelTable = true
		if uint32(n) < l.MaxLevel {
			l.MaxLevel = uint32(n)
		}
	}
	if v := int64(int32(d.MaxColosseumTicket)); v > 0 {
		l.ColosseumTickets = v
	}
	if v := int64(int32(d.MaxUnitCount)); v > 0 {
		l.UnitSlots = max(v-int64(gme.KBaseUnitBoxSlots), 0)
	}
	if v := int64(int32(d.MaxWarehouseCount)); v > 0 {
		l.WarehouseSlots = v
	}
	return l
}

// progression returns the level table (level 1 at index 0), empty without a cache.
func progression() []packets.UserLevelMst {
	if c := cache.Instance(); c != nil {
		return c.InitializeResp().Progression
	}
	return nil
}

// LevelInfo holds the level, the EXP within the tier and what the level gives.
type LevelInfo struct {
	Level     int64
	Exp       int64 // EXP accumulated within the tier
	Next      int64 // EXP of the tier (UserLevelMst.exp of the next level); 0 at the cap or without a table
	Max       uint32
	AtMax     bool
	EnergyMax int64 // maximum energy at the level; 0 without a table
}

// NextLevelExp returns the EXP of the tier after level (UserLevelMst.exp of level level+1), 0
// at the cap or without a table.
func NextLevelExp(level int64, maxLevel uint32) int64 {
	prog := progression()
	if level < 1 || level >= int64(maxLevel) || level >= int64(len(prog)) {
		return 0
	}
	return int64(prog[level].Exp)
}

func levelInfo(level, exp int64, lim Limits) LevelInfo {
	li := LevelInfo{Level: level, Exp: exp, Max: lim.MaxLevel, AtMax: level >= int64(lim.MaxLevel)}
	if prog := progression(); level >= 1 && level <= int64(len(prog)) {
		li.EnergyMax = int64(uint32(prog[level-1].Energy))
	}
	li.Next = NextLevelExp(level, lim.MaxLevel)
	return li
}

// PlayerSheet holds the header and counters of the sheet.
type PlayerSheet struct {
	PlayerDetail
	FriendID          string
	AccountName       string
	HunterRank        int64
	AchievePoint      int64
	FightPoint        int64
	MaxFightPoint     int64
	TutorialEnd       bool
	SandboxAt         int64
	ReinforceUserID   string
	SummonerSP        int64
	WarehouseStacks   int64 // stacks occupied in item storage (equipped spheres excluded)
	UnitSlotsBase     int64 // base unit slots (400)
	LevelInfo         LevelInfo
	Activity          Activity
	SessionOpen       bool // gumi_live_users.token_hash present
	DeviceKnown       bool // the device row exists
	DeviceLastLoginAt int64
}

// UnitCapacity returns the unit slots (base plus bought).
func (p *PlayerSheet) UnitCapacity() int64 { return p.UnitSlotsBase + p.MaxUnitCount }

// GetPlayerSheet returns a player's sheet; ErrNoPlayer if the player does not exist.
func (s *Service) GetPlayerSheet(ctx context.Context, id string) (sheet *PlayerSheet, err error) {
	detail, err := s.GetPlayer(ctx, id)
	if err != nil {
		return nil, err
	}
	defer db.Recover(&err)
	sheet = &PlayerSheet{PlayerDetail: *detail, UnitSlotsBase: int64(gme.KBaseUnitBoxSlots)}
	rows, err := s.db.Exec(ctx,
		"SELECT COALESCE(u.friend_id, '') AS friend_id, u.hunter_rank, u.achieve_point, u.fight_point,"+
			" u.max_fight_point, u.tutorial_end_flag, u.sandbox_at, u.reinforce_user_id,"+
			" COALESCE(a.username, '') AS account_name, COALESCE(g.token_hash, '') AS token,"+
			" COALESCE(g.id, '') AS device, COALESCE(g.last_login_at, 0) AS last_login,"+
			" COALESCE(m.sp, 0) AS sp"+
			" FROM user_info u LEFT JOIN player_accounts a ON a.user_id = u.id"+
			" LEFT JOIN gumi_live_users g ON g.id = u.gumi_user_id"+
			" LEFT JOIN user_summoner m ON m.user_id = u.id WHERE u.id = $1;", id)
	if err != nil {
		return nil, err
	}
	if rows.Empty() {
		return nil, ErrNoPlayer
	}
	row := rows.At(0)
	sheet.FriendID, sheet.AccountName = row.String("friend_id"), row.String("account_name")
	sheet.HunterRank, sheet.AchievePoint = row.Int64("hunter_rank"), row.Int64("achieve_point")
	sheet.FightPoint, sheet.MaxFightPoint = row.Int64("fight_point"), row.Int64("max_fight_point")
	sheet.TutorialEnd, sheet.SandboxAt = row.Int64("tutorial_end_flag") != 0, row.Int64("sandbox_at")
	sheet.ReinforceUserID, sheet.SummonerSP = row.String("reinforce_user_id"), row.Int64("sp")
	sheet.SessionOpen, sheet.DeviceKnown = row.String("token") != "", row.String("device") != ""
	sheet.DeviceLastLoginAt = row.Int64("last_login")
	stacks, err := s.db.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_warehouse_rows WHERE user_id = $1 AND equip_unit_id = 0 AND item_num > 0;", id)
	if err != nil {
		return nil, err
	}
	sheet.WarehouseStacks = stacks.At(0).Int64("n")
	sheet.LevelInfo = levelInfo(sheet.Level, sheet.Exp, s.Limits())
	if sheet.Activity, err = s.PlayerActivity(ctx, id); err != nil {
		return nil, err
	}
	return sheet, nil
}

// ---- Account: device and transfers ----------------------------------------------------

// Device is a player's device (gumi account). Neither the key nor the token leaves here.
type Device struct {
	ID          string
	Hint        string // device hint (device_hint)
	CreatedAt   int64
	LastLoginAt int64
	UnboundAt   int64
	SessionOpen bool
}

// Transfer is an account transfer that involves the player (account_transfers).
type Transfer struct {
	At       int64
	Via      string
	FromGumi string
	ToGumi   string
	Incoming bool // the player arrived on this device
}

// PlayerDevices returns the player's device (nil if missing) and its transfers, most recent
// first.
func (s *Service) PlayerDevices(ctx context.Context, id string) (dev *Device, transfers []Transfer, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx,
		"SELECT g.id AS id, COALESCE(g.device_hint, '') AS hint, g.created_at, g.last_login_at, g.unbound_at,"+
			" CASE WHEN g.token_hash IS NULL OR g.token_hash = '' THEN 0 ELSE 1 END AS session"+
			" FROM user_info u JOIN gumi_live_users g ON g.id = u.gumi_user_id WHERE u.id = $1;", id)
	if err != nil {
		return nil, nil, err
	}
	if !rows.Empty() {
		r := rows.At(0)
		dev = &Device{ID: r.String("id"), Hint: r.String("hint"), CreatedAt: r.Int64("created_at"),
			LastLoginAt: r.Int64("last_login_at"), UnboundAt: r.Int64("unbound_at"), SessionOpen: r.Int64("session") != 0}
	}
	tr, err := s.db.Exec(ctx,
		"SELECT created_at, via, COALESCE(from_gumi_user_id, '') AS from_gumi, to_gumi_user_id, to_user_id"+
			" FROM account_transfers WHERE from_user_id = $1 OR to_user_id = $1 ORDER BY id DESC LIMIT 50;", id)
	if err != nil {
		return nil, nil, err
	}
	transfers = []Transfer{}
	for _, r := range tr.Rows() {
		transfers = append(transfers, Transfer{At: r.Int64("created_at"), Via: r.String("via"),
			FromGumi: r.String("from_gumi"), ToGumi: r.String("to_gumi_user_id"), Incoming: r.String("to_user_id") == id})
	}
	return dev, transfers, nil
}

// ---- Progression ----------------------------------------------------------------------

// Progress is a player's progression, in figures.
type Progress struct {
	MissionsCleared   int64 // user_campaign_missions in state 2
	MissionClears     int64 // victories, replays included
	LastMissionID     int64
	LastMissionAt     int64
	MissionRuns       int64 // battles started (user_mission_runs)
	FrontierGates     int64
	FHCycles          int64
	FHClears          int64
	FHBest            int64
	Arena             bool
	ArenaRank         int64
	ArenaMaxRank      int64
	ArenaPoints       int64
	ArenaBattles      int64
	ArenaWins         int64
	Colosseum         bool
	ColosseumCBP      int64
	ColosseumTotalCBP int64
	GuildID           int64
	GuildName         string
	GuildRole         int64
	Relations         int64 // friendship links (user_relations), requests included
	RaidRank          int64
	RaidClears        int64
	LevelRaceAt       int64 // arrival at level 999 (race), 0 if none
}

// PlayerProgress returns a player's progression (read-only).
func (s *Service) PlayerProgress(ctx context.Context, id string) (p Progress, err error) {
	defer db.Recover(&err)
	read := func(sql string) db.Result {
		if err != nil {
			return db.Result{}
		}
		var rows db.Result
		rows, err = s.db.Exec(ctx, sql, id)
		return rows
	}
	missions := read("SELECT COUNT(*) AS n, COALESCE(SUM(clear_count), 0) AS clears FROM user_campaign_missions" +
		" WHERE user_id = $1 AND state = 2;")
	last := read("SELECT mission_id, last_cleared_at FROM user_campaign_missions WHERE user_id = $1 AND state = 2" +
		" ORDER BY last_cleared_at DESC, mission_id LIMIT 1;")
	runs := read("SELECT COUNT(*) AS n FROM user_mission_runs WHERE user_id = $1;")
	gates := read("SELECT COUNT(*) AS n FROM user_frontier_gates WHERE user_id = $1;")
	fh := read("SELECT COUNT(DISTINCT cycle) AS cycles, COALESCE(SUM(clears), 0) AS clears," +
		" COALESCE(MAX(best_score), 0) AS best FROM user_frohun_scores WHERE user_id = $1;")
	arena := read("SELECT rank_id, max_rank_id, points, battle_cnt, win_cnt FROM user_arena WHERE user_id = $1;")
	colo := read("SELECT cbp, total_cbp FROM user_colosseum WHERE user_id = $1;")
	guild := read("SELECT m.guild_id, m.member_type, g.name FROM user_guild_members m" +
		" JOIN user_guilds g ON g.guild_id = m.guild_id WHERE m.member_id = $1;")
	relations := read("SELECT COUNT(*) AS n FROM user_relations WHERE user_id = $1;")
	raid := read("SELECT rc FROM raid_user WHERE user_id = $1;")
	raidClears := read("SELECT COUNT(*) AS n FROM raid_clear WHERE user_id = $1;")
	race := read("SELECT reached_at FROM level_race WHERE user_id = $1;")
	if err != nil {
		return p, err
	}
	p.MissionsCleared, p.MissionClears = missions.At(0).Int64("n"), missions.At(0).Int64("clears")
	if !last.Empty() {
		p.LastMissionID, _ = strconv.ParseInt(last.At(0).String("mission_id"), 10, 64)
		p.LastMissionAt = last.At(0).Int64("last_cleared_at")
	}
	p.MissionRuns, p.FrontierGates = runs.At(0).Int64("n"), gates.At(0).Int64("n")
	p.FHCycles, p.FHClears, p.FHBest = fh.At(0).Int64("cycles"), fh.At(0).Int64("clears"), fh.At(0).Int64("best")
	if !arena.Empty() {
		r := arena.At(0)
		p.Arena, p.ArenaRank, p.ArenaMaxRank = true, r.Int64("rank_id"), r.Int64("max_rank_id")
		p.ArenaPoints, p.ArenaBattles, p.ArenaWins = r.Int64("points"), r.Int64("battle_cnt"), r.Int64("win_cnt")
	}
	if !colo.Empty() {
		p.Colosseum, p.ColosseumCBP, p.ColosseumTotalCBP = true, colo.At(0).Int64("cbp"), colo.At(0).Int64("total_cbp")
	}
	if !guild.Empty() {
		p.GuildID, p.GuildRole, p.GuildName = guild.At(0).Int64("guild_id"), guild.At(0).Int64("member_type"), guild.At(0).String("name")
	}
	p.Relations, p.RaidClears = relations.At(0).Int64("n"), raidClears.At(0).Int64("n")
	if !raid.Empty() {
		p.RaidRank = raid.At(0).Int64("rc")
	}
	if !race.Empty() {
		p.LevelRaceAt = race.At(0).Int64("reached_at")
	}
	return p, nil
}

// ---- Units (read-only; editing them belongs to batch W5) --------------------------------

// OwnedUnit is a player's unit.
type OwnedUnit struct {
	UserUnitID int64
	UnitID     int64
	Type       int64
	Level      int64
	Locked     bool
}

// PlayerUnits returns a player's units, by instance id (limit at most, 0: all); total
// counts them all.
func (s *Service) PlayerUnits(ctx context.Context, id string, limit int) (total int, out []OwnedUnit, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx,
		"SELECT user_unit_id, unit_id, unit_type_id, unit_lvl, favorite_flg FROM user_units WHERE user_id = $1"+
			" ORDER BY user_unit_id;", id)
	if err != nil {
		return 0, nil, err
	}
	out = []OwnedUnit{}
	for _, r := range rows.Rows() {
		if limit <= 0 || len(out) < limit {
			out = append(out, OwnedUnit{UserUnitID: r.Int64("user_unit_id"), UnitID: r.Int64("unit_id"),
				Type: r.Int64("unit_type_id"), Level: r.Int64("unit_lvl"), Locked: r.Int64("favorite_flg") != 0})
		}
	}
	return rows.Len(), out, nil
}

// ---- Inventories ----------------------------------------------------------------------

// Stock is a quantity of an item or of a counter by type.
type Stock struct {
	ID    string
	Count int64
	Extra int64 // depending on the list: equipped spheres, cap of a key, slot of a bar…
	Total int64 // items: the total owned (item storage, equipped spheres, bars, raid)
}

// Inventory is what a player owns, units excluded.
type Inventory struct {
	Items      []Stock // user_items (aggregated quantity, equipped spheres excluded); Extra: equipped
	Equipped   []Stock // equipped spheres (item storage rows attached to a unit), per item
	Stacks     int64   // stacks occupied in item storage
	Bar        []Stock // battle item bar (user_equip_items); Extra: slot
	BonusBar   []Stock // bonus bar (user_equip_bonus_items)
	RaidBar    []Stock // raid bar (raid_equip_items)
	Campaign   string  // Grand Quest in progress: items taken along (eqp_items), "" if none
	Keys       []Stock // dungeon keys; Extra: cap (possession_limit), 0 unknown
	Medals     []Stock
	Tokens     []Stock
	TicketsV2  []Stock
	Selectors  []Stock
	Arms       []Stock // Summoner arms; Count: level
	SummonerSP int64
}

func stocks(rows db.Result, id, count, extra string) []Stock {
	out := []Stock{}
	for _, r := range rows.Rows() {
		st := Stock{ID: r.String(id), Count: r.Int64(count)}
		if extra != "" {
			st.Extra = r.Int64(extra)
		}
		out = append(out, st)
	}
	return out
}

// PlayerInventory returns a player's inventory (direct read of the tables).
func (s *Service) PlayerInventory(ctx context.Context, id string) (inv Inventory, err error) {
	defer db.Recover(&err)
	read := func(sql string) db.Result {
		if err != nil {
			return db.Result{}
		}
		var rows db.Result
		rows, err = s.db.Exec(ctx, sql, id)
		return rows
	}
	items := read("SELECT item_id, item_num FROM user_items WHERE user_id = $1 ORDER BY item_id;")
	equipped := read("SELECT item_id, COUNT(*) AS n FROM user_warehouse_rows WHERE user_id = $1 AND equip_unit_id > 0" +
		" GROUP BY item_id ORDER BY item_id;")
	stacks := read("SELECT COUNT(*) AS n FROM user_warehouse_rows WHERE user_id = $1 AND equip_unit_id = 0 AND item_num > 0;")
	bar := read("SELECT item_id, item_num, disp_order FROM user_equip_items WHERE user_id = $1 ORDER BY disp_order;")
	bonus := read("SELECT item_id, item_num, disp_order FROM user_equip_bonus_items WHERE user_id = $1 ORDER BY disp_order;")
	raid := read("SELECT item_id, item_num, disp_order FROM raid_equip_items WHERE user_id = $1 ORDER BY kind, disp_order;")
	camp := read("SELECT eqp_items, run_open FROM user_campaign_state WHERE user_id = $1;")
	keys := read("SELECT dungeon_key_id, possession FROM user_dungeon_keys WHERE user_id = $1 ORDER BY dungeon_key_id;")
	medals := read("SELECT medal_id, possession FROM user_brave_medals WHERE user_id = $1 ORDER BY medal_id;")
	tokens := read("SELECT token_id, count FROM user_event_tokens WHERE user_id = $1 ORDER BY token_id;")
	tickets := read("SELECT ticket_id, count FROM user_summon_tickets_v2 WHERE user_id = $1 ORDER BY ticket_id;")
	selectors := read("SELECT ticket_id, count FROM user_selector_tickets WHERE user_id = $1 ORDER BY ticket_id;")
	arms := read("SELECT summoner_arm_id, level FROM user_summoner_arms WHERE user_id = $1 ORDER BY summoner_arm_id;")
	sp := read("SELECT sp FROM user_summoner WHERE user_id = $1;")
	if err != nil {
		return inv, err
	}
	inv.Items = stocks(items, "item_id", "item_num", "")
	inv.Equipped = stocks(equipped, "item_id", "n", "")
	worn := map[string]int64{}
	for _, e := range inv.Equipped {
		worn[e.ID] = e.Count
	}
	inv.Stacks = stacks.At(0).Int64("n")
	inv.Bar = stocks(bar, "item_id", "item_num", "disp_order")
	inv.BonusBar = stocks(bonus, "item_id", "item_num", "disp_order")
	inv.RaidBar = stocks(raid, "item_id", "item_num", "disp_order")
	// The total owned: item storage, plus what is outside user_items (equipped spheres,
	// battle bars, raid bar); an item that is only in a bar has its row.
	held := map[string]int{}
	for i := range inv.Items {
		inv.Items[i].Extra = worn[inv.Items[i].ID]
		inv.Items[i].Total = inv.Items[i].Count + inv.Items[i].Extra
		held[inv.Items[i].ID] = i
	}
	add := func(id string, n int64) {
		i, ok := held[id]
		if !ok {
			held[id] = len(inv.Items)
			inv.Items = append(inv.Items, Stock{ID: id})
			i = len(inv.Items) - 1
		}
		inv.Items[i].Total += n
	}
	for _, e := range inv.Equipped {
		if _, ok := held[e.ID]; !ok {
			add(e.ID, e.Count)
			inv.Items[held[e.ID]].Extra = e.Count
		}
	}
	for _, list := range [][]Stock{inv.Bar, inv.BonusBar, inv.RaidBar} {
		for _, st := range list {
			add(st.ID, st.Count)
		}
	}
	if !camp.Empty() && camp.At(0).Int64("run_open") != 0 {
		inv.Campaign = camp.At(0).String("eqp_items")
	}
	inv.Keys = stocks(keys, "dungeon_key_id", "possession", "")
	for i := range inv.Keys {
		if k, ok := DungeonKey(inv.Keys[i].ID); ok {
			inv.Keys[i].Extra = int64(int32(k.PossessionLimit))
		}
	}
	inv.Medals = stocks(medals, "medal_id", "possession", "")
	inv.Tokens = stocks(tokens, "token_id", "count", "")
	inv.TicketsV2 = stocks(tickets, "ticket_id", "count", "")
	inv.Selectors = stocks(selectors, "ticket_id", "count", "")
	inv.Arms = stocks(arms, "summoner_arm_id", "level", "")
	if !sp.Empty() {
		inv.SummonerSP = sp.At(0).Int64("sp")
	}
	return inv, nil
}

// DungeonKey returns a DungeonKeyMst key by its id.
func DungeonKey(id string) (packets.DungeonKeyMst, bool) {
	c := cache.Instance()
	if c == nil {
		return packets.DungeonKeyMst{}, false
	}
	keys := c.DungeonKeyMst()
	i := slices.IndexFunc(keys, func(k packets.DungeonKeyMst) bool { return strconv.Itoa(int(int32(k.ID))) == id })
	if i < 0 {
		return packets.DungeonKeyMst{}, false
	}
	return keys[i], true
}

// Medal returns a MedalMst medal by its id.
func Medal(id string) (packets.MedalMst, bool) {
	c := cache.Instance()
	if c == nil {
		return packets.MedalMst{}, false
	}
	medals := c.MedalMst()
	i := slices.IndexFunc(medals, func(m packets.MedalMst) bool { return strconv.Itoa(int(int32(m.MedalID))) == id })
	if i < 0 {
		return packets.MedalMst{}, false
	}
	return medals[i], true
}

// ---- Audit log ------------------------------------------------------------------------

// PlayerAuditLog returns the latest audit entries that target this player, most recent
// first.
func (s *Service) PlayerAuditLog(ctx context.Context, id string, limit int) ([]audit.Record, error) {
	return audit.List(ctx, s.db, audit.Filter{TargetKind: "player", TargetID: id, Limit: limit})
}
