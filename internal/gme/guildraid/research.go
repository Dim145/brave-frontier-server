package guildraid

// The guild research center (batch R3): guild skills, guardian summon, donations of zel and
// karma per window, contribution points and tokens. The client requests: GuildResearchInfo
// (0Dl4rdsn), GuildUpgradeCont (38bad198, a donation to a skill), GuildGuardianSummonContribute
// (yDDcC0vW, a donation to the summon), GuildUpgrade (a38B82bG, reset of the donations for
// gems). docs/guild-raids.md § 6.

import (
	"context"
	"math/rand/v2"
	"time"

	"bfserver/internal/db"
)

// Resources of a donation (1ZF3zLrC): GuildResearchDetailScene::touchBegan sets 1 (zel) or 2
// (karma); jHwRSRfL is 1 for the bonus button.
const (
	ResourceZel   = 1
	ResourceKarma = 2
)

// SkillProgress is the progress of a guild research: level acquired (0: none) and donations
// toward the next level.
type SkillProgress struct {
	Level      int32
	Zel, Karma int64
}

// Guardian is a guild guardian.
type Guardian struct {
	ID    int64 // GroupInfoID (vn83gRn8)
	Group int32 // GuardGroupID (80101…)
	Level int32
	Exp   int64
}

// UserWindow holds the zel and karma donated by a player in the current window of a research
// type.
type UserWindow struct {
	Start, End int64
	Zel, Karma int64
}

// ResearchState is what the research center shows a player.
type ResearchState struct {
	GuildID    int32
	GuildLevel int32
	Skills     map[int32]SkillProgress // guild skills
	Summon     SkillProgress           // donations toward the next summon
	Guardians  []Guardian
	Windows    map[string]UserWindow
	CP         int64 // contribution points of the player in this guild
}

// WindowBounds returns the donation window that contains now (hours in the server time zone).
func WindowBounds(now int64, w Window) (start, end int64) {
	t := time.Unix(now, 0).In(time.Local)
	day := time.Date(t.Year(), t.Month(), t.Day(), int(w.StartHour), 0, 0, 0, time.Local)
	if day.After(t) {
		day = day.AddDate(0, 0, -1)
	}
	step := time.Duration(w.Hours) * time.Hour
	s := day
	for !s.Add(step).After(t) {
		s = s.Add(step)
	}
	return s.Unix(), s.Add(step).Unix()
}

// EnsureGuild creates, on a guild's first visit, its summon row and its starting guardians.
// Idempotent.
func EnsureGuild(ctx context.Context, d db.Database, c *Content, guildID int32) error {
	res, err := d.Exec(ctx, "INSERT OR IGNORE INTO guild_research (guild_id, kind, skill_id, level, zel, karma)"+
		" VALUES ($1, $2, 0, 0, 0, 0);", guildID, KindGuardianSummon)
	if err != nil {
		return err
	}
	if res.AffectedRows() == 0 {
		return nil
	}
	for _, g := range c.Research.StartingGuardians {
		if _, err := addGuardian(ctx, d, guildID, g); err != nil {
			return err
		}
	}
	return nil
}

func addGuardian(ctx context.Context, d db.Database, guildID, group int32) (int64, error) {
	res, err := d.Exec(ctx, "INSERT INTO guild_guardians (guild_id, guard_group_id, level, exp, created_at)"+
		" VALUES ($1, $2, 1, 0, $3);", guildID, group, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.InsertID(), nil
}

// LoadResearch returns the state of the research center for a player of the guild.
func LoadResearch(ctx context.Context, d db.Database, c *Content, guildID, guildLevel int32, userID string, now int64) (ResearchState, error) {
	st := ResearchState{GuildID: guildID, GuildLevel: guildLevel, Skills: map[int32]SkillProgress{},
		Windows: map[string]UserWindow{}}
	if err := EnsureGuild(ctx, d, c, guildID); err != nil {
		return st, err
	}
	rows, err := d.Exec(ctx, "SELECT kind, skill_id, level, zel, karma FROM guild_research WHERE guild_id = $1;", guildID)
	if err != nil {
		return st, err
	}
	for _, r := range rows.Rows() {
		p := SkillProgress{Level: r.Int32("level"), Zel: r.Int64("zel"), Karma: r.Int64("karma")}
		switch r.String("kind") {
		case KindGuildSkill:
			st.Skills[r.Int32("skill_id")] = p
		case KindGuardianSummon:
			st.Summon = p
		}
	}
	gs, err := d.Exec(ctx, "SELECT id, guard_group_id, level, exp FROM guild_guardians WHERE guild_id = $1 ORDER BY id;", guildID)
	if err != nil {
		return st, err
	}
	for _, r := range gs.Rows() {
		st.Guardians = append(st.Guardians, Guardian{ID: r.Int64("id"), Group: r.Int32("guard_group_id"),
			Level: r.Int32("level"), Exp: r.Int64("exp")})
	}
	for _, w := range c.Research.Windows {
		start, end := WindowBounds(now, w)
		uw := UserWindow{Start: start, End: end}
		r, err := d.Exec(ctx, "SELECT window_start, zel, karma FROM guild_research_user"+
			" WHERE user_id = $1 AND kind = $2;", userID, w.Kind)
		if err != nil {
			return st, err
		}
		if r.Len() > 0 && r.Front().Int64("window_start") == start {
			uw.Zel, uw.Karma = r.Front().Int64("zel"), r.Front().Int64("karma")
		}
		st.Windows[w.Kind] = uw
	}
	cp, err := d.Exec(ctx, "SELECT cp FROM guild_member_cp WHERE guild_id = $1 AND user_id = $2;", guildID, userID)
	if err != nil {
		return st, err
	}
	if cp.Len() > 0 {
		st.CP = cp.Front().Int64("cp")
	}
	return st, nil
}

// MemberCP returns the contribution points of a guild's members.
func MemberCP(ctx context.Context, d db.Database, guildID int32) (map[string]int64, error) {
	rows, err := d.Exec(ctx, "SELECT user_id, cp FROM guild_member_cp WHERE guild_id = $1;", guildID)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for _, r := range rows.Rows() {
		out[r.String("user_id")] = r.Int64("cp")
	}
	return out, nil
}

// Contribution is a donation requested by the client.
type Contribution struct {
	Kind     string // KindGuildSkill or KindGuardianSummon
	SkillID  int32  // guild skill (0 for the summon)
	Resource int32  // ResourceZel or ResourceKarma
	Bonus    bool   // bonus button (next batch: no bonus offer served)
}

// ContributionResult is what the donation did.
type ContributionResult struct {
	Paid       int64 // zel or karma taken from the player
	CP, Tokens int64
	LevelUp    bool  // the skill went up a level
	Summoned   int32 // group of the summoned guardian, 0 otherwise
}

// Contribute makes a donation, in transaction tx. Non-empty why: the rejection to show, nothing
// was written. st is the state read in the same transaction.
func Contribute(ctx context.Context, tx db.Database, c *Content, st ResearchState, userID string, k Contribution, now int64) (res ContributionResult, why string, err error) {
	w, ok := c.Window(k.Kind)
	if !ok {
		return res, "This research is not available.", nil
	}
	if k.Resource != ResourceZel && k.Resource != ResourceKarma {
		return res, "Unknown contribution.", nil
	}
	uw := st.Windows[k.Kind]
	if k.Resource == ResourceZel && uw.Zel+int64(w.ZelPerCont) > int64(w.ZelLimit) ||
		k.Resource == ResourceKarma && uw.Karma+int64(w.KarmaPerCont) > int64(w.KarmaLimit) {
		return res, "You have reached the contribution limit. It resets soon.", nil
	}

	// What the research still requires.
	var progress SkillProgress
	var needZel, needKarma int64
	switch k.Kind {
	case KindGuildSkill:
		progress = st.Skills[k.SkillID]
		if c.MemberSkillMax(k.SkillID) == 0 {
			return res, "Unknown Guild skill.", nil
		}
		row, ok := c.MemberSkillAt(k.SkillID, progress.Level+1)
		if !ok {
			return res, "This Guild skill is at its highest level.", nil
		}
		if st.GuildLevel < row.GuildLevel {
			return res, "Your Guild level is too low for this skill.", nil
		}
		needZel, needKarma = row.Zel, row.Karma
	case KindGuardianSummon:
		if int32(len(st.Guardians)) >= c.Research.Rates.BaseGuardianLimit {
			return res, "Your Guild already has the maximum number of Guardians.", nil
		}
		progress = st.Summon
		needZel, needKarma = c.Research.Rates.GuardianSummonZel, c.Research.Rates.GuardianSummonKar
	default:
		return res, "This research is not available.", nil
	}
	amount, column, cpRate := int64(w.ZelPerCont), "zel", int64(c.Research.Rates.ZelPerCP)
	have, need := progress.Zel, needZel
	if k.Resource == ResourceKarma {
		amount, column, cpRate = int64(w.KarmaPerCont), "karma", int64(c.Research.Rates.KarmaPerCP)
		have, need = progress.Karma, needKarma
	}
	if have >= need {
		return res, "This research needs no more of that resource.", nil
	}
	paid, err := tx.Exec(ctx, "UPDATE user_info SET "+column+" = "+column+" - $1 WHERE id = $2 AND "+column+" >= $1;", amount, userID)
	if err != nil {
		return res, "", err
	}
	if paid.AffectedRows() == 0 {
		if k.Resource == ResourceZel {
			return res, "Not enough Zel.", nil
		}
		return res, "Not enough Karma.", nil
	}
	res.Paid = amount

	// The donation counts in the player's window.
	zc, kc := uw.Zel, uw.Karma
	if k.Resource == ResourceZel {
		zc += amount
	} else {
		kc += amount
	}
	if _, err := tx.Exec(ctx, "INSERT OR REPLACE INTO guild_research_user (user_id, kind, window_start, zel, karma)"+
		" VALUES ($1, $2, $3, $4, $5);", userID, k.Kind, uw.Start, zc, kc); err != nil {
		return res, "", err
	}

	// The research progresses; a level passes when the requested zel and karma are gathered.
	if k.Resource == ResourceZel {
		progress.Zel += amount
	} else {
		progress.Karma += amount
	}
	if progress.Zel >= needZel && progress.Karma >= needKarma {
		progress.Zel -= needZel
		progress.Karma -= needKarma
		switch k.Kind {
		case KindGuildSkill:
			progress.Level++
			res.LevelUp = true
			if next, more := c.MemberSkillAt(k.SkillID, progress.Level+1); !more {
				progress.Zel, progress.Karma = 0, 0
			} else {
				// The excess carries over to the next level, without exceeding what it requires.
				progress.Zel, progress.Karma = min(progress.Zel, next.Zel), min(progress.Karma, next.Karma)
			}
		case KindGuardianSummon:
			group := pickGuardian(c, st.Guardians)
			if _, err := addGuardian(ctx, tx, st.GuildID, group); err != nil {
				return res, "", err
			}
			res.Summoned = group
			progress.Zel, progress.Karma = 0, 0
		}
	}
	if _, err := tx.Exec(ctx, "INSERT OR REPLACE INTO guild_research (guild_id, kind, skill_id, level, zel, karma)"+
		" VALUES ($1, $2, $3, $4, $5, $6);", st.GuildID, k.Kind, k.SkillID, progress.Level, progress.Zel, progress.Karma); err != nil {
		return res, "", err
	}

	// Contribution points and guild tokens.
	res.CP = amount / cpRate
	res.Tokens = res.CP / int64(c.Research.Rates.CPPerToken)
	if res.CP > 0 {
		if _, err := tx.Exec(ctx, "INSERT INTO guild_member_cp (guild_id, user_id, cp) VALUES ($1, $2, $3)"+
			" ON CONFLICT (guild_id, user_id) DO UPDATE SET cp = cp + excluded.cp;", st.GuildID, userID, res.CP); err != nil {
			return res, "", err
		}
	}
	if res.Tokens > 0 {
		if _, err := tx.Exec(ctx, "UPDATE user_info SET guild_tokens = MIN(guild_tokens + $1, $2) WHERE id = $3;",
			res.Tokens, MaxGuildTokens, userID); err != nil {
			return res, "", err
		}
	}
	return res, "", nil
}

// MaxGuildTokens is the cap of a player's guild tokens.
const MaxGuildTokens = 999_999_999

// pickGuardian returns the guardian of a summon: the first element the guild does not have
// (rank 01), otherwise a rank it does not have, otherwise any one.
func pickGuardian(c *Content, have []Guardian) int32 {
	owned := map[int32]bool{}
	elems := map[int32]bool{}
	for _, g := range have {
		owned[g.Group] = true
		elems[g.Group/100] = true
	}
	for _, g := range c.Guardians.Groups {
		if !elems[g.ID/100] {
			return g.ID
		}
	}
	var free []int32
	for _, g := range c.Guardians.Groups {
		if !owned[g.ID] {
			free = append(free, g.ID)
		}
	}
	if len(free) == 0 {
		for _, g := range c.Guardians.Groups {
			free = append(free, g.ID)
		}
	}
	return free[rand.IntN(len(free))]
}

// ResetWindow handles GuildUpgrade, the reset of the player's donations for a research type,
// for the window's gems. Non-empty why: the rejection.
func ResetWindow(ctx context.Context, tx db.Database, c *Content, userID, kind string, now int64) (string, error) {
	w, ok := c.Window(kind)
	if !ok {
		return "This research is not available.", nil
	}
	if w.GemCost > 0 {
		paid, err := tx.Exec(ctx, "UPDATE user_info SET gems = gems - $1 WHERE id = $2 AND gems >= $1;", w.GemCost, userID)
		if err != nil {
			return "", err
		}
		if paid.AffectedRows() == 0 {
			return "Not enough Gems.", nil
		}
	}
	start, _ := WindowBounds(now, w)
	_, err := tx.Exec(ctx, "INSERT OR REPLACE INTO guild_research_user (user_id, kind, window_start, zel, karma)"+
		" VALUES ($1, $2, $3, 0, 0);", userID, kind, start)
	return "", err
}
