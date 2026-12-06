package guildraid

// Guild raid data: <balance_root>/server/guild_raid.json, read once at startup (LoadContent).
// Made by scripts/raids/content.py from the wiki survey and the ids of the game dictionary;
// the invented numbers are marked in it. Without this file (or if it is rejected), the
// research center stays empty as it is today.
// docs/guild-raids.md § 6.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/storage"
)

// Research types (field h6UL9A1B of requests and responses).
const (
	KindGuildSkill     = "GUILD_SKILL"     // guild skills (members)
	KindActiveSkill    = "ACTIVE_SKILL"    // guardian skills ("coming soon" in the client)
	KindGuardianSummon = "GUARDIAN_SUMMON" // guardian summon
)

// ContentPath is the path of the file under the overlay root.
const ContentPath = "server/guild_raid.json"

const maxContentSize = 4 << 20

// Window is the donation window of a research type (GuildContributionRestrictionMst): zel and
// karma a player can donate (AMOUNTS: GuildResearchDetailScene::touchBegan rejects if
// donated + ZelPerCont > ZelLimit), reset every Hours hours from StartHour (server time, TZ),
// or for GemCost gems.
type Window struct {
	Kind         string `json:"kind"`
	StartHour    int32  `json:"start_hour"`
	Hours        int32  `json:"hours"`
	ZelLimit     int32  `json:"zel_limit"`
	KarmaLimit   int32  `json:"karma_limit"`
	GemCost      int32  `json:"gem_cost"`
	ZelPerCont   int32  `json:"zel_per_cont"`
	KarmaPerCont int32  `json:"karma_per_cont"`
	GemPerCont   int32  `json:"gem_per_cont"`
}

// Rates is GuildRatesMst: conversion of donations into contribution points and tokens, cost
// of a guardian summon, number of guardians of a guild.
type Rates struct {
	ZelPerCP          int32 `json:"zel_per_cp"`
	KarmaPerCP        int32 `json:"karma_per_cp"`
	CPPerToken        int32 `json:"cp_per_token"`
	GemPerCP          int32 `json:"gem_per_cp"`
	GuardianSummonZel int64 `json:"guardian_summon_zel"`
	GuardianSummonKar int64 `json:"guardian_summon_karma"`
	BaseGuardianLimit int32 `json:"base_guardian_limit"`
}

// Bonus holds the bonus offers of a donation (GuildUserContributionBonusInfo): golden xN button
// on the resource, or xGemMultiplier for one gem.
type Bonus struct {
	ChancePercent    int32   `json:"chance_percent"`
	Multipliers      []int32 `json:"multipliers"`
	GemChancePercent int32   `json:"gem_chance_percent"`
	GemMultiplier    int32   `json:"gem_multiplier"`
}

// MemberSkill is one level of a guild skill (GuildMemberSkillMst).
type MemberSkill struct {
	ID           int32  `json:"id"`
	Level        int32  `json:"level"`
	GuildLevel   int32  `json:"guild_level"`
	Zel          int64  `json:"zel"`
	Karma        int64  `json:"karma"`
	Gems         int32  `json:"gems"`
	ProcessID    int32  `json:"process_id"`
	ProcessParam string `json:"process_param"`
}

// Research is the research center.
type Research struct {
	Windows           []Window      `json:"windows"`
	Rates             Rates         `json:"rates"`
	Bonus             Bonus         `json:"bonus"`
	MemberSkills      []MemberSkill `json:"member_skills"`
	StartingGuardians []int32       `json:"starting_guardians"`
}

// GuardianGroup is GuildGuardianGroupMst.
type GuardianGroup struct {
	ID         int32 `json:"id"`
	FusionType int32 `json:"fusion_type"`
	MaxLevel   int32 `json:"max_level"`
}

// GroupLevel is GuildGuardianGroupLevelMst.
type GroupLevel struct {
	Group      int32 `json:"group"`
	Level      int32 `json:"level"`
	Exp        int64 `json:"exp"`
	GuildLevel int32 `json:"guild_level"`
}

// Stat holds the stats of a guardian's main part at a level (server side:
// GuildGuardianPartInfo of a guild guardian).
type Stat struct {
	Group int32 `json:"group"`
	Level int32 `json:"level"`
	HP    int64 `json:"hp"`
	Atk   int64 `json:"atk"`
	Def   int64 `json:"def"`
	Rec   int64 `json:"rec"`
}

// Part is GuildGuardianPartMst, one part of a guardian.
type Part struct {
	ID             int32  `json:"id"`
	Group          int32  `json:"group"`
	Main           bool   `json:"main"`
	Rare           int32  `json:"rare"`
	Sex            int32  `json:"sex"`
	Series         int32  `json:"series"`
	Tribe          int32  `json:"tribe"`
	Kind           int32  `json:"kind"`
	Element        int32  `json:"element"`
	ImgAnime       string `json:"img_anime"`
	ImgCgg         string `json:"img_cgg"`
	ImgCgs         string `json:"img_cgs"`
	ImgCgsAtk      string `json:"img_cgs_atk"`
	ImgScale       string `json:"img_scale"`
	EffectFrame    string `json:"effect_frame"`
	DamageFrame    string `json:"damage_frame"`
	MoveSpeed      int32  `json:"move_speed"`
	AttackMoveType int32  `json:"attack_move_type"`
	BackMoveType   int32  `json:"back_move_type"`
	SkillMoveType  int32  `json:"skill_move_type"`
	MoveOffset     string `json:"move_offset"`
	AiID           string `json:"ai_id"`
	DispOrder      int32  `json:"disp_order"`
	DetailImgPos   string `json:"detail_img_pos"`
	HpDispPos      string `json:"hp_disp_pos"`
	CursorDispPos  string `json:"cursor_disp_pos"`
	Position       string `json:"position"`
	AdjustExp      int32  `json:"adjust_exp"`
	PassiveSkills  string `json:"passive_skills"`
	TargetArea     string `json:"target_area"`
	ZOrder         int32  `json:"z_order"`
	MaxActCount    int32  `json:"max_act_count"`
	MinActCount    int32  `json:"min_act_count"`
	ActRate        string `json:"act_rate"`
	ResistGroup    int32  `json:"resist_group"`
	DropCheckCount int32  `json:"drop_check_count"`
	// Skill slots "slot:power" (L, M, H), separated by commas
	// (GuildGuardianPartInfo::getBaseSlotPowerType, 0x1c8d7dc).
	SkillSlots string `json:"skill_slots"`
}

// PartLevel is GuildGuardianPartLevelMst, the resistances of a resistance group.
type PartLevel struct {
	ID              int32  `json:"id"`
	ResistGroup     int32  `json:"resist_group"`
	Level           int32  `json:"level"`
	BadStateResists string `json:"bad_state_resists"`
	DebuffResist    string `json:"debuff_resist"`
	DamageResist    string `json:"damage_resist"`
}

// Passive is GuildGuardianPassiveSkillMst.
type Passive struct {
	ID           int32  `json:"id"`
	Group        int32  `json:"group"`
	Level        int32  `json:"level"`
	ProcessID    string `json:"process_id"`
	ProcessParam string `json:"process_param"`
}

// SkillGroup is GuildGuardianSkillGroupMst (power LOW, MEDIUM, HIGH).
type SkillGroup struct {
	ID      int32  `json:"id"`
	Power   string `json:"power"`
	Params  string `json:"params"`
	AiGroup int32  `json:"ai_group"`
}

// DefaultPartSkills returns the skills of a guardian part that the player has not chosen, in
// the format the client reads (6c3vHQJY, BattleUnit::setGuildGuardianUnitSkill, 0x112116c:
// "slot:power:level:group", separated by commas; without four fields, it crashes): for each
// slot of skill_slots ("1:L,2:M,3:H"), the first skill group of that power, at level 1. A slot
// without a group is omitted.
func (c *Content) DefaultPartSkills(slots string) string {
	power := map[string]string{"L": "LOW", "M": "MEDIUM", "H": "HIGH"}
	var out []string
	for _, slot := range strings.Split(slots, ",") {
		num, p, ok := strings.Cut(strings.TrimSpace(slot), ":")
		if !ok {
			continue
		}
		for _, g := range c.Guardians.SkillGroups {
			if g.Power == power[p] {
				out = append(out, fmt.Sprintf("%s:%s:1:%d", num, p, g.ID))
				break
			}
		}
	}
	return strings.Join(out, ",")
}

// SkillGroupLevel is GuildGuardianSkillGroupLevelMst, the cost of a skill level.
type SkillGroupLevel struct {
	ID         int32 `json:"id"`
	Group      int32 `json:"group"`
	Level      int32 `json:"level"`
	Zel        int64 `json:"zel"`
	Karma      int64 `json:"karma"`
	GuildLevel int32 `json:"guild_level"`
}

// Skill is GuildGuardianSkillMst.
type Skill struct {
	ID            int32  `json:"id"`
	Group         int32  `json:"group"`
	ProcessType   int32  `json:"process_type"`
	TargetType    int32  `json:"target_type"`
	TargetArea    string `json:"target_area"`
	MoveMotion    int32  `json:"move_motion"`
	AtkMotion     int32  `json:"atk_motion"`
	NameDispFrame int32  `json:"name_disp_frame"`
	EffectFrame   string `json:"effect_frame"`
	DamageFrame   string `json:"damage_frame"`
	StartFrame    int32  `json:"start_frame"`
	Wait          int32  `json:"wait"`
	Element       int32  `json:"element"`
}

// SkillLevel is GuildGuardianSkillLevelMst.
type SkillLevel struct {
	ID     int32  `json:"id"`
	Skill  int32  `json:"skill"`
	Level  int32  `json:"level"`
	Params string `json:"params"`
}

// SkillAI is GuildGuardianSkillAIMst.
type SkillAI struct {
	ID         int32  `json:"id"`
	AiGroup    int32  `json:"ai_group"`
	Priority   int32  `json:"priority"`
	Target     string `json:"target"`
	SearchTerm string `json:"search_term"`
	ActionID   int32  `json:"action_id"`
	Percent    int32  `json:"percent"`
}

// Guardians holds the guardian tables.
type Guardians struct {
	Groups           []GuardianGroup   `json:"groups"`
	GroupLevels      []GroupLevel      `json:"group_levels"`
	Parts            []Part            `json:"parts"`
	PartLevels       []PartLevel       `json:"part_levels"`
	Stats            []Stat            `json:"stats"`
	Passives         []Passive         `json:"passives"`
	SkillGroups      []SkillGroup      `json:"skill_groups"`
	SkillGroupLevels []SkillGroupLevel `json:"skill_group_levels"`
	Skills           []Skill           `json:"skills"`
	SkillLevels      []SkillLevel      `json:"skill_levels"`
	SkillAI          []SkillAI         `json:"skill_ai"`
}

// Difficulty is GuildRaidDifficultyMst, a room difficulty (dictionary names:
// MST_GR_DIFFICULTY_<id>_NAME, Open, Hard, Extreme): squad cost, modifiers of the outpost
// guardians and of the boss (decimal numbers, as text).
type Difficulty struct {
	ID         int32  `json:"id"`
	SquadCost  int32  `json:"squad_cost"`
	OutpostHP  string `json:"outpost_hp"`
	OutpostAtk string `json:"outpost_atk"`
	OutpostDef string `json:"outpost_def"`
	OutpostRec string `json:"outpost_rec"`
	BossHP     string `json:"boss_hp"`
	BossAtk    string `json:"boss_atk"`
	BossDef    string `json:"boss_def"`
	BossRec    string `json:"boss_rec"`
	// BCP is the battle point multiplier of the difficulty ("": 1).
	BCP string `json:"bcp"`
}

// BCPMultiplier returns the battle point multiplier of a difficulty (1 without a setting).
func (c *Content) BCPMultiplier(difficulty int32) float64 {
	if c != nil {
		for _, d := range c.Raid.Difficulties {
			if d.ID == difficulty && d.BCP != "" {
				if f, err := strconv.ParseFloat(d.BCP, 64); err == nil && f > 0 {
					return f
				}
			}
		}
	}
	return 1
}

// Raid holds the guild battle tables (batch R4; map, buffs and chests in batches R6 to R8).
type Raid struct {
	Difficulties []Difficulty `json:"difficulties"`
	// GuildDefineMst: players per room and rooms of a guild per match (0: 20 and 3).
	MaxPlayersInRoom int32    `json:"max_players_in_room"`
	MaxRoomsInMatch  int32    `json:"max_rooms_in_match"`
	Maps             []Map    `json:"maps"`
	Actions          []Action `json:"actions"`
	// The monsters of neutral outposts: one archive mission per difficulty.
	OutpostMissions []OutpostMission `json:"outpost_missions"`
	// The objectives ("Objective"): player and team quests.
	Quests []Quest `json:"quests"`
	// The outpost bonuses (fGhi37w9), one per outpost in order A to E.
	OutpostBuffs []OutpostBuff `json:"outpost_buffs"`
	// The end-of-round rewards (the "chests"), by guild rank.
	RoundRewards []RoundReward `json:"round_rewards"`
}

// RoundReward is the end-of-round reward of the participants of a guild ranked MaxRank or
// better (the first tier that fits). The 2.19.6 client never reads its chest tables (6D38bDae,
// K39BaO3e, gl7aQbv8, j38a79px): the server delivers through the Presents box and lights the
// "!" badge (3Bzw3aeq). Specification: shared notes, raids-guilde-r11-spec.md § B.
type RoundReward struct {
	MaxRank int32 `json:"max_rank"`
	Zel     int64 `json:"zel"`
	Karma   int64 `json:"karma"`
	Gems    int64 `json:"gems"`
}

// RewardFor returns the reward of a rank (0: no BCP, nothing).
func (c *Content) RewardFor(rank int32) (RoundReward, bool) {
	if c == nil || rank <= 0 {
		return RoundReward{}, false
	}
	for _, r := range c.Raid.RoundRewards {
		if rank <= r.MaxRank {
			return r, true
		}
	}
	return RoundReward{}, false
}

// OutpostBuff is GuildRaidOutpostBuffMst, the bonus of an outpost. The client applies it itself
// according to the outpost's owner (drawBuffIcons: pos if it belongs to the player's room, neg
// if it belongs to the rival, default if it is neutral): PLAYER to the squad in all battles of
// the raid, GUARDIAN to the passives of the guardian fought. Processes and parameters: those of
// leader skills (1: "atk,def,rec,crit,hp" in %). Icons: "p1@p2@p3", always three parts (cells
// of battle/battle_buff_icon.png for pos, neg and default). Texts: "<id>_1" and "<id>_2" from
// the dictionary (20101 to 20118). Specification: shared notes, raids-guilde-r11-spec.md § A.
type OutpostBuff struct {
	ID             int32  `json:"id"`
	Kind           string `json:"kind"` // GUARDIAN or PLAYER
	PosProcess     string `json:"pos_process"`
	PosParam       string `json:"pos_param"`
	NegProcess     string `json:"neg_process"`
	NegParam       string `json:"neg_param"`
	DefaultProcess string `json:"default_process"`
	DefaultParam   string `json:"default_param"`
	Icons          string `json:"icons"`
}

// Quest is an objective (GuildQuestMst, PjfsG32). Team: objective of the room (ldHdS87),
// otherwise of the player (Nds65hg). Metric: what is counted during the round (player) or the
// match (room): victories (battles won), outposts (outposts captured), boss (bosses defeated),
// bcp.
type Quest struct {
	ID          int32         `json:"id"`
	Team        bool          `json:"team"`
	Metric      string        `json:"metric"`
	Target      int64         `json:"target"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Rewards     []QuestReward `json:"rewards"`
}

// QuestReward is an objective reward (GuildRewardQuestMst, LH8Hss0): Type 8 gems, 8003 BCP
// (the two the server knows how to give).
type QuestReward struct {
	Type   int32 `json:"type"`
	Amount int64 `json:"amount"`
}

// Objective reward types.
const (
	QuestRewardGems = 8
	QuestRewardBCP  = 8003
)

// Objective metrics.
const (
	QuestVictories = "victories"
	QuestOutposts  = "outposts"
	QuestBoss      = "boss"
	QuestBCP       = "bcp"
)

// QuestOf returns the objective id.
func (c *Content) QuestOf(id int32) (Quest, bool) {
	if c != nil {
		for _, q := range c.Raid.Quests {
			if q.ID == id {
				return q, true
			}
		}
	}
	return Quest{}, false
}

// OutpostMission is the mission (archive/mission.json) whose battle tables fill the neutral
// outposts of a difficulty. The client does not look for a guardian on a neutral outpost
// (GuildRaidFieldScene::touchPointBtn: room < 1) and then does not rebuild the battle tables:
// it takes those of the response at the start of the battle (without them, those of the
// previous battle).
type OutpostMission struct {
	Difficulty int32  `json:"difficulty"`
	Mission    uint32 `json:"mission"`
}

// OutpostMissionFor returns the mission of a neutral outpost, drawn among those of the
// difficulty (draw: the room, the hour and the point; maintainer decision of 2026-11-23).
func (c *Content) OutpostMissionFor(difficulty int32, draw uint64) (uint32, bool) {
	var list []uint32
	if c != nil {
		for _, o := range c.Raid.OutpostMissions {
			if o.Difficulty == difficulty {
				list = append(list, o.Mission)
			}
		}
	}
	if len(list) == 0 {
		return 0, false
	}
	return list[draw%uint64(len(list))], true
}

// Action is GuildRaidActionMst, the AP cost of an action for a difficulty. The client looks it
// up by its exact name (GuildRaidActionMstList::getActionByDifficultyID, 0x1d02274): MOVE,
// FAST MOVE (teleport), RECOVER (rest) or BATTLE; without it, it refuses to walk ("Out of
// AP").
type Action struct {
	ID         int32  `json:"id"`
	Difficulty int32  `json:"difficulty"`
	Name       string `json:"name"`
	Cost       int32  `json:"cost"`
}

// Action names (AP_USE_TYPE 0 to 3 of the client).
const (
	ActionMove     = "MOVE"
	ActionFastMove = "FAST MOVE"
	ActionRecover  = "RECOVER"
	ActionBattle   = "BATTLE"
)

// ActionCost returns the AP cost of an action for a difficulty; def if the data has no action.
func (c *Content) ActionCost(difficulty int32, name string, def int32) int32 {
	if c != nil {
		for _, a := range c.Raid.Actions {
			if a.Difficulty == difficulty && a.Name == name {
				return a.Cost
			}
		}
	}
	return def
}

// Map is a map (GuildRaidMapMst): its tiles ("image:x:y", separated by commas; x and y in
// pixels, the client divides them by two), the whole rectangle and the view area ("x:y", like
// raid_map_mst, in pixels of the assembled tiles: the client also divides them by two and
// bounds its camera to it, cameraPosSet), its points and its routes.
type Map struct {
	ID           int32   `json:"id"`
	Name         string  `json:"name"`
	Images       string  `json:"images"`
	WholeStart   string  `json:"whole_start"`
	WholeEnd     string  `json:"whole_end"`
	DisplayStart string  `json:"display_start"`
	DisplayEnd   string  `json:"display_end"`
	Points       []Point `json:"points"`
	Routes       []Route `json:"routes"`
}

// Point is GuildRaidMapPointMst; Type: CAMP (start, GuildMapPointMst::isCamp), TELEPORT
// (portal, isTeleport) or NORMAL.
type Point struct {
	ID        int32  `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	X         int32  `json:"x"`
	Y         int32  `json:"y"`
	BattleImg string `json:"battle_img"`
	// BattleEffect holds the background effects ("layer:group,…", like missions), 6Bd1nc83.
	BattleEffect string `json:"battle_effect"`
	BattleBgm    string `json:"battle_bgm"`
	BossBgm      string `json:"boss_bgm"`
}

// Route is GuildRaidMapRouteMst, from From to To, in both directions or not; Teleport: a jump
// between portals.
type Route struct {
	ID       int32 `json:"id"`
	From     int32 `json:"from"`
	To       int32 `json:"to"`
	TwoWay   bool  `json:"two_way"`
	Teleport bool  `json:"teleport"`
}

// MapOf returns the map id.
func (c *Content) MapOf(id int32) (Map, bool) {
	for _, m := range c.Raid.Maps {
		if m.ID == id {
			return m, true
		}
	}
	return Map{}, false
}

// Content is the whole file.
type Content struct {
	Format    int       `json:"format"`
	Research  Research  `json:"research"`
	Guardians Guardians `json:"guardians"`
	Raid      Raid      `json:"raid"`
}

// Window returns the window of this research type.
func (c *Content) Window(kind string) (Window, bool) {
	for _, w := range c.Research.Windows {
		if w.Kind == kind {
			return w, true
		}
	}
	return Window{}, false
}

// MemberSkillAt returns level lv of guild skill id (its cost and its effect).
func (c *Content) MemberSkillAt(id, lv int32) (MemberSkill, bool) {
	for _, s := range c.Research.MemberSkills {
		if s.ID == id && s.Level == lv {
			return s, true
		}
	}
	return MemberSkill{}, false
}

// MemberSkillMax returns the highest level of guild skill id.
func (c *Content) MemberSkillMax(id int32) int32 {
	var m int32
	for _, s := range c.Research.MemberSkills {
		if s.ID == id && s.Level > m {
			m = s.Level
		}
	}
	return m
}

// MemberSkillIDs returns the guild skills, in file order.
func (c *Content) MemberSkillIDs() []int32 {
	var out []int32
	seen := map[int32]bool{}
	for _, s := range c.Research.MemberSkills {
		if !seen[s.ID] {
			seen[s.ID] = true
			out = append(out, s.ID)
		}
	}
	return out
}

// Group returns the guardian group id.
func (c *Content) Group(id int32) (GuardianGroup, bool) {
	for _, g := range c.Guardians.Groups {
		if g.ID == id {
			return g, true
		}
	}
	return GuardianGroup{}, false
}

// StatAt returns the stats of the group at level lv.
func (c *Content) StatAt(group, lv int32) (Stat, bool) {
	for _, s := range c.Guardians.Stats {
		if s.Group == group && s.Level == lv {
			return s, true
		}
	}
	return Stat{}, false
}

// PartsOf returns the parts of the group.
func (c *Content) PartsOf(group int32) []Part {
	var out []Part
	for _, p := range c.Guardians.Parts {
		if p.Group == group {
			out = append(out, p)
		}
	}
	return out
}

// ParseContent reads and validates the file: format 1, known keys only, references kept.
func ParseContent(b []byte) (*Content, error) {
	if len(b) > maxContentSize {
		return nil, fmt.Errorf("file larger than %d bytes", maxContentSize)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var c Content
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	if c.Format != 1 {
		return nil, errors.New(`"format" must be 1`)
	}
	return &c, c.validate()
}

func (c *Content) validate() error {
	for _, k := range []string{KindGuildSkill, KindActiveSkill, KindGuardianSummon} {
		w, ok := c.Window(k)
		if !ok {
			return fmt.Errorf("research.windows: no window for %s", k)
		}
		if w.Hours <= 0 || 24%w.Hours != 0 || w.StartHour < 0 || w.StartHour >= 24 {
			return fmt.Errorf("research.windows %s: hours must divide 24 and start_hour be 0..23", k)
		}
		if w.ZelPerCont <= 0 || w.KarmaPerCont <= 0 || w.GemPerCont <= 0 || w.GemCost < 0 ||
			w.ZelLimit < w.ZelPerCont || w.KarmaLimit < w.KarmaPerCont {
			return fmt.Errorf("research.windows %s: amounts must be positive and each limit at least one contribution", k)
		}
	}
	r := c.Research.Rates
	if r.ZelPerCP <= 0 || r.KarmaPerCP <= 0 || r.CPPerToken <= 0 || r.GemPerCP <= 0 ||
		r.GuardianSummonZel <= 0 || r.GuardianSummonKar <= 0 || r.BaseGuardianLimit <= 0 {
		return errors.New("research.rates: every rate must be positive")
	}
	b := c.Research.Bonus
	if b.ChancePercent < 0 || b.ChancePercent > 100 || b.GemChancePercent < 0 || b.GemChancePercent > 100 {
		return errors.New("research.bonus: chances are percentages")
	}
	for _, m := range b.Multipliers {
		if m < 2 {
			return errors.New("research.bonus.multipliers: each multiplier must be 2 or more")
		}
	}
	if b.GemChancePercent > 0 && b.GemMultiplier < 2 {
		return errors.New("research.bonus.gem_multiplier must be 2 or more")
	}
	// The row of level L: what level L costs (and its effect); levels 1, 2… without gaps.
	levels := map[int32]int32{}
	for _, s := range c.Research.MemberSkills {
		if s.ID <= 0 || s.Level != levels[s.ID]+1 {
			return fmt.Errorf("research.member_skills: skill %d level %d out of order (levels start at 1, one row each)", s.ID, s.Level)
		}
		levels[s.ID] = s.Level
		if s.Zel < 0 || s.Karma < 0 || s.Gems < 0 || s.Zel+s.Karma == 0 {
			return fmt.Errorf("research.member_skills: skill %d level %d costs nothing", s.ID, s.Level)
		}
	}
	groups := map[int32]GuardianGroup{}
	for _, g := range c.Guardians.Groups {
		if _, dup := groups[g.ID]; dup || g.ID <= 0 || g.MaxLevel <= 0 {
			return fmt.Errorf("guardians.groups: group %d duplicated or without max_level", g.ID)
		}
		groups[g.ID] = g
	}
	for _, g := range c.Guardians.Groups {
		for lv := int32(1); lv <= g.MaxLevel; lv++ {
			if _, ok := c.StatAt(g.ID, lv); !ok {
				return fmt.Errorf("guardians.stats: group %d has no level %d", g.ID, lv)
			}
		}
		main := 0
		for _, p := range c.PartsOf(g.ID) {
			if p.Main {
				main++
			}
		}
		if main != 1 {
			return fmt.Errorf("guardians.parts: group %d needs exactly one main part", g.ID)
		}
	}
	// For each part of a guardian in battle, the client looks up its level row by
	// (resistance group, level) and each of its passives by (passive group, level)
	// (GuildUtils::createMonsterMstForBattleGuardian): a missing row makes it crash.
	partLevels, passives := map[[2]int32]bool{}, map[[2]int32]bool{}
	for _, x := range c.Guardians.PartLevels {
		// Six status ailment resistances, read by index without a guard (BattleUnit::
		// judgeBadCondition); the two other lists must not be empty (strtok).
		if f := strings.Split(x.BadStateResists, ":"); len(f) != 6 || x.DebuffResist == "" || x.DamageResist == "" {
			return fmt.Errorf("guardians.part_levels: resist group %d level %d needs bad_state_resists a:b:c:d:e:f, debuff_resist and damage_resist",
				x.ResistGroup, x.Level)
		}
		partLevels[[2]int32{x.ResistGroup, x.Level}] = true
	}
	for _, x := range c.Guardians.Passives {
		// The client splits processes and parameters at "@" without a guard
		// (CommonUtils::parseList, strtok): if empty, the battle crashes
		// (MonsterUnit::setPassiveList).
		if strings.Trim(x.ProcessID, "@ ") == "" || strings.Trim(x.ProcessParam, "@ ") == "" {
			return fmt.Errorf("guardians.passives: passive group %d level %d needs process_id and process_param", x.Group, x.Level)
		}
		passives[[2]int32{x.Group, x.Level}] = true
	}
	for _, p := range c.Guardians.Parts {
		g, ok := groups[p.Group]
		if !ok {
			return fmt.Errorf("guardians.parts: part %d names unknown group %d", p.ID, p.Group)
		}
		// position "x:y": the client reads two values without a guard
		// (MonsterParty::entryMonsters).
		if x, y, ok := strings.Cut(p.Position, ":"); !ok || !isNumber(x) || !isNumber(y) {
			return fmt.Errorf("guardians.parts: part %d needs position x:y, not %q", p.ID, p.Position)
		}
		for lv := int32(1); lv <= g.MaxLevel; lv++ {
			if !partLevels[[2]int32{p.ResistGroup, lv}] {
				return fmt.Errorf("guardians.part_levels: resist group %d (part %d) has no level %d", p.ResistGroup, p.ID, lv)
			}
			for _, f := range strings.Split(p.PassiveSkills, ",") {
				if f = strings.TrimSpace(f); f == "" {
					continue
				}
				id, err := strconv.ParseInt(f, 10, 32)
				if err != nil || !passives[[2]int32{int32(id), lv}] {
					return fmt.Errorf("guardians.passives: passive group %s (part %d) has no level %d", f, p.ID, lv)
				}
			}
		}
	}
	// params of a skill group: "skill:display name" separated by "@". The client also reads the
	// images (frames) of a skill and the parameters of its levels without a guard.
	skills := map[int32]bool{}
	for _, x := range c.Guardians.Skills {
		if x.EffectFrame == "" || x.DamageFrame == "" {
			return fmt.Errorf("guardians.skills: skill %d needs effect_frame and damage_frame", x.ID)
		}
		skills[x.ID] = true
	}
	for _, x := range c.Guardians.SkillLevels {
		if strings.TrimSpace(x.Params) == "" {
			return fmt.Errorf("guardians.skill_levels: skill %d level %d needs params", x.Skill, x.Level)
		}
	}
	for _, g := range c.Guardians.SkillGroups {
		for _, e := range strings.Split(g.Params, "@") {
			id, _, _ := strings.Cut(e, ":")
			n, err := strconv.ParseInt(id, 10, 32)
			if err != nil || !skills[int32(n)] {
				return fmt.Errorf("guardians.skill_groups: group %d: params %q need skill:flag entries naming known skills", g.ID, g.Params)
			}
		}
	}
	for _, id := range c.Research.StartingGuardians {
		if _, ok := groups[id]; !ok {
			return fmt.Errorf("research.starting_guardians: unknown group %d", id)
		}
	}
	if int32(len(c.Research.StartingGuardians)) > r.BaseGuardianLimit {
		return errors.New("research.starting_guardians: more than base_guardian_limit")
	}
	for _, m := range c.Raid.Maps {
		pts := map[int32]bool{}
		for _, p := range m.Points {
			if p.ID <= 0 || pts[p.ID] {
				return fmt.Errorf("raid.maps %d: point %d duplicated or invalid", m.ID, p.ID)
			}
			pts[p.ID] = true
		}
		for _, r := range m.Routes {
			if !pts[r.From] || !pts[r.To] || r.From == r.To {
				return fmt.Errorf("raid.maps %d: route %d joins unknown points", m.ID, r.ID)
			}
		}
	}
	seen := map[int32]bool{}
	for _, d := range c.Raid.Difficulties {
		seen[d.ID] = d.ID > 0 && !seen[d.ID]
	}
	actions := map[int32]bool{}
	byName := map[string]bool{}
	for _, a := range c.Raid.Actions {
		key := fmt.Sprintf("%d:%s", a.Difficulty, a.Name)
		switch {
		case a.ID <= 0 || actions[a.ID]:
			return fmt.Errorf("raid.actions: action %d duplicated or invalid", a.ID)
		case a.Name != ActionMove && a.Name != ActionFastMove && a.Name != ActionRecover && a.Name != ActionBattle:
			return fmt.Errorf("raid.actions: action %d: name %q not one of MOVE, FAST MOVE, RECOVER, BATTLE", a.ID, a.Name)
		case !seen[a.Difficulty]:
			return fmt.Errorf("raid.actions: action %d: unknown difficulty %d", a.ID, a.Difficulty)
		case byName[key]:
			return fmt.Errorf("raid.actions: action %s for difficulty %d given twice", a.Name, a.Difficulty)
		case a.Cost < 0:
			return fmt.Errorf("raid.actions: action %d: negative cost", a.ID)
		}
		actions[a.ID], byName[key] = true, true
	}
	last := int32(0)
	for _, r := range c.Raid.RoundRewards {
		if r.MaxRank <= last || r.Zel < 0 || r.Karma < 0 || r.Gems < 0 || r.Zel+r.Karma+r.Gems == 0 {
			return fmt.Errorf("raid.round_rewards: rank %d: ranks must increase and give something", r.MaxRank)
		}
		last = r.MaxRank
	}
	buffs := map[int32]bool{}
	for _, b := range c.Raid.OutpostBuffs {
		switch {
		case b.ID <= 0 || buffs[b.ID]:
			return fmt.Errorf("raid.outpost_buffs: buff %d duplicated or invalid (one id per outpost)", b.ID)
		case b.Kind != "GUARDIAN" && b.Kind != "PLAYER":
			return fmt.Errorf("raid.outpost_buffs: buff %d: kind %q not GUARDIAN or PLAYER", b.ID, b.Kind)
		case len(strings.Split(b.Icons, "@")) != 3:
			return fmt.Errorf("raid.outpost_buffs: buff %d: icons need p1@p2@p3", b.ID)
		}
		for _, v := range []string{b.PosProcess, b.PosParam, b.NegProcess, b.NegParam, b.DefaultProcess, b.DefaultParam} {
			if strings.TrimSpace(v) == "" {
				return fmt.Errorf("raid.outpost_buffs: buff %d: processes and params must not be empty (default: 1 / 0,0,0,0,0)", b.ID)
			}
		}
		buffs[b.ID] = true
	}
	quests := map[int32]bool{}
	for _, q := range c.Raid.Quests {
		switch {
		case q.ID <= 0 || quests[q.ID]:
			return fmt.Errorf("raid.quests: quest %d duplicated or invalid", q.ID)
		case q.Metric != QuestVictories && q.Metric != QuestOutposts && q.Metric != QuestBoss && q.Metric != QuestBCP:
			return fmt.Errorf("raid.quests: quest %d: metric %q not one of victories, outposts, boss, bcp", q.ID, q.Metric)
		case q.Target <= 0 || q.Title == "":
			return fmt.Errorf("raid.quests: quest %d needs a target and a title", q.ID)
		}
		for _, r := range q.Rewards {
			if (r.Type != QuestRewardGems && r.Type != QuestRewardBCP) || r.Amount <= 0 {
				return fmt.Errorf("raid.quests: quest %d: reward type %d (8 gems, 8003 BCP) or amount %d invalid", q.ID, r.Type, r.Amount)
			}
		}
		quests[q.ID] = true
	}
	outpostMissions := map[[2]int64]bool{}
	for _, o := range c.Raid.OutpostMissions {
		key := [2]int64{int64(o.Difficulty), int64(o.Mission)}
		if !seen[o.Difficulty] || o.Mission == 0 || outpostMissions[key] {
			return fmt.Errorf("raid.outpost_missions: difficulty %d unknown, mission %d given twice or missing", o.Difficulty, o.Mission)
		}
		outpostMissions[key] = true
	}
	for _, d := range c.Raid.Difficulties {
		if d.BCP != "" {
			if f, err := strconv.ParseFloat(d.BCP, 64); err != nil || f <= 0 {
				return fmt.Errorf("raid.difficulties: difficulty %d needs a positive bcp multiplier", d.ID)
			}
		}
	}
	seen = map[int32]bool{}
	for _, d := range c.Raid.Difficulties {
		if d.ID <= 0 || seen[d.ID] || d.SquadCost < 0 {
			return fmt.Errorf("raid.difficulties: difficulty %d duplicated or invalid", d.ID)
		}
		seen[d.ID] = true
		for _, v := range []string{d.OutpostHP, d.OutpostAtk, d.OutpostDef, d.OutpostRec, d.BossHP, d.BossAtk, d.BossDef, d.BossRec} {
			if f, err := strconv.ParseFloat(v, 64); err != nil || f <= 0 {
				return fmt.Errorf("raid.difficulties: difficulty %d needs positive modifiers", d.ID)
			}
		}
	}
	return nil
}

var content struct {
	sync.RWMutex
	c      *Content
	status string
	root   string // the root read at startup (ReloadContent)
}

// SetContent puts data in service (tests, startup).
func SetContent(c *Content) {
	content.Lock()
	defer content.Unlock()
	content.c = c
}

// CurrentContent returns the data in service, or nil.
func CurrentContent() *Content {
	content.RLock()
	defer content.RUnlock()
	return content.c
}

// ContentStatus returns the outcome of the read at startup, for the log and the admin.
func ContentStatus() string {
	content.RLock()
	defer content.RUnlock()
	return content.status
}

// LoadContent reads <root>/server/guild_raid.json at startup; missing or rejected: nothing in
// service (the research center stays empty).
func LoadContent(root string) error {
	set := func(c *Content, status string) {
		content.Lock()
		content.c, content.status, content.root = c, status, root
		content.Unlock()
	}
	if root == "" {
		set(nil, "no overlay root")
		return nil
	}
	b, err := storage.ReadFile(filepath.Join(root, filepath.FromSlash(ContentPath)))
	if err != nil {
		set(nil, "absent")
		return nil
	}
	c, err := ParseContent(b)
	if err != nil {
		set(nil, "refused: "+err.Error())
		return err
	}
	set(c, fmt.Sprintf("%d guild skill levels, %d guardian groups", len(c.Research.MemberSkills), len(c.Guardians.Groups)))
	return nil
}

// isNumber: is s a number (integer or decimal)?
func isNumber(s string) bool {
	_, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return err == nil
}
