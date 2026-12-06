package events

// Port of gme/handlers/Exchange.cpp: the events Bazaar (EventExchangeInfo 49zxdfl3,
// EventExchangePurchase SLf48fs0) and the guild exchange (GuildTrade 38adiJeb).

import (
	"context"
	"slices"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/social"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("EventExchangeInfo", EventExchangeInfo)
	handlers.Register("EventExchangePurchase", EventExchangePurchase)
	handlers.Register("GuildTrade", GuildTrade)
}

// EventExchangeInfo implements HANDLEF(EventExchangeInfo): the Bazaar offers of a token and
// the balances.
func EventExchangeInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.EventExchangeReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Invalid exchange request"), nil
	}
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if len(req.Tokens) != 1 {
		return handlers.Error("Select one event currency"), nil
	}
	token, err := util.Stoi(req.Tokens[0].TokenID)
	if err != nil {
		return handlers.Error("Invalid event currency"), nil
	}
	var resp packets.ExchangeResp
	offers, err := ev.LoadEventExchangeOffers(ctx, handlers.TheDb(), identity, token)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp.Offers = &offers
	tokens, err := ev.LoadEventTokens(ctx, handlers.TheDb(), identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	resp.EventTokenInfo = &tokens
	return handlers.SuccessPacket(&resp), nil
}

// EventExchangePurchase implements HANDLEF(EventExchangePurchase): a purchase at the Bazaar
// (at most 50 offers of the same currency per request).
func EventExchangePurchase(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.EventExchangePurchaseReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil || len(req.Nodes) == 0 || len(req.Nodes) > 50 {
		return handlers.Error("Invalid exchange purchase"), nil
	}
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var resp packets.ExchangeResp
	results := []packets.EventExchangeResult{}
	var token int32
	refusal, err := inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) {
		var granted gme.GrantedRewards
		for _, node := range req.Nodes {
			catalog := ev.EventExchangeCatalog()
			i := slices.IndexFunc(catalog, func(offer ev.ExchangeOffer) bool {
				return offer.ID == node.ID && itoa(offer.TokenID) == node.TokenID
			})
			if i < 0 || (token != 0 && token != catalog[i].TokenID) {
				_ = tx.Rollback()
				return refuse(handlers.Error("Unknown offer or mismatched event currency"))
			}
			offer := catalog[i]
			token = offer.TokenID
			// The Bazaar of a featured event closes at the end of its week (plus the grace
			// period): back to the home screen rather than a shop whose stock is no longer
			// valid.
			if _, open := ev.EventShopFor(token, gme.UnixNow()); !open {
				_ = tx.Rollback()
				return refuse(handlers.RefuseToHome(
					"This event's Bazaar has closed for the week. This week's featured event has its own Bazaar open now."))
			}
			why, err := ev.PurchaseExchange(ctx, tx, identity, offer, int32(node.Count), false, &granted)
			if err != nil {
				return nil, err
			}
			if why != "" {
				_ = tx.Rollback()
				return refuse(handlers.Error(why))
			}
			results = append(results, packets.EventExchangeResult{ID: node.ID, Success: 1, Message: ""})
		}
		resp.Results = &results
		offers, err := ev.LoadEventExchangeOffers(ctx, tx, identity, token)
		if err != nil {
			return nil, err
		}
		resp.Offers = &offers
		tokens, err := ev.LoadEventTokens(ctx, tx, identity)
		if err != nil {
			return nil, err
		}
		resp.EventTokenInfo = &tokens
		return nil, gme.EmitGrantedRewards(ctx, tx, identity, granted, &resp)
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != nil {
		return *refusal, nil
	}
	return handlers.SuccessPacket(&resp), nil
}

// GuildTrade implements HANDLEF(GuildTrade): a purchase at the guild points exchange.
func GuildTrade(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.GuildTradeReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil || len(req.Nodes) != 1 {
		return handlers.Error("Invalid Guild exchange purchase"), nil
	}
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	offer, ok := ev.GuildExchangeOffer(int32(req.Nodes[0].ID))
	if !ok {
		return handlers.Error("Unknown Guild exchange offer"), nil
	}
	var resp packets.ExchangeResp
	refusal, err := inTransaction(ctx, func(tx *db.Tx) (*handlers.HandleResult, error) {
		// gme::loadGuild (Guilds.cpp, batch L5): only the presence of a guild matters.
		_, inGuild, err := social.LoadGuild(ctx, tx, identity)
		if err != nil {
			return nil, err
		}
		if !inGuild {
			_ = tx.Rollback()
			// Reachable since a player can be kicked, or their guild disbanded, while the
			// exchange is open: a message and the home screen.
			return refuse(handlers.RefuseToHome("You are no longer in a guild.",
				"GuildTrade: "+identity.UserID+" is in no guild"))
		}
		var granted gme.GrantedRewards
		why, err := ev.PurchaseExchange(ctx, tx, identity, offer, int32(req.Nodes[0].Count), true, &granted)
		if err != nil {
			return nil, err
		}
		if why != "" {
			_ = tx.Rollback()
			return refuse(handlers.Error(why))
		}
		stock, err := ev.LoadGuildExchangeStock(ctx, tx, identity)
		if err != nil {
			return nil, err
		}
		resp.GuildStock = &stock
		members, err := social.GuildRoster(ctx, tx, identity)
		if err != nil {
			return nil, err
		}
		resp.GuildMembers = &members
		return nil, gme.EmitGrantedRewards(ctx, tx, identity, granted, &resp)
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != nil {
		return *refusal, nil
	}
	return handlers.SuccessPacket(&resp), nil
}
