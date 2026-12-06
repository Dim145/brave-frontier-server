package social

// Port of gme/handlers/FriendGet.cpp: FriendGet (2o4axPIC), the "Choose a Helper" screen
// before a mission (and after MissionEnd), and gme::buildHelperLists, declared in
// Relations.hpp: the two helper lists as FriendGet sends them, which other responses
// attach too (UnitMix, UnitEvo, UnitOmniEvo, UnitFavorite).

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("FriendGet", FriendGet)
	// gme::buildHelperLists is defined here in C++: the core, which cannot import this
	// package, holds it in a variable (internal/gme/relations.go).
	gme.BuildHelperLists = BuildHelperLists
}

// BuildHelperLists is gme::buildHelperLists(database, identity), the helper choice
// (xZH6EIQ7) and the social list (tojMy68W), plus the Honor rates (6e4b7sQt).
// database can be the caller's open transaction.
//
// THE TWO LISTS DO NOT CARRY THE SAME SET: an NPC friend whose evolution line no longer
// reaches the player's rarity disappears from the CHOICE but stays in the SOCIAL list,
// where the player sees it and can remove it.
//
// ISO C++: a DrogonDbException along the way is logged and the response goes out as
// already filled (with the Honor rates); any other exception leaves.
func BuildHelperLists(ctx context.Context, database db.Database, identity gme.UserIdentity) (packets.FriendGetResp, error) {
	var resp packets.FriendGetResp

	caught, err := catchDb(func() error { return buildHelperLists(ctx, database, identity, &resp) })
	if err != nil {
		return packets.FriendGetResp{}, err
	}
	if caught != nil {
		logWarn("FriendGet: roster query failed: " + caught.Msg)
	}

	// What each of these cards is worth (6e4b7sQt): a singleton the client sets to "0" when
	// it is built; the choice this response draws is its only reader.
	resp.FriendPointInfo = gme.FriendPointInfo()
	return resp, nil
}

// buildHelperLists is the body of the try of gme::buildHelperLists, which fills resp step
// by step.
func buildHelperLists(ctx context.Context, database db.Database, identity gme.UserIdentity, resp *packets.FriendGetResp) error {
	userID := identity.UserID

	peak, err := gme.GetPlayerPeak(ctx, database, identity)
	if err != nil {
		return err
	}
	// The WHOLE list: staleness is decided friend by friend.
	roster, err := gme.LoadFriendRoster(ctx, database, identity, false)
	if err != nil {
		return err
	}
	loginTimestamp := int32(gme.UnixNow()) // static_cast<int32_t>(std::time(nullptr))

	for _, mate := range roster {
		unit := gme.FriendUnitFor(mate, peak)
		if unit.UnitID == 0 {
			logWarn("FriendGet: " + mate.HandleName + " has unknown chain base " +
				itoa(mate.BaseUnitID) + "; skipped rather than sent half-built")
			continue
		}

		// Does this friend still keep up? Otherwise, it leaves the choice only.
		stale := gme.ChainTopRarity(mate.BaseUnitID) < peak.Rarity
		if stale {
			continue
		}

		// ReinforcementInfo (xZH6EIQ7): the helper choice.
		var ri packets.ReinforcementInfo
		ri.UserID = mate.FriendID
		ri.HandleName = mate.HandleName
		ri.TeamLv = 999
		ri.TargetLv = packets.I32Str(unit.Level)
		// MUST be 1: existTypeOK accepts nothing else, and that is what pays a friend's Honor
		// rate rather than a stranger's.
		ri.FriendType = 1
		ri.LastLoginDate = packets.I32Str(loginTimestamp)
		ri.UnitID = packets.I32Str(unit.UnitID)
		ri.BaseHp = packets.I32Str(unit.BaseHp)
		ri.BaseAtk = packets.I32Str(unit.BaseAtk)
		ri.BaseDef = packets.I32Str(unit.BaseDef)
		ri.BaseHeal = packets.I32Str(unit.BaseRec)
		ri.FriendPoint = packets.I32Str(gme.KHonorPerFriendHelper)
		ri.NormalFriendPoint = packets.I32Str(gme.KHonorPerNormalHelper)
		ri.SkillID = packets.I32Str(unit.BbID)
		ri.SkillLv = packets.I32Str(unit.BbLvl)
		ri.ExtraSkillID = packets.I32Str(unit.SbbID)
		ri.ExtraSkillLv = packets.I32Str(unit.SbbLvl)
		ri.UnitTypeID = packets.I32Str(unit.UnitTypeID)
		ri.Element = itoa(unit.Element)
		ri.UserUnitID = packets.I32Str(gme.KFriendUnitIDBase + int32(len(resp.ReinforceInfo)))
		// The helper's SPHERES (Ge8Yo32T is setEquipItemID), STORED and not rerolled; the
		// second slot opens at 7 stars.
		ri.EquipitemID = packets.I32Str(mate.Sphere1)
		if unit.Rarity >= gme.KSecondSphereRarity {
			ri.EquipitemId2 = packets.I32Str(mate.Sphere2)
		} else {
			ri.EquipitemId2 = 0
		}
		resp.ReinforceInfo = append(resp.ReinforceInfo, ri)
	}

	// The social list, through the constructor shared by all friend responses (tojMy68W
	// replaces everything); it also carries the requests (types 2 and 3).
	if err := gme.ExpireStaleRequests(ctx, database, userID); err != nil {
		return err
	}
	friends, err := gme.BuildSocialList(ctx, database, identity, nil)
	if err != nil {
		return err
	}
	resp.FriendInfo = friends

	// REAL PLAYERS IN THE CHOICE: friends at the very top (friend rate), a few recently
	// active strangers after the NPC list.
	realSlot := int32(0)
	var realFriends []packets.ReinforcementInfo
	relations, err := gme.LoadRelations(ctx, database, userID)
	if err != nil {
		return err
	}
	for _, rel := range relations {
		if rel.State != gme.KRelFriend {
			continue
		}
		// A friend on the other side of the Sandbox line stays in the social list but does
		// not lend a helper.
		same, err := gme.Sandbox.SamePool(ctx, database, userID, rel.OtherID)
		if err != nil {
			return err
		}
		if !same {
			continue
		}
		card, ok, err := gme.LoadPlayerCard(ctx, database, rel.OtherID)
		if err != nil {
			return err
		}
		if ok {
			realFriends = append(realFriends, gme.ReinforcementFromCard(card, gme.KRelFriend, gme.KRealHelperUnitIDBase+realSlot))
			realSlot++
		}
	}
	resp.ReinforceInfo = append(realFriends, resp.ReinforceInfo...)

	// THE PLAYER'S UNITS (squad 10): no Honor, the cards say 0. Each also has a friend row
	// of priority 2 under its id, which the social list, the counters and the gift list
	// skip; the choice thus ranks it with the friends. NOT a favorite (ticket #142).
	var ownUnits []packets.ReinforcementInfo
	ownSlot := int32(0)
	cards, err := gme.LoadOwnHelperCards(ctx, database, userID)
	if err != nil {
		return err
	}
	for _, card := range cards {
		ri := gme.ReinforcementFromCard(card, 0, gme.KOwnHelperUnitIDBase+ownSlot)
		ownSlot++
		ri.FriendPoint = 0
		ri.NormalFriendPoint = 0
		ownUnits = append(ownUnits, ri)

		row := gme.FriendInfoFromCard(card, gme.KRelFriend, nil)
		row.Favorite = 0
		row.Priority = 2
		resp.FriendInfo = append(resp.FriendInfo, row)
	}
	resp.ReinforceInfo = append(ownUnits, resp.ReinforceInfo...)
	strangers, err := gme.UnrelatedPlayers(ctx, database, userID, gme.KRealStrangerCount, true)
	if err != nil {
		return err
	}
	for _, card := range strangers {
		resp.ReinforceInfo = append(resp.ReinforceInfo, gme.ReinforcementFromCard(card, 0, gme.KRealHelperUnitIDBase+realSlot))
		realSlot++
	}

	// A stranger card, shared by the developer encounter and the suggestions. STRANGERS GO
	// IN THE CHOICE ONLY: in the social list, they would suppress the post-mission "add as
	// friend?" prompt. friend_type is not 1 there.
	addStranger := func(who gme.FriendRow, userUnitID int32) bool {
		unit := gme.FriendUnitFor(who, peak)
		if unit.UnitID == 0 {
			return false
		}

		var ri packets.ReinforcementInfo
		ri.UserID = who.FriendID
		ri.HandleName = who.HandleName
		ri.TeamLv = 999
		ri.TargetLv = packets.I32Str(unit.Level)
		ri.FriendType = 0 // a stranger, for now
		ri.LastLoginDate = packets.I32Str(loginTimestamp)
		ri.UnitID = packets.I32Str(unit.UnitID)
		ri.BaseHp = packets.I32Str(unit.BaseHp)
		ri.BaseAtk = packets.I32Str(unit.BaseAtk)
		ri.BaseDef = packets.I32Str(unit.BaseDef)
		ri.BaseHeal = packets.I32Str(unit.BaseRec)
		// Both at a stranger's rate.
		ri.FriendPoint = packets.I32Str(gme.KHonorPerNormalHelper)
		ri.NormalFriendPoint = packets.I32Str(gme.KHonorPerNormalHelper)
		ri.SkillID = packets.I32Str(unit.BbID)
		ri.SkillLv = packets.I32Str(unit.BbLvl)
		ri.ExtraSkillID = packets.I32Str(unit.SbbID)
		ri.ExtraSkillLv = packets.I32Str(unit.SbbLvl)
		ri.UnitTypeID = packets.I32Str(unit.UnitTypeID)
		ri.Element = itoa(unit.Element)
		ri.UserUnitID = packets.I32Str(userUnitID)
		// A STRANGER's kit is rolled on the spot, seeded by their id: what the choice shows is
		// what recruitFriend will fix.
		spheres := gme.RollFriendSpheres(who.FriendID, gme.ChainTopRarity(who.BaseUnitID))
		ri.EquipitemID = packets.I32Str(spheres.First)
		if unit.Rarity >= gme.KSecondSphereRarity {
			ri.EquipitemId2 = packets.I32Str(spheres.Second)
		} else {
			ri.EquipitemId2 = 0
		}
		resp.ReinforceInfo = append(resp.ReinforceInfo, ri)
		return true
	}

	// A single day key for the whole response.
	day := gme.GiftToday()

	// THE DEVELOPER ENCOUNTER OF THE DAY, at the head of the strangers.
	if met, ok := gme.DevEncounterFor(roster, userID, day); ok {
		asRow := gme.FriendRow{FriendID: gme.DevFriendID(met), HandleName: met.Name, BaseUnitID: met.BaseUnitID, IsDev: 1, Favorite: 0}
		if addStranger(asRow, gme.KEncounterUnitID) {
			logInfo("FriendGet: " + met.Name + " is out there today, fielding " + met.Unit)
		}
	}

	// THE OTHER SUMMONERS: without them, the post-mission friend prompt would never
	// come.
	offered := int32(0)
	for _, who := range gme.StrangerSuggestions(roster, userID, day, peak) {
		if addStranger(who, gme.KStrangerUnitIDBase+offered) {
			offered++
		}
	}

	logInfo("FriendGet: " + itoa(len(resp.ReinforceInfo)) + " pickable (" +
		itoa(offered) + " stranger(s)) of " + itoa(len(resp.FriendInfo)) +
		" friend(s) for " + userID + " at peak r" + itoa(peak.Rarity) + " lv " + itoa(peak.Level))
	return nil
}

// FriendGet is HANDLEF(FriendGet), a request with only an identity.
func FriendGet(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FriendGet: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FriendGetReq
	_ = handlers.ReadRequest("FriendGet", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp, err := gme.BuildHelperLists(ctx, handlers.TheDb(), identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}
