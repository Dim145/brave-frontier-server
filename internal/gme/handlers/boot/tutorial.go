package boot

// Port of gme/handlers/Tutorial.cpp: NgwordCheck (name check, always accepted),
// CreateUser (creation of the player and their starter units), TutorialSkip and
// TutorialUpdate (tutorial progress and end gifts).

import (
	"context"
	"errors"
	"strconv"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("NgwordCheck", NgwordCheck)
	handlers.Register("CreateUser", CreateUser)
	handlers.Register("TutorialSkip", TutorialSkip)
	handlers.Register("TutorialUpdate", TutorialUpdate)
}

// kTutorialPotionItemID is the healing potion every new player receives; the start
// of the tutorial uses it to explain battle items.
const kTutorialPotionItemID uint32 = 20000

// kTutorialGiftReceiptType marks an end-of-tutorial gift; it also serves as a guard
// (TutorialUpdate comes back several times with end_flag=1).
const kTutorialGiftReceiptType int32 = 1

// The forge's starter pack (starter.json, otherwise 5 gems, 10000 zel and 3 potions),
// in the common reward vocabulary (30Kw4WBa).
const (
	kTutorialGiftText = "Tutorial Complete Bonus" // ZC0msu2L, the tile text
	kPresentZel       = int32(3)
	kPresentItem      = int32(4)
	kPresentUnit      = int32(6)
	kPresentGems      = int32(8)
	kPresentKarma     = int32(11)
)

// getStarterUnit returns the starter unit of the chosen element.
func getStarterUnit(element uint32) (uint32, bool) {
	switch element {
	case 1:
		return 10011, true
	case 2:
		return 20011, true
	case 3:
		return 30011, true
	case 4:
		return 40011, true
	}
	return 0, false
}

// NgwordCheck ports HANDLEF(NgwordCheck).
func NgwordCheck(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	return handlers.Success("{}"), nil
}

// errUserExists means a player already exists for this account, as seen in the transaction
// (E11).
var errUserExists = errors.New("user already exists")

// CreateUser ports HANDLEF(CreateUser).
func CreateUser(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.CreateUserReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		e := err.Error()
		logError("CreateUserReq deserialization failed:\n" + e)
		return handlers.Error("Deserialization error", e), nil
	}

	handleName := req.LoginInfo.HandleName
	// Intended deviation (E11): the name follows the DeckEdit rule (1 to 8 characters, no
	// control characters, no "<" ">", no invisible formatting); a rejected character is
	// removed, the excess cut. The C++ server stored the name as is (up to 1 MiB, control
	// characters included), then showed it to other players (friends, guilds, arena, raids).
	if clean := gme.SanitizeHandleName(handleName); clean != handleName {
		logWarn("CreateUser: unusable handle name (" + itoa(len(handleName)) + " bytes) stored as \"" + clean + "\"")
		handleName = clean
	}
	if handleName == "" {
		return handlers.Error("Missing handle name",
			"CreateUser request did not include a handle name"), nil
	}

	// A stale user_id from the client is ignored, as in Initialize; CreateUser only
	// runs if this connection has no player (checked below).
	res, err := gme.GetUserIdentity(ctx, handlers.TheDb(), req.LoginInfo, true, true)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	identity := res.Data
	if identity.UserID != "" {
		return handlers.Error("User already exists",
			"CreateUser cannot create a second user for this Gumi Live user"), nil
	}
	identity.UserID = util.RandomID()

	// The starter units.
	starterUnitID, ok := getStarterUnit(uint32(req.SelectedElement.Element))
	if !ok {
		return handlers.Error("Invalid tutorial starter element"), nil
	}
	units := archive.UnitArchiverInstance()
	starter, okStarter := gme.FromArchivedUnit(starterUnitID, units.GetRandomType())
	burny, okBurny := gme.FromArchivedUnit(10030, units.GetRandomType())
	sparky, okSparky := gme.FromArchivedUnit(40030, units.GetRandomType())
	if !okStarter || !okBurny || !okSparky {
		return handlers.Error("Archive error", "Unable to create tutorial units from archive"), nil
	}

	// One transaction, to avoid an invalid intermediate state; committed at the end of the
	// block (destruction of the shared_ptr).
	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	err = catchRollback(tx, func() error {
		// Intended deviation (E11): "no player yet" rechecked inside the transaction.
		// The C++ server only checked it before: two simultaneous CreateUser calls created
		// two players for the same account (the second, unreachable, stayed in the
		// rankings and lists).
		existing, err := tx.Exec(ctx, "SELECT 1 FROM user_info WHERE gumi_user_id = $1 LIMIT 1;", identity.GumiUserID)
		if err != nil {
			return err
		}
		if !existing.Empty() {
			return errUserExists
		}

		// The new player.
		levelMst, ok := gme.GetLevelMst(1)
		if !ok {
			return runtimeError("Unable to create user without level MST")
		}

		inserted, err := db.DatabaseInterface.Insert(ctx, tx, "user_info",
			db.Data("id", identity.UserID),
			db.Data("gumi_user_id", identity.GumiUserID),
			db.Data("device_id", ""),
			db.Data("username", handleName),
			db.Data("level", uint32(1)),
			db.Data("zel", uint64(5000)),
			db.Data("karma", uint64(1000)),
			db.Data("energy", uint32(levelMst.Energy)),
			db.Data("energy_full_ts", uint64(0)),
			db.Data("max_warehouse_count", gme.KBaseItemBoxSlots))
		if err != nil {
			return err
		}
		if _, err := inserted.NonEmpty(); err != nil {
			return err
		}

		addUnit := func(unit *packets.UserUnitInfo) error {
			added, err := gme.AddUserUnit(ctx, tx, identity, *unit, true)
			if err != nil {
				return err
			}
			*unit, err = added.NonEmpty()
			return err
		}
		addDeck := func(userUnitID packets.U32Str, dispOrder int32) error {
			added, err := db.PacketInterfaceFor[packets.UserPartyDeckInfo]{}.Insert(ctx, tx, "user_decks",
				packets.UserPartyDeckInfo{
					UserUnitID: packets.I64Str(userUnitID),
					DeckType:   1,
					DeckNum:    0,
					MemberType: 1,
					DispOrder:  packets.I32Str(dispOrder),
				},
				db.Data("user_id", identity.UserID))
			if err != nil {
				return err
			}
			_, err = added.NonEmpty()
			return err
		}

		if err := addUnit(&starter); err != nil {
			return err
		}
		decks, err := gme.AddDefaultDecks(ctx, tx, identity, starter)
		if err != nil {
			return err
		}
		if _, err := decks.NonEmpty(); err != nil {
			return err
		}
		if err := addUnit(&burny); err != nil {
			return err
		}
		if err := addDeck(burny.UserUnitID, 0); err != nil {
			return err
		}
		if err := addUnit(&sparky); err != nil {
			return err
		}
		if err := addDeck(sparky.UserUnitID, 1); err != nil {
			return err
		}

		// A healing potion (item 20000) for every new player…
		item, err := gme.AddUserItem(ctx, tx, identity, kTutorialPotionItemID, 1)
		if err != nil {
			return err
		}
		if _, err := item.NonEmpty(); err != nil {
			return err
		}

		// … and in the battle item bar: tuto1.txt BLOCKS without it ("Tap
		// the cure to give it a try").
		equipped, err := db.DatabaseInterface.Insert(ctx, tx, "user_equip_items",
			db.Data("user_id", identity.UserID),
			db.Data("disp_order", uint32(0)),
			db.Data("item_id", kTutorialPotionItemID),
			db.Data("item_num", uint32(1)))
		if err != nil {
			return err
		}
		if _, err := equipped.NonEmpty(); err != nil {
			return err
		}

		// The town, right away: nothing else creates it, and an empty town crashes the
		// client on entry (tuto15.txt goes through it on the way to the summon gate).
		return gme.ProvisionTown(ctx, tx, identity)
	})
	if errors.Is(err, errUserExists) {
		return handlers.Error("User already exists",
			"CreateUser cannot create a second user for this Gumi Live user"), nil
	}
	if err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.Success("{}"), nil
}

// TutorialSkip ports HANDLEF(TutorialSkip), a simple acknowledgement.
func TutorialSkip(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var resp packets.TutorialSkipResp
	resp.TutorialSkipInfo.Ack = true
	return handlers.SuccessPacket(&resp), nil
}

// TutorialUpdate ports HANDLEF(TutorialUpdate). The two tutorial markers travel
// in the login envelope and are stored as is; at the end of the tutorial, the
// gifts promised by the client are put in the box, only once.
func TutorialUpdate(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.TutorialUpdateReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		e := err.Error()
		logError("TutorialUpdateReq deserialization failed:\n" + e)
		return handlers.Error("Deserialization error", e), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// tutorial_status (9sQM2XcN) points to the client's next script;
	// tutorial_end_flag (sv6BEI8X) is its own "I'm done" verdict.
	updated, err := db.DatabaseInterface.Update(ctx, handlers.TheDb(), "user_info",
		db.Data("tutorial_status", int32(req.LoginInfo.TutorialStatus)),
		db.Data("tutorial_end_flag", bool(req.LoginInfo.TutorialEndFlag)),
		db.Lookup("gumi_user_id", identity.GumiUserID),
		db.Lookup("id", identity.UserID))
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if _, err := updated.NonEmpty(); err != nil {
		return handlers.HandleResult{}, err
	}

	endFlag := "0"
	if req.LoginInfo.TutorialEndFlag {
		endFlag = "1"
	}
	logInfo("TutorialUpdate: status=" + itoa(int32(req.LoginInfo.TutorialStatus)) + " end_flag=" + endFlag)

	// The end-of-tutorial gifts. ⚠ THE CHECK AND THE BOXING ARE A SINGLE
	// TRANSACTION: six simultaneous copies go through one after the other, and each
	// copy after the first finds the first one's gifts.
	if req.LoginInfo.TutorialEndFlag {
		tx, err := gme.NewTransaction(ctx, handlers.TheDb())
		if err != nil {
			return handlers.HandleResult{}, err
		}
		queued := 0
		err = catchRollback(tx, func() error {
			existing, err := tx.Exec(ctx,
				"SELECT 1 FROM user_presents WHERE user_id = $1 AND receipt_type = $2 LIMIT 1;",
				identity.UserID, kTutorialGiftReceiptType)
			if err != nil {
				return err
			}
			if !existing.Empty() {
				return nil
			}

			// One gift per currency and per item line, one per unit.
			pack := forge.GetStarterPack()
			type gift struct {
				kind   int32
				target string
				count  int32
			}
			var gifts []gift
			if pack.Gems > 0 {
				gifts = append(gifts, gift{kPresentGems, "", pack.Gems})
			}
			if pack.Zel > 0 {
				gifts = append(gifts, gift{kPresentZel, "", pack.Zel})
			}
			if pack.Karma > 0 {
				gifts = append(gifts, gift{kPresentKarma, "", pack.Karma})
			}
			for _, item := range pack.Items {
				gifts = append(gifts, gift{kPresentItem, strconv.FormatInt(int64(item.ID), 10), item.Count})
			}
			for _, unit := range pack.Units {
				gifts = append(gifts, gift{kPresentUnit, strconv.FormatInt(int64(unit), 10), 1})
			}
			for _, g := range gifts {
				if err := gme.AddUserPresent(ctx, tx, identity, g.kind, g.target, g.count,
					kTutorialGiftReceiptType, kTutorialGiftText, 0); err != nil {
					return err
				}
			}
			queued = len(gifts)
			return nil
		})
		if err != nil {
			tx.Release()
			return handlers.HandleResult{}, err
		}

		// A rejected commit stored nothing: the next TutorialUpdate retries.
		if !gme.CommitTransaction(tx) {
			logError("TutorialUpdate: tutorial-completion gifts for " + identity.UserID + " did not commit")
		} else if queued > 0 {
			logInfo("TutorialUpdate: queued " + itoa(queued) + " tutorial-completion gift(s) for " + identity.UserID)
		}
	}

	return handlers.Success("{}"), nil
}
