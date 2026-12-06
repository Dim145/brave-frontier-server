package summon

// Port of gme/common/SummonTickets.hpp: the summon tickets. TWO economies that the client
// keeps separate:
//
//   - the PLAIN ticket: a counter, user_info.summon_tickets, sent in team_info and
//     spent by the "summon tickets" option of a rare gate (gift of type 8000);
//   - the V2 ticket: an inventory per TYPE (SummonTicketV2Mst.id, b0D2iq2d), each type
//     valid on one gate (target_gacha); gift of type 8001. The inventory goes out as
//     SummonTicketV2UserInfo under a3d5d12i, and each send REPLACES the whole list.

import (
	"context"
	"strconv"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// LoadSummonTicketsV2 is loadSummonTicketsV2(database, identity), the V2 inventory as
// a3d5d12i rows: every type the player has a row for, ZEROS INCLUDED (the list is only
// replaced if the key carries at least one row), by ticket id.
func LoadSummonTicketsV2(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.SummonTicketV2UserInfo, error) {
	rows, err := database.Exec(ctx,
		"SELECT ticket_id, count FROM user_summon_tickets_v2"+
			" WHERE user_id = $1 ORDER BY ticket_id;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	var tickets []packets.SummonTicketV2UserInfo
	for _, row := range rows.Rows() {
		tickets = append(tickets, packets.SummonTicketV2UserInfo{
			ID:     packets.I32Str(row.Int32("ticket_id")),
			Amount: packets.I32Str(max(row.Int32("count"), 0)),
		})
	}
	return tickets, nil
}

// GrantSummonTicketV2 is grantSummonTicketV2(database, identity, ticketId, count); it adds V2
// tickets of one type (gift of type 8001, or any other grant); at least one.
func GrantSummonTicketV2(ctx context.Context, database db.Database, identity gme.UserIdentity, ticketID string, count int32) error {
	_, err := database.Exec(ctx,
		"INSERT INTO user_summon_tickets_v2 (user_id, ticket_id, count) VALUES ($1, $2, $3)"+
			" ON CONFLICT(user_id, ticket_id) DO UPDATE SET count = count + $3;",
		identity.UserID, ticketID, max(count, 1))
	return err
}

// SummonTicketTypesForGate is summonTicketTypesForGate(gachaId), the price of a pull on
// gachaId for each ticket type that can pay for it (ticket id → tickets per pull; missing
// required_tickets counts as 1). Empty when the gate takes no ticket.
func SummonTicketTypesForGate(gachaID uint32) map[string]int32 {
	types := map[string]int32{}
	if gachaID == 0 {
		return types
	}
	wanted := strconv.FormatUint(uint64(gachaID), 10)
	for _, mst := range theCache().UserInfoResp().SummonTicketV2 {
		if mst.ID == nil || mst.TargetGacha == nil || *mst.TargetGacha != wanted {
			continue
		}
		required := int32(1)
		if mst.RequiredTickets != nil {
			required = int32(*mst.RequiredTickets)
		}
		types[itoa(int32(*mst.ID))] = max(required, 1)
	}
	return types
}

// SpendSummonTicketsV2 is spendSummonTicketsV2(database, identity, gachaId, pulls); it spends
// the tickets of pulls pulls on gachaId, in the order of the held types. True when the whole
// price is paid (and debited); false, without debiting anything, when the player cannot cover
// it. A balance that changed since the read throws an exception (the caller's transaction
// then rolls back the debits already made).
func SpendSummonTicketsV2(ctx context.Context, database db.Database, identity gme.UserIdentity, gachaID, pulls uint32) (bool, error) {
	types := SummonTicketTypesForGate(gachaID)
	if len(types) == 0 {
		return false, nil
	}

	rows, err := database.Exec(ctx,
		"SELECT ticket_id, count FROM user_summon_tickets_v2"+
			" WHERE user_id = $1 AND count > 0 ORDER BY ticket_id;",
		identity.UserID)
	if err != nil {
		return false, err
	}

	// Each type has its price: the cost is counted in "pulls this type can still pay
	// for", not in tickets.
	type heldTicket struct {
		ticketID string
		count    int32
	}
	var held []heldTicket
	var affordable uint32
	for _, row := range rows.Rows() {
		ticketID := row.String("ticket_id")
		price, ok := types[ticketID]
		if !ok {
			continue
		}
		count := row.Int32("count")
		held = append(held, heldTicket{ticketID, count})
		affordable += uint32(count / price)
	}
	if affordable < pulls {
		return false, nil
	}

	remaining := pulls
	for _, h := range held {
		if remaining == 0 {
			break
		}
		price := types[h.ticketID]
		canPay := min(remaining, uint32(h.count/price))
		if canPay == 0 {
			continue
		}
		debited, err := database.Exec(ctx,
			"UPDATE user_summon_tickets_v2 SET count = count - $1"+
				" WHERE user_id = $2 AND ticket_id = $3 AND count >= $1;",
			int32(canPay*uint32(price)), identity.UserID, h.ticketID)
		if err != nil {
			return false, err
		}
		if debited.AffectedRows() != 1 {
			return false, runtimeError("Summon ticket balance changed during the pull")
		}
		remaining -= canPay
	}
	return remaining == 0, nil
}
