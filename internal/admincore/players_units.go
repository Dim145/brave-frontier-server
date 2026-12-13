package admincore

// Units of a player (batch W5, docs/web/units.md): list with their uses, bounds taken from
// the game tables, gift (Presents box, the default, or direct), editing and deletion. Each
// write takes the game lock and writes its audit record in its transaction (Service.write).
//
// The calculations are those of fusion (gme.UnitExpForLevel, UnitLevelFromExp,
// UnitStatAtLevel, UnitSkillMaxLevel; inventory.OmniImpBonus and OmniSpStep). The direct gift
// goes through gme.FromArchivedUnit then gme.AddUserUnit (unit guide, unit_sum_cnt counter,
// skill of an Elgif, hidden second slot), the gift as a present through gme.AddUserPresent
// (one unit per present), deletion through gme.ReturnEquippedSpheres. The species of a unit
// is never edited: an evolution goes through the game.

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// Unit-specific bounds.
const (
	// MaxUnitGift is the number of units given at once (presents or direct).
	MaxUnitGift = 10
	// kFeMaxSpCap is the enhancement SP limit that Omni Emperors reach (the 0x82 of
	// checkElemUnit, kOmniEmperorLimCap of UnitMix); each Omni+ level raises it by its step
	// (unit_evo_omni_mst).
	kFeMaxSpCap = 130
	// kMaxUnitType is the number of unit types (Lord… Oracle, then Rex).
	kMaxUnitType = 6
)

// ErrNoUnit means the unit does not exist for this player.
var ErrNoUnit = &Error{StatusNotFound, "unit_not_found", tr.N("unit unknown for this player")}

func conflict(code string, msg i18n.Msg) *Error { return &Error{StatusConflict, code, msg} }

// ---- Reading --------------------------------------------------------------------------

// UnitUse is a place where a unit is used.
type UnitUse struct {
	Kind   string // escouade, essai, grand_quest, dbb
	Label  i18n.Msg
	Leader bool // leader of a squad: not removed from it here
	Helper bool // leader of the active squad: the helper unit friends see
}

// PlayerUnit is a unit of a player (stats: HP, ATK, DEF, REC).
type PlayerUnit struct {
	UserUnitID, UnitID         int64
	Type, Level, Exp, TotalExp int64
	Base, Add, Imps, LimitOver [4]int64
	BbID, SbbID                string
	BbLvl, SbbLvl              int64
	Sphere1, Sphere2           int64 // equipped items (0: empty)
	Frame2                     int64 // eqip_item_frame_id2: -1 without a second slot
	SphereExt                  bool
	Locked                     bool  // favorite_flg
	ElgifSkill                 int64 // extra_passive_skill_id2: the Elgif skill received
	CarriedSkill               int64 // add_extra_passive_skill_id: the one an Elgif carries
	Omni                       int64
	FeSp, FeUsedSp, FeMaxSp    int64
	DbbUnlocked                bool
	// ImgType is unit_img_type: gme.UnitImgTypeAlt when the unit shows the alternate artwork
	// of its species, 0 otherwise. AltArt: the player has unlocked that artwork
	// (user_unit_alt_art), which the client requires before showing it.
	ImgType int64
	AltArt  bool
	Uses    []UnitUse
}

// InSquad reports whether the unit is used anywhere (squad, trial, Grand Quest, DBB).
func (u *PlayerUnit) InSquad() bool { return len(u.Uses) > 0 }

// Leader reports whether the unit leads a squad.
func (u *PlayerUnit) Leader() bool {
	return slices.ContainsFunc(u.Uses, func(x UnitUse) bool { return x.Leader })
}

// Helper reports whether the unit is the helper unit friends see.
func (u *PlayerUnit) Helper() bool {
	return slices.ContainsFunc(u.Uses, func(x UnitUse) bool { return x.Helper })
}

// Stat returns base, additions, imps and limit over of a stat (0 HP … 3 REC).
func (u *PlayerUnit) Stat(i int) int64 { return u.Base[i] + u.Add[i] + u.Imps[i] + u.LimitOver[i] }

func scanUnit(r db.Row) PlayerUnit {
	four := func(prefix string) [4]int64 {
		return [4]int64{r.Int64(prefix + "hp"), r.Int64(prefix + "atk"), r.Int64(prefix + "def"), r.Int64(prefix + "rec")}
	}
	return PlayerUnit{UserUnitID: r.Int64("user_unit_id"), UnitID: r.Int64("unit_id"), Type: r.Int64("unit_type_id"),
		Level: r.Int64("unit_lvl"), Exp: r.Int64("exp"), TotalExp: r.Int64("total_exp"),
		Base: four("base_"), Add: four("add_"), Imps: four("ext_"), LimitOver: four("limit_over_"),
		BbID: r.String("bb_id"), BbLvl: r.Int64("bb_lvl"), SbbID: r.String("sbb_id"), SbbLvl: r.Int64("sbb_lvl"),
		Sphere1: r.Int64("eqip_item_id"), Sphere2: r.Int64("eqip_item_id2"), Frame2: r.Int64("eqip_item_frame_id2"),
		SphereExt: r.Int64("sphere_ext") != 0, Locked: r.Int64("favorite_flg") != 0,
		ElgifSkill: r.Int64("extra_passive_skill_id2"), CarriedSkill: r.Int64("add_extra_passive_skill_id"),
		Omni: r.Int64("omni_level"), FeSp: r.Int64("fe_sp"), FeUsedSp: r.Int64("fe_used_sp"), FeMaxSp: r.Int64("fe_max_sp"),
		DbbUnlocked: r.Int64("dbb_unlocked") != 0, ImgType: r.Int64("unit_img_type"), AltArt: r.Int64("alt_art") != 0}
}

// unitColumns are the columns scanUnit reads, from user_units (the alternate artwork unlock
// included, through user_unit_alt_art).
const unitColumns = "user_unit_id, unit_id, unit_type_id, unit_lvl, exp, total_exp," +
	" base_hp, base_atk, base_def, base_rec, add_hp, add_atk, add_def, add_rec," +
	" ext_hp, ext_atk, ext_def, ext_rec, limit_over_hp, limit_over_atk, limit_over_def, limit_over_rec," +
	" bb_id, bb_lvl, sbb_id, sbb_lvl, eqip_item_id, eqip_item_id2, eqip_item_frame_id2, sphere_ext," +
	" favorite_flg, extra_passive_skill_id2, add_extra_passive_skill_id, omni_level," +
	" fe_sp, fe_used_sp, fe_max_sp, dbb_unlocked, unit_img_type," +
	" (SELECT COUNT(*) FROM user_unit_alt_art a WHERE a.user_id = user_units.user_id" +
	" AND a.unit_id = CAST(user_units.unit_id AS INTEGER)) AS alt_art"

// unitUses returns the uses of a player's units, by instance id (the same definition of
// "free" as evolution by duplicate in unit_evo.go: squads, trial and Grand Quest squads, DBB
// links on both sides).
func unitUses(ctx context.Context, d db.Database, id string) (map[int64][]UnitUse, error) {
	out := map[int64][]UnitUse{}
	decks, err := d.Exec(ctx, "SELECT d.user_unit_id, d.deck_type, d.deck_num, d.member_type, i.active_deck"+
		" FROM user_decks d JOIN user_info i ON i.id = d.user_id WHERE d.user_id = $1"+
		" ORDER BY d.deck_type, d.deck_num, d.disp_order;", id)
	if err != nil {
		return nil, err
	}
	for _, r := range decks.Rows() {
		typ, num, leader := r.Int64("deck_type"), r.Int64("deck_num"), r.Int64("member_type") == 0
		n := strconv.FormatInt(num+1, 10)
		label := tr.M("squad %s", n)
		switch {
		case typ == 1 && num == r.Int64("active_deck"):
			label = tr.M("squad %s (active)", n)
		case typ == 4:
			label = tr.M("Summoner's Road, squad %s", n)
		case typ != 1:
			label = tr.M("squad %s (type %d)", n, typ)
		}
		helper := leader && typ == 1 && num == r.Int64("active_deck")
		if leader {
			label = tr.M("%s, leader", label)
		}
		uid := r.Int64("user_unit_id")
		out[uid] = append(out[uid], UnitUse{Kind: "squad", Label: label, Leader: leader, Helper: helper})
	}
	for _, t := range []struct {
		kind  string
		label func(n string) i18n.Msg
		sql   string
	}{
		{"trial", func(n string) i18n.Msg { return tr.M("trial squad %s", n) }, "SELECT user_unit_id, deck_num, member_type FROM user_trial_decks WHERE user_id = $1 ORDER BY deck_num, disp_order;"},
		{"grand_quest", func(n string) i18n.Msg { return tr.M("Grand Quest squad %s", n) }, "SELECT user_unit_id, deck_num, member_type FROM user_campaign_decks WHERE user_id = $1 ORDER BY deck_num, disporder;"},
	} {
		rows, err := d.Exec(ctx, t.sql, id)
		if err != nil {
			return nil, err
		}
		for _, r := range rows.Rows() {
			leader := r.Int64("member_type") == 0
			label := t.label(strconv.FormatInt(r.Int64("deck_num")+1, 10))
			if leader {
				label = tr.M("%s, leader", label)
			}
			uid := r.Int64("user_unit_id")
			out[uid] = append(out[uid], UnitUse{Kind: t.kind, Label: label, Leader: leader})
		}
	}
	dbb, err := d.Exec(ctx, "SELECT user_unit_id, bonded_user_unit_id FROM user_unit_dbb WHERE user_id = $1;", id)
	if err != nil {
		return nil, err
	}
	for _, r := range dbb.Rows() {
		a, b := r.Int64("user_unit_id"), r.Int64("bonded_user_unit_id")
		out[a] = append(out[a], UnitUse{Kind: "dbb", Label: tr.M("DBB link with unit %d", b)})
		if b != a {
			out[b] = append(out[b], UnitUse{Kind: "dbb", Label: tr.M("DBB link with unit %d", a)})
		}
	}
	return out, nil
}

// PlayerUnitList returns all units of a player, by instance id, with their uses
// (read-only).
func (s *Service) PlayerUnitList(ctx context.Context, id string) (out []PlayerUnit, err error) {
	defer db.Recover(&err)
	rows, err := s.db.Exec(ctx, "SELECT "+unitColumns+" FROM user_units WHERE user_id = $1 ORDER BY user_unit_id;", id)
	if err != nil {
		return nil, err
	}
	uses, err := unitUses(ctx, s.db, id)
	if err != nil {
		return nil, err
	}
	out = make([]PlayerUnit, 0, rows.Len())
	for _, r := range rows.Rows() {
		u := scanUnit(r)
		u.Uses = uses[u.UserUnitID]
		out = append(out, u)
	}
	return out, nil
}

// readUnit returns a unit and its uses; ErrNoUnit if it is missing.
func readUnit(ctx context.Context, d db.Database, id string, uid int64) (PlayerUnit, error) {
	rows, err := d.Exec(ctx, "SELECT "+unitColumns+" FROM user_units WHERE user_id = $1 AND user_unit_id = $2;", id, uid)
	if err != nil {
		return PlayerUnit{}, err
	}
	if rows.Empty() {
		return PlayerUnit{}, ErrNoUnit
	}
	u := scanUnit(rows.At(0))
	uses, err := unitUses(ctx, d, id)
	if err != nil {
		return PlayerUnit{}, err
	}
	u.Uses = uses[uid]
	return u, nil
}

// PlayerUnit returns a unit of a player; ErrNoPlayer or ErrNoUnit if either is missing.
func (s *Service) PlayerUnit(ctx context.Context, id string, uid int64) (u PlayerUnit, err error) {
	defer db.Recover(&err)
	if _, err := s.PlayerName(ctx, id); err != nil {
		return PlayerUnit{}, err
	}
	return readUnit(ctx, s.db, id, uid)
}

// ---- Bounds ---------------------------------------------------------------------------

// UnitRules is what the game tables allow for a unit.
type UnitRules struct {
	Known           bool // a unit_mst row: level, stats and imps can be computed
	Rarity, Element int64
	Cost            int64
	MaxLevel        int64
	ExpTable        bool // the EXP pattern has rows: the level can be edited
	HasBb, HasSbb   bool
	BbMax, SbbMax   int64
	ImpCaps         [4]int64 // imp caps at the Omni+ level of the rules
	OmniUnit        bool     // rarity 8: Omni+ from 0 to OmniMax
	OmniMax         int64    // the highest Omni+ level unit_evo_omni_mst knows for this cost
	Elgif           bool     // the unit is the Elgif: it always carries its skill
	FeMax           int64    // cap of fe_max_sp
	mst             *packets.UnitMst
	pat             []packets.UnitExpPatternMst
	pattern         int32
}

func unitMst(id int64) *packets.UnitMst {
	c := cache.Instance()
	if c == nil {
		return nil
	}
	rows := c.UnitMst()
	for i := range rows {
		if int64(int32(rows[i].ID)) == id {
			return &rows[i]
		}
	}
	return nil
}

func hasSkill(id string) bool { return id != "" && id != "0" }

// UnitRulesFor returns the bounds of a unit at Omni+ level omni.
func UnitRulesFor(u *PlayerUnit, omni int64) UnitRules {
	r := UnitRules{HasBb: hasSkill(u.BbID), HasSbb: hasSkill(u.SbbID), Elgif: u.UnitID == int64(gme.KElgifUnitID)}
	if r.HasBb {
		r.BbMax = int64(gme.UnitSkillMaxLevel(u.BbID))
	}
	if r.HasSbb {
		r.SbbMax = int64(gme.UnitSkillMaxLevel(u.SbbID))
	}
	m := unitMst(u.UnitID)
	if m == nil {
		return r
	}
	c := cache.Instance()
	r.Known, r.mst = true, m
	r.Rarity, r.Element, r.Cost, r.MaxLevel = int64(int32(m.Rarity)), int64(int32(m.Element)), int64(int32(m.Cost)), int64(int32(m.MaxLv))
	r.pat, r.pattern = c.InitializeResp().ExpPattern, int32(m.ExpPatternID)
	r.ExpTable = slices.ContainsFunc(r.pat, func(e packets.UnitExpPatternMst) bool { return int32(e.ID) == r.pattern })
	r.OmniUnit = r.Rarity == 8
	for _, row := range c.UnitEvoOmniMst() {
		if int64(int32(row.Cost)) == r.Cost {
			r.OmniMax = max(r.OmniMax, min(int64(int32(row.OmniLevel)), int64(ginventory.KOmniPlusMaxLevel)))
		}
	}
	pm := []int32(m.ParamMax)
	bonus := ginventory.OmniImpBonus(int32(r.Cost), int32(omni))
	for i := range 4 {
		if i < len(pm) {
			r.ImpCaps[i] = max(int64(pm[i]), 0)
		}
		if r.ImpCaps[i] > 0 {
			r.ImpCaps[i] += int64(bonus[i])
		}
	}
	r.FeMax = kFeMaxSpCap
	for l := int32(1); l <= int32(omni); l++ {
		r.FeMax += int64(ginventory.OmniSpStep(int32(r.Cost), l))
	}
	return r
}

// ExpFor returns the cumulative EXP to reach level.
func (r UnitRules) ExpFor(level int64) int64 {
	return int64(gme.UnitExpForLevel(r.pat, r.pattern, int32(level)))
}

// LevelSpan returns the EXP of the tier of level (up to the next level), 0 at the cap.
func (r UnitRules) LevelSpan(level int64) int64 {
	if level >= r.MaxLevel {
		return 0
	}
	return r.ExpFor(level+1) - r.ExpFor(level)
}

// LevelOf returns the level totalExp gives (total_exp is authoritative, as in fusion).
func (r UnitRules) LevelOf(totalExp int64) int64 {
	return int64(gme.UnitLevelFromExp(r.pat, r.pattern, int32(r.MaxLevel), int32(totalExp)))
}

// statAt returns the curve of a stat (0 HP … 3 REC) at level level.
func (r UnitRules) statAt(i int, level int64) int64 {
	m := r.mst
	mins := [4]int32{int32(m.MinHp), int32(m.MinAtk), int32(m.MinDef), int32(m.MinRec)}
	maxs := [4]int32{int32(m.MaxHp), int32(m.MaxAtk), int32(m.MaxDef), int32(m.MaxRec)}
	return int64(gme.UnitStatAtLevel(mins[i], maxs[i], int32(level), int32(r.MaxLevel)))
}

// ---- Editing --------------------------------------------------------------------------

// UnitEdit holds the fields to edit (nil: unchanged) and the reason.
type UnitEdit struct {
	Level       *int64    // 1 to MaxLevel
	Exp         *int64    // EXP within the tier; nil: 0 if the level changes
	ResetGrowth bool      // base stats = the curve alone (type growth removed)
	Type        *int64    // 1 to 6
	BbLvl       *int64    // 1 to BbMax (0 without BB)
	SbbLvl      *int64    // 0 to SbbMax, 0 while the BB is not at maximum
	Imps        [4]*int64 // 0 to the cap (ParamMax, plus the Omni+ bonus)
	Omni        *int64    // Omni units: 0 to 3
	SphereExt   *bool     // second sphere slot
	ElgifSkill  *int64    // Elgif skill (0: none); for an Elgif, the one it carries
	FeSp        *int64    // unspent enhancement SP
	FeMaxSp     *int64    // SP limit; fe_sp + fe_used_sp ≤ fe_max_sp
	Locked      *bool
	// AltArt shows the alternate artwork of the species (unit_img_type 2), once the player has
	// unlocked it; false: the ordinary artwork.
	AltArt *bool
	Reason string
}

func (e *UnitEdit) empty() bool {
	return e.Level == nil && e.Exp == nil && !e.ResetGrowth && e.Type == nil && e.BbLvl == nil && e.SbbLvl == nil &&
		e.Imps == [4]*int64{} && e.Omni == nil && e.SphereExt == nil && e.ElgifSkill == nil && e.FeSp == nil &&
		e.FeMaxSp == nil && e.Locked == nil && e.AltArt == nil
}

func outOfBounds(msg i18n.Msg) *Error { return invalid("out_of_bounds", msg) }

func val(p *int64, def int64) int64 {
	if p != nil {
		return *p
	}
	return def
}

func between(v, lo, hi int64) bool { return v >= lo && v <= hi }

var statNames = [4]string{"HP", "ATK", "DEF", "REC"}

// PlanUnitEdit returns the unit after the edit, checked against the game tables (plan,
// appendix D: total_exp is authoritative, base_* = curve plus type growth, imps ≤ ParamMax
// plus the Omni+ bonus, SBB at 0 while the BB is not at maximum, second frame at -1 without
// sphere_ext, an Elgif always carries its skill, fe_sp + fe_used_sp ≤ fe_max_sp). Only the
// requested groups are checked: a unit already outside the rules stays editable otherwise.
// Nothing is written.
func PlanUnitEdit(u *PlayerUnit, e *UnitEdit) (PlayerUnit, error) {
	after := *u
	after.Uses = nil
	r := UnitRulesFor(u, u.Omni)

	if e.Omni != nil && *e.Omni != u.Omni {
		switch {
		case !r.OmniUnit:
			return after, invalid("not_omni", tr.N("Omni+: only for an Omni unit (rarity 8)"))
		case !between(*e.Omni, 0, r.OmniMax):
			return after, outOfBounds(tr.M("Omni+: from 0 to %d for a unit of cost %d (unit_evo_omni_mst)", r.OmniMax, r.Cost))
		}
		after.Omni = *e.Omni
	}
	ra := UnitRulesFor(u, after.Omni) // caps at the requested Omni+ level

	if e.Level != nil || e.Exp != nil || e.ResetGrowth {
		if !r.Known || !r.ExpTable {
			return after, invalid("unknown_unit", tr.M("level and stats: unit %d is missing from unit_mst or from its EXP pattern", u.UnitID))
		}
		level := val(e.Level, u.Level)
		exp := val(e.Exp, u.Exp)
		if e.Level != nil && e.Exp == nil && *e.Level != u.Level {
			exp = 0
		}
		if !between(level, 1, r.MaxLevel) {
			return after, outOfBounds(tr.M("level: from 1 to %d", r.MaxLevel))
		}
		span := r.LevelSpan(level)
		if exp < 0 || (span == 0 && exp != 0) || (span > 0 && exp >= span) {
			if span == 0 {
				return after, outOfBounds(tr.M("EXP: 0 at level %d (the cap)", level))
			}
			return after, outOfBounds(tr.M("EXP: from 0 to %d at level %d", span-1, level))
		}
		after.Level, after.Exp, after.TotalExp = level, exp, r.ExpFor(level)+exp
		// The type growth already rolled is kept (base minus the curve at the level the old
		// total_exp gives, like UnitMix), or removed on request.
		oldLevel := r.LevelOf(u.TotalExp)
		for i := range 4 {
			growth := u.Base[i] - r.statAt(i, oldLevel)
			if e.ResetGrowth {
				growth = 0
			}
			after.Base[i] = r.statAt(i, level) + growth
		}
	}

	if e.Type != nil && !between(*e.Type, 1, kMaxUnitType) {
		return after, outOfBounds(tr.M("type: from 1 to %d", int64(kMaxUnitType)))
	}
	after.Type = val(e.Type, u.Type)

	if e.BbLvl != nil || e.SbbLvl != nil {
		bb, sbb := val(e.BbLvl, u.BbLvl), val(e.SbbLvl, u.SbbLvl)
		switch {
		case !r.HasBb && bb != 0:
			return after, outOfBounds(tr.N("BB: the unit has no Brave Burst (level 0)"))
		case r.HasBb && !between(bb, 1, r.BbMax):
			return after, outOfBounds(tr.M("BB: from 1 to %d", r.BbMax))
		case !r.HasSbb && sbb != 0:
			return after, outOfBounds(tr.N("SBB: the unit has no Super Brave Burst (level 0)"))
		case r.HasSbb && !between(sbb, 0, r.SbbMax):
			return after, outOfBounds(tr.M("SBB: from 0 to %d", r.SbbMax))
		case sbb > 0 && bb != r.BbMax:
			return after, outOfBounds(tr.M("SBB: 0 as long as the BB is not at its maximum (%d)", r.BbMax))
		}
		after.BbLvl, after.SbbLvl = bb, sbb
	}

	for i, p := range e.Imps {
		if p != nil {
			if !ra.Known {
				return after, invalid("unknown_unit", tr.M("imps: unit %d is missing from unit_mst", u.UnitID))
			}
			if !between(*p, 0, ra.ImpCaps[i]) {
				return after, outOfBounds(tr.M("imps %s: from 0 to %d (ParamMax plus the Omni+ bonus)", statNames[i], ra.ImpCaps[i]))
			}
			after.Imps[i] = *p
		} else if ra.Known && after.Omni != u.Omni && after.Imps[i] > ra.ImpCaps[i] {
			after.Imps[i] = ra.ImpCaps[i] // Omni+ goes down: the imps follow their cap
		}
	}

	if e.SphereExt != nil && *e.SphereExt != u.SphereExt {
		if *e.SphereExt {
			after.SphereExt, after.Frame2 = true, max(0, u.Frame2)
		} else {
			if u.Sphere2 != 0 {
				return after, conflict("sphere_equipped", tr.N("second slot: a sphere is equipped there; the player must remove it in game"))
			}
			after.SphereExt, after.Frame2 = false, int64(gme.KNoSecondSphereSlot)
		}
	}

	if e.ElgifSkill != nil {
		v := *e.ElgifSkill
		known := v > 0 && v <= 2147483647 && gme.IsExtraPassiveSkill(int32(v))
		switch {
		case r.Elgif && !known:
			return after, outOfBounds(tr.N("carried skill: an Elgif always carries one (ExtraPassiveSkillMst)"))
		case r.Elgif:
			after.CarriedSkill = v
		case v != 0 && !known:
			return after, outOfBounds(tr.N("Elgif skill: 0 or a row of ExtraPassiveSkillMst"))
		default:
			after.ElgifSkill = v
		}
	}

	if e.FeSp != nil || e.FeMaxSp != nil || after.Omni != u.Omni {
		feMax, feSp := val(e.FeMaxSp, u.FeMaxSp), val(e.FeSp, u.FeSp)
		if e.FeSp != nil || e.FeMaxSp != nil {
			switch {
			case !between(feMax, 0, ra.FeMax):
				return after, outOfBounds(tr.M("SP limit: from 0 to %d", ra.FeMax))
			case feSp < 0 || feSp+u.FeUsedSp > feMax:
				return after, outOfBounds(tr.M("SP: from 0 to %d (SP + SP spent %d ≤ limit %d)", max(feMax-u.FeUsedSp, 0), u.FeUsedSp, feMax))
			}
		}
		after.FeMaxSp, after.FeSp = feMax, feSp
	}

	if e.Locked != nil {
		after.Locked = *e.Locked
	}

	if e.AltArt != nil {
		switch {
		case !*e.AltArt:
			after.ImgType = 0
		case !u.AltArt:
			return after, conflict("alt_art_locked", tr.N("alternate artwork: the player has not unlocked it for this species (Merit Shop, or Unlock under Alternate artworks)"))
		default:
			after.ImgType = gme.UnitImgTypeAlt
		}
	}
	return after, nil
}

// unitField is a unit field for the audit and the summaries.
type unitField struct {
	key   string
	label i18n.Msg // zero: not in the summary
	v     func(u *PlayerUnit) int64
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

var unitFields = []unitField{
	{"level", tr.N("level"), func(u *PlayerUnit) int64 { return u.Level }},
	{"exp", tr.N("EXP"), func(u *PlayerUnit) int64 { return u.Exp }},
	{"total_exp", i18n.Msg{}, func(u *PlayerUnit) int64 { return u.TotalExp }},
	{"type", tr.N("type"), func(u *PlayerUnit) int64 { return u.Type }},
	{"base_hp", i18n.Msg{}, func(u *PlayerUnit) int64 { return u.Base[0] }},
	{"base_atk", i18n.Msg{}, func(u *PlayerUnit) int64 { return u.Base[1] }},
	{"base_def", i18n.Msg{}, func(u *PlayerUnit) int64 { return u.Base[2] }},
	{"base_rec", i18n.Msg{}, func(u *PlayerUnit) int64 { return u.Base[3] }},
	{"bb", tr.N("BB"), func(u *PlayerUnit) int64 { return u.BbLvl }},
	{"sbb", tr.N("SBB"), func(u *PlayerUnit) int64 { return u.SbbLvl }},
	{"imp_hp", tr.N("HP imps"), func(u *PlayerUnit) int64 { return u.Imps[0] }},
	{"imp_atk", tr.N("ATK imps"), func(u *PlayerUnit) int64 { return u.Imps[1] }},
	{"imp_def", tr.N("DEF imps"), func(u *PlayerUnit) int64 { return u.Imps[2] }},
	{"imp_rec", tr.N("REC imps"), func(u *PlayerUnit) int64 { return u.Imps[3] }},
	{"omni", tr.N("Omni+"), func(u *PlayerUnit) int64 { return u.Omni }},
	{"second_slot", tr.N("second slot"), func(u *PlayerUnit) int64 { return b2i(u.SphereExt) }},
	{"elgif", tr.N("Elgif skill"), func(u *PlayerUnit) int64 { return u.ElgifSkill }},
	{"carried_skill", tr.N("carried skill"), func(u *PlayerUnit) int64 { return u.CarriedSkill }},
	{"sp", tr.N("SP"), func(u *PlayerUnit) int64 { return u.FeSp }},
	{"sp_limit", tr.N("SP limit"), func(u *PlayerUnit) int64 { return u.FeMaxSp }},
	{"locked", tr.N("lock"), func(u *PlayerUnit) int64 { return b2i(u.Locked) }},
	{"img_type", tr.N("artwork shown (2: alternate)"), func(u *PlayerUnit) int64 { return u.ImgType }},
}

// unitDiff returns the changed fields (before, after) and their summary.
func unitDiff(before, after *PlayerUnit) (b, a map[string]any, summary i18n.Msg) {
	b, a = map[string]any{}, map[string]any{}
	var parts []i18n.Msg
	for _, f := range unitFields {
		x, y := f.v(before), f.v(after)
		if x == y {
			continue
		}
		b[f.key], a[f.key] = x, y
		if !f.label.IsZero() {
			parts = append(parts, tr.M("%s %d → %d", f.label, x, y))
		}
	}
	return b, a, joinList(parts)
}

func unitRef(u *PlayerUnit) i18n.Msg {
	return tr.M("unit %d (%d)", u.UserUnitID, u.UnitID)
}

// writeUnit rewrites the unit row from after (same columns as fusion).
func writeUnit(ctx context.Context, tx *db.Tx, id string, u *PlayerUnit) error {
	_, err := tx.Exec(ctx, "UPDATE user_units SET unit_type_id = $1, unit_lvl = $2, exp = $3, total_exp = $4,"+
		" base_hp = $5, base_atk = $6, base_def = $7, base_rec = $8, ext_hp = $9, ext_atk = $10, ext_def = $11, ext_rec = $12,"+
		" bb_lvl = $13, sbb_lvl = $14, omni_level = $15, sphere_ext = $16, eqip_item_frame_id2 = $17,"+
		" extra_passive_skill_id2 = $18, add_extra_passive_skill_id = $19, fe_sp = $20, fe_max_sp = $21, favorite_flg = $22,"+
		" unit_img_type = $23 WHERE user_id = $24 AND user_unit_id = $25;",
		u.Type, u.Level, u.Exp, u.TotalExp, u.Base[0], u.Base[1], u.Base[2], u.Base[3],
		u.Imps[0], u.Imps[1], u.Imps[2], u.Imps[3], u.BbLvl, u.SbbLvl, u.Omni, b2i(u.SphereExt), u.Frame2,
		u.ElgifSkill, u.CarriedSkill, u.FeSp, u.FeMaxSp, b2i(u.Locked), u.ImgType, id, u.UserUnitID)
	return err
}

// EditUnit edits a unit (players.unit.update); returns the unit before and after.
func (s *Service) EditUnit(ctx context.Context, actor Actor, id string, uid int64, e UnitEdit) (before, after PlayerUnit, err error) {
	e.Reason = truncate(e.Reason, 200)
	c := &change{actor: actor, action: "players.unit.update", kind: "player", target: id,
		summary: tr.M("unit %d", uid), after: map[string]any{"unit": uid, "reason": e.Reason}}
	if e.empty() {
		err = invalid("bad_request", tr.N("nothing to change"))
		s.refused(ctx, c, err)
		return
	}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		if _, _, err := identityOf(ctx, tx, id); err != nil {
			return err
		}
		if before, err = readUnit(ctx, tx, id, uid); err != nil {
			return err
		}
		c.summary = unitRef(&before)
		if after, err = PlanUnitEdit(&before, &e); err != nil {
			return err
		}
		b, a, sum := unitDiff(&before, &after)
		b["unit"], a["unit"], a["reason"] = uid, uid, e.Reason
		c.before, c.after = b, a
		if sum.IsZero() {
			c.summary = tr.M("unit %d (%d) unchanged", before.UserUnitID, before.UnitID)
			return nil
		}
		c.summary = tr.M("%s: %s", unitRef(&before), sum)
		return writeUnit(ctx, tx, id, &after)
	})
	after.Uses = before.Uses
	return before, after, err
}

// ---- Gift -----------------------------------------------------------------------------

// UnitGift holds units to give.
type UnitGift struct {
	UnitID int64
	Count  int64 // 1 to MaxUnitGift
	Direct bool  // false: the Presents box (the default, Q11), one unit per present
	// Direct only: the type (0: rolled like the game, 1 to 5) and the settings applied
	// after creation, with the bounds of EditUnit.
	Type int64
	Edit UnitEdit
	// ElgifSkill is the skill of a given Elgif (0: rolled by the game).
	ElgifSkill int64
	Text       string // present text; empty: DefaultGiftText
	Reason     string
}

// UnitGiven is what the gift created.
type UnitGiven struct {
	UserUnitIDs []int64 // direct
	PresentIDs  []int64 // Presents box
}

// GiveUnit gives units (players.unit.give), through the Presents box (present of type 6) or
// directly (gme.FromArchivedUnit then gme.AddUserUnit, settings included).
func (s *Service) GiveUnit(ctx context.Context, actor Actor, id string, g UnitGift) (out UnitGiven, err error) {
	g.Reason, g.Text = truncate(g.Reason, 200), truncate(strings.TrimSpace(g.Text), 200)
	mode := "gift"
	if g.Direct {
		mode = "direct"
	}
	summary := tr.M("unit gift %d ×%d (gift)", g.UnitID, g.Count)
	if g.Direct {
		summary = tr.M("unit gift %d ×%d (direct)", g.UnitID, g.Count)
	}
	c := &change{actor: actor, action: "players.unit.give", kind: "player", target: id,
		summary: summary,
		after:   map[string]any{"unit": g.UnitID, "count": g.Count, "mode": mode, "reason": g.Reason}}
	elgif := g.UnitID == int64(gme.KElgifUnitID)
	switch {
	case g.UnitID <= 0 || g.UnitID > 4294967295:
		err = invalid("bad_id", tr.N("invalid unit id"))
	case !between(g.Count, 1, MaxUnitGift):
		err = outOfBounds(tr.M("count: from 1 to %d", int64(MaxUnitGift)))
	case g.ElgifSkill != 0 && !elgif:
		err = invalid("bad_extra_skill", tr.M("carried skill: only for the Elgif (%d)", int64(gme.KElgifUnitID)))
	case g.ElgifSkill != 0 && (g.ElgifSkill < 0 || g.ElgifSkill > 2147483647 || !gme.IsExtraPassiveSkill(int32(g.ElgifSkill))):
		err = outOfBounds(tr.N("carried skill: a row of ExtraPassiveSkillMst"))
	case !g.Direct && (g.Type != 0 || !g.Edit.empty()):
		err = invalid("bad_request", tr.N("type and settings: only for a direct gift; the Presents box gives the unit like the game"))
	case g.Direct && !between(g.Type, 0, kMaxUnitType):
		err = outOfBounds(tr.M("type: from 1 to %d (0: rolled like the game)", int64(kMaxUnitType)))
	}
	if err == nil {
		// The archive must know the unit: otherwise the present would stay unclaimed.
		err = CheckGiftTarget(GiftKind{Code: 6}, strconv.FormatInt(g.UnitID, 10))
	}
	if err == nil && g.Direct && (archive.UnitArchiverInstance() == nil || !archive.UnitArchiverInstance().Contains(uint32(g.UnitID))) {
		err = invalid("unknown_unit", tr.M("unit %s missing from the archive", itoa(g.UnitID)))
	}
	if err != nil {
		s.refused(ctx, c, err)
		return out, err
	}
	text := g.Text
	if text == "" {
		text = DefaultGiftText
	}
	maxUnits := s.Limits().UnitSlots + int64(gme.KBaseUnitBoxSlots)
	err = s.write(ctx, c, func(tx *db.Tx) error {
		identity, _, err := identityOf(ctx, tx, id)
		if err != nil {
			return err
		}
		if !g.Direct {
			for range g.Count {
				if err := gme.AddUserPresent(ctx, tx, identity, 6, strconv.FormatInt(g.UnitID, 10), 1, 0, text, int32(g.ElgifSkill)); err != nil {
					return err
				}
				last, err := tx.Exec(ctx, "SELECT MAX(present_id) AS id FROM user_presents WHERE user_id = $1;", id)
				if err != nil {
					return err
				}
				out.PresentIDs = append(out.PresentIDs, last.At(0).Int64("id"))
			}
			c.after.(map[string]any)["gifts"] = out.PresentIDs
			c.after.(map[string]any)["text"] = text
			return nil
		}
		owned, err := tx.Exec(ctx, "SELECT COUNT(*) AS n FROM user_units WHERE user_id = $1;", id)
		if err != nil {
			return err
		}
		if n := owned.At(0).Int64("n"); n+g.Count > maxUnits {
			return conflict("unit_box_full", tr.M("unit slots: %d owned, %d at most (Defines.MaxUnitCount)", n, int64(maxUnits)))
		}
		var made []map[string]any
		for range g.Count {
			ty := uint32(g.Type)
			if ty == 0 {
				ty = archive.UnitArchiverInstance().GetRandomType()
			}
			unit, ok := gme.FromArchivedUnit(uint32(g.UnitID), ty)
			if !ok {
				return invalid("unknown_unit", tr.M("unit %s missing from the archive", itoa(g.UnitID)))
			}
			if g.ElgifSkill > 0 {
				unit.AddExtraPassiveSkillID = packets.I32Str(g.ElgifSkill)
			}
			res, err := gme.AddUserUnit(ctx, tx, identity, unit, true)
			if err != nil {
				return err
			}
			added, err := res.NonEmpty()
			if err != nil {
				return err
			}
			uid := int64(added.UserUnitID)
			out.UserUnitIDs = append(out.UserUnitIDs, uid)
			u, err := readUnit(ctx, tx, id, uid)
			if err != nil {
				return err
			}
			if !g.Edit.empty() {
				after, err := PlanUnitEdit(&u, &g.Edit)
				if err != nil {
					return err
				}
				if err := writeUnit(ctx, tx, id, &after); err != nil {
					return err
				}
				u = after
			}
			made = append(made, map[string]any{"instance": uid, "type": u.Type, "level": u.Level, "bb": u.BbLvl,
				"sbb": u.SbbLvl, "omni": u.Omni, "imps": u.Imps, "carried_skill": u.CarriedSkill})
		}
		c.after.(map[string]any)["units"] = made
		c.summary = tr.M("%s: instances %s", c.summary, joinIDs(out.UserUnitIDs))
		return nil
	})
	if err != nil {
		return UnitGiven{}, err
	}
	return out, nil
}

// joinSemicolons returns the texts joined by semicolons: "a; b; c".
func joinSemicolons(parts []i18n.Msg) i18n.Msg {
	if len(parts) == 0 {
		return i18n.Msg{}
	}
	out := parts[0]
	for _, p := range parts[1:] {
		out = tr.M("%s; %s", out, p)
	}
	return out
}

func joinIDs(ids []int64) string {
	parts := make([]string, len(ids))
	for i, v := range ids {
		parts[i] = itoa(v)
	}
	return strings.Join(parts, ", ")
}

// ---- Deletion -------------------------------------------------------------------------

// UnitDelete holds the options of a deletion.
type UnitDelete struct {
	// FromSquads removes the unit from its squads (except as leader) and undoes its DBB
	// links; otherwise a unit in use is rejected.
	FromSquads bool
	// Confirm is the instance id typed again, required for a locked unit.
	Confirm string
	// EndSession ends the game session (the client reloads everything; without it, it keeps
	// the old list and may send the unit back into a squad).
	EndSession bool
	Reason     string
}

// UnitDeleted is what the deletion undid.
type UnitDeleted struct {
	Unit         PlayerUnit
	Squads, Dbb  int64  // squad rows and DBB links removed
	Spheres      uint32 // spheres returned to item storage
	SessionEnded bool
}

// DeleteUnit deletes a unit (players.unit.delete). Rejected: the last unit, a squad
// leader (including the helper unit friends see), a unit in use without FromSquads, a locked
// unit without Confirm. Then: squad rows and DBB links (both columns) removed, equipped
// spheres returned (gme.ReturnEquippedSpheres), row deleted and, on request, session ended.
func (s *Service) DeleteUnit(ctx context.Context, actor Actor, id string, uid int64, o UnitDelete) (out UnitDeleted, err error) {
	o.Reason = truncate(o.Reason, 200)
	c := &change{actor: actor, action: "players.unit.delete", kind: "player", target: id,
		summary: tr.M("deletion of unit %d", uid), after: map[string]any{"unit": uid, "reason": o.Reason}}
	err = s.write(ctx, c, func(tx *db.Tx) error {
		identity, _, err := identityOf(ctx, tx, id)
		if err != nil {
			return err
		}
		u, err := readUnit(ctx, tx, id, uid)
		if err != nil {
			return err
		}
		out.Unit = u
		var places []i18n.Msg
		for _, x := range u.Uses {
			places = append(places, x.Label)
		}
		c.summary = tr.M("deletion of unit %d (%d)", u.UserUnitID, u.UnitID)
		c.before = map[string]any{"unit": uid, "unit_id": u.UnitID, "level": u.Level, "type": u.Type, "bb": u.BbLvl,
			"sbb": u.SbbLvl, "imps": u.Imps, "omni": u.Omni, "spheres": []int64{u.Sphere1, u.Sphere2},
			"locked": u.Locked, "usages": places}
		count, err := tx.Exec(ctx, "SELECT COUNT(*) AS n FROM user_units WHERE user_id = $1;", id)
		if err != nil {
			return err
		}
		switch {
		case count.At(0).Int64("n") <= 1:
			return conflict("last_unit", tr.N("this is the player's last unit: they need at least one"))
		case u.Helper():
			return conflict("unit_leader", tr.N("leader of the active squad, hence the helper unit friends see: the player must change the leader in game"))
		case u.Leader():
			return conflict("unit_leader", tr.M("leader of a squad (%s): the player must change the leader in game", joinSemicolons(places)))
		case u.InSquad() && !o.FromSquads:
			return conflict("unit_in_squad", tr.M("the unit is in use (%s): tick \"remove from squads\" to remove it", joinSemicolons(places)))
		case u.Locked && strings.TrimSpace(o.Confirm) != strconv.FormatInt(uid, 10):
			return conflict("confirm_required", tr.M("locked unit: type its instance id again (%d) to confirm", uid))
		}
		for _, sql := range []string{
			"DELETE FROM user_decks WHERE user_id = $1 AND user_unit_id = $2;",
			"DELETE FROM user_trial_decks WHERE user_id = $1 AND user_unit_id = $2;",
			"DELETE FROM user_campaign_decks WHERE user_id = $1 AND user_unit_id = $2;",
		} {
			res, err := tx.Exec(ctx, sql, id, uid)
			if err != nil {
				return err
			}
			out.Squads += res.AffectedRows()
		}
		res, err := tx.Exec(ctx, "DELETE FROM user_unit_dbb WHERE user_id = $1 AND (user_unit_id = $2 OR bonded_user_unit_id = $2);", id, uid)
		if err != nil {
			return err
		}
		out.Dbb = res.AffectedRows()
		if out.Spheres, err = gme.ReturnEquippedSpheres(ctx, tx, identity, strconv.FormatInt(uid, 10)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM user_units WHERE user_id = $1 AND user_unit_id = $2;", id, uid); err != nil {
			return err
		}
		if o.EndSession {
			res, err := tx.Exec(ctx, "UPDATE gumi_live_users SET token_hash = NULL WHERE id = $1 AND token_hash IS NOT NULL AND token_hash <> '';",
				identity.GumiUserID)
			if err != nil {
				return err
			}
			out.SessionEnded = res.AffectedRows() > 0
		}
		c.after = map[string]any{"unit": uid, "squads_removed": out.Squads, "dbb_links": out.Dbb,
			"spheres_returned": out.Spheres, "session_ended": out.SessionEnded, "reason": o.Reason}
		return nil
	})
	return out, err
}
