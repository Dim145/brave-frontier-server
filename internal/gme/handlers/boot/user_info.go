package boot

// Port of gme/handlers/UserInfo.cpp: UserInfo (GetUserInfo, iVgUrp46), the full
// snapshot of the player at login. Aggregator: it reads almost every domain, through
// internal/gme and the modules of the other batches (internal/gme/<domain>);
// gme::dungeonKeyState is defined in DungeonKey.cpp (internal/gme/handlers/mission).

import (
	"context"
	"slices"
	"strconv"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/challenge"
	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/handlers/mission"
	"bfserver/internal/gme/inventory"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/gme/raid"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("UserInfo", UserInfo) }

// UserInfo ports HANDLEF(UserInfo).
func UserInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.UserInfoReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		fmte := err.Error()
		logDebug("Gme UserInfo Error during JSON read: " + fmte)
		return handlers.Error("Deserialization error", fmte), nil
	}

	// The cached response, copied, then completed.
	resp := util.DeepCopy(*theCache().UserInfoResp())

	d := handlers.TheDb()
	res, err := gme.GetUserIdentity(ctx, d, req.LoginInfo, true, false)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	identity, err := res.NonEmpty()
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// The operator's announcements (NewsPosts.hpp), in the player's language (X40).
	lang, err := gme.PlayerLanguage(ctx, d, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	gmeboot.ApplyNewsNotice(&resp.NoticeInfo, lang)

	// The player must exist at this point.
	if resp.EnteredFeatures, err = gmeboot.LoadFeatureVisits(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	login, err := gme.GetLoginInfo(ctx, d, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.LoginInfo, err = login.NonEmpty(); err != nil {
		return handlers.HandleResult{}, err
	}
	// Go extension (accounts, step 3): the "Secure your account?" reminder.
	if err := applyAccountReminder(ctx, d, identity.UserID, &resp.LoginInfo); err != nil {
		return handlers.HandleResult{}, err
	}
	// Go extension (guild raids): the patched client's Pusher key.
	applyGuildRaidKey(req.LoginInfo, &resp.LoginInfo)
	// Arena Orbs regenerate on the client's clock: the stored count is
	// caught up before being reported.
	if err := challenge.Arena.SyncOrbs(ctx, d, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.TeamInfo, err = teamInfo(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	rest, err := challenge.Arena.OrbRestSeconds(ctx, d, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp.TeamInfo.FightRestTimer = packets.I32Str(rest)

	// The "max" threshold of the header energy: this player's max energy.
	resp.EnergyRecover.ActionPointThreshold = resp.TeamInfo.MaxActionPoint

	// UserInfo refreshes the collection: the stored "new" flags are reset
	// before returning all the units.
	if _, err := db.DatabaseInterface.Update(ctx, d, "user_units",
		db.Data("new", false),
		db.Lookup("user_id", identity.UserID)); err != nil {
		return handlers.HandleResult{}, err
	}

	// Item storage BEFORE the units: its reconciliation points the frame of each equipped
	// sphere to the row of its copy. Dictionary and favorites add to what the
	// cached response already holds.
	{
		warehouse, err := gme.LoadWarehouseSnapshot(ctx, d, identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.ItemDictionaryInfo = append(resp.ItemDictionaryInfo, warehouse.Dictionary...)
		resp.ItemFavorite = append(resp.ItemFavorite, warehouse.Favorites...)
		resp.WarehouseInfo = warehouse.Warehouse
	}

	// At least one unit: the game does not allow deleting the only one in the squad.
	units, err := db.PacketInterfaceFor[packets.UserUnitInfo]{}.Read(ctx, d, "user_units",
		db.Lookup("user_id", identity.UserID))
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.UnitInfo, err = units.NonEmpty(); err != nil {
		return handlers.HandleResult{}, err
	}

	// Raid squads (type 3), then Chapter 3 squads (type 4, led by the Summoner).
	if err := raid.SeedRaidDecks(ctx, d, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	if err := inventory.SeedSummonerDecks(ctx, d, identity.UserID); err != nil {
		return handlers.HandleResult{}, err
	}
	decks, err := db.PacketInterfaceFor[packets.UserPartyDeckInfo]{}.Read(ctx, d, "user_decks",
		db.Lookup("user_id", identity.UserID))
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.PartyDeckInfo, err = decks.NonEmpty(); err != nil {
		return handlers.HandleResult{}, err
	}

	// Through the common constructor (the alternate artwork unlock is derived).
	if resp.UnitDictionary, err = gme.LoadUnitDictionary(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// The battle item bars, REPORTED as stored.
	if resp.EquipInfo, err = inventory.LoadEquipBar(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.EquipBoostItemInfo, err = inventory.LoadBonusBar(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// The cleared missions (UT1SVg59), THE engine of progression, then the feature
	// locks computed on that same set.
	if resp.ClearMissionInfo, err = gme.GetClearedMissions(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	resp.ReleaseInfo = gme.EvaluateFunctionReleases(resp.ClearMissionInfo)

	// Today's login counted BEFORE reading the archive (idempotent per day).
	if err := gme.TouchLoginStreak(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.Archive, err = gme.LoadTeamArchive(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// A real row, not []: PQ56vbkI is a singleton.
	if resp.ArenaArchive, err = challenge.Arena.LoadArenaArchive(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.ArenaInfo, err = challenge.Arena.LoadArenaInfo(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// The favorite units (3kcmQy7B).
	{
		rows, err := d.Exec(ctx,
			"SELECT user_unit_id FROM user_units"+
				" WHERE user_id = $1 AND favorite_flg = 1;",
			identity.UserID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		for _, row := range rows.Rows() {
			resp.Favorite = append(resp.Favorite, packets.UserFavorite{
				UserUnitID:  packets.I32Str(row.Int32("user_unit_id")),
				Favorite:    1,
				UnitImgType: 0,
			})
		}
	}

	// The cleared set, derived once: it opens the town below.
	var clearedMissions util.SortedSet[int32]
	for _, done := range resp.ClearMissionInfo {
		clearedMissions.Insert(int32(done.MissionID))
	}

	// The town: the three arrays travel together.
	if resp.TownFacilityInfo, err = gme.Town.FacilityState(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gme.Town.LocationState(ctx, d, identity, clearedMissions,
		&resp.TownLocationInfo, &resp.TownLocationDetail); err != nil {
		return handlers.HandleResult{}, err
	}

	// The synthesis menu (51yQrDBR).
	if resp.PermitReceipes, err = gme.Town.PermittedRecipes(ctx, d, identity, clearedMissions); err != nil {
		return handlers.HandleResult{}, err
	}

	// The summon catalogue (gates 1IR86sAv and rail IBs49NiH), identical to
	// GachaList and deliberately duplicated: the tutorial opens summoning without
	// GachaList.
	resp.GachaInfo = archive.GachaArchiverInstance().PopulateAllPackets()
	resp.GachaCategories = util.DeepCopy(theCache().GachaListRsp().GachaCategories)
	// A Sandbox account receives the whole rotation pool.
	sandboxed, err := gme.Sandbox.IsOn(ctx, d, identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	{
		// The week's featured banners, like GachaList.
		now := gme.UnixNow()
		summon.ApplyWeeklyRail(&resp.GachaCategories, now, sandboxed)
		summon.ApplyFeaturedNotes(resp.GachaInfo, now)
	}
	{
		// … including the selector tiles, specific to the player.
		selectors, err := summon.SelectorGachaCategories(ctx, d, identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.GachaCategories = append(resp.GachaCategories, selectors...)
	}
	// … but the tutorial gate only during the tutorial.
	inTutorial, err := summon.TutorialInProgress(ctx, d, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if !inTutorial {
		summon.HideTutorialGacha(&resp.GachaCategories, &resp.GachaInfo)
	}

	// The area table (Vortex tiles), organised at startup. ⚠ This key
	// REPLACES the client's whole AreaMstList.
	resp.AreaMst = slices.Clone(theCache().ClientAreaMst())

	// Dual Brave Burst: the catalogue, then the player's blocks.
	resp.DbbMst = packets.Ptr(slices.Clone(theCache().DbbMst()))
	resp.DbbBondRecipeMst = packets.Ptr(slices.Clone(theCache().DbbBondRecipeMst()))
	if err := inventory.FillDbb(ctx, d, identity, &resp.DbbInfo, &resp.DbbLevelInfo, nil); err != nil {
		return handlers.HandleResult{}, err
	}

	resp.CampaignInfo.CurrentDay = 1
	resp.CampaignInfo.TotalDays = 96
	resp.CampaignInfo.FirstForTheDay = false
	resp.CampaignInfo.ID = 1

	resp.SummonerJournal.UserID = identity.UserID
	// ⚠ THE REWARDS TILE DOES NOT EXIST AS LONG AS THIS IS 0.
	resp.SummonerJournal.JournalFlag = 1
	resp.SummonerJournal.Points = 0
	resp.SignalKey.Key = "5EdKHavF"

	// The Vortex dungeon keys (eFU7Qtb0), missing rows created.
	if resp.DungeonKeyInfo, err = mission.DungeonKeyState(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// The Brave Medals, seeded on first read.
	if resp.MedalInfo, err = summon.LoadBraveMedals(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// The owned Summoner arms (dhMmbm5p).
	if resp.SummonerArmInfo, err = gme.LoadSummonerArms(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// Merit Points: the client displays this field as the balance.
	{
		read, err := db.DatabaseInterface.Read(ctx, d, "user_info",
			db.Data("achieve_point"), db.Lookup("id", identity.UserID))
		if err != nil {
			return handlers.HandleResult{}, err
		}
		points, err := db.Front[int32](read, "achieve_point")
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.AchievementInfo.ID = packets.I32Str(points)
	}

	// The selector CATALOGUE (JukkSeNA) and the weekly rotation of the starter
	// hero, then the 50-gem unit choice, like GachaList.
	resp.UnitSelectorGacha = util.DeepCopy(theCache().UnitSelectorGacha())
	summon.ApplyWeeklySelector(resp.UnitSelectorGacha)
	if err := summon.AddUnitPick(ctx, d, identity,
		&resp.GachaCategories, &resp.GachaInfo, &resp.UnitSelectorGacha); err != nil {
		return handlers.HandleResult{}, err
	}
	// The rail as GachaList filters it, and the area table as PermitPlace (forge rules).
	forgeRules := forge.Rules()
	var hiddenDungeons *util.SortedSet[int32]
	if forgeRules.HidesGates() || forgeRules.HidesTiles() {
		var cleared util.SortedSet[int32] // read above for UT1SVg59
		for _, done := range resp.ClearMissionInfo {
			cleared.Insert(int32(done.MissionID))
		}
		gates, at := gme.Sandbox.ForGates(&cleared, sandboxed), gme.UnixNow()
		if forgeRules.HidesGates() {
			hidden := forgeRules.HiddenGates(gates, at)
			forge.FilterRail(&resp.GachaCategories, &hidden)
		}
		if forgeRules.HidesTiles() {
			// Under a category the client draws every sub-area of this table, permitted or
			// not: a closed area leaves the table as it leaves PermitPlace.
			hidden := forgeRules.HiddenFor(gates, at)
			resp.AreaMst = forge.DropHiddenAreas(resp.AreaMst, &hidden)
			hiddenDungeons = &hidden.Dungeons
		}
	}
	// Intended deviation (E52): below the root the client shows no countdown on an area's
	// tile; a Vortex area that will close comes up to the root while it is open.
	if gme.VortexCountdown() {
		var lifted int
		resp.AreaMst, lifted = gmemission.LiftClosingVortexAreas(theCache(), resp.AreaMst, forgeRules,
			hiddenDungeons, gme.UnixNow(), sandboxed)
		if lifted > 0 {
			logInfo("UserInfo: " + strconv.Itoa(lifted) + " Vortex area(s) that will close moved to the root")
		}
	}
	// Intended deviation (E54): the client lists the areas of a category in table order;
	// they go in display order.
	if gme.VortexOrder() {
		resp.AreaMst = gmemission.SortVortexSubAreas(resp.AreaMst)
	}

	// The starter selector due at rank 50, then the tickets.
	if _, err := summon.GrantStarterSelectorIfDue(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.SelectorTicketInfo, err = gme.LoadSelectorTickets(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}
	if err := summon.AddUnitPickTickets(ctx, d, identity, &resp.SelectorTicketInfo); err != nil {
		return handlers.HandleResult{}, err
	}

	// The V2 summon tickets (a3d5d12i), per type.
	if resp.SummonTicketV2User, err = summon.LoadSummonTicketsV2(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// The event tokens (l234vdKs), full replacement.
	if resp.EventTokenInfo, err = ev.LoadEventTokens(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// What a Summoner Helper borrowed for Honor is worth (6e4b7sQt).
	resp.FriendPointInfo = gme.FriendPointInfo()

	// An interrupted battle (5PR2VmH1): THIS BLOCK IS THE TRIGGER of the resume screen.
	if resp.MissionBreak, err = gmemission.LoadMissionBreak(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// The owned Music House tracks (d98mjNDc), full replacement.
	if resp.SoundInfo, err = ev.LoadOwnedSounds(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// The padlocks (2375D38i); their texts in the player's language (X14, intended
	// deviation E28).
	resp.FeatureGateInfo = gmeboot.FeatureGates(func(s string) string { return handlers.LocalizedText(ctx, s) })

	// THE PRESENTS BOX (30uygM9m): never empty (setGiftList crashes on an empty
	// list); the simulated friend's daily gift is created in it if missing.
	if resp.GiftInfo, err = gme.LoadGiftInbox(ctx, d, identity); err != nil {
		return handlers.HandleResult{}, err
	}

	// THE LOGIN CALENDAR (3da6bd0a): the day turns here at launch.
	state, err := ev.AdvanceLoginCampaign(ctx, d, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp.CampaignInfo = ev.LoginCampaignInfo(state)

	// The Summoner itself (n5mdIUqj), a SINGLETON: exactly one row.
	{
		summoner, err := gme.LoadSummonerInfo(ctx, d, identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		resp.SummonerInfo = []packets.UserSummonerInfo{summoner}
	}

	buffer := string(packets.Marshal(&resp))

	// Normal PermitPlace: a full replacement, rebuilt from the current state.
	permit, err := gmemission.BuildPermitPlace(ctx, d, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if err := gmemission.InjectPermitPlace(&buffer, permit); err != nil {
		return handlers.HandleResult{}, err
	}

	// Go extension (X15, batch B4): the native bundles of the Shop menu (ShopTopScene
	// requests nothing on entry); no block without an open native offer or with BF_SHOP
	// disabled.
	buffer = handlers.InjectNativeBundles(ctx, identity.UserID, buffer)

	// Intended deviation (E62): the list of units the phone holds from now on (HomeInfo).
	if gme.KeepUnitChoices() {
		sentUnitLists.record(ctx, identity.UserID, req.LoginInfo, digestUnits(resp.UnitInfo))
	}

	return handlers.Success(buffer), nil
}
