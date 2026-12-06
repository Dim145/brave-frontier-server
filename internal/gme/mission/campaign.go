package mission

// Port of gme/common/Campaign.hpp: the Grand Quest helpers (the client's "Campaign")
// shared by the Campaign* handlers. user_campaign_missions also serves as the quest
// history (MissionEnd writes the quest ids there for UT1SVg59): everything here is
// limited to the ids of F_GRAND_MISSION_MST.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// IsGrandMission is isGrandMission(missionId): does the id name a Grand Mission
// (std::stoi, false if it fails)?
func IsGrandMission(missionID string) bool {
	id, err := util.Stoi(missionID)
	if err != nil {
		return false
	}
	for _, m := range theCache().GrandMissionMst() {
		if int32(m.MissionID) == id {
			return true
		}
	}
	return false
}

// campaignProgress is the Progress struct of loadCampaignMissions.
type campaignProgress struct {
	attainPercent int32
	state         int32
	rewardsGot    string
}

// LoadCampaignMissions is loadCampaignMissions(database, identity): ALL the Grand
// Missions as 2I9V0o6J entries: state, best progress and unique rewards already won
// (get_reward) for those the player has played, zeros for the others (the client skips
// the tile of a quest without a row). mission_on_flg stays empty. Sorted by id as text
// (std::sort).
func LoadCampaignMissions(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.CampaignMissionEntry, error) {
	rows, err := database.Exec(ctx,
		"SELECT mission_id, attain_percent, state, rewards_got"+
			" FROM user_campaign_missions WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return nil, err
	}

	played := map[string]campaignProgress{}
	for _, row := range rows.Rows() {
		progress := campaignProgress{
			attainPercent: row.Int32("attain_percent"),
			state:         row.Int32("state"),
			rewardsGot:    row.String("rewards_got"),
		}
		key := row.String("mission_id")
		if _, ok := played[key]; !ok { // std::map::emplace: the first one wins
			played[key] = progress
		}
	}

	var missions []packets.CampaignMissionEntry
	for _, mission := range theCache().GrandMissionMst() {
		entry := packets.CampaignMissionEntry{MissionID: itoa(int32(mission.MissionID))}
		if p, ok := played[entry.MissionID]; ok {
			entry.AttainPercent = packets.I32Str(p.attainPercent)
			entry.State = packets.I32Str(p.state)
			entry.GetReward = p.rewardsGot
		}
		missions = append(missions, entry)
	}
	util.Sort(missions, func(lhs, rhs packets.CampaignMissionEntry) bool {
		return lhs.MissionID < rhs.MissionID
	})
	return missions, nil
}

// ParseCampaignItems is parseCampaignItems(stored): the Grand Quest item list stored as
// JSON (CampaignItemEntry). An empty or unreadable column is an empty list.
func ParseCampaignItems(stored string) []packets.CampaignItemEntry {
	var items []packets.CampaignItemEntry
	if stored == "" {
		return items
	}
	r := util.NewJSONReader([]byte(stored))
	err := r.Array(func() error {
		var v packets.CampaignItemEntry
		err := r.PacketWith(&v, packets.Options{}) // error_on_unknown_keys = false
		items = append(items, v)
		return err
	})
	if err != nil {
		logWarn("Campaign: unreadable stored item loadout — treating it as empty")
		items = nil
	}
	return items
}

// ToCampaignItems is toCampaignItems(slots): the client's slots (CampaignItemReqEntry)
// in stored / response form, without the empty slots.
func ToCampaignItems(slots []packets.CampaignItemReqEntry) []packets.CampaignItemEntry {
	var items []packets.CampaignItemEntry
	for _, slot := range slots {
		if slot.ItemID == "" || slot.ItemID == "0" || slot.ItemNum <= 0 {
			continue
		}
		items = append(items, packets.CampaignItemEntry{
			ItemID:    slot.ItemID,
			DispOrder: slot.DispOrder,
			ItemNum:   slot.ItemNum,
		})
	}
	return items
}

// CampaignItemsJSON is glz::write_json(items).value_or("[]"): a Grand Quest item list
// as JSON.
func CampaignItemsJSON(items []packets.CampaignItemEntry) string {
	b := []byte{'['}
	for i := range items {
		if i > 0 {
			b = append(b, ',')
		}
		b = packets.AppendJSON(b, &items[i])
	}
	return string(append(b, ']'))
}

// EnsureCampaignState is ensureCampaignState(database, identity): makes sure the
// player's user_campaign_state row exists.
func EnsureCampaignState(ctx context.Context, database db.Database, identity gme.UserIdentity) error {
	_, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO user_campaign_state (user_id) VALUES ($1);",
		identity.UserID)
	return err
}

// OpenCampaignRun is openCampaignRun(database, identity, missionId): records the Grand
// Mission played and opens the run (BattleStart and BattleEnd do not name it).
func OpenCampaignRun(ctx context.Context, database db.Database, identity gme.UserIdentity, missionID string) error {
	if err := EnsureCampaignState(ctx, database, identity); err != nil {
		return err
	}
	if IsGrandMission(missionID) {
		if _, err := database.Exec(ctx,
			"UPDATE user_campaign_state SET active_mission_id = $1, run_open = 1 WHERE user_id = $2;",
			missionID, identity.UserID); err != nil {
			return err
		}
	}
	return nil
}

// CampaignRoutes is campaignRoutes(): the routes of the Grand Quest map, without the
// edge that leads nowhere (route 322 of mission 5000002: point 24 missing).
func CampaignRoutes() []packets.GrandMissionRouteMst {
	c := theCache()

	spots := map[int32]*util.SortedSet[int32]{}
	for _, spot := range c.GrandMissionSpotMst() {
		set, ok := spots[int32(spot.MissionID)]
		if !ok {
			set = &util.SortedSet[int32]{}
			spots[int32(spot.MissionID)] = set
		}
		set.Insert(int32(spot.PointNum))
	}

	routes := []packets.GrandMissionRouteMst{}
	for _, route := range c.GrandMissionRouteMst() {
		if set, ok := spots[int32(route.MissionID)]; ok &&
			(!set.Contains(int32(route.PointNumStart)) || !set.Contains(int32(route.PointNumEnd))) {
			logWarn("Grand Quest route " + itoa(int32(route.ID)) + " on mission " + itoa(int32(route.MissionID)) +
				" joins " + itoa(int32(route.PointNumStart)) + " -> " + itoa(int32(route.PointNumEnd)) +
				", which is not a spot on that map; dropped")
			continue
		}
		routes = append(routes, route)
	}
	return routes
}

// CampaignMst holds the ten Grand Quest master tables, in the order of
// fillCampaignMst.
type CampaignMst struct {
	MissionMst     []packets.GrandMissionMst
	MapMst         []packets.GrandMissionMapMst
	SpotMst        []packets.GrandMissionSpotMst
	RouteMst       []packets.GrandMissionRouteMst
	IconMst        []packets.GrandMissionIconMst
	TreasureMst    []packets.GrandMissionTreasureMst
	FlgMst         []packets.GrandMissionFlgMst
	EndCndMst      []packets.GrandMissionEndCndMst
	EventMst       []packets.GrandMissionEventMst
	RewardBonusMst []packets.GrandMissionRewardMst
}

// LoadCampaignMst returns the tables that fillCampaignMst(resp) copies into a response
// (CampaignMissionGet; also CampaignStart, intended deviation E46), read in the C++ order.
func LoadCampaignMst() CampaignMst {
	c := theCache()
	return CampaignMst{
		MissionMst:     c.GrandMissionMst(),
		MapMst:         c.GrandMissionMapMst(),
		SpotMst:        c.GrandMissionSpotMst(),
		RouteMst:       CampaignRoutes(),
		IconMst:        c.GrandMissionIconMst(),
		TreasureMst:    c.GrandMissionTreasureMst(),
		FlgMst:         c.GrandMissionFlgMst(),
		EndCndMst:      c.GrandMissionEndCndMst(),
		EventMst:       c.GrandMissionEventMst(),
		RewardBonusMst: c.GrandMissionRewardMst(),
	}
}

// StoreCampaignDeckPos is storeCampaignDeckPos(database, identity, decks): where each
// campaign squad stands on the map (group Yusr3Zg5 of CampaignSave, CampaignBattleEnd
// and CampaignEnd). An empty list does nothing.
func StoreCampaignDeckPos(ctx context.Context, database db.Database, identity gme.UserIdentity, decks []packets.CampaignDeckPosEntry) error {
	for _, deck := range decks {
		if _, err := database.Exec(ctx,
			"INSERT INTO user_campaign_deck_pos (user_id, deck_num, now_point_num, arrival_order)"+
				" VALUES ($1, $2, $3, $4)"+
				" ON CONFLICT(user_id, deck_num) DO UPDATE SET"+
				" now_point_num = $3, arrival_order = $4;",
			identity.UserID,
			int32(deck.DeckNum),
			int32(deck.NowPointNum),
			int32(deck.ArrivalOrder)); err != nil {
			return err
		}
	}
	return nil
}

// kCampaignReserveDeck is the client's number for the reserve squad
// (CampaignSceneBase::fieldDeckCreate: 0x63 when isUseReserveAndReserveIndex).
const kCampaignReserveDeck int32 = 99

// CampaignStartDeckPos is an intended deviation (E46): where each squad stands at the start
// of a new run of the Grand Mission missionID: the map_init_point (Mw3F0V8C) point of its
// rank. One row per squad of deckNums (those the client composed), sorted; the reserve
// squad (99) takes the point after those of the pt_num squads (5000015: "2,1,15", two
// squads and the reserve). Several squads on the same point arrive there in the order of
// their number (arrival_order 1, 2…). Without deckNums, the pt_num squads, and the reserve
// if the mission enables it by default. False if missionID names no Grand Mission.
//
// The client does not place its squads itself: CampaignSceneBase::missionDeckInfoAdd reads
// map_init_point only in the form "squad,point:…", which no row of the table has, and the
// CampaignStart response (Yusr3Zg5) replaces its list. The positions stored by the previous
// run, which the C++ sent back, or zeros for a new player, left the squads on a point
// missing from the map: no clickable point.
func CampaignStartDeckPos(missionID string, deckNums []int32) ([]packets.CampaignStartMissionDeckEntry, bool) {
	id, err := util.Stoi(missionID)
	if err != nil {
		return nil, false
	}
	var mission *packets.GrandMissionMst
	missions := theCache().GrandMissionMst()
	for i := range missions {
		if int32(missions[i].MissionID) == id {
			mission = &missions[i]
			break
		}
	}
	if mission == nil {
		return nil, false
	}
	ptNum := int32(mission.PtNum)

	var nums util.SortedSet[int32]
	for _, n := range deckNums {
		nums.Insert(n)
	}
	if len(deckNums) == 0 {
		for n := int32(0); n < ptNum; n++ {
			nums.Insert(n)
		}
		if int32(mission.ReservePartyFlgDef) == 1 {
			nums.Insert(kCampaignReserveDeck)
		}
	}

	arrived := map[int32]int32{}
	var decks []packets.CampaignStartMissionDeckEntry
	for _, n := range nums.Values() {
		rank := n
		if n == kCampaignReserveDeck {
			rank = ptNum
		}
		var point int32
		if rank >= 0 && int(rank) < len(mission.MapInitPoint) {
			point = mission.MapInitPoint[rank]
		}
		arrived[point]++
		decks = append(decks, packets.CampaignStartMissionDeckEntry{
			DeckNum:      packets.I32Str(n),
			NowPointNum:  packets.I32Str(point),
			ArrivalOrder: packets.I32Str(arrived[point]),
		})
	}
	return decks, true
}

// ResetCampaignDeckPos is an intended deviation (E46): the new run replaces the stored
// positions with those of its start.
func ResetCampaignDeckPos(ctx context.Context, database db.Database, identity gme.UserIdentity, decks []packets.CampaignStartMissionDeckEntry) error {
	if _, err := database.Exec(ctx,
		"DELETE FROM user_campaign_deck_pos WHERE user_id = $1;", identity.UserID); err != nil {
		return err
	}
	pos := make([]packets.CampaignDeckPosEntry, 0, len(decks))
	for _, d := range decks {
		pos = append(pos, packets.CampaignDeckPosEntry(d))
	}
	return StoreCampaignDeckPos(ctx, database, identity, pos)
}

// LoadCampaignDeckPos is loadCampaignDeckPos(database, identity): the positions as
// Yusr3Zg5 rows: always ten rows, the stored position or zeros.
func LoadCampaignDeckPos(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.CampaignStartMissionDeckEntry, error) {
	const kCampaignDeckSlots int32 = 10

	rows, err := database.Exec(ctx,
		"SELECT deck_num, now_point_num, arrival_order FROM user_campaign_deck_pos"+
			" WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return nil, err
	}

	type pos struct{ point, order int32 }
	stored := map[int32]pos{}
	for _, row := range rows.Rows() {
		stored[row.Int32("deck_num")] = pos{row.Int32("now_point_num"), row.Int32("arrival_order")}
	}

	decks := make([]packets.CampaignStartMissionDeckEntry, 0, kCampaignDeckSlots)
	for slot := int32(0); slot < kCampaignDeckSlots; slot++ {
		deck := packets.CampaignStartMissionDeckEntry{DeckNum: packets.I32Str(slot)}
		if p, ok := stored[slot]; ok {
			deck.NowPointNum = packets.I32Str(p.point)
			deck.ArrivalOrder = packets.I32Str(p.order)
		}
		decks = append(decks, deck)
	}
	return decks, nil
}
