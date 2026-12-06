package summon

// Port of gme/common/SelectorBanners.hpp: the tiles of the selector rail, shown only while
// the player holds the matching ticket. The summon screen cross-references two lists
// (IBs49NiH, the tiles; 1IR86sAv, the gates): a tile that names a gate without a GachaInfo
// row opens an empty scroller. gacha_category_mst.json holds the permanent tiles; these are
// added per request, per player.

import (
	"context"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// SelectorGachaCategories is selectorGachaCategories(database, identity), one tile per
// selector ticket held, in ticket id order; empty without a ticket.
func SelectorGachaCategories(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.GachaCategory, error) {
	rows, err := database.Exec(ctx,
		"SELECT ticket_id, count FROM user_selector_tickets"+
			" WHERE user_id = $1 AND count >= 1 ORDER BY CAST(ticket_id AS INTEGER);",
		identity.UserID)
	if err != nil {
		return nil, err
	}

	var categories []packets.GachaCategory
	for _, row := range rows.Rows() {
		ticketID := row.String("ticket_id")

		// The selector catalogue says which gate this ticket opens…
		var sel *packets.UnitSelectorGachaMst
		selectors := theCache().UnitSelectorGacha()
		for i := range selectors {
			if itoa(int32(selectors[i].SelectorID)) == ticketID {
				sel = &selectors[i]
				break
			}
		}
		if sel == nil {
			continue
		}

		// …and the gate must exist, otherwise the tile opens an empty scroller.
		gate, ok := archive.GachaArchiverInstance().Lookup(uint32(int32(sel.GachaID)))
		if !ok {
			continue
		}

		id, err := util.Stoi(ticketID)
		if err != nil {
			continue
		}
		category := packets.GachaCategory{
			// Faithful port: 100 + std::stoi(ticketId) as int (overflow not checked).
			ID:  packets.I32Str(100 + id),
			Img: "gacha_hero_selector_banner.png",
			// After the permanent tiles (1 to 3).
			DispOrder:   packets.I32Int(5 + int32(len(categories))),
			GachaIDList: itoa(int32(sel.GachaID)),
			// Always open: the client compares the time with these dates and truncates the
			// end to signed 32 bits.
			StartDate: 0,
			EndDate:   kUnixEndOfTime,
		}
		if gate.Banner != nil {
			category.Img = *gate.Banner
		}
		categories = append(categories, category)
	}
	return categories, nil
}
