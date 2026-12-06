package unit

// Port of gme/handlers/TrialDeck.cpp: the trial squads of the Research Lab (former trials,
// dungeon_type 2). TrialDeckGet (gY63Zvy7) is sent when the client's list is empty;
// TrialDeckEdit (MbdL5D4K) precedes EVERY trial MissionStart. The rows travel under PnjQ49wK
// in both directions, each number as a string. Squad numbers: 0-2 the Trial Zone, 10 the Ep3
// trial (Battle Hall), 99 the new trial (Strategy Zone).
//
// ISO C++: TrialDeckReq / TrialDeckResp are hand-written glz::meta (absent from the KDL).
// The request is read in two passes (IKqx1Cn9 by internal/packets, PnjQ49wK by the forge's
// glaze reader, the other key skipped): same acceptance as glaze, only the error message
// differs.
//
// Ported here by batch L2, with DeckEdit, and not with the missions.

import (
	"context"
	"errors"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() {
	handlers.Register("TrialDeckGet", TrialDeckGet)
	handlers.Register("TrialDeckEdit", TrialDeckEdit)
}

// trialDeckRow is TrialDeckRow, a squad slot as the client writes and reads it.
type trialDeckRow struct {
	deckNum    string // zsiAn9P1
	userUnitID string // edy7fq3L
	memberType string // gr48vsdJ (0 leader, 1 member, 2 Strategy Zone reserve)
	dispOrder  string // XuJL4pc5
}

func (r *trialDeckRow) fields() []forge.GlzField {
	return []forge.GlzField{
		{Key: "zsiAn9P1", Required: true, Read: func(g *forge.GlzReader) { g.String(&r.deckNum) }},
		{Key: "edy7fq3L", Required: true, Read: func(g *forge.GlzReader) { g.String(&r.userUnitID) }},
		{Key: "gr48vsdJ", Required: true, Read: func(g *forge.GlzReader) { g.String(&r.memberType) }},
		{Key: "XuJL4pc5", Required: true, Read: func(g *forge.GlzReader) { g.String(&r.dispOrder) }},
	}
}

// trialDeckReq is TrialDeckReq (TrialDeckGet: login block only; TrialDeckEdit: login block
// and squads).
type trialDeckReq struct {
	loginInfo packets.LoginInfoReq // IKqx1Cn9
	decks     []trialDeckRow       // PnjQ49wK
}

// readTrialDeckReq is glz::read<glz::opts{ .error_on_unknown_keys = false }>(req, json).
func readTrialDeckReq(json string) (trialDeckReq, error) {
	var req trialDeckReq
	// IKqx1Cn9: single_array<LoginInfoReq>, the same member as SummonerJournalInfoReq.
	var login packets.SummonerJournalInfoReq
	loginErr := packets.Unmarshal([]byte(json), &login)
	req.loginInfo = login.LoginInfo

	r := forge.NewGlzReader([]byte(json), packets.Options{})
	decksErr := r.Read(func(g *forge.GlzReader) {
		g.Object([]forge.GlzField{
			{Key: "PnjQ49wK", Required: true, Read: func(g *forge.GlzReader) {
				req.decks = req.decks[:0]
				g.Array(func(int) {
					var row trialDeckRow
					g.Object(row.fields())
					req.decks = append(req.decks, row)
				})
			}},
		})
	})
	if loginErr != nil {
		return req, loginErr
	}
	return req, decksErr
}

// writeTrialDeckResp is glz::write_json(TrialDeckResp{decks}).
func writeTrialDeckResp(decks []trialDeckRow) string {
	var b strings.Builder
	b.WriteString(`{"PnjQ49wK":[`)
	for i, row := range decks {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(`{"zsiAn9P1":` + glazeString(row.deckNum) +
			`,"edy7fq3L":` + glazeString(row.userUnitID) +
			`,"gr48vsdJ":` + glazeString(row.memberType) +
			`,"XuJL4pc5":` + glazeString(row.dispOrder) + `}`)
	}
	b.WriteString(`]}`)
	return b.String()
}

// kMaxTrialSlots is kMaxTrialSlots, the slots per squad (5 units plus up to
// max_reserve_num reserves); the bound only discards noise.
const kMaxTrialSlots int64 = 32

// trialDeckGroup is TrialDeckGroup, the squads a TrialDeckEdit row can name, grouped as the
// client counts them.
type trialDeckGroup int

const (
	trialZone trialDeckGroup = iota
	trialEp3
	trialNew
)

// trialDeckGroupOf is trialDeckGroup(deckNum).
func trialDeckGroupOf(deckNum int64) (trialDeckGroup, bool) {
	switch {
	case deckNum >= 0 && deckNum <= 2:
		return trialZone, true
	case deckNum == 10:
		return trialEp3, true
	case deckNum == 99:
		return trialNew, true
	}
	return 0, false
}

// groupFilter is groupFilter(group), the numbers the DELETE clears for a group.
func groupFilter(group trialDeckGroup) string {
	switch group {
	case trialZone:
		return "deck_num BETWEEN 0 AND 2"
	case trialEp3:
		return "deck_num = 10"
	case trialNew:
		return "deck_num = 99"
	}
	return "0"
}

// trialParseInt is parseInt(raw), a decimal int64 over the whole text.
func trialParseInt(raw string) (int64, bool) {
	value, n, ec := fromCharsInt64(raw)
	if raw == "" || ec != util.FromCharsOK || n != len(raw) {
		return 0, false
	}
	return value, true
}

// TrialDeckGet is HANDLEF(TrialDeckGet), the player's trial squads. With none, squad 1 is
// seeded from the active normal squad (what the client would do by itself); units sold since
// are left out.
func TrialDeckGet(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	req, err := readTrialDeckReq(json)
	if err != nil {
		logWarn("TrialDeckGet: parse error: " + err.Error())
	}

	identity, err := userIdentity(ctx, req.loginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	d := handlers.TheDb()
	scenario := ""
	if req.loginInfo.ScenarioInfo != nil {
		scenario = *req.loginInfo.ScenarioInfo
	}
	if err := gme.StoreClientScenarioMarkers(ctx, d, identity,
		req.loginInfo.SpecialScenarioInfo, scenario); err != nil {
		return handlers.HandleResult{}, err
	}

	// Read before writing: a failed read must arrive as an error, not as "no squad".
	stored, err := d.Exec(ctx,
		"SELECT EXISTS (SELECT 1 FROM user_trial_decks WHERE user_id = $1) AS any_row;", identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if stored.Empty() || stored.At(0).Int64("any_row") == 0 {
		// try { … } catch (const drogon::orm::DrogonDbException&): nothing stored to lose.
		err := func() (err error) {
			defer func() {
				if r := recover(); r != nil {
					if e, ok := r.(*db.Error); ok {
						err = e
						return
					}
					panic(r)
				}
			}()
			seeded, err := d.Exec(ctx,
				"INSERT OR IGNORE INTO user_trial_decks (user_id, deck_num, disp_order, member_type, user_unit_id)"+
					" SELECT d.user_id, 0, d.disp_order, d.member_type, d.user_unit_id"+
					" FROM user_decks d JOIN user_info i ON i.id = d.user_id"+
					" WHERE d.user_id = $1 AND d.deck_type = 1 AND d.deck_num = i.active_deck AND d.user_unit_id > 0;",
				identity.UserID)
			if err != nil {
				return err
			}
			if n := seeded.AffectedRows(); n > 0 {
				logInfo("TrialDeckGet: seeded trial squad 1 (" + itoa(n) +
					" unit(s)) from the active squad for " + identity.UserID)
			}
			return nil
		}()
		if err != nil {
			var dbErr *db.Error
			if !errors.As(err, &dbErr) {
				return handlers.HandleResult{}, err
			}
			logWarn("TrialDeckGet: could not seed trial squad 1 for " + identity.UserID + ": " + dbErr.Msg)
		}
	}

	rows, err := d.Exec(ctx,
		"SELECT t.deck_num, t.user_unit_id, t.member_type, t.disp_order FROM user_trial_decks t"+
			" JOIN user_units u ON u.user_unit_id = t.user_unit_id AND u.user_id = t.user_id"+
			" WHERE t.user_id = $1 ORDER BY t.deck_num, t.disp_order;",
		identity.UserID)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	decks := make([]trialDeckRow, 0, rows.Len())
	for _, r := range rows.Rows() {
		decks = append(decks, trialDeckRow{
			deckNum:    r.String("deck_num"),
			userUnitID: r.String("user_unit_id"),
			memberType: r.String("member_type"),
			dispOrder:  r.String("disp_order"),
		})
	}

	logInfo("TrialDeckGet: " + itoa(len(decks)) + " squad slot(s) for " + identity.UserID)
	return handlers.Success(writeTrialDeckResp(decks)), nil
}

// TrialDeckEdit is HANDLEF(TrialDeckEdit), saves the trial squads. It precedes every trial
// MissionStart: a malformed row is discarded, never rejected.
func TrialDeckEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	req, err := readTrialDeckReq(json)
	if err != nil {
		// A half-read body must not replace the stored squads.
		logError("TrialDeckEdit: parse error, squads left unchanged: " + err.Error())
		return handlers.Success("{}"), nil
	}

	identity, err := userIdentity(ctx, req.loginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	tx, err := gme.NewTransaction(ctx, handlers.TheDb())
	if err != nil {
		return handlers.HandleResult{}, err
	}
	defer tx.Release()
	if _, err := guard(tx, func() (*handlers.HandleResult, error) {
		scenario := ""
		if req.loginInfo.ScenarioInfo != nil {
			scenario = *req.loginInfo.ScenarioInfo
		}
		if err := gme.StoreClientScenarioMarkers(ctx, tx, identity,
			req.loginInfo.SpecialScenarioInfo, scenario); err != nil {
			return nil, err
		}

		var owned util.SortedSet[int64]
		ownedRows, err := tx.Exec(ctx,
			"SELECT user_unit_id FROM user_units WHERE user_id = $1;", identity.UserID)
		if err != nil {
			return nil, err
		}
		for _, row := range ownedRows.Rows() {
			owned.Insert(row.Int64("user_unit_id"))
		}

		// The client sends its whole list: a cleared squad is simply absent. A group with no
		// row at all is left as it is.
		var groups util.SortedSet[int]
		for _, member := range req.decks {
			if deckNum, ok := trialParseInt(member.deckNum); ok {
				if group, ok := trialDeckGroupOf(deckNum); ok {
					groups.Insert(int(group))
				}
			}
		}
		for group := range groups.All() {
			if _, err := tx.Exec(ctx,
				"DELETE FROM user_trial_decks WHERE user_id = $1 AND "+groupFilter(trialDeckGroup(group))+";",
				identity.UserID); err != nil {
				return nil, err
			}
		}

		stored, dropped := 0, 0
		for _, member := range req.decks {
			deckNum, deckOK := trialParseInt(member.deckNum)
			unit, unitOK := trialParseInt(member.userUnitID)
			memberType, typeOK := trialParseInt(member.memberType)
			dispOrder, orderOK := trialParseInt(member.dispOrder)
			_, groupOK := trialDeckGroupOf(deckNum)
			if !deckOK || !groupOK || !unitOK || !owned.Contains(unit) ||
				!typeOK || memberType < 0 || memberType > 2 ||
				!orderOK || dispOrder < 0 || dispOrder >= kMaxTrialSlots {
				logWarn("TrialDeckEdit: slot dropped (deck '" + member.deckNum + "', unit '" +
					member.userUnitID + "', type '" + member.memberType + "', order '" +
					member.dispOrder + "')")
				dropped++
				continue
			}
			if _, err := tx.Exec(ctx,
				"INSERT INTO user_trial_decks (user_id, deck_num, disp_order, member_type, user_unit_id)"+
					" VALUES ($1, $2, $3, $4, $5)"+
					" ON CONFLICT(user_id, deck_num, disp_order) DO UPDATE SET"+
					" member_type = excluded.member_type, user_unit_id = excluded.user_unit_id;",
				identity.UserID, deckNum, dispOrder, memberType, unit); err != nil {
				return nil, err
			}
			stored++
		}

		logInfo("TrialDeckEdit: stored " + itoa(stored) + " squad slot(s), dropped " + itoa(dropped) +
			" for " + identity.UserID)
		return nil, nil
	}); err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.Success("{}"), nil
}
