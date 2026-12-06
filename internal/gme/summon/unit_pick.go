package summon

// Port of gme/common/UnitPick.hpp and UnitPick.cpp: THE 50-GEM UNIT PICK (once per
// account, any unit of the archive) and THE LEVEL 999 RACE (the first ten accounts to
// reach level 999 pick a 7★ or Omni unit, for free).
//
// The client cannot show the whole archive in a single selector: the archive is split
// by rarity and by element, 24 selectors for the 50-gem pick (4 tiles: Omni, 7★, 5-6★,
// 1-4★, each scrolling from Fire to Dark), 12 for the race. Nothing here is data: gates,
// tiles and selector rows are built at startup from the unit archive and added to every
// response. The tickets are VIRTUAL: an account that has not used the offer receives one
// of each, 0 otherwise; only the pick leaves a trace (user_unit_pick, user_race_pick).

import (
	"context"
	"slices"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// KUnitPickPrice is kUnitPickPrice, the price of the pick, in gems.
const KUnitPickPrice int32 = 50

// UnitPickOffer is struct UnitPickOffer, one of the selectors of the pick.
type UnitPickOffer struct {
	TicketID int32   // ticketId: UnitSelectorGachaMst XIvaD6Jp, 9001-9024
	GateID   int32   // gateId: the gate the selector opens from
	Label    string  // label: "Fire Omni"
	Pool     []int32 // pool
}

// kGates are the gates of the 24 selectors, "Featured Summon" rows from 2021 that no
// gate of the archive, selector or ticket uses.
var kGates = [24]int32{
	20187, 20188, 20189, 20193, 20194, 20195, // Omni      Fire..Dark
	20196, 20197, 20198, 20199, 20200, 20201, // 7★
	20202, 20203, 20204, 20205, 20206, 20207, // 5-6★
	20208, 20209, 20210, 20211, 20212, 20213, // 1-4★
}

// kFirstTicket: tickets 9001-9024, far from the 1-54 of the original selectors.
const kFirstTicket int32 = 9001

// kFirstTile: ids of the rail tiles, one per band.
const kFirstTile int32 = 9101

// kFirstTileOrder: after the permanent tiles (1-7) and those of the owned selectors.
const kFirstTileOrder int32 = 40

// kRaceGates are the 12 gates of the race (Omni Fire..Dark, then 7★); tickets
// 9031-9042, tiles 9111-9112.
var kRaceGates = [12]int32{
	20186, 20185, 20184, 20179, 20178, 20176, // Omni      Fire..Dark
	20175, 20174, 20169, 20167, 20166, 20161, // 7★
}

const (
	kFirstRaceTicket    int32 = 9031
	kFirstRaceTile      int32 = 9111
	kFirstRaceTileOrder int32 = 38
)

// racePickFile is RacePickFile, deploy/archive/race_pick.json.
type racePickFile struct {
	about string
	units []int32
}

func (f *racePickFile) fields() []forge.GlzField {
	return []forge.GlzField{
		{Key: "about", Required: true, Read: func(r *forge.GlzReader) { r.String(&f.about) }},
		{Key: "units", Required: true, Read: func(r *forge.GlzReader) { r.Int32s(&f.units) }},
	}
}

// band is struct Band, a rarity band.
type band struct {
	name    string // in the labels: "Fire Omni"
	caption string // in the gate text
	lo, hi  uint32 // rarity bounds
}

var kBands = [4]band{
	{"Omni", "Omni", 8, 8},
	{"7★", "7★", 7, 7},
	{"5-6★", "5★ and 6★", 5, 6},
	{"1-4★", "1★ to 4★", 1, 4},
}

// element is struct Element, an element and its markup color in the client.
type element struct {
	name  string
	color string
}

// kElements are elements 1-6 of the archive.
var kElements = [6]element{
	{"Fire", "255:0:0"},
	{"Water", "0:96:255"},
	{"Earth", "0:255:0"},
	{"Thunder", "255:255:0"},
	{"Light", "247:229:156"},
	{"Dark", "117:0:117"},
}

// family is struct Family, a family of selectors: what LoadUnitPick builds and what the
// responses carry.
type family struct {
	offers    []UnitPickOffer
	gates     []packets.GachaInfoMst
	selectors []packets.UnitSelectorGachaMst
	tiles     []packets.GachaCategory
}

var (
	gPick family // the 50-gem pick
	gRace family // the level 999 race
)

func gateCaption(b band, e element, units int) string {
	return "<center>[<color=255:255:0>Unit Pick: " + e.name + " " + b.name +
		"</color>]<br>Choose <color=255:0:0>any one</color> of these <color=" + e.color + ">" +
		itoa(units) + " " + e.name + "</color> " + b.caption +
		" units for <color=255:255:0>" + itoa(KUnitPickPrice) + " gems</color>." +
		"<br>One pick per account, across every Unit Pick gate.<center>"
}

func gateDetail() string {
	return "<center>Pick <color=255:0:0>one</color> unit. Costs <color=255:255:0>" +
		itoa(KUnitPickPrice) + " gems</color>, once per account.<center>"
}

func raceCaption(b band, e element, units int) string {
	return "<center>[<color=255:255:0>Level 999 Race: " + e.name + " " + b.name +
		"</color>]<br>Choose <color=255:0:0>any one</color> of these <color=" + e.color + ">" +
		itoa(units) + " " + e.name + "</color> " + b.caption +
		" units, <color=255:255:0>free</color>.<br>One pick, across every Level 999 Race gate.<center>"
}

func raceDetail() string {
	return "<center>Your reward for being one of the first ten players to reach " +
		"<color=255:255:0>level 999</color>. Pick <color=255:0:0>one</color> unit.<center>"
}

// look is struct Look, the appearance of a family's gates.
type look struct {
	prefix         string // "Unit Pick" / "Level 999 Race"
	gems           int32
	caption        func(band, element, int) string
	detail         func() string
	selectorSuffix string
}

// buildFamily is buildFamily(bands, gateIds, firstTicket, firstTile, firstTileOrder, look,
// archiveGates, wanted), one selector per band and per element, from the units that
// wanted accepts. Empty, with an error in the log, if a gate is unusable.
func buildFamily(bands []int, gateIDs []int32, firstTicket, firstTile, firstTileOrder int32,
	lk look, archiveGates []int32, wanted func(int32) bool) family {
	var fam family
	for b, bandIndex := range bands {
		bd := kBands[bandIndex]
		for e, el := range kElements {
			index := b*len(kElements) + e

			offer := UnitPickOffer{
				TicketID: firstTicket + int32(index),
				GateID:   gateIDs[index],
				Label:    el.name + " " + bd.name,
			}
			for id, unit := range archive.UnitArchiverInstance().All() {
				if uint64(unit.Element) == uint64(e+1) && uint32(unit.Rarity) >= bd.lo &&
					uint32(unit.Rarity) <= bd.hi && wanted(int32(id)) {
					offer.Pool = append(offer.Pool, int32(id))
				}
			}
			// The order of the ids keeps the stages of an evolution line side by side.
			slices.Sort(offer.Pool)

			if slices.Contains(archiveGates, offer.GateID) {
				logger().Error(lk.prefix + ": gate " + itoa(offer.GateID) +
					" is an archive gate already; this pick is OFF (gme/common/UnitPick.cpp)")
				return family{}
			}
			background, door := "gacha_hero_summon.png", "gacha_rare_door.png"
			caption, detail := lk.caption(bd, el, len(offer.Pool)), lk.detail()
			record := packets.GachaRecord{
				ID:         packets.U32Int(uint32(offer.GateID)),
				Background: &background,
				Door:       &door,
				CaptionMsg: &caption,
				DetailMsg:  &detail,
				Priority:   1,
			}
			var gate packets.GachaInfoMst
			if !archive.GachaArchiverInstance().PopulatePacket(&record, &gate) {
				logger().Error(lk.prefix + ": gate " + itoa(offer.GateID) + " has no GachaMst row; this pick is OFF")
				return family{}
			}
			gate.Name = lk.prefix + ": " + offer.Label
			gate.Gems = packets.U32Str(uint32(lk.gems))
			fam.gates = append(fam.gates, gate)

			fam.selectors = append(fam.selectors, packets.UnitSelectorGachaMst{
				SelectorID: packets.I32Str(offer.TicketID),
				GachaID:    packets.I32Str(offer.GateID),
				Name:       lk.prefix + ": " + offer.Label + lk.selectorSuffix,
				Image:      "unit_selector_ticket.png",
				UnitPool:   packets.I32CommaList(slices.Clone(offer.Pool)),
			})

			fam.offers = append(fam.offers, offer)
		}
	}

	for b := range bands {
		var list strings.Builder
		for e := range kElements {
			if e > 0 {
				list.WriteByte(',')
			}
			list.WriteString(itoa(gateIDs[b*len(kElements)+e]))
		}
		fam.tiles = append(fam.tiles, packets.GachaCategory{
			ID:          packets.I32Str(firstTile + int32(b)),
			Img:         "gacha_hero_selector_banner.png",
			DispOrder:   packets.I32Int(firstTileOrder + int32(b)),
			GachaIDList: list.String(),
			// Always open; see SelectorGachaCategories for the 32-bit end.
			StartDate: 0,
			EndDate:   kUnixEndOfTime,
		})
	}
	return fam
}

// unitsIn is unitsIn(family), the number of units in all its selectors.
func unitsIn(fam *family) int {
	total := 0
	for _, offer := range fam.offers {
		total += len(offer.Pool)
	}
	return total
}

// offerOf is offerOf(family, ticketId), the selector of this ticket, or nil.
func offerOf(fam *family, ticketID uint32) *UnitPickOffer {
	for i := range fam.offers {
		if uint32(fam.offers[i].TicketID) == ticketID {
			return &fam.offers[i]
		}
	}
	return nil
}

// racePickState is racePickState(database, identity): 0 without a race, 1 granted and not
// yet used, 2 used.
func racePickState(ctx context.Context, database db.Database, identity gme.UserIdentity) (int, error) {
	rows, err := database.Exec(ctx,
		"SELECT picked_at FROM user_race_pick WHERE user_id = $1;", identity.UserID)
	if err != nil {
		return 0, err
	}
	if rows.Empty() {
		return 0, nil
	}
	if rows.At(0).Int64("picked_at") == 0 {
		return 1, nil
	}
	return 2, nil
}

// LoadUnitPick is loadUnitPick(archiveRoot); it builds the 24 selectors from the unit
// archive, and the 12 of the race from archiveRoot/race_pick.json. UnitArchiver and
// GachaArchiver must be ready; a family with an unusable gate is switched off, with an
// error in the log.
func LoadUnitPick(archiveRoot string) {
	gPick = family{}
	gRace = family{}

	// The gates of the archive (Lookup would log an error for each missing id).
	var archiveGates []int32
	for _, gate := range archive.GachaArchiverInstance().PopulateAllPackets() {
		archiveGates = append(archiveGates, int32(gate.ID))
	}

	pickLook := look{"Unit Pick", KUnitPickPrice, gateCaption, gateDetail,
		" (" + itoa(KUnitPickPrice) + " gems)"}
	gPick = buildFamily([]int{0, 1, 2, 3}, kGates[:], kFirstTicket, kFirstTile, kFirstTileOrder,
		pickLook, archiveGates, func(int32) bool { return true })
	logger().Info("Unit pick: " + itoa(len(gPick.offers)) + " pickers, " + itoa(unitsIn(&gPick)) + " units, " +
		itoa(KUnitPickPrice) + " gems once per account")

	var file racePickFile
	if err := loadJSONFields(archiveRoot, "race_pick.json", file.fields()); err != nil {
		logger().Error("Level 999 Race: failed to load race_pick.json, the race pick is OFF: " + err.Error())
		return
	}
	raceUnits := map[int32]bool{} // std::set<int32_t>
	for _, unit := range file.units {
		raceUnits[unit] = true
	}
	raceLook := look{"Level 999 Race", 0, raceCaption, raceDetail, ""}
	gRace = buildFamily([]int{0, 1}, kRaceGates[:], kFirstRaceTicket, kFirstRaceTile, kFirstRaceTileOrder,
		raceLook, archiveGates, func(id int32) bool { return raceUnits[id] })
	logger().Info("Level 999 Race: " + itoa(len(gRace.offers)) + " pickers, " + itoa(unitsIn(&gRace)) +
		" units (of " + itoa(len(raceUnits)) + " in race_pick.json)")
}

// GetUnitPickOffer is unitPickOffer(ticketId), the 50-gem pick selector of this ticket, or
// nil (renamed: the type UnitPickOffer already has that name).
func GetUnitPickOffer(ticketID uint32) *UnitPickOffer { return offerOf(&gPick, ticketID) }

// RacePickOffer is racePickOffer(ticketId), the race selector of this ticket, or nil.
func RacePickOffer(ticketID uint32) *UnitPickOffer { return offerOf(&gRace, ticketID) }

// UnitPickUsed is unitPickUsed(database, identity): the account has used its pick.
func UnitPickUsed(ctx context.Context, database db.Database, identity gme.UserIdentity) (bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT 1 FROM user_unit_pick WHERE user_id = $1;", identity.UserID)
	if err != nil {
		return false, err
	}
	return !rows.Empty(), nil
}

// AddUnitPick is addUnitPick(database, identity, categories, gates, selectors); it adds the
// pick to a GachaList or UserInfo response: gates and selector rows always (the same for
// everyone), the tiles only while the offer remains to be used.
func AddUnitPick(ctx context.Context, database db.Database, identity gme.UserIdentity,
	categories *[]packets.GachaCategory, gates *[]packets.GachaInfoMst,
	selectors *[]packets.UnitSelectorGachaMst) error {
	// Reversed: a tile scrolls its gates in the REVERSE order of GachaInfoList.
	for _, fam := range []*family{&gRace, &gPick} {
		for i := len(fam.gates) - 1; i >= 0; i-- {
			*gates = append(*gates, fam.gates[i])
		}
		*selectors = append(*selectors, fam.selectors...)
	}
	if len(gRace.offers) > 0 {
		state, err := racePickState(ctx, database, identity)
		if err != nil {
			return err
		}
		if state == 1 {
			*categories = append(*categories, gRace.tiles...)
		}
	}
	if len(gPick.offers) > 0 {
		used, err := UnitPickUsed(ctx, database, identity)
		if err != nil {
			return err
		}
		if !used {
			*categories = append(*categories, gPick.tiles...)
		}
	}
	return nil
}

// AddUnitPickTickets is addUnitPickTickets(database, identity, tickets); it adds the 24
// virtual tickets, and the 12 of the race, to a selector inventory (CGHaOZda). Every
// response that sends LoadSelectorTickets must call it: the list is replaced as a whole.
func AddUnitPickTickets(ctx context.Context, database db.Database, identity gme.UserIdentity,
	tickets *[]packets.UnitSelectorGachaUserInfo) error {
	if len(gPick.offers) > 0 {
		used, err := UnitPickUsed(ctx, database, identity)
		if err != nil {
			return err
		}
		count := packets.I32Str(1)
		if used {
			count = 0
		}
		for _, offer := range gPick.offers {
			*tickets = append(*tickets, packets.UnitSelectorGachaUserInfo{TicketID: itoa(offer.TicketID), Count: count})
		}
	}
	if len(gRace.offers) > 0 {
		state, err := racePickState(ctx, database, identity)
		if err != nil {
			return err
		}
		count := packets.I32Str(0)
		if state == 1 {
			count = 1
		}
		for _, offer := range gRace.offers {
			*tickets = append(*tickets, packets.UnitSelectorGachaUserInfo{TicketID: itoa(offer.TicketID), Count: count})
		}
	}
	return nil
}
