package mcpadmin

// The shop, for the diagnostics (internal/diag/shop.go, docs/web/diagnostics.md) and the order
// of the page: the same functions as the web pages of the shop.

import (
	"context"
	"strconv"

	"bfserver/internal/mcpkeys"
	"bfserver/internal/shop"
)

type shopReviewInput struct {
	Offer    int64       `json:"offer,omitempty" jsonschema:"id of a saved offer; absent, without proposal: every offer that is not archived"`
	Proposal *offerInput `json:"proposal,omitempty" jsonschema:"an offer you intend to save, with the fields of shop_offer_save: it is reviewed without being written"`
}

type shopMoveInput struct {
	Kind      string `json:"kind" jsonschema:"offer (moves within its category) or category"`
	ID        int64  `json:"id" jsonschema:"its id"`
	Direction string `json:"direction" jsonschema:"up or down, by one place"`
}

// content returns the offer of an input, as SaveOffer takes it.
func (in offerInput) content() shop.OfferInput {
	return shop.OfferInput{CategoryID: in.Category, Channels: in.Channels, TitleEN: in.TitleEN, TitleFR: in.TitleFR, TextEN: in.TextEN,
		TextFR: in.TextFR, Image: in.Image, Icon: in.Icon, Rewards: in.Rewards, Cost: in.Cost, PlayerLimit: in.PlayerLimit, LimitReset: in.Renewal,
		MaxPerPurchase: in.MaxPerPurchase, GlobalStock: in.Stock, MinLevel: in.MinLevel, Sandbox: in.Sandbox, Always: in.Always,
		Periods: in.Periods, SortOrder: in.Order}
}

func (h *Handler) shopDiagTools() []tool {
	var out []tool
	if d := h.cfg.Diag; d != nil {
		out = append(out, add(h, spec{Name: "shop_review", Title: "Review the shop offers", Scope: mcpkeys.ScopeGameRead, Read: true, Idempotent: true,
			Desc: "Whether shop offers make sense: price compared with what the other offers give for the same currency (factor), an offer that gives back more than it costs, " +
				"free without a limit, content the game does not know, no period or a period that is over, closed category, missing image, sold out. " +
				"One offer, all of them, or an offer you intend to save (proposal). Call it before shop_offer_save and shop_offer_set_state."},
			func(ctx context.Context, _ *call, in shopReviewInput) (any, error) {
				switch {
				case in.Offer != 0 && in.Proposal != nil:
					return nil, refusal{"give either offer or proposal"}
				case in.Proposal != nil:
					o := shop.Offer{ID: in.Proposal.ID, OfferInput: in.Proposal.content()}
					r, err := d.OfferReview(ctx, o, h.now())
					return r, diagErr(err)
				case in.Offer != 0:
					r, err := d.OfferReviewByID(ctx, in.Offer, h.now())
					return r, diagErr(err)
				}
				list, err := d.ShopReview(ctx, h.now())
				if err != nil {
					return nil, diagErr(err)
				}
				return map[string]any{"offers": list}, nil
			}))
	}
	if sh := h.cfg.Shop; sh != nil {
		out = append(out, add(h, spec{Name: "shop_move", Title: "Move an offer or a category", Scope: mcpkeys.ScopeGameWrite,
			Desc: "Moves a shop offer within its category, or a category among the others, one place up or down, like the admin. moved is false when it was already at that end. " +
				"The version of the offer does not change."},
			func(ctx context.Context, c *call, in shopMoveInput) (any, error) {
				c.target = in.Kind + " " + strconv.FormatInt(in.ID, 10)
				if in.Direction != "up" && in.Direction != "down" {
					return nil, refusal{"expected direction: up or down"}
				}
				move := sh.MoveOffer
				switch in.Kind {
				case "offer":
				case "category":
					move = sh.MoveCategory
				default:
					return nil, refusal{"expected kind: offer or category"}
				}
				moved, err := move(ctx, c.coreActor(), in.ID, in.Direction == "up")
				if err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "moved": moved}, nil
			}))
	}
	return out
}
