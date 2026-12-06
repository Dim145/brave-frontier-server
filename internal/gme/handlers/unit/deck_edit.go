package unit

// Port of gme/handlers/DeckEdit.cpp: DeckEdit (m2Ve9PkJ), the active squad, the Arena squad,
// the squads sent and, on a name change (PlayerInfoScene2), the new name the client adds to
// the team node (Ti62XfZK.B5JQyV8j, missing from the generated packet, so read from the raw
// body).

import (
	"context"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("DeckEdit", DeckEdit) }

// parseArenaDeck is parseArenaDeck(raw), the Arena squad number (0 to 9); any other text is
// ignored rather than stored.
func parseArenaDeck(raw *string) (int32, bool) {
	if raw == nil || *raw == "" {
		return 0, false
	}
	value, n, ec := util.FromCharsInt32(*raw)
	if ec != util.FromCharsOK || n != len(*raw) || value < 0 || value > 9 {
		return 0, false
	}
	return value, true
}

// requestedHandleName is requestedHandleName(json), the new name a rename sends, "" if
// none. The body is read as a glz::generic (strict JSON, string bytes kept as they are):
// gme.NewRaidRequest is its port.
func requestedHandleName(json string) string {
	parsed := gme.NewRaidRequest(json)
	raw := parsed.Raw("Ti62XfZK") // "": non-object root, unreadable JSON or missing key
	if raw == "" {
		return ""
	}
	// An array: only its FIRST element counts (empty: nothing). Raw is rewritten as compact
	// JSON, so "[{" says the first element is an object.
	if strings.HasPrefix(raw, "[") && !strings.HasPrefix(raw, "[{") {
		return ""
	}
	team := parsed.Node("Ti62XfZK") // the object, or the first element of the array
	if team == nil || !team.IsObject() || !team.Contains("B5JQyV8j") {
		return ""
	}
	name := team.Get("B5JQyV8j")
	if !name.IsString() {
		return ""
	}
	return name.Str()
}

// acceptableHandleName is acceptableHandleName(name), the name check, moved into the core
// (gme.AcceptableHandleName) to be shared with CreateUser (intended deviation E11).
func acceptableHandleName(name string) bool { return gme.AcceptableHandleName(name) }

// DeckEdit is HANDLEF(DeckEdit).
func DeckEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.DeckEditReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		e := err.Error()
		logError("DeckEditReq deserialization failed:\n" + e)
		return handlers.Error("Deserialization error", e), nil
	}

	res, err := gme.GetUserIdentity(ctx, handlers.TheDb(), req.LoginInfo, true, false)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	identity, err := res.NonEmpty()
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// A rejected name is logged and skipped, never rejected: the squad must be saved.
	newName := requestedHandleName(json)
	rename := newName != "" && acceptableHandleName(newName)
	if newName != "" && !rename {
		logWarn("DeckEdit: " + identity.UserID + " asked for an unusable name; kept the old one")
	}

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	if _, err := guard(tx, func() (*handlers.HandleResult, error) {
		updated, err := db.DatabaseInterface.Update(ctx, tx, "user_info",
			db.Data("active_deck", uint32(req.TeamInfo.ActiveDeck)),
			db.Lookup("id", identity.UserID))
		if err != nil {
			return nil, err
		}
		if _, err := updated.NonEmpty(); err != nil {
			return nil, err
		}

		// The Arena squad travels in the same node.
		if arenaDeck, ok := parseArenaDeck(req.TeamInfo.ArenaDeck); ok {
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET active_arena_deck = $1 WHERE id = $2;",
				arenaDeck, identity.UserID); err != nil {
				return nil, err
			}
		}

		if rename {
			if _, err := tx.Exec(ctx,
				"UPDATE user_info SET username = $1 WHERE id = $2;", newName, identity.UserID); err != nil {
				return nil, err
			}
			logInfo("DeckEdit: " + identity.UserID + " is now named " + newName)
		}

		if len(req.PartyDeckInfo) > 0 {
			decks, err := gme.UpdateDecks(ctx, tx, identity, req.PartyDeckInfo)
			if err != nil {
				return nil, err
			}
			if _, err := decks.NonEmpty(); err != nil {
				return nil, err
			}
		}

		// The login block carries the progress of the client's cutscenes.
		scenario := ""
		if req.LoginInfo.ScenarioInfo != nil {
			scenario = *req.LoginInfo.ScenarioInfo
		}
		return nil, gme.StoreClientScenarioMarkers(ctx, tx, identity,
			req.LoginInfo.SpecialScenarioInfo, scenario)
	}); err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.Success("{}"), nil
}
