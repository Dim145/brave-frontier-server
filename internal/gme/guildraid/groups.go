package guildraid

// The response blocks of the research center and of the guardians. Keys and fields found in
// libgame.so (GameResponseParser::getResponseObject, 0x1392568, and the readParam of each
// class); the client reads any block in any response and every value is a string.

import (
	"strconv"
	"strings"
)

// Block keys.
const (
	GroupMemberSkillMst      = "fDLao3cs" // GuildMemberSkillMstResponse
	GroupMemberSkill         = "dag38b71" // GuildMemberSkillResponse
	GroupRestriction         = "by8ad3ga" // GuildContributionRestrictionResponse
	GroupRestrictionMst      = "d3gaby8a" // GuildContributionRestrictionMstResponse
	GroupContributionBonus   = "zw8zo15D" // GuildUserContributionBonusResponse
	GroupRatesMst            = "BgawIieF" // GuildRatesMstResponse
	GroupGuardianSummon      = "asl26Gjz" // GuildGuardianSummonResponse
	GroupGuardianSkill       = "FxewAaR2" // GuildGuardianSkillResponse
	GroupGuardianGroupInfo   = "m67Di3wq" // GuildGuardianGroupInfoResponse
	GroupGuardianPartInfo    = "m3hq3kLc" // GuildGuardianPartInfoResponse
	GroupGuardianGroupMst    = "37uDa81B" // GuildGuardianGroupMstResponse
	GroupGuardianGroupLvMst  = "p3Axq56b" // GuildGuardianGroupLevelMstResponse
	GroupGuardianPartMst     = "83Bda1Bv" // GuildGuardianPartMstResponse
	GroupGuardianPartLvMst   = "TNTSQNCT" // GuildGuardianPartLevelMstResponse
	GroupGuardianPassiveMst  = "H04AphFP" // GuildGuardianPassiveSkillMstResponse
	GroupGuardianSkillGrMst  = "zCe38bie" // GuildGuardianSkillGroupMstResponse
	GroupGuardianSkillGrLv   = "HwCngVzI" // GuildGuardianSkillGroupLevelMstResponse
	GroupGuardianSkillMst    = "zwDqib73" // GuildGuardianSkillMstResponse
	GroupGuardianSkillLvMst  = "88bDa1bw" // GuildGuardianSkillLevelMstResponse
	GroupGuardianSkillAIMst  = "bVe381bC" // GuildGuardianSkillAIMstResponse
	GroupResourceMst         = "5MJd7t6F" // ResourceMstResponse (SAM animation files)
	GroupTeamInfo            = "fEi17cnx" // UserTeamInfoResponse
	GroupMapMst              = "z3aid2b7" // GuildRaidMapMstResponse
	GroupMapPointMst         = "hei2Bawq" // GuildRaidMapPointMstResponse
	GroupMapRouteMst         = "p76Dci3b" // GuildRaidMapRouteMstResponse
	GroupBattleMap           = "7boad17y" // GuildRaidBattleMapResponse
	GroupOutpostBuffMst      = "fGhi37w9" // GuildRaidOutpostBuffMstResponse
	GroupBattleLog           = "M9ctnu4Q" // GuildRaidBattleLogListResponse
	GroupChatLog             = "em4noAR5" // SGChatLogInfoListResponse
	GroupGuildMembers        = "csIuech30"
	guardianAnimeDir         = "unit_sam/"
	guardianAnimeSheetSuffix = "_256x256"
)

type row = map[string]string

func i32(v int32) string { return strconv.FormatInt(int64(v), 10) }
func i64(v int64) string { return strconv.FormatInt(v, 10) }

func b01(v bool) string {
	if v {
		return "1"
	}
	return "0"
}

// MstGroups returns the tables of the research center and of the guardians.
func MstGroups(c *Content) map[string]any {
	out := map[string]any{}
	var ms []row
	for _, s := range c.Research.MemberSkills {
		ms = append(ms, row{"ibY38bDn": i32(s.ID), "D9wXQI2V": i32(s.Level), "osidufj5": i32(s.GuildLevel),
			"Najhr8m6": i64(s.Zel), "HTVh8a65": i64(s.Karma), "38Baj1Mq": i32(s.Gems),
			"hjAy9St3": i32(s.ProcessID), "2Smu5Mtq": s.ProcessParam})
	}
	out[GroupMemberSkillMst] = ms
	var rm []row
	for _, w := range c.Research.Windows {
		rm = append(rm, row{"ba91D10a": i32(w.StartHour), "ba3Dba91": i32(w.Hours), "Najhr8m6": i32(w.ZelLimit),
			"HTVh8a65": i32(w.KarmaLimit), "z3bD10bu": i32(w.GemCost), "cEsJzMhy": i32(w.ZelPerCont),
			"yba3la1b": i32(w.KarmaPerCont), "b8aMhyLs": i32(w.GemPerCont), "h6UL9A1B": w.Kind})
	}
	out[GroupRestrictionMst] = rm
	r := c.Research.Rates
	out[GroupRatesMst] = []row{{"0C8LeMY5": i32(r.ZelPerCP), "OR4hDDqX": i32(r.KarmaPerCP), "7BCoN1QU": i32(r.CPPerToken),
		"5bgAlcTW": i32(r.GemPerCP), "b8a2639b": i64(r.GuardianSummonZel), "8ry3BGj8": i64(r.GuardianSummonKar),
		"B6aKlg71": i32(r.BaseGuardianLimit)}}

	g := c.Guardians
	var groups, glv, parts, plv, pas, sgr, sgl, sk, skl, ai, res []row
	for _, x := range g.Groups {
		groups = append(groups, row{"3Da8bm3b": i32(x.ID), "iXvbWEyO": i32(x.FusionType), "EI1DF8Yt": i32(x.MaxLevel)})
	}
	for _, x := range g.GroupLevels {
		glv = append(glv, row{"3Da8bm3b": i32(x.Group), "D9wXQI2V": i32(x.Level), "P_REQ_EXP": i64(x.Exp), "osidufj5": i32(x.GuildLevel)})
	}
	anime := map[string]bool{}
	for _, p := range g.Parts {
		body := "PART"
		if p.Main {
			body = "MAIN"
		}
		parts = append(parts, row{"R3DqBi3b": i32(p.ID), "3Da8bm3b": i32(p.Group), "7Hf3DnVj": body,
			"7ofj5xa1": i32(p.Rare), "9i2xhMaJ": i32(p.Sex), "9PsmH7tz": i32(p.Series), "07nTrLdD": i32(p.Tribe),
			"xP9oi5Z2": i32(p.Kind), "iNy0ZU5M": i32(p.Element), "eyUo6a8c": p.EffectFrame, "6Aou5M9r": p.DamageFrame,
			"J2hPXGo5": i32(p.MoveSpeed), "mv4o39Uz": i32(p.AttackMoveType), "h2L1YI90": i32(p.BackMoveType),
			"XE7Yi5c3": i32(p.SkillMoveType), "jFX0a7qe": p.MoveOffset, "i74vGUFa": p.AiID, "XuJL4pc5": i32(p.DispOrder),
			"2EF0d6ue": p.ImgAnime, "QqfI9mM4": p.ImgCgg, "0QxL2is7": p.ImgCgs, "7i386ba8": p.ImgCgsAtk,
			"5aT5KXod": p.ImgScale, "6z54rgb3": p.DetailImgPos, "3BpHN6VD": p.HpDispPos, "Lkh6gYkT": p.CursorDispPos,
			"3g8PW6x0": p.Position, "Gd4NS7H6": i32(p.AdjustExp), "eW3bdR83": p.PassiveSkills, "8GNxt1XE": p.TargetArea,
			"2gZIRQ7D": i32(p.ZOrder), "oMGC3hW0": i32(p.MaxActCount), "m4EK7Gt6": i32(p.MinActCount),
			"6fwL59FT": p.ActRate, "G5n7InOg": i32(p.ResistGroup), "5uzOf758": i32(p.DropCheckCount)})
		// The client looks up the animation by its name without extension
		// (GuildRaidBattleStartScene::downloadFiles cuts img_anime at the dot), and downloads
		// img_anime as is through monster/img/ (GameScene::requestMissionPartsMstFiles), as for
		// raid bosses.
		if name, _, _ := strings.Cut(p.ImgAnime, "."); name != "" && !anime[name] {
			anime[name] = true
			res = append(res, animeResources(name)...)
		}
	}
	for _, x := range g.PartLevels {
		plv = append(plv, row{"tqGUGlru": i32(x.ID), "G5n7InOg": i32(x.ResistGroup), "D9wXQI2V": i32(x.Level),
			"CEeqs63b": x.BadStateResists, "Y6bd4fXp": x.DebuffResist, "jm6JSK2D": x.DamageResist})
	}
	for _, x := range g.Passives {
		pas = append(pas, row{"4m16ttn0": i32(x.ID), "Jdbj9S28": i32(x.Group), "D9wXQI2V": i32(x.Level),
			"t5R47iwj": x.ProcessParam, "hjAy9St3": x.ProcessID})
	}
	for _, x := range g.SkillGroups {
		sgr = append(sgr, row{"yu35Bdwr": i32(x.ID), "t5R47iwj": x.Params, "y8WXGps6": i32(x.AiGroup), "j3hpz537": x.Power})
	}
	for _, x := range g.SkillGroupLevels {
		sgl = append(sgl, row{"d07ewqx5": i32(x.ID), "yu35Bdwr": i32(x.Group), "3NbeC8AB": i32(x.Level),
			"GjmR04Vf": i64(x.Karma), "ScyFz1D8": i64(x.Zel), "jf4udL7d": i32(x.GuildLevel)})
	}
	for _, x := range g.Skills {
		sk = append(sk, row{"fu73ghxq": i32(x.ID), "yu35Bdwr": i32(x.Group), "hjAy9St3": i32(x.ProcessType),
			"moWQ30GH": i32(x.TargetType), "IZt73kLG": x.TargetArea, "I7cmtqW8": i32(x.MoveMotion),
			"K2i8emcH": i32(x.AtkMotion), "diGe6u21": i32(x.NameDispFrame), "eyUo6a8c": x.EffectFrame,
			"6Aou5M9r": x.DamageFrame, "qYCx73y2": i32(x.StartFrame), "9pXSKmn1": i32(x.Wait), "iNy0ZU5M": i32(x.Element)})
	}
	for _, x := range g.SkillLevels {
		skl = append(skl, row{"oT3aeqb3": i32(x.ID), "fu73ghxq": i32(x.Skill), "3NbeC8AB": i32(x.Level), "2Smu5Mtq": x.Params})
	}
	for _, x := range g.SkillAI {
		ai = append(ai, row{"irIzPQhb": i32(x.ID), "y8WXGps6": i32(x.AiGroup), "yu18xScw": i32(x.Priority),
			"4xctV8gF": x.Target, "VBj9u0ot": x.SearchTerm, "Hhgi79M1": i32(x.ActionID), "ug9xV4Fz": i32(x.Percent)})
	}
	put := func(k string, v []row) {
		if len(v) > 0 {
			out[k] = v
		}
	}
	put(GroupGuardianGroupMst, groups)
	put(GroupGuardianGroupLvMst, glv)
	put(GroupGuardianPartMst, parts)
	put(GroupGuardianPartLvMst, plv)
	put(GroupGuardianPassiveMst, pas)
	put(GroupGuardianSkillGrMst, sgr)
	put(GroupGuardianSkillGrLv, sgl)
	put(GroupGuardianSkillMst, sk)
	put(GroupGuardianSkillLvMst, skl)
	put(GroupGuardianSkillAIMst, ai)
	put(GroupResourceMst, res)
	var maps, points, routes []row
	for _, m := range c.Raid.Maps {
		maps = append(maps, row{"H9sx5D08": i32(m.ID), "0QyCU1dR": m.Name, "b5VveUd8": m.Images,
			"d54Z3hUc": m.WholeStart, "sdE1oku7": m.WholeEnd, "U0s6Wkoq": m.DisplayStart, "W4QdZ6pE": m.DisplayEnd})
		for _, p := range m.Points {
			points = append(points, row{"me7eDiXs": i32(p.ID), "H9sx5D08": i32(m.ID), "s35idar9": p.Name,
				"SnNtTh51": i32(p.X), "M6C1aXfR": i32(p.Y), "yg3aEnv3": p.BattleImg, "6Bd1nc83": p.BattleEffect,
				"P_NORMAL_BATLE_BGM": p.BattleBgm, "MboL127V": p.BossBgm, "1ZF3zLrC": p.Type})
		}
		for _, r := range m.Routes {
			routes = append(routes, row{"K38bDa1g": i32(r.ID), "Sd3wbe8B": i32(r.From), "TyB28adb": i32(r.To),
				"g3Dq48Bz": b01(r.TwoWay), "ix03u73b": b01(r.Teleport)})
		}
	}
	put(GroupMapMst, maps)
	put(GroupMapPointMst, points)
	put(GroupMapRouteMst, routes)
	// The outpost bonuses (never with GuildRaidMissionBattleStart: its constructor does not
	// initialize the status set by drawBuffIcons).
	var buffs []row
	for _, b := range c.Raid.OutpostBuffs {
		buffs = append(buffs, row{"Jq2sQQJd": i32(b.ID), "5D3xa9b8": "1", "1ZF3zLrC": b.Kind,
			"57Di16we": b.PosProcess, "yuD28ib2": b.PosParam, "R29hg3Em": b.NegProcess, "u8dsA83b": b.NegParam,
			"ty83Awb7": b.DefaultProcess, "mu8D173G": b.DefaultParam, "173Gmu8D": b.Icons})
	}
	put(GroupOutpostBuffMst, buffs)
	// The objectives: the map shows a banner strip per objective reached and reads its title
	// without a check (GuildRaidFieldScene::drawSlideQuestNotification).
	for k, v := range QuestMstGroups(c) {
		out[k] = v
	}
	return out
}

// animeResources returns the files of a guardian SAM animation (unit_sam/<name>/), which
// GameScene::requestSAMFilesFromResourceMst (0x160e874) looks up by name in ResourceMst.
func animeResources(name string) []row {
	dir := guardianAnimeDir + name + "/" + name
	out := []row{{"02eYbcSD": name + "_sam", "ZwstRU92": dir + ".sam"}}
	for i := 1; i <= 5; i++ {
		suffix := guardianAnimeSheetSuffix + ".png"
		if i > 1 {
			suffix = guardianAnimeSheetSuffix + "_" + strconv.Itoa(i) + ".png"
		}
		out = append(out, row{"02eYbcSD": name + "_" + strconv.Itoa(i), "ZwstRU92": dir + suffix})
	}
	return out
}

// StateGroups returns the state of the guild and of the player in the research center.
func StateGroups(c *Content, st ResearchState, now int64) map[string]any {
	out := map[string]any{}
	var skills []row
	for _, id := range c.MemberSkillIDs() {
		// The level IN RESEARCH (acquired + 1): the client reads the row of that level and
		// describes the acquired one as "level − 1" (GuildResearchListScene::setupMemberSkillFrame,
		// 0x1e5bb6c). At the highest level: that level, its donations complete.
		p := st.Skills[id]
		lv, zel, karma := p.Level+1, p.Zel, p.Karma
		lock := false
		if m, ok := c.MemberSkillAt(id, lv); ok {
			lock = st.GuildLevel < m.GuildLevel
		} else if m, ok := c.MemberSkillAt(id, p.Level); ok {
			lv, zel, karma = p.Level, m.Zel, m.Karma
		}
		skills = append(skills, row{"ibY38bDn": i32(id), "3NbeC8AB": i32(lv), "Najhr8m6": i64(zel),
			"HTVh8a65": i64(karma), "38bdtu1j": b01(lock)})
	}
	if len(skills) > 0 {
		out[GroupMemberSkill] = skills
	}
	var restr []row
	for _, w := range c.Research.Windows {
		uw := st.Windows[w.Kind]
		left := uw.End - now
		if left < 0 {
			left = 0
		}
		restr = append(restr, row{"h6UL9A1B": w.Kind, "ba3Dba91": i32(w.Hours), "Najhr8m6": i32(w.ZelLimit),
			"HTVh8a65": i32(w.KarmaLimit), "z3bD10bu": i32(w.GemCost), "idRYSXQR": i64(uw.Zel),
			"dHODYWyi": i64(uw.Karma), "fE2d6ivS": i64(left), "cEsJzMhy": i32(w.ZelPerCont),
			"yba3la1b": i32(w.KarmaPerCont), "b8aMhyLs": i32(w.GemPerCont)})
	}
	out[GroupRestriction] = restr
	out[GroupGuardianSummon] = []row{{"Najhr8m6": i64(st.Summon.Zel), "HTVh8a65": i64(st.Summon.Karma),
		"mn5Tj3fz": "0", "20qd9shE": "0", "Al1icBG": ""}}
	out[GroupGuardianGroupInfo], out[GroupGuardianPartInfo] = GuardianGroups(c, st.Guardians)
	var gsk []row
	for i, x := range c.Guardians.SkillGroups {
		gsk = append(gsk, row{"mXlvqgFU": strconv.Itoa(i + 1), "yu35Bdwr": i32(x.ID), "D9wXQI2V": "1",
			"Najhr8m6": "0", "HTVh8a65": "0", "38bdtu1j": "0"})
	}
	if len(gsk) > 0 {
		out[GroupGuardianSkill] = gsk
	}
	return out
}

// GuardianGroups returns the guild's guardians (GuildGuardianGroupInfo) and their parts
// (GuildGuardianPartInfo); the id of a part is the guardian's × 10 + its rank.
func GuardianGroups(c *Content, gs []Guardian) (groups, parts []row) {
	groups, parts = []row{}, []row{}
	for _, g := range gs {
		// iXvbWEyO at 0: a free guardian. GuildGuardianGroupInfoList::getAvailableCount
		// (0x1c8f1cc) counts only those; otherwise the research center list stays empty.
		groups = append(groups, row{"vn83gRn8": i64(g.ID), "3Da8bm3b": i32(g.Group), "iXvbWEyO": "0",
			"1ZF3zLrC": "1", "D9wXQI2V": i32(g.Level), "d96tuT2E": i64(g.Exp), "gQInj3H6": i64(g.Exp)})
		st, _ := c.StatAt(g.Group, g.Level)
		for i, p := range c.PartsOf(g.Group) {
			hp, atk, def, rec := st.HP, st.Atk, st.Def, st.Rec
			if !p.Main {
				hp, atk, def, rec = hp/2, atk/2, def/2, rec/2
			}
			parts = append(parts, row{"C4Bjk2wp": i64(g.ID*10 + int64(i) + 1), "vn83gRn8": i64(g.ID),
				"R3DqBi3b": i32(p.ID), "e7DK0FQT": i64(hp), "67CApcti": i64(atk), "q08xLEsy": i64(def),
				"PWXu25cg": i64(rec), "6c3vHQJY": p.SkillSlots})
		}
	}
	return groups, parts
}

// Merge combines response blocks (the last ones win).
func Merge(parts ...map[string]any) map[string]any {
	out := map[string]any{}
	for _, p := range parts {
		for k, v := range p {
			out[k] = v
		}
	}
	return out
}

// SkillSlotPowers returns the powers of the slots of a part ("1:L,2:M,3:H").
func SkillSlotPowers(slots string) map[int]string {
	out := map[int]string{}
	for _, s := range strings.Split(slots, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(s), ":")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(k)
		if err == nil {
			out[n] = v
		}
	}
	return out
}
