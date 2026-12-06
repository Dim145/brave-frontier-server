package gme

// Port of gme/common/Relations.hpp and Relations.cpp: friends between REAL players
// (requests, social graph, cards seen by others). A relation = two rows of
// user_relations, one per side, written in a single query; their state is the client's
// friend_type for that side: 1 friend, 2 request sent, 3 request received.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// Values of FriendInfo.friend_type emitted here (FRIENDS_SPEC §1.2).
const (
	KRelFriend    int32 = 1 // kRelFriend
	KRelSent      int32 = 2 // kRelSent
	KRelReceived  int32 = 3 // kRelReceived
	KRelSearchRow int32 = 4 // kRelSearchRow
)

// Chosen limits (FRIENDS_SPEC §6.5).
const (
	KMaxPendingOut        int32 = 30             // kMaxPendingOut
	KMaxPendingIn         int32 = 50             // kMaxPendingIn
	KPendingExpirySec     int64 = 14 * 24 * 3600 // kPendingExpirySec
	KRandomSearchCount    int32 = 20             // kRandomSearchCount
	KRealStrangerCount    int32 = 10             // kRealStrangerCount
	KRealHelperUnitIDBase int32 = 992000         // kRealHelperUnitIdBase
	KOwnHelperCount       int32 = 10             // kOwnHelperCount
	KHelperSquad          int32 = 9              // kHelperSquad: user_decks.deck_num of "Squad 10"
	KOwnHelperUnitIDBase  int32 = 993000         // kOwnHelperUnitIdBase
	KOwnHelperPrefix            = "MYUNIT"       // kOwnHelperPrefix
)

// OwnHelperID is ownHelperId(userUnitId), the card id of one of the player's units in
// their own helper choice.
func OwnHelperID(userUnitID int64) string { return KOwnHelperPrefix + itoa(userUnitID) }

// IsOwnHelperID is isOwnHelperId(id).
func IsOwnHelperID(id string) bool {
	return len(id) > len(KOwnHelperPrefix) && strings.HasPrefix(id, KOwnHelperPrefix)
}

// OwnHelperUnitID is ownHelperUnitId(id), the user_unit_id of an id MYUNIT<digits>
// (std::from_chars on int64_t, "-" sign allowed); false otherwise.
func OwnHelperUnitID(id string) (int64, bool) {
	if !IsOwnHelperID(id) {
		return 0, false
	}
	v, n, ec := fromCharsInt64(id[len(KOwnHelperPrefix):])
	if ec != util.FromCharsOK || n != len(id)-len(KOwnHelperPrefix) {
		return 0, false
	}
	return v, true
}

// fromCharsInt64 is std::from_chars(first, last, int64_t&) in base 10.
func fromCharsInt64(s string) (int64, int, util.FromCharsError) {
	neg := s != "" && s[0] == '-'
	digits := s
	limit := uint64(1<<63 - 1)
	if neg {
		digits = s[1:]
		limit = 1 << 63
	}
	var u uint64
	n, over := 0, false
	for n < len(digits) && util.IsDigit(digits[n]) {
		d := uint64(digits[n] - '0')
		if !over && u > (limit-d)/10 {
			over = true
		} else if !over {
			u = u*10 + d
		}
		n++
	}
	if n == 0 {
		return 0, 0, util.FromCharsInvalid
	}
	if neg {
		n++
	}
	if over {
		return 0, n, util.FromCharsOutOfRange
	}
	if neg {
		return -int64(u), n, util.FromCharsOK
	}
	return int64(u), n, util.FromCharsOK
}

// PlayerCard is what others see of a player: name, level and leader.
type PlayerCard struct {
	UserID       string // user_id
	HandleName   string // handle_name
	FriendID     string // friend_id
	WantGift     string // want_gift
	GuildID      int32  // guild_id, 0 without a guild
	Level        int32  // level
	LastLoginAt  int64  // last_login_at
	UnitID       int32  // unit_id
	UnitLv       int32  // unit_lv
	UnitTypeID   int32  // unit_type_id
	Element      int32  // element
	BaseHp       int32
	BaseAtk      int32
	BaseDef      int32
	BaseRec      int32
	ExtHp        int32
	ExtAtk       int32
	ExtDef       int32
	ExtRec       int32
	BbID         int32
	BbLvl        int32
	SbbID        int32
	SbbLvl       int32
	Sphere1      int32  // sphere_1
	Sphere2      int32  // sphere_2
	FeSkillInfo  string // fe_skill_info: the leader's SP enhancements
	ElgifSkillID int32  // elgif_skill_id: the Extra Skill an Elgif gave it
}

// NewPlayerCard returns the C++ PlayerCard{} (level, unit_lv, unit_type_id, element,
// bb_lvl and sbb_lvl default to 1; Go's zero value sets them to 0).
func NewPlayerCard() PlayerCard {
	return PlayerCard{Level: 1, UnitLv: 1, UnitTypeID: 1, Element: 1, BbLvl: 1, SbbLvl: 1}
}

// Relation is this side's row of a relation.
type Relation struct {
	OtherID   string // other_id
	State     int32  // state
	Favorite  int32  // favorite
	CreatedAt int64  // created_at
}

// ApplyOutcome is enum class ApplyOutcome.
type ApplyOutcome int

const (
	ApplyOutcomeSent ApplyOutcome = iota
	ApplyOutcomeAlreadyPending
	ApplyOutcomeAlreadyFriends
	ApplyOutcomeAutoAccepted
	ApplyOutcomeLimited
	ApplyOutcomeNotFound
)

// AgreeOutcome is enum class AgreeOutcome.
type AgreeOutcome int

const (
	AgreeOutcomeAccepted AgreeOutcome = iota
	AgreeOutcomeNoRequest
	AgreeOutcomeSelfFull
	AgreeOutcomeTargetFull
)

// nowSec is nowSec() of Relations.cpp, std::time(nullptr).
func nowSec() int64 { return systemSeconds() }

// leadingInt is leadingInt(raw), the leading integer of a stored id ("10011", "10011_x",
// ""); 0 if none.
func leadingInt(raw string) int32 {
	if raw == "" {
		return 0
	}
	v, err := util.Stoi(raw)
	if err != nil {
		return 0
	}
	return v
}

// elementID is elementId(s), the word of user_units.element as a client element id;
// 1 for an unknown word.
func elementID(s string) int32 {
	switch s {
	case "fire":
		return 1
	case "water":
		return 2
	case "earth":
		return 3
	case "thunder":
		return 4
	case "light":
		return 5
	case "dark":
		return 6
	}
	return 1
}

// reqTimeString is reqTimeString(at), req_time (3InKeya4), "YYYY-MM-DD hh:mm:ss"
// (strftime), which sorts as a string.
//
// Intended deviation E44: the time in the server's time zone; the C++ writes the UTC time
// (gmtime_r).
func reqTimeString(at int64) string { return formatTm(localTime(at)) }

// secondsSinceLogin is secondsSinceLogin(lastLoginAt), 0CAQ6wUe as the client reads it:
// SECONDS since the last login.
func secondsSinceLogin(lastLoginAt int64) int32 {
	if lastLoginAt <= 0 {
		return 0
	}
	return int32(max(0, nowSec()-lastLoginAt))
}

// kPairWhere selects the two rows of the pair (me, other), in either direction. $1 and
// $2 must be the FIRST parameters of the query (numbered by appearance).
const kPairWhere = "((user_id = $1 AND other_id = $2) OR (user_id = $2 AND other_id = $1))"

func myState(ctx context.Context, database db.Database, me, other string) (int32, error) {
	row, err := database.Exec(ctx,
		"SELECT state FROM user_relations WHERE user_id = $1 AND other_id = $2;", me, other)
	if err != nil {
		return 0, err
	}
	if row.Empty() {
		return 0, nil
	}
	return row.At(0).Int32("state"), nil
}

func countState(ctx context.Context, database db.Database, userID string, state int32) (int32, error) {
	row, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_relations WHERE user_id = $1 AND state = $2;", userID, state)
	if err != nil {
		return 0, err
	}
	return row.At(0).Int32("n"), nil
}

func hasRoom(ctx context.Context, database db.Database, userID string) (bool, error) {
	count, err := FriendCount(ctx, database, userID)
	if err != nil {
		return false, err
	}
	capacity, err := FriendCapacity(ctx, database, userID)
	if err != nil {
		return false, err
	}
	return count < capacity, nil
}

func befriendBoth(ctx context.Context, database db.Database, me, other string) error {
	_, err := database.Exec(ctx,
		"UPDATE user_relations SET state = 1, created_at = $1"+
			" WHERE (user_id = $2 AND other_id = $3) OR (user_id = $3 AND other_id = $2);",
		nowSec(), me, other)
	return err
}

// cardFromRow is cardFromRow(r), a card built from the columns of kCardColumns.
func cardFromRow(r db.Row) PlayerCard {
	c := NewPlayerCard()
	c.UserID = r.String("id")
	c.HandleName = r.String("username")
	c.FriendID = r.String("fid")
	c.WantGift = r.String("want_gift")
	c.GuildID = r.Int32("gid")
	c.Level = r.Int32("level")
	c.LastLoginAt = r.Int64("lla")
	c.UnitID = leadingInt(r.String("unit_id"))
	c.UnitLv = max(r.Int32("unit_lvl"), 1)
	c.UnitTypeID = r.Int32("unit_type_id")
	c.Element = elementID(r.String("element"))
	c.BaseHp = r.Int32("base_hp")
	c.BaseAtk = r.Int32("base_atk")
	c.BaseDef = r.Int32("base_def")
	c.BaseRec = r.Int32("base_rec")
	c.ExtHp = r.Int32("ext_hp")
	c.ExtAtk = r.Int32("ext_atk")
	c.ExtDef = r.Int32("ext_def")
	c.ExtRec = r.Int32("ext_rec")
	c.BbID = leadingInt(r.String("bb_id"))
	c.BbLvl = r.Int32("bb_lvl")
	c.SbbID = leadingInt(r.String("sbb_id"))
	c.SbbLvl = r.Int32("sbb_lvl")
	c.Sphere1 = max(r.Int32("s1"), 0)
	c.Sphere2 = max(r.Int32("s2"), 0)
	c.FeSkillInfo = r.String("fe_skill_info")
	c.ElgifSkillID = max(leadingInt(r.String("es2")), 0)
	return c
}

// LoadOwnHelperCards is loadOwnHelperCards(database, userId), the cards of the units of
// squad 10 (KHelperSquad), in screen order, user_id = OwnHelperID.
func LoadOwnHelperCards(ctx context.Context, database db.Database, userID string) ([]PlayerCard, error) {
	rows, err := database.Exec(ctx,
		"SELECT i.id, i.username, i.level, i.want_gift, COALESCE(i.friend_id, '') AS fid, 0 AS gid,"+
			" COALESCE(g.last_login_at, 0) AS lla, CAST(u.unit_id AS TEXT) AS unit_id, u.unit_lvl,"+
			" u.unit_type_id, u.element, u.base_hp, u.base_atk, u.base_def, u.base_rec,"+
			" u.ext_hp, u.ext_atk, u.ext_def, u.ext_rec, u.bb_id, u.bb_lvl, u.sbb_id, u.sbb_lvl,"+
			" COALESCE(u.eqip_item_id, 0) AS s1, COALESCE(u.eqip_item_id2, 0) AS s2, u.fe_skill_info,"+
			" COALESCE(u.extra_passive_skill_id2, 0) AS es2, u.user_unit_id AS uuid"+
			" FROM user_decks d"+
			" JOIN user_info i ON i.id = d.user_id"+
			" LEFT JOIN gumi_live_users g ON g.id = i.gumi_user_id"+
			" JOIN user_units u ON u.user_id = d.user_id AND u.user_unit_id = d.user_unit_id"+
			" WHERE d.user_id = $1 AND d.deck_type = 1 AND d.deck_num = $2"+
			" ORDER BY d.disp_order LIMIT $3;",
		userID, KHelperSquad, KOwnHelperCount)
	if err != nil {
		return nil, err
	}
	var out []PlayerCard
	for _, r := range rows.Rows() {
		card := cardFromRow(r)
		if card.UnitID == 0 {
			continue
		}
		card.UserID = OwnHelperID(r.Int64("uuid"))
		out = append(out, card)
	}
	return out, nil
}

// LoadUnitCard is loadUnitCard(database, userId, userUnitId), the card of a specific
// unit of the player (raid helper); false if the player does not own it.
func LoadUnitCard(ctx context.Context, database db.Database, userID, userUnitID string) (PlayerCard, bool, error) {
	rows, err := database.Exec(ctx,
		"SELECT i.id, i.username, i.level, i.want_gift, COALESCE(i.friend_id, '') AS fid,"+
			" COALESCE((SELECT gm.guild_id FROM user_guild_members gm WHERE gm.member_id = i.id"+
			"  ORDER BY gm.joined_day LIMIT 1), 0) AS gid,"+
			" COALESCE(g.last_login_at, 0) AS lla, CAST(u.unit_id AS TEXT) AS unit_id, u.unit_lvl,"+
			" u.unit_type_id, u.element, u.base_hp, u.base_atk, u.base_def, u.base_rec,"+
			" u.ext_hp, u.ext_atk, u.ext_def, u.ext_rec, u.bb_id, u.bb_lvl, u.sbb_id, u.sbb_lvl,"+
			" COALESCE(u.eqip_item_id, 0) AS s1, COALESCE(u.eqip_item_id2, 0) AS s2, u.fe_skill_info,"+
			" COALESCE(u.extra_passive_skill_id2, 0) AS es2"+
			" FROM user_info i"+
			" LEFT JOIN gumi_live_users g ON g.id = i.gumi_user_id"+
			" JOIN user_units u ON u.user_id = i.id"+
			" WHERE i.id = $1 AND u.user_unit_id = $2;",
		userID, userUnitID)
	if err != nil {
		return PlayerCard{}, false, err
	}
	if rows.Empty() {
		return PlayerCard{}, false, nil
	}
	card := cardFromRow(rows.At(0))
	if card.UnitID == 0 {
		return PlayerCard{}, false, nil
	}
	return card, true, nil
}

// IsRealPlayer is isRealPlayer(database, userId): this id names a real account
// (user_info), not an NPC.
func IsRealPlayer(ctx context.Context, database db.Database, userID string) (bool, error) {
	if userID == "" {
		return false, nil
	}
	row, err := database.Exec(ctx, "SELECT 1 FROM user_info WHERE id = $1;", userID)
	if err != nil {
		return false, err
	}
	return !row.Empty(), nil
}

// LoadRelations is loadRelations(database, userId), this side's relations, most recent
// first.
func LoadRelations(ctx context.Context, database db.Database, userID string) ([]Relation, error) {
	rows, err := database.Exec(ctx,
		"SELECT other_id, state, favorite, created_at FROM user_relations"+
			" WHERE user_id = $1 ORDER BY created_at DESC;", userID)
	if err != nil {
		return nil, err
	}
	var out []Relation
	for _, r := range rows.Rows() {
		out = append(out, Relation{r.String("other_id"), r.Int32("state"), r.Int32("favorite"), r.Int64("created_at")})
	}
	return out, nil
}

// kCardColumns lists the columns of a card (loadPlayerCard).
const kCardColumns = "SELECT i.id, i.username, i.level, i.want_gift, COALESCE(i.friend_id, '') AS fid," +
	" COALESCE((SELECT gm.guild_id FROM user_guild_members gm WHERE gm.member_id = i.id" +
	"  ORDER BY gm.joined_day LIMIT 1), 0) AS gid," +
	" COALESCE(g.last_login_at, 0) AS lla, CAST(u.unit_id AS TEXT) AS unit_id, u.unit_lvl," +
	" u.unit_type_id, u.element, u.base_hp, u.base_atk, u.base_def, u.base_rec," +
	" u.ext_hp, u.ext_atk, u.ext_def, u.ext_rec, u.bb_id, u.bb_lvl, u.sbb_id, u.sbb_lvl," +
	" COALESCE(u.eqip_item_id, 0) AS s1, COALESCE(u.eqip_item_id2, 0) AS s2, u.fe_skill_info," +
	" COALESCE(u.extra_passive_skill_id2, 0) AS es2" +
	" FROM user_info i" +
	" LEFT JOIN gumi_live_users g ON g.id = i.gumi_user_id"

// LoadPlayerCard is loadPlayerCard(database, userId), a player's card: the leader of the
// active squad, otherwise their strongest unit; false if they have no unit.
func LoadPlayerCard(ctx context.Context, database db.Database, userID string) (PlayerCard, bool, error) {
	rows, err := database.Exec(ctx, kCardColumns+
		" JOIN user_decks d ON d.user_id = i.id AND d.deck_type = 1"+
		"  AND d.deck_num = i.active_deck AND d.member_type = 0"+
		" JOIN user_units u ON u.user_unit_id = d.user_unit_id AND u.user_id = i.id"+
		" WHERE i.id = $1"+
		" ORDER BY u.unit_lvl DESC LIMIT 1;",
		userID)
	if err != nil {
		return PlayerCard{}, false, err
	}
	if rows.Empty() {
		if rows, err = database.Exec(ctx, kCardColumns+
			" JOIN user_units u ON u.user_id = i.id"+
			" LEFT JOIN user_decks d ON d.user_id = i.id AND d.user_unit_id = u.user_unit_id"+
			"  AND d.deck_type = 1 AND d.deck_num = i.active_deck AND d.member_type = 0"+
			" WHERE i.id = $1"+
			" ORDER BY (d.user_unit_id IS NOT NULL) DESC, u.unit_lvl DESC LIMIT 1;",
			userID); err != nil {
			return PlayerCard{}, false, err
		}
	}
	if rows.Empty() {
		return PlayerCard{}, false, nil
	}
	card := cardFromRow(rows.At(0))
	if card.UnitID == 0 {
		return PlayerCard{}, false, nil
	}
	return card, true, nil
}

// UserIDForPublicID is userIdForPublicId(database, digits), the user_id of a typed public
// friend id; false if nobody has it.
func UserIDForPublicID(ctx context.Context, database db.Database, digits string) (string, bool, error) {
	row, err := database.Exec(ctx, "SELECT id FROM user_info WHERE friend_id = $1;", digits)
	if err != nil {
		return "", false, err
	}
	if row.Empty() {
		return "", false, nil
	}
	return row.At(0).String("id"), true, nil
}

// UnrelatedPlayers is unrelatedPlayers(database, me, limit, recentFirst), real players
// with no relation at all to me, from the same Sandbox pool, closest level first
// (recentFirst: last login first).
func UnrelatedPlayers(ctx context.Context, database db.Database, me string, limit int32, recentFirst bool) ([]PlayerCard, error) {
	sandboxed, err := Sandbox.IsOn(ctx, database, me)
	if err != nil {
		return nil, err
	}
	stranger := " WHERE i.id <> $1" +
		" AND NOT EXISTS (SELECT 1 FROM user_relations r WHERE r.user_id = $1 AND r.other_id = i.id)" +
		" AND EXISTS (SELECT 1 FROM user_units u WHERE u.user_id = i.id)" +
		Sandbox.PoolSQL("i.id", sandboxed)

	var ids db.Result // drogon::orm::Result ids{nullptr}: empty
	if recentFirst {
		// Last login first, stopped at the limit (CROSS JOIN: gumi_live_users as the
		// outer loop).
		if ids, err = database.Exec(ctx,
			"SELECT i.id FROM gumi_live_users g CROSS JOIN user_info i ON i.gumi_user_id = g.id"+
				stranger+" ORDER BY g.last_login_at DESC LIMIT $2;",
			me, limit); err != nil {
			return nil, err
		}
	}
	if !recentFirst || ids.Len() < int(max(limit, 0)) {
		order := " ORDER BY ABS(i.level - (SELECT level FROM user_info WHERE id = $1))," +
			" COALESCE(g.last_login_at, 0) DESC"
		if recentFirst {
			order = " ORDER BY COALESCE(g.last_login_at, 0) DESC"
		}
		if ids, err = database.Exec(ctx,
			"SELECT i.id FROM user_info i LEFT JOIN gumi_live_users g ON g.id = i.gumi_user_id"+
				stranger+order+" LIMIT $2;",
			me, limit); err != nil {
			return nil, err
		}
	}

	var out []PlayerCard
	for _, r := range ids.Rows() {
		card, ok, err := LoadPlayerCard(ctx, database, r.String("id"))
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, card)
		}
	}
	return out, nil
}

// FriendCount is friendCount(database, userId), the friends held (NPC list + real ones).
func FriendCount(ctx context.Context, database db.Database, userID string) (int32, error) {
	row, err := database.Exec(ctx,
		"SELECT (SELECT COUNT(*) FROM user_friends WHERE user_id = $1)"+
			" + (SELECT COUNT(*) FROM user_relations WHERE user_id = $1 AND state = 1) AS n;",
		userID)
	if err != nil {
		return 0, err
	}
	return row.At(0).Int32("n"), nil
}

// FriendCapacity is friendCapacity(database, userId), the client's "n / cap" cap: the
// level's share plus the purchased slots (ShopUse type 7); 0 with no player, 9999 with
// no level table.
func FriendCapacity(ctx context.Context, database db.Database, userID string) (int32, error) {
	info, err := database.Exec(ctx,
		"SELECT level, max_friend_count FROM user_info WHERE id = $1;", userID)
	if err != nil {
		return 0, err
	}
	if info.Empty() {
		return 0, nil
	}
	levelMst, ok := GetLevelMst(info.At(0).Uint32("level"))
	if !ok {
		return 9999, nil // no table: do not invent a cap
	}
	return int32(levelMst.FriendCount) +
		min(info.At(0).Int32("max_friend_count"), int32(levelMst.AddFriendCount)), nil
}

// SendRequest is sendRequest(database, me, other), FriendApply to a real player; it never
// makes the request fail (FRIENDS_SPEC §4.2).
//
// Intended deviation (E19): the state, the slots and the friendship form a transaction
// (joined if database already is one), like AcceptRequest and RecruitFriend. The C++
// counted the slots then wrote the friendship outside a transaction: simultaneous
// requests went past the player's "n / cap" cap.
func SendRequest(ctx context.Context, database db.Database, me, other string) (ApplyOutcome, error) {
	var outcome ApplyOutcome
	err := withTransaction(ctx, database, func(tx *db.Tx) error {
		var err error
		outcome, err = sendRequest(ctx, tx, me, other)
		return err
	})
	return outcome, err
}

// sendRequest is the body of SendRequest, inside its transaction.
func sendRequest(ctx context.Context, database db.Database, me, other string) (ApplyOutcome, error) {
	if me == other {
		return ApplyOutcomeNotFound, nil
	}
	if isReal, err := IsRealPlayer(ctx, database, other); err != nil || !isReal {
		return ApplyOutcomeNotFound, err
	}
	// Nobody to ask on the other side of the Sandbox line.
	if same, err := Sandbox.SamePool(ctx, database, me, other); err != nil || !same {
		return ApplyOutcomeNotFound, err
	}

	state, err := myState(ctx, database, me, other)
	if err != nil {
		return 0, err
	}
	switch state {
	case KRelFriend:
		return ApplyOutcomeAlreadyFriends, nil
	case KRelSent:
		return ApplyOutcomeAlreadyPending, nil
	case KRelReceived:
		// They already asked me: asking back counts as yes (FRIENDS_SPEC §6.3), if
		// there is room on both sides.
		room, err := hasRoom(ctx, database, me)
		if err != nil {
			return 0, err
		}
		if room {
			if room, err = hasRoom(ctx, database, other); err != nil {
				return 0, err
			}
		}
		if !room {
			return ApplyOutcomeAlreadyPending, nil
		}
		if err := befriendBoth(ctx, database, me, other); err != nil {
			return 0, err
		}
		return ApplyOutcomeAutoAccepted, nil
	}

	sent, err := countState(ctx, database, me, KRelSent)
	if err != nil {
		return 0, err
	}
	limited := sent >= KMaxPendingOut
	if !limited {
		received, err := countState(ctx, database, other, KRelReceived)
		if err != nil {
			return 0, err
		}
		limited = received >= KMaxPendingIn
	}
	if limited {
		return ApplyOutcomeLimited, nil
	}

	// Both rows in a single query.
	if _, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO user_relations (user_id, other_id, state, favorite, created_at)"+
			" VALUES ($1, $2, 2, 0, $3), ($2, $1, 3, 0, $3);",
		me, other, nowSec()); err != nil {
		return 0, err
	}
	return ApplyOutcomeSent, nil
}

// AcceptRequest is acceptRequest(database, me, other), FriendAgree: their request becomes
// a friendship on both sides. Intended deviation (E19): in a transaction (see SendRequest).
func AcceptRequest(ctx context.Context, database db.Database, me, other string) (AgreeOutcome, error) {
	var outcome AgreeOutcome
	err := withTransaction(ctx, database, func(tx *db.Tx) error {
		var err error
		outcome, err = acceptRequest(ctx, tx, me, other)
		return err
	})
	return outcome, err
}

// acceptRequest is the body of AcceptRequest, inside its transaction.
func acceptRequest(ctx context.Context, database db.Database, me, other string) (AgreeOutcome, error) {
	state, err := myState(ctx, database, me, other)
	if err != nil {
		return 0, err
	}
	if state != KRelReceived {
		return AgreeOutcomeNoRequest, nil
	}
	if room, err := hasRoom(ctx, database, me); err != nil || !room {
		return AgreeOutcomeSelfFull, err
	}
	if room, err := hasRoom(ctx, database, other); err != nil || !room {
		return AgreeOutcomeTargetFull, err
	}
	if err := befriendBoth(ctx, database, me, other); err != nil {
		return 0, err
	}
	return AgreeOutcomeAccepted, nil
}

// RefuseOrCancel is refuseOrCancel(database, me, ids): it deletes the PENDING pairs (in
// either direction) for each id; returns how many.
func RefuseOrCancel(ctx context.Context, database db.Database, me string, ids []string) (int32, error) {
	dropped := int32(0)
	for _, id := range ids {
		res, err := database.Exec(ctx,
			"DELETE FROM user_relations WHERE state IN (2, 3) AND "+kPairWhere+";",
			me, id)
		if err != nil {
			return 0, err
		}
		if res.AffectedRows() > 0 {
			dropped++
		}
	}
	return dropped, nil
}

// RemoveRelation is removeRelation(database, me, other), FriendDelete of a real id: both
// sides, whatever the state.
func RemoveRelation(ctx context.Context, database db.Database, me, other string) (bool, error) {
	res, err := database.Exec(ctx, "DELETE FROM user_relations WHERE "+kPairWhere+";", me, other)
	if err != nil {
		return false, err
	}
	return res.AffectedRows() > 0, nil
}

// SetRelationFavorite is setRelationFavorite(database, me, other, on), FriendFavorite of
// a real friend, on this side only.
func SetRelationFavorite(ctx context.Context, database db.Database, me, other string, on bool) (bool, error) {
	flag := int32(0)
	if on {
		flag = 1
	}
	res, err := database.Exec(ctx,
		"UPDATE user_relations SET favorite = $1 WHERE user_id = $2 AND other_id = $3 AND state = 1;",
		flag, me, other)
	if err != nil {
		return false, err
	}
	return res.AffectedRows() > 0, nil
}

// ExpireStaleRequests is expireStaleRequests(database, me): it deletes the pending
// requests older than KPendingExpirySec that involve me.
func ExpireStaleRequests(ctx context.Context, database db.Database, me string) error {
	_, err := database.Exec(ctx,
		"DELETE FROM user_relations WHERE state IN (2, 3) AND created_at < $1"+
			" AND (user_id = $2 OR other_id = $2);",
		nowSec()-KPendingExpirySec, me)
	return err
}

// FriendInfoFromCard is friendInfoFromCard(card, friendType, rel), a card as a FriendInfo
// row; rel (nil allowed) gives favorite and req_time.
func FriendInfoFromCard(card PlayerCard, friendType int32, rel *Relation) packets.FriendInfo {
	var fi packets.FriendInfo
	fi.UserID = card.UserID
	fi.HandleName = card.HandleName
	fi.TeamLv = packets.I32Str(card.Level)
	fi.FriendType = packets.I32Str(friendType)
	fi.LastLoginDate = packets.I32Str(secondsSinceLogin(card.LastLoginAt))
	fi.UnitID = packets.I32Str(card.UnitID)
	fi.UnitLv = packets.I32Str(card.UnitLv)
	fi.BaseHp = packets.I32Str(card.BaseHp)
	fi.BaseAtk = packets.I32Str(card.BaseAtk)
	fi.BaseDef = packets.I32Str(card.BaseDef)
	fi.BaseHeal = packets.I32Str(card.BaseRec)
	fi.ExtHp = packets.I32Str(card.ExtHp)
	fi.ExtAtk = packets.I32Str(card.ExtAtk)
	fi.ExtDef = packets.I32Str(card.ExtDef)
	fi.ExtHeal = packets.I32Str(card.ExtRec)
	fi.SkillID = itoa(card.BbID)
	fi.SkillLv = packets.I32Str(card.BbLvl)
	fi.ExtraSkillID = itoa(card.SbbID)
	fi.ExtraSkillLv = packets.I32Str(card.SbbLvl)
	fi.UnitTypeID = packets.I32Str(card.UnitTypeID)
	fi.Element = packets.I32Str(card.Element)
	fi.EquipitemID = itoa(card.Sphere1)
	fi.EquipitemId2 = itoa(card.Sphere2)
	fi.FriendID = card.FriendID
	// sD73jd20: a profile shows View Guild when it is not 0.
	fi.GuildID = packets.I32Str(card.GuildID)
	fi.AbilityInfo = "0"
	fi.WantGift = PadWantGift(card.WantGift) // three wishes or GiftSendScene2 crashes
	fi.FriendMessage = ""
	if rel != nil {
		fi.Favorite = packets.I32Str(rel.Favorite)
	}
	if rel != nil && (friendType == KRelSent || friendType == KRelReceived) {
		fi.ReqTime = reqTimeString(rel.CreatedAt)
	}
	// priority > 1 hides a row; jkldTrhL (Ep3) is 0 for the classic game.
	fi.Priority = 1
	fi.UnkJkldTrhL = 0
	return fi
}

// ReinforcementFromCard is reinforcementFromCard(card, friendType, userUnitId), a card as
// a row of the helper choice; friendType 1 for a friend, 0 otherwise.
func ReinforcementFromCard(card PlayerCard, friendType int32, userUnitID int32) packets.ReinforcementInfo {
	var ri packets.ReinforcementInfo
	ri.UserID = card.UserID
	ri.HandleName = card.HandleName
	ri.TeamLv = packets.I32Str(card.Level)
	ri.TargetLv = packets.I32Str(card.UnitLv)
	ri.FriendType = packets.I32Str(friendType)
	ri.LastLoginDate = packets.I32Str(secondsSinceLogin(card.LastLoginAt))
	ri.GuildID = packets.I32Str(card.GuildID)
	ri.UnitID = packets.I32Str(card.UnitID)
	ri.BaseHp = packets.I32Str(card.BaseHp)
	ri.BaseAtk = packets.I32Str(card.BaseAtk)
	ri.BaseDef = packets.I32Str(card.BaseDef)
	ri.BaseHeal = packets.I32Str(card.BaseRec)
	ri.ExtHp = packets.I32Str(card.ExtHp)
	ri.ExtAtk = packets.I32Str(card.ExtAtk)
	ri.ExtDef = packets.I32Str(card.ExtDef)
	ri.ExtHeal = packets.I32Str(card.ExtRec)
	// The row opens the door, 6e4b7sQt gives the amount (see FriendPointInfo).
	if friendType == KRelFriend {
		ri.FriendPoint = packets.I32Str(KHonorPerFriendHelper)
	} else {
		ri.FriendPoint = packets.I32Str(KHonorPerNormalHelper)
	}
	ri.NormalFriendPoint = packets.I32Str(KHonorPerNormalHelper)
	ri.SkillID = packets.I32Str(card.BbID)
	ri.SkillLv = packets.I32Str(card.BbLvl)
	ri.ExtraSkillID = packets.I32Str(card.SbbID)
	ri.ExtraSkillLv = packets.I32Str(card.SbbLvl)
	ri.UnitTypeID = packets.I32Str(card.UnitTypeID)
	ri.Element = itoa(card.Element)
	ri.UserUnitID = packets.I32Str(userUnitID)
	ri.EquipitemID = packets.I32Str(card.Sphere1)
	ri.EquipitemId2 = packets.I32Str(card.Sphere2)
	// Battle reads the SP and the three Extra Skills on the helper.
	ri.FeSkillInfo = card.FeSkillInfo
	ri.ExtraPassiveSkillID = packets.I32Str(UnitOwnExtraSkill(uint32(card.UnitID)))
	ri.ExtraPassiveSkillId2 = packets.I32Str(card.ElgifSkillID)
	ri.FriendID = packets.I32Str(leadingInt(card.FriendID))
	ri.Priority = 1
	return ri
}

// BuildSocialList is buildSocialList(database, identity, extra), THE builder of
// tojMy68W: NPC list (type 1) + all real relations + extra. An empty list gets a
// sentinel row that every reader skips (type 0, priority 2).
func BuildSocialList(ctx context.Context, database db.Database, identity UserIdentity, extra []packets.FriendInfo) ([]packets.FriendInfo, error) {
	peak, err := GetPlayerPeak(ctx, database, identity)
	if err != nil {
		return nil, err
	}
	roster, err := LoadFriendRoster(ctx, database, identity, false)
	if err != nil {
		return nil, err
	}
	out := SocialList(roster, peak)

	relations, err := LoadRelations(ctx, database, identity.UserID)
	if err != nil {
		return nil, err
	}
	for i := range relations {
		rel := &relations[i]
		card, ok, err := LoadPlayerCard(ctx, database, rel.OtherID)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, FriendInfoFromCard(card, rel.State, rel))
		}
	}
	out = append(out, extra...)

	if len(out) == 0 {
		var sentinel packets.FriendInfo
		sentinel.UserID = "0"
		sentinel.FriendType = 0
		sentinel.Priority = 2
		sentinel.AbilityInfo = "0" // mgNdrCEe, as always
		out = append(out, sentinel)
	}
	return out, nil
}

// SocialReply is socialReply(database, identity, extra), a complete FriendSocialResp
// body, ready to return.
func SocialReply(ctx context.Context, database db.Database, identity UserIdentity, extra []packets.FriendInfo) (string, error) {
	var resp packets.FriendSocialResp
	friends, err := BuildSocialList(ctx, database, identity, extra)
	if err != nil {
		return "", err
	}
	resp.FriendInfo = friends
	resp.FriendPointInfo = FriendPointInfo()
	// glz::write_json cannot fail on this packet: the C++ "{}" branch is never used.
	return string(packets.Marshal(&resp)), nil
}

var (
	allowRateMu    sync.Mutex
	allowRateCalls = map[string][]int64{}
)

// AllowRate is allowRate(bucket, userId, maxCalls, windowSec), an in-memory sliding
// window limiter (reset on restart); true when the call is allowed and counted.
func AllowRate(bucket, userID string, maxCalls int32, windowSec int64) bool {
	allowRateMu.Lock()
	defer allowRateMu.Unlock()
	key := bucket + ":" + userID
	q := allowRateCalls[key]
	now := nowSec()
	for len(q) > 0 && q[0] <= now-windowSec {
		q = q[1:]
	}
	if int32(len(q)) >= maxCalls {
		allowRateCalls[key] = q
		return false
	}
	allowRateCalls[key] = append(q, now)
	return true
}

// String returns the C++ name of a FriendApply outcome (logs).
func (o ApplyOutcome) String() string {
	switch o {
	case ApplyOutcomeSent:
		return "Sent"
	case ApplyOutcomeAlreadyPending:
		return "AlreadyPending"
	case ApplyOutcomeAlreadyFriends:
		return "AlreadyFriends"
	case ApplyOutcomeAutoAccepted:
		return "AutoAccepted"
	case ApplyOutcomeLimited:
		return "Limited"
	case ApplyOutcomeNotFound:
		return "NotFound"
	}
	return fmt.Sprintf("ApplyOutcome(%d)", int(o))
}

// BuildHelperLists is gme::buildHelperLists(database, identity), declared in
// Relations.hpp, defined in gme/handlers/FriendGet.cpp: the two helper lists as
// FriendGet sends them (xZH6EIQ7, tojMy68W, 6e4b7sQt). UnitMix, UnitEvo, UnitOmniEvo and
// UnitFavorite also attach them to their response.
//
// A variable, because the core cannot import a handlers package: the package
// internal/gme/handlers/social assigns it from its init() (friend_get.go), and
// cmd/bfserver always links it (internal/gme/handlers/all). The value below is only used
// in a test binary that does not link it.
var BuildHelperLists = func(ctx context.Context, database db.Database, identity UserIdentity) (packets.FriendGetResp, error) {
	return packets.FriendGetResp{}, errors.New("gme::buildHelperLists: internal/gme/handlers/social is not linked")
}
