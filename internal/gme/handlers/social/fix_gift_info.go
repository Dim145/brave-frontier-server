package social

// Port of gme/handlers/FixGiftInfo.cpp: FixGiftInfo (gLRIn74v), the ONLY write of the
// gift screens: receive and send. It carries three things at once:
//
//	s2WnRw9N  the gift the player ASKS their friends for (preference for tomorrow's pull)
//	23Xi0jom  the CLAIMED gift_identify_id values, comma-separated
//	qD74LPXb  the SENT gifts, "user_id_to:gift_id" pairs
//
// THE RESPONSE CARRIES THE GIFT LIST (30uygM9m): the client empties its two lists when
// reading this response. ONE REQUEST PER VISIT, everything is idempotent. Never an error
// response (it would close the session).

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
)

func init() { handlers.Register("FixGiftInfo", FixGiftInfo) }

// kWantGiftSlots, kMaxWantGiftBytes are the three wished gifts the card shows, and a length
// that no list of three catalogue ids comes close to. Intended deviation (E6).
const (
	kWantGiftSlots    = 3
	kMaxWantGiftBytes = 64
)

// clipWantGift returns the gift preference as it is stored, its first three pieces; ""
// (nothing stored) if it stays oversized.
//
// Intended deviation (E6): the C++ server stores the client string as is (up to 1 MiB),
// and padWantGift walks all of it, including the catalogue for each piece, every time
// this player's card is shown to others (friends, suggestions, guilds).
func clipWantGift(userID, wantGift string) string {
	pieces := 0
	for i := 0; i < len(wantGift); i++ {
		if wantGift[i] == ',' {
			if pieces++; pieces == kWantGiftSlots {
				wantGift = wantGift[:i]
				break
			}
		}
	}
	if len(wantGift) > kMaxWantGiftBytes {
		logWarn("FixGiftInfo: " + userID + " sent a " + itoa(len(wantGift)) +
			"-byte wish list; the stored one is kept")
		return ""
	}
	return wantGift
}

// FixGiftInfo is HANDLEF(FixGiftInfo).
func FixGiftInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("FixGiftInfo: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.FixGiftInfoReq
	_ = handlers.ReadRequest("FixGiftInfo", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var wantGift, receiveIDs, sendPairs string
	for _, node := range req.Nodes {
		wantGift = node.WantGift
		receiveIDs = node.ReceiveIds
		sendPairs = node.SendPairs
	}

	wantGift = clipWantGift(identity.UserID, wantGift)
	sends := gme.ParseGiftSends(sendPairs)
	paid := int32(0)
	delivered := int32(0)
	caught, err := catchDb(func() error {
		tx, err := gme.NewTransaction(ctx, handlers.TheDb())
		if err != nil {
			return err
		}
		// The transaction goes out of scope at the end of the try block: commit if still open
		// (a failed request has already rolled it back).
		defer tx.Release()

		// The preference first: even a claim that gives nothing stores it.
		if wantGift != "" {
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET want_gift = $1 WHERE id = $2;",
				wantGift, identity.UserID); err != nil {
				return err
			}
		}

		if paid, err = gme.ClaimGifts(ctx, tx, identity, receiveIDs); err != nil {
			return err
		}
		delivered, err = gme.SendGifts(ctx, tx, identity, sends)
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FixGiftInfo: DB error: " + caught.Msg)
		// SUCCESS anyway: an error response closes the session.
		return handlers.Success("{}"), nil
	}

	wants := ""
	if wantGift != "" {
		wants = ", wants " + wantGift
	}
	logInfo("FixGiftInfo: " + identity.UserID + " claimed " + itoa(paid) + " gift(s), delivered " +
		itoa(delivered) + " of " + itoa(len(sends)) + " sent" + wants)

	// Reloaded AFTER the commit of the writes: a failure while building the list cannot
	// undo a claim or a send.
	var resp packets.GetGiftInfoResp
	if err := catchStd(func() error {
		var err error
		resp.GiftInfo, err = gme.LoadGiftInbox(ctx, handlers.TheDb(), identity)
		return err
	}); err != nil {
		logError("FixGiftInfo: gift list for the reply failed: " + err.Error())
		return handlers.Success("{}"), nil
	}
	return handlers.SuccessPacket(&resp), nil
}
