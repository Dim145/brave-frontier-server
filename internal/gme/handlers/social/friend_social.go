package social

// Port of gme/handlers/FriendSocial.cpp: the social menu between real players (requests,
// search, favorites). Each response is the COMPLETE social list (gme::socialReply), since
// FriendInfoList is replaced whole on the client side. A database error still answers
// "{}" as a success: an error response closes the session.

import (
	"context"
	"sort"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gsocial "bfserver/internal/gme/social"
	"bfserver/internal/packets"
	"bfserver/internal/push"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("FriendGetAgree", FriendGetAgree)
	handlers.Register("FriendAgree", FriendAgree)
	handlers.Register("FriendRefuse", FriendRefuse)
	handlers.Register("FriendSearch", FriendSearch)
	handlers.Register("FriendRandomSearch", FriendRandomSearch)
	handlers.Register("FriendFavorite", FriendFavorite)
}

// namedIds is namedIds(req), all the ids the request names: h7eY3sAK plus the
// comma-separated list of FriendRefuse, without duplicates (std::set: byte order), 100 at
// most.
func namedIds(req *packets.FriendTargetReq) []string {
	ids := map[string]struct{}{}
	for _, node := range req.Nodes {
		if node.UserID != "" {
			ids[node.UserID] = struct{}{}
		}
		item := []byte{}
		for _, ch := range []byte(node.UserIdsCsv + ",") {
			if ch != ',' {
				item = append(item, ch)
				continue
			}
			if len(item) > 0 {
				ids[string(item)] = struct{}{}
			}
			item = item[:0]
		}
	}
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	sort.Strings(out)
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

// typedDigits is typedDigits(req), the typed public id if it looks like one (1 to 12
// ASCII digits, whitespace removed), otherwise "".
func typedDigits(req *packets.FriendSearchReq) string {
	if len(req.Nodes) == 0 {
		return ""
	}
	text := req.Nodes[0].FriendID
	kept := make([]byte, 0, len(text))
	for i := 0; i < len(text); i++ {
		if !util.IsSpace(text[i]) {
			kept = append(kept, text[i])
		}
	}
	digits := len(kept) > 0 && len(kept) <= 12
	for i := 0; digits && i < len(kept); i++ {
		digits = util.IsDigit(kept[i])
	}
	if !digits {
		return ""
	}
	return string(kept)
}

// replyWithList is replyWithList(name, identity, extra), the response of each handler of
// the file; "{}" if the database fails during the build.
func replyWithList(ctx context.Context, name string, identity gme.UserIdentity, extra []packets.FriendInfo) (handlers.HandleResult, error) {
	var reply string
	caught, err := catchDb(func() error {
		var err error
		reply, err = gme.SocialReply(ctx, handlers.TheDb(), identity, extra)
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError(name + ": DB error building the list: " + caught.Msg)
		return handlers.Success("{}"), nil
	}
	return handlers.Success(reply), nil
}

// FriendGetAgree is HANDLEF(FriendGetAgree) (aVqJrR08), the requests screen: the list,
// with requests older than two weeks removed first.
func FriendGetAgree(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.FriendGetAgreeReq
	_ = handlers.ReadRequest("FriendGetAgree", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	caught, err := catchDb(func() error {
		return gme.ExpireStaleRequests(ctx, handlers.TheDb(), identity.UserID)
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logWarn("FriendGetAgree: expiry failed: " + caught.Msg)
	}
	return replyWithList(ctx, "FriendGetAgree", identity, nil)
}

// FriendAgree is HANDLEF(FriendAgree) (NYKBH4V6), accept a request. The ONLY friend
// response that can reject (FriendAgreeConnectScene goes back to the list on -4000).
func FriendAgree(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.FriendTargetReq
	_ = handlers.ReadRequest("FriendAgree", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	var refusal *handlers.HandleResult
	var accepted []string // Go extension (push notifications): the requesters to notify
	caught, err := catchDb(func() error {
		for _, node := range req.Nodes {
			outcome, err := gme.AcceptRequest(ctx, handlers.TheDb(), identity.UserID, node.UserID)
			if err != nil {
				return err
			}
			if outcome == gme.AgreeOutcomeSelfFull {
				r := handlers.RefuseToRetry("Your friend list is full.")
				refusal = &r
				return nil
			}
			if outcome == gme.AgreeOutcomeTargetFull {
				r := handlers.RefuseToRetry("That Summoner's friend list is full.")
				refusal = &r
				return nil
			}
			what := " (no pending request)"
			if outcome == gme.AgreeOutcomeAccepted {
				what = " accepted"
				accepted = append(accepted, node.UserID)
			}
			logInfo("FriendAgree: " + identity.UserID + " <- " + node.UserID + what)
		}
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if refusal != nil {
		return *refusal, nil
	}
	if caught != nil {
		logError("FriendAgree: DB error: " + caught.Msg)
	} else {
		for _, applicant := range accepted {
			push.NotifyFriendAccepted(identity.UserID, applicant)
		}
	}
	return replyWithList(ctx, "FriendAgree", identity, nil)
}

// FriendRefuse is HANDLEF(FriendRefuse) (N5SQd7oA), reject a received request, cancel a
// sent request, or reject everything. Only pending pairs are touched.
func FriendRefuse(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.FriendTargetReq
	_ = handlers.ReadRequest("FriendRefuse", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	caught, err := catchDb(func() error {
		dropped, err := gme.RefuseOrCancel(ctx, handlers.TheDb(), identity.UserID, namedIds(&req))
		if err != nil {
			return err
		}
		logInfo("FriendRefuse: " + identity.UserID + " dropped " + itoa(dropped) + " request(s)")
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FriendRefuse: DB error: " + caught.Msg)
	}
	return replyWithList(ctx, "FriendRefuse", identity, nil)
}

// FriendSearch is HANDLEF(FriendSearch) (umNt8M7i), find a player by their public id: a
// type 4 row. The client itself decides "that's you" and "not found".
// The account reset goes through this box (AccountReset.hpp).
func FriendSearch(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.FriendSearchReq
	_ = handlers.ReadRequest("FriendSearch", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	if !gme.AllowRate("search", identity.UserID, 20, 600) {
		return handlers.RefuseToRetry("Too many searches. Try again in a few minutes."), nil
	}

	digits := typedDigits(&req)
	if digits != "" {
		var popup string
		var shown bool
		caught, err := catchDb(func() error {
			var err error
			popup, shown, err = gsocial.AccountResetSearch(ctx, handlers.TheDb(), identity, digits)
			return err
		})
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if caught != nil {
			logError("FriendSearch: account reset: DB error: " + caught.Msg)
			return handlers.RefuseToRetry(
				"Something went wrong, so nothing was reset. Search 000000 to try again."), nil
		}
		if shown {
			return handlers.RefuseToRetry(popup), nil
		}
	}

	var found []packets.FriendInfo
	caught, err := catchDb(func() error {
		database := handlers.TheDb()
		var who string
		var have bool
		if digits != "" {
			var err error
			if who, have, err = gme.UserIDForPublicID(ctx, database, digits); err != nil {
				return err
			}
		}
		// Sandbox and normal accounts do not find each other.
		if have {
			same, err := gme.Sandbox.SamePool(ctx, database, identity.UserID, who)
			if err != nil {
				return err
			}
			have = same
		}
		if have {
			card, ok, err := gme.LoadPlayerCard(ctx, database, who)
			if err != nil {
				return err
			}
			if ok {
				found = append(found, gme.FriendInfoFromCard(card, gme.KRelSearchRow, nil))
			}
		}
		logInfo("FriendSearch: " + identity.UserID + " searched '" + digits + "': " +
			itoa(len(found)) + " match")
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FriendSearch: DB error: " + caught.Msg)
	}
	return replyWithList(ctx, "FriendSearch", identity, found)
}

// FriendRandomSearch is HANDLEF(FriendRandomSearch) (mE5gUQOp), "suggest players".
// Never a rejection. Real players at the closest level first; NPC strangers fill in so
// that an almost empty server suggests someone.
func FriendRandomSearch(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.FriendRandomSearchReq
	_ = handlers.ReadRequest("FriendRandomSearch", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	var rows []packets.FriendInfo
	caught, err := catchDb(func() error {
		database := handlers.TheDb()
		if gme.AllowRate("random", identity.UserID, 30, 600) {
			cards, err := gme.UnrelatedPlayers(ctx, database, identity.UserID, gme.KRandomSearchCount, false)
			if err != nil {
				return err
			}
			for _, card := range cards {
				rows = append(rows, gme.FriendInfoFromCard(card, gme.KRelSearchRow, nil))
			}
		}
		if len(rows) < 5 {
			peak, err := gme.GetPlayerPeak(ctx, database, identity)
			if err != nil {
				return err
			}
			roster, err := gme.LoadFriendRoster(ctx, database, identity, false)
			if err != nil {
				return err
			}
			npc := gme.SocialList(gme.StrangerSuggestions(roster, identity.UserID, gme.GiftToday(), peak), peak)
			for _, row := range npc {
				row.FriendType = packets.I32Str(gme.KRelSearchRow)
				rows = append(rows, row)
			}
		}
		logInfo("FriendRandomSearch: " + itoa(len(rows)) + " candidate(s) for " + identity.UserID)
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FriendRandomSearch: DB error: " + caught.Msg)
	}
	return replyWithList(ctx, "FriendRandomSearch", identity, rows)
}

// FriendFavorite is HANDLEF(FriendFavorite) (ps6Vgx4R), star a friend. A real friend
// keeps the flag on the relation on this side, an NPC friend on its row of the list.
func FriendFavorite(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.FriendTargetReq
	_ = handlers.ReadRequest("FriendFavorite", json, &req)
	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	caught, err := catchDb(func() error {
		database := handlers.TheDb()
		for _, node := range req.Nodes {
			on := node.Favorite == 1
			set, err := gme.SetRelationFavorite(ctx, database, identity.UserID, node.UserID, on)
			if err != nil {
				return err
			}
			if !set {
				flag := int32(0) // on ? 1 : 0 (int)
				if on {
					flag = 1
				}
				if _, err := database.Exec(ctx,
					"UPDATE user_friends SET favorite = $1 WHERE user_id = $2 AND friend_id = $3;",
					flag, identity.UserID, node.UserID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if caught != nil {
		logError("FriendFavorite: DB error: " + caught.Msg)
	}
	return replyWithList(ctx, "FriendFavorite", identity, nil)
}
