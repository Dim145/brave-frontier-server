// Package gme ports gme/common of the C++ server (joppe2001): the core shared by all
// the handlers (identity and session, player information, units, items and
// item storage, rewards, energy, game day and game week, town, friends, gifts…).
//
// One Go file per C++ file, same function names in CamelCase:
// common.go (Common.hpp), warehouse.go (Warehouse.cpp), transactions.go,
// game_day.go, game_clock.go, game_week.go, relations.go, sandbox.go, energy.go,
// extra_skills.go, town.go, raid_request.go, friends.go, friend_points.go,
// helper_lends.go, gifts.go. Coroutines become ordinary calls with a
// context.Context as first parameter; a C++ exception becomes a returned error
// (*util.Exception, *SessionError, *db.Error…), and the getters of internal/db
// panic like as<T>(). See README.md.
package gme

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
	"bfserver/internal/util"
)

// ---------------------------------------------------------------------------
// What the C++ finds in App.hpp and utils/Macros.hpp.

var (
	theDbPtr atomic.Pointer[db.DB]
	logPtr   atomic.Pointer[slog.Logger]
	noCache  = cache.New()
)

// SetDb sets the database that TheDb returns; set by the server at startup (or by a test).
func SetDb(d *db.DB) { theDbPtr.Store(d) }

// TheDb is theDb(), the server's SQLite client (a single connection).
func TheDb() *db.DB { return theDbPtr.Load() }

// SetLogger sets gme's logger (slog.Default() otherwise).
func SetLogger(l *slog.Logger) { logPtr.Store(l) }

// Logger returns gme's logger (LOG_INFO, LOG_WARN… of the C++).
func Logger() *slog.Logger {
	if l := logPtr.Load(); l != nil {
		return l
	}
	return slog.Default()
}

// theCache is theServer()->cache(). With no cache installed (tests of other packages), an
// empty cache: the tables are empty, as before ServerCache::Setup.
func theCache() *cache.ServerCache {
	if c := cache.Instance(); c != nil {
		return c
	}
	return noCache
}

// cacheMemo is an index built once from the cache (the C++ local statics, filled on
// the first call), rebuilt only if the installed cache changes (tests).
type cacheMemo[T any] struct {
	mu    sync.Mutex
	owner *cache.ServerCache
	built bool
	val   T
}

func (m *cacheMemo[T]) get(build func(c *cache.ServerCache) T) T {
	c := theCache()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.built || m.owner != c {
		m.val, m.owner, m.built = build(c), c, true
	}
	return m.val
}

// tryDb runs fn like a "try { … } catch (const drogon::orm::DrogonDbException&
// ex)" block: a *db.Error returned or raised (panic of a getter, RangeError) is caught
// and returned in caught. Any other error is returned in err; any other panic
// (*db.ConvError: std::invalid_argument from as<T>, which is not a
// DrogonDbException) propagates.
func tryDb(fn func() error) (caught *db.Error, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*db.Error)
			if !ok {
				panic(r)
			}
			caught, err = e, nil
		}
	}()
	if err = fn(); err != nil {
		var dbErr *db.Error
		if errors.As(err, &dbErr) {
			return dbErr, nil
		}
	}
	return nil, err
}

// nilDatabase is !database (null DbClientPtr).
func nilDatabase(d db.Database) bool {
	switch x := d.(type) {
	case nil:
		return true
	case *db.DB:
		return x == nil
	case *db.Tx:
		return x == nil
	}
	return false
}

// b2i is a bool written by operator<< without boolalpha ("1" or "0").
func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// itoa is std::to_string of an integer.
func itoa[T int32 | int64 | uint32 | uint64 | int](v T) string {
	return strconv.FormatInt(int64(v), 10)
}

// utoa is std::to_string of an unsigned integer.
func utoa[T uint32 | uint64](v T) string { return strconv.FormatUint(uint64(v), 10) }

// invalidArgument and runtimeError are throw std::invalid_argument(what) /
// std::runtime_error(what).
func invalidArgument(what string) error {
	return &util.Exception{Type: util.InvalidArgument, What: what}
}

func runtimeError(what string) error {
	return &util.Exception{Type: util.RuntimeError, What: what}
}

// stoull is std::stoull (unsigned long long: 64 bits), what() = "stoull".
func stoull(s string) (uint64, error) {
	v, err := util.Stoul(s)
	var ex *util.Exception
	if errors.As(err, &ex) {
		return 0, &util.Exception{Type: ex.Type, What: "stoull"}
	}
	return v, err
}

// findFrom is std::string::find(c, from), -1 for npos.
func findFrom(s string, c byte, from int) int {
	if from > len(s) {
		return -1
	}
	if i := strings.IndexByte(s[from:], c); i >= 0 {
		return from + i
	}
	return -1
}

// trimSpace is the isspace(front)/isspace(back) loops of the C++ ("C" locale).
func trimSpace(s string) string {
	for s != "" && util.IsSpace(s[0]) {
		s = s[1:]
	}
	for s != "" && util.IsSpace(s[len(s)-1]) {
		s = s[:len(s)-1]
	}
	return s
}

// ---------------------------------------------------------------------------
// Common.hpp

// UserIdentity is the local identity resolved from a Gumi Live login.
type UserIdentity struct {
	GumiUserID string // gumiUserId
	UserID     string // userId
}

// KNoSecondSphereSlot is kNoSecondSphereSlot, user_units.eqip_item_frame_id2 without a
// second sphere slot (-1; 0 = empty slot; >0 = the equipped copy).
const KNoSecondSphereSlot int32 = -1

// UsagePatternTier is a tier of DungeonKeyMst.usage_pattern.
type UsagePatternTier struct {
	KeysRequired int32   // keysRequired
	ActiveType   int32   // activeType
	MissionIDs   []int32 // missionIds
}

// ParseUsagePatternTiers is parseUsagePatternTiers(pattern). Tiers are separated by
// "/", fields by ":" (keys_required:active_type:name:missions:unknown); a
// malformed tier is skipped.
func ParseUsagePatternTiers(pattern string) []UsagePatternTier {
	toInt := func(text string) (int32, bool) {
		v, n, ec := util.FromCharsInt32(text)
		return v, ec == util.FromCharsOK && n == len(text)
	}

	var tiers []UsagePatternTier
	rungStart := 0
	for rungStart <= len(pattern) {
		slash := findFrom(pattern, '/', rungStart)
		var rung string
		if slash < 0 {
			rung = pattern[rungStart:]
			rungStart = len(pattern) + 1
		} else {
			rung = pattern[rungStart:slash]
			rungStart = slash + 1
		}
		if rung == "" {
			continue
		}

		// At most five fields; the name cannot contain ":".
		var parts []string
		fieldStart := 0
		for fieldStart <= len(rung) && len(parts) < 5 {
			colon := findFrom(rung, ':', fieldStart)
			last := len(parts) == 4 || colon < 0
			if last {
				parts = append(parts, rung[fieldStart:])
				break
			}
			parts = append(parts, rung[fieldStart:colon])
			fieldStart = colon + 1
		}
		if len(parts) < 4 {
			continue
		}

		var tier UsagePatternTier
		var ok bool
		if tier.KeysRequired, ok = toInt(parts[0]); !ok {
			continue
		}
		if tier.ActiveType, ok = toInt(parts[1]); !ok {
			continue
		}

		ids := parts[3]
		idStart := 0
		for idStart <= len(ids) {
			comma := findFrom(ids, ',', idStart)
			var text string
			if comma < 0 {
				text = ids[idStart:]
				idStart = len(ids) + 1
			} else {
				text = ids[idStart:comma]
				idStart = comma + 1
			}
			if text != "" {
				if id, ok := toInt(text); ok && id > 0 {
					tier.MissionIDs = append(tier.MissionIDs, id)
				}
			}
		}
		tiers = append(tiers, tier)
	}
	return tiers
}

// FromArchivedUnit is fromArchivedUnit(unit_id, unit_type_id), a level 1 UserUnitInfo
// taken from the archive (internal/archive); false when the unit is missing.
func FromArchivedUnit(unitID, unitTypeID uint32) (packets.UserUnitInfo, bool) {
	return archive.FromArchivedUnit(unitID, unitTypeID)
}

// UnitFormWithLowerForms is unitFormWithLowerForms(unitId), the form then all the lower
// forms of its evolution line (UnitEvoMst), breadth first.
//
// Identical to the C++: the limit of 64 is checked only in the outer loop.
func UnitFormWithLowerForms(unitID uint32) []uint32 {
	line := []uint32{unitID}
	evo := theCache().UnitEvoMst()
	for i := 0; i < len(line) && len(line) < 64; i++ {
		for _, row := range evo {
			if uint32(int32(row.EvoUnitID)) == line[i] && !slices.Contains(line, uint32(int32(row.UnitID))) {
				line = append(line, uint32(int32(row.UnitID)))
			}
		}
	}
	return line
}

// RecordUnitDictionary is recordUnitDictionary(database, userId, unitId); it records the
// form and its lower forms in user_unit_dictionary (OR IGNORE).
func RecordUnitDictionary(ctx context.Context, database db.Database, userID string, unitID uint32) error {
	var values strings.Builder
	for _, form := range UnitFormWithLowerForms(unitID) {
		if values.Len() > 0 {
			values.WriteByte(',')
		}
		values.WriteString("(" + utoa(form) + ")")
	}
	_, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO user_unit_dictionary (user_id, unit_id)"+
			" SELECT $1, column1 FROM (VALUES "+values.String()+");",
		userID)
	return err
}

// AddUserUnit is addUserUnit(database, identity, unit, isNew = true), the UserUnitInfo
// overload: it inserts the unit and returns the packet with its base fields.
func AddUserUnit(ctx context.Context, database db.Database, identity UserIdentity, unit packets.UserUnitInfo, isNew bool) (db.InterfaceResult[packets.UserUnitInfo], error) {
	packet := unit
	packet.UserID = identity.UserID
	packet.IsNew = packets.BoolStr(isNew)

	// A single sphere slot, except for a frog already fused.
	if packet.ExtCount == 0 {
		packet.EquipitemFrameId2 = packets.I32Str(KNoSecondSphereSlot)
	}
	// Intended deviation (E40): only the Elgif carries a skill; a gift from before the fix
	// (Marksman Lario of the Level Up Campaign, test skill 2) gives the unit without it.
	if !CarriesElgifSkill(uint32(packet.UnitID)) {
		packet.AddExtraPassiveSkillID = 0
	}
	// An Elgif whose source names no skill carries one (#38).
	if uint32(packet.UnitID) == uint32(KElgifUnitID) && packet.AddExtraPassiveSkillID <= 0 {
		packet.AddExtraPassiveSkillID = packets.I32Str(RandomElgifSkill())
	}
	result, err := db.PacketInterfaceFor[packets.UserUnitInfo]{}.Insert(ctx, database, "user_units", packet)
	if err != nil {
		return db.InterfaceResult[packets.UserUnitInfo]{}, err
	}

	userUnitID, err := db.Front[uint32](result, "user_unit_id")
	if err != nil {
		return db.InterfaceResult[packets.UserUnitInfo]{}, err
	}
	packet.UserUnitID = packets.U32Str(userUnitID)
	packet.ReceivedOrder = packet.UserUnitID

	if err := RecordUnitDictionary(ctx, database, identity.UserID, uint32(packet.UnitID)); err != nil {
		return db.InterfaceResult[packets.UserUnitInfo]{}, err
	}

	// TROPHY 100190 (units obtained): every copy counts.
	caught, err := tryDb(func() error {
		_, err := database.Exec(ctx,
			"INSERT INTO user_team_archive (user_id, unit_sum_cnt) VALUES ($1, 1)"+
				" ON CONFLICT(user_id) DO UPDATE SET unit_sum_cnt = unit_sum_cnt + 1;",
			identity.UserID)
		return err
	})
	if err != nil {
		return db.InterfaceResult[packets.UserUnitInfo]{}, err
	}
	if caught != nil {
		Logger().Warn("addUserUnit: unit_sum_cnt: " + caught.Msg)
	}

	// The response carries the unit like a read (its own Extra Skill, #38).
	userUnitReadHook(&packet)

	return db.InterfaceResult[packets.UserUnitInfo]{Data: packet, Affected: result.Affected}, nil
}

// AddUserPresent is addUserPresent(database, identity, presentType, targetId, targetCnt,
// receiptType = 0, description = {}, unitExtraSkill = 0), a gift in the Presents box.
func AddUserPresent(ctx context.Context, database db.Database, identity UserIdentity, presentType int32, targetID string, targetCnt int32, receiptType int32, description string, unitExtraSkill int32) error {
	now := systemSeconds()
	_, err := database.Exec(ctx,
		"INSERT INTO user_presents"+
			" (user_id, present_type, target_id, target_cnt, receipt_type, description, present_date,"+
			" unit_extra_skill)"+
			" VALUES ($1, $2, $3, $4, $5, $6, $7, $8);",
		identity.UserID, presentType, targetID, targetCnt, receiptType, description, now,
		unitExtraSkill)
	return err
}

// ProvisionTown is provisionTown(database, identity), one base row per facility and
// per place of the town (INSERT OR IGNORE). Facilities with id >= 1000 (Bazaar) are
// skipped.
func ProvisionTown(ctx context.Context, database db.Database, identity UserIdentity) error {
	ini := theCache().InitializeResp()

	var facilitySQL strings.Builder
	for _, facility := range ini.TownFacility {
		if facility.ID >= 1000 {
			continue
		}
		if facilitySQL.Len() == 0 {
			facilitySQL.WriteString("INSERT OR IGNORE INTO user_town_facilities (user_id, facility_id, lv) VALUES ")
		} else {
			facilitySQL.WriteString(",")
		}
		facilitySQL.WriteString("('" + identity.UserID + "'," + itoa(int32(facility.ID)) + "," +
			itoa(Town.FacilityBaseLevel(int32(facility.ID))) + ")")
	}
	if facilitySQL.Len() > 0 {
		if _, err := database.Exec(ctx, facilitySQL.String()+";"); err != nil {
			return err
		}
	}

	var locationSQL strings.Builder
	for _, location := range ini.TownLocation {
		if locationSQL.Len() == 0 {
			locationSQL.WriteString("INSERT OR IGNORE INTO user_town_locations (user_id, location_id, lv) VALUES ")
		} else {
			locationSQL.WriteString(",")
		}
		locationSQL.WriteString("('" + identity.UserID + "'," + itoa(int32(location.ID)) + "," +
			itoa(Town.LocationBaseLevel(int32(location.ID))) + ")")
	}
	if locationSQL.Len() > 0 {
		if _, err := database.Exec(ctx, locationSQL.String()+";"); err != nil {
			return err
		}
	}
	return nil
}

// AddUserItem is addUserItem(database, identity, itemId, quantity = 1); it adds to the
// (user_id, item_id) stack: an upsert that adds up item_num.
func AddUserItem(ctx context.Context, database db.Database, identity UserIdentity, itemID uint32, quantity uint32) (db.InterfaceResult[struct{}], error) {
	if nilDatabase(database) || identity.UserID == "" || itemID == 0 {
		Logger().Error(fmt.Sprintf("Invalid addUserItem call: db=%d, user_id_empty=%d, item_id=%d",
			b2i(!nilDatabase(database)), b2i(identity.UserID == ""), itemID))
		return db.InterfaceResult[struct{}]{}, invalidArgument("Invalid addUserItem call")
	}
	return db.DatabaseInterface.Upsert(ctx, database, "user_items",
		db.Cells{
			db.Data("user_id", identity.UserID),
			db.Data("item_id", itemID),
			db.Data("item_num", quantity),
		},
		db.Keys{"user_id", "item_id"},
		db.Keys{"item_num"})
}

// ReturnEquippedSpheres is returnEquippedSpheres(database, identity, userUnitIdList); it
// returns to item storage the spheres carried by units about to be deleted. Call it
// before the DELETE, with the same list of ids ("1,2,3").
func ReturnEquippedSpheres(ctx context.Context, database db.Database, identity UserIdentity, userUnitIDList string) (uint32, error) {
	if nilDatabase(database) || identity.UserID == "" || userUnitIDList == "" {
		return 0, nil
	}

	var userUnitIDs db.Values
	for start := 0; start <= len(userUnitIDList); {
		end := findFrom(userUnitIDList, ',', start)
		token := userUnitIDList[start:]
		if end >= 0 {
			token = userUnitIDList[start:end]
		}
		if token != "" {
			v, err := stoull(token)
			if err != nil {
				return 0, err
			}
			userUnitIDs = append(userUnitIDs, v)
		}
		if end < 0 {
			break
		}
		start = end + 1
	}
	if len(userUnitIDs) == 0 {
		return 0, nil
	}

	result, err := db.DatabaseInterface.Read(ctx, database, "user_units",
		db.Data("eqip_item_id"),
		db.Data("eqip_item_id2"),
		db.Data("user_unit_id"),
		db.Lookup("user_id", identity.UserID),
		db.LookupIn("user_unit_id", userUnitIDs...))
	if err != nil {
		return 0, err
	}
	if err := SyncWarehouse(ctx, database, identity); err != nil {
		return 0, err
	}
	var returned uint32
	for _, row := range result.Data.Rows() {
		for _, col := range [...]string{"eqip_item_id", "eqip_item_id2"} {
			itemID := row.Uint32(col)
			if itemID == 0 {
				continue
			}
			slot := int32(2)
			if col == "eqip_item_id" {
				slot = 1
			}
			if err := ReleaseWarehouseSphere(ctx, database, identity, row.Uint32("user_unit_id"), slot); err != nil {
				return 0, err
			}
			if _, err := AddUserItem(ctx, database, identity, itemID, 1); err != nil {
				return 0, err
			}
			returned++
		}
	}
	return returned, nil
}

// GrantedRewards is what a reward payment changed, so that its response refreshes
// exactly the client caches that became stale (EmitGrantedRewards).
type GrantedRewards struct {
	// UserUnitIDs is the user_unit_id of each created unit (userUnitIds).
	UserUnitIDs []uint32
	// Items tells whether a user_items stack changed (items).
	Items bool
}

// WarehouseSnapshot is the item storage as the client holds it (9wjrh74P), with the
// item dictionary and the favourites that come with it.
type WarehouseSnapshot struct {
	Warehouse  []packets.UserWarehouseInfo
	Dictionary []packets.UserItemDictionaryInfo
	Favorites  []packets.ItemFavorite
}

// UnseenWarehouseRow is an item storage row the client has not received yet.
type UnseenWarehouseRow struct {
	InstanceID  int64
	Count       int64
	Favorite    bool
	EquipUnitID int64
}

// LoadUnitDictionary is loadUnitDictionary(database, identity), the whole unit
// dictionary (GV81ctzR), with the unlocked alternative artwork (2pAyFjmZ).
func LoadUnitDictionary(ctx context.Context, database db.Database, identity UserIdentity) ([]packets.UserUnitDictionary, error) {
	result, err := db.PacketInterfaceFor[packets.UserUnitDictionary]{}.Read(ctx, database,
		"user_unit_dictionary", db.Lookup("user_id", identity.UserID))
	if err != nil {
		return nil, err
	}
	rows := result.Data

	alt, err := database.Exec(ctx, "SELECT unit_id FROM user_unit_alt_art WHERE user_id = $1;", identity.UserID)
	if err != nil {
		return nil, err
	}
	unlocked := map[uint32]bool{}
	for _, row := range alt.Rows() {
		unlocked[row.Uint32("unit_id")] = true
	}
	if len(unlocked) > 0 {
		for i := range rows {
			if unlocked[uint32(rows[i].UnitID)] {
				rows[i].ImgTypeFlag = 1
			}
		}
	}
	return rows, nil
}

// ReadUserUnits is readUserUnits(database, identity, userUnitIds), the units reread
// in the exact form of the login; an absent id is simply omitted.
func ReadUserUnits(ctx context.Context, database db.Database, identity UserIdentity, userUnitIDs []uint32) ([]packets.UserUnitInfo, error) {
	if len(userUnitIDs) == 0 {
		return []packets.UserUnitInfo{}, nil
	}
	ids := make(db.Values, len(userUnitIDs))
	for i, id := range userUnitIDs {
		ids[i] = uint64(id)
	}
	result, err := db.PacketInterfaceFor[packets.UserUnitInfo]{}.Read(ctx, database, "user_units",
		db.Lookup("user_id", identity.UserID),
		db.LookupIn("user_unit_id", ids...))
	if err != nil {
		return nil, err
	}
	return result.Data, nil
}

// LoadSummonerArms is loadSummonerArms(database, identity), all the Summoner arms
// (dhMmbm5p); the equipped arm is always owned (#135).
func LoadSummonerArms(ctx context.Context, database db.Database, identity UserIdentity) ([]packets.UserSummonerArmsInfo, error) {
	if _, err := database.Exec(ctx,
		"INSERT INTO user_summoner_arms (user_id, summoner_arm_id, exp, level)"+
			" SELECT $1, COALESCE((SELECT arm_id FROM user_summoner WHERE user_id = $1), '10'), 0, 1"+
			" WHERE true ON CONFLICT(user_id, summoner_arm_id) DO NOTHING;",
		identity.UserID); err != nil {
		return nil, err
	}
	rows, err := database.Exec(ctx,
		"SELECT summoner_arm_id, exp, level FROM user_summoner_arms"+
			" WHERE user_id = $1 ORDER BY summoner_arm_id;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	arms := make([]packets.UserSummonerArmsInfo, 0, rows.Len())
	for _, row := range rows.Rows() {
		arms = append(arms, packets.UserSummonerArmsInfo{
			UserID:        identity.UserID,
			SummonerArmID: row.String("summoner_arm_id"),
			Exp:           packets.I32Str(row.Int32("exp")),
			Level:         packets.I32Str(row.Int32("level")),
		})
	}
	return arms, nil
}

// LoadSelectorTickets is loadSelectorTickets(database, identity), each ticket of the
// selector catalogue (CGHaOZda) with the number owned, 0 included, once per id.
func LoadSelectorTickets(ctx context.Context, database db.Database, identity UserIdentity) ([]packets.UnitSelectorGachaUserInfo, error) {
	rows, err := database.Exec(ctx,
		"SELECT ticket_id, count FROM user_selector_tickets WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	held := map[string]int32{}
	for _, row := range rows.Rows() {
		held[row.String("ticket_id")] = row.Int32("count")
	}

	var tickets []packets.UnitSelectorGachaUserInfo
	seen := map[string]bool{}
	for _, selector := range theCache().UnitSelectorGacha() {
		ticketID := itoa(int32(selector.SelectorID))
		if seen[ticketID] {
			continue
		}
		seen[ticketID] = true
		count := int32(0)
		if v, ok := held[ticketID]; ok {
			count = max(v, 0)
		}
		tickets = append(tickets, packets.UnitSelectorGachaUserInfo{
			TicketID: ticketID,
			Count:    packets.I32Str(count),
		})
	}
	return tickets, nil
}

// LoadSummonerInfo is loadSummonerInfo(database, identity), the single Summoner row
// (n5mdIUqj), taken from user_summoner, with the SummonerLevelMst stats for the level.
func LoadSummonerInfo(ctx context.Context, database db.Database, identity UserIdentity) (packets.UserSummonerInfo, error) {
	rows, err := database.Exec(ctx,
		"SELECT sp, sex, element, hair_id, level, exp,"+
			" level1, exp1, level2, exp2, level3, exp3,"+
			" level4, exp4, level5, exp5, level6, exp6,"+
			" friend_point, summon_limit, ability_info, arm_id, eqp_item_id,"+
			" extra_passive_skill_id, extra_passive_skill_id2"+
			" FROM user_summoner WHERE user_id = $1;", identity.UserID)
	if err != nil {
		return packets.UserSummonerInfo{}, err
	}
	has := !rows.Empty()
	num := func(col string, fallback int32) int32 {
		if has && !rows.At(0).IsNull(col) {
			return rows.At(0).Int32(col)
		}
		return fallback
	}
	str := func(col, fallback string) string {
		if has && !rows.At(0).IsNull(col) {
			return rows.At(0).String(col)
		}
		return fallback
	}

	sp := num("sp", 0)
	summonerLevel := num("level", 1)

	// The dummy values of init() if the level has no MST row.
	hp, atk, def, hel := int32(1), int32(1), int32(1), int32(1)
	for _, l := range theCache().SummonerLevelMst() {
		if int32(l.Lv) == summonerLevel {
			hp, atk, def, hel = int32(l.BaseHp), int32(l.BaseAtk), int32(l.BaseDef), int32(l.BaseRec)
			break
		}
	}

	var s packets.UserSummonerInfo
	s.UserID = identity.UserID
	s.Sex = packets.I32Str(num("sex", 1))
	s.Element = packets.I32Str(num("element", 1))
	s.SummonerArmID = str("arm_id", "10")
	// hair_id '' closes Summoner's Home > Manage Squad (#135): the first hairstyle.
	hair := str("hair_id", "")
	if hair == "" {
		s.SummonerHairID = "1"
	} else {
		s.SummonerHairID = hair
	}
	s.Exp = packets.I32Str(num("exp", 0))
	s.Level = packets.I32Str(summonerLevel)
	s.Exp1, s.Level1 = packets.I32Str(num("exp1", 0)), packets.I32Str(num("level1", 1))
	s.Exp2, s.Level2 = packets.I32Str(num("exp2", 0)), packets.I32Str(num("level2", 1))
	s.Exp3, s.Level3 = packets.I32Str(num("exp3", 0)), packets.I32Str(num("level3", 1))
	s.Exp4, s.Level4 = packets.I32Str(num("exp4", 0)), packets.I32Str(num("level4", 1))
	s.Exp5, s.Level5 = packets.I32Str(num("exp5", 0)), packets.I32Str(num("level5", 1))
	s.Exp6, s.Level6 = packets.I32Str(num("exp6", 0)), packets.I32Str(num("level6", 1))
	s.Sp = packets.I32Str(sp)
	s.SummonerFriendPoint = packets.I32Str(num("friend_point", 0))
	s.Hp, s.Atk, s.Def, s.Hel = packets.I32Str(hp), packets.I32Str(atk), packets.I32Str(def), packets.I32Str(hel)
	s.SummonLimit = packets.I32Str(num("summon_limit", 1))
	s.Ep3CurrentDeckNo = 0
	s.SummonerAbilityInfo = str("ability_info", "")
	s.EqpItemFrameID = ""
	s.EqpItemID = str("eqp_item_id", "")
	s.ExtraPassiveSkillID = str("extra_passive_skill_id", "")
	s.ExtraPassiveSkillId2 = str("extra_passive_skill_id2", "")
	return s, nil
}

// EmitGrantedRewards is emitGrantedRewards(database, identity, granted, resp); it puts on
// the response the blocks the payment changed, each one complete:
//
//	unit_info (qC2tJs4E), unit_dictionary (GV81ctzR): if units were created;
//	warehouse_info (9wjrh74P), item_dictionary_info (bd5Rj6pN) and, if the response has
//	one, item_favorite (VSRPkdId): if an item stack changed.
//
// Like the C++ template, resp is any response that declares these members: they are
// found by their KDL name (kdl tag); an optional member (*[]T) is filled, a required
// member ([]T) replaced. A struct pointer must be passed.
func EmitGrantedRewards[R any](ctx context.Context, database db.Database, identity UserIdentity, granted GrantedRewards, resp *R) error {
	rv := reflect.ValueOf(resp).Elem()
	if len(granted.UserUnitIDs) > 0 {
		units, err := ReadUserUnits(ctx, database, identity, granted.UserUnitIDs)
		if err != nil {
			return err
		}
		setMember(rv, "unit_info", units, true)
		dictionary, err := LoadUnitDictionary(ctx, database, identity)
		if err != nil {
			return err
		}
		setMember(rv, "unit_dictionary", dictionary, true)
	}

	if granted.Items {
		warehouse, err := LoadWarehouseSnapshot(ctx, database, identity)
		if err != nil {
			return err
		}
		setMember(rv, "warehouse_info", warehouse.Warehouse, true)
		setMember(rv, "item_dictionary_info", warehouse.Dictionary, true)
		// if constexpr (requires { resp.item_favorite; })
		setMember(rv, "item_favorite", warehouse.Favorites, false)
	}
	return nil
}

// setMember assigns value to the member with tag kdl:"name" of the struct rv. An
// absent member panics if required (in C++, the template would not compile).
func setMember[T any](rv reflect.Value, name string, value []T, required bool) {
	t := rv.Type()
	for i := range t.NumField() {
		tag, _, _ := strings.Cut(t.Field(i).Tag.Get("kdl"), ",")
		if tag != name {
			continue
		}
		f := rv.Field(i)
		v := reflect.ValueOf(value)
		switch {
		case f.Kind() == reflect.Pointer && f.Type().Elem() == v.Type():
			p := reflect.New(v.Type())
			p.Elem().Set(v)
			f.Set(p)
		case f.Type() == v.Type():
			f.Set(v)
		default:
			panic(fmt.Sprintf("gme.EmitGrantedRewards: member %s of %s is not a %s", name, t, v.Type()))
		}
		return
	}
	if required {
		panic(fmt.Sprintf("gme.EmitGrantedRewards: %s has no member %s", t, name))
	}
}

// ElementIDToString is elementIdToString(id), the numeric element of UnitMst in the
// form of user_units.element; "fire" outside 2..6.
func ElementIDToString(id int32) string {
	switch id {
	case 2:
		return "water"
	case 3:
		return "earth"
	case 4:
		return "thunder"
	case 5:
		return "light"
	case 6:
		return "dark"
	}
	return "fire"
}

// AddUserUnitMst is addUserUnit(database, identity, const UnitMst& unit), the UnitMst
// overload: a new level 1 unit (minimum stats, skills at level 10, type drawn from 1
// to 6). Returns the user_unit_id (0 if the insert returns nothing).
func AddUserUnitMst(ctx context.Context, database db.Database, identity UserIdentity, unit *packets.UnitMst) (uint32, error) {
	if nilDatabase(database) || identity.UserID == "" {
		Logger().Error(fmt.Sprintf("Invalid addUserUnit call: db=%d, user_id_empty=%d",
			b2i(!nilDatabase(database)), b2i(identity.UserID == "")))
		return 0, invalidArgument("Invalid addUserUnit call")
	}

	skillLv := int32(0)
	if unit.SkillID > 0 {
		skillLv = 10
	}
	extraSkillLv := int32(0)
	if unit.ExtraSkillID > 0 {
		extraSkillLv = 10
	}

	unitType := randomEngineInt32(1, 6)
	// Identical to the C++: drawn during argument evaluation, after the unit type.
	elgifSkill := int32(0)
	if int32(unit.ID) == KElgifUnitID {
		elgifSkill = RandomElgifSkill()
	}

	inserted, err := database.Exec(ctx,
		"INSERT INTO user_units "+
			"(user_id, unit_id, unit_lvl,"+
			" base_hp,  add_hp,  ext_hp,  limit_over_hp,"+
			" base_atk, add_atk, ext_atk, limit_over_atk,"+
			" base_def, add_def, ext_def, limit_over_def,"+
			" base_rec, add_rec, ext_rec, limit_over_rec,"+
			" exp, total_exp,"+
			" skill_id, skill_lv, extra_skill_id, extra_skill_lv,"+
			" leader_skill_id,"+
			" element, unit_type_id, \"new\","+
			" eqip_item_frame_id2,"+
			" add_extra_passive_skill_id) "+
			"VALUES ($1,$2,1,"+
			" $3,0,0,0, $4,0,0,0, $5,0,0,0,"+
			" $6,0,0,0,"+
			" 1,1,"+
			" $7,$8,$9,$10,"+
			" $11,"+
			" $12,$13,1,"+
			" -1, $14) RETURNING user_unit_id;",
		identity.UserID, itoa(int32(unit.ID)),
		int32(unit.MinHp), int32(unit.MinAtk), int32(unit.MinDef), int32(unit.MinRec),
		int32(unit.SkillID), skillLv, int32(unit.ExtraSkillID), extraSkillLv,
		int32(unit.LeaderSkillID),
		ElementIDToString(int32(unit.Element)),
		unitType,
		elgifSkill)
	if err != nil {
		return 0, err
	}

	if err := RecordUnitDictionary(ctx, database, identity.UserID, uint32(int32(unit.ID))); err != nil {
		return 0, err
	}
	if inserted.Empty() {
		return 0, nil
	}
	return inserted.At(0).Uint32("user_unit_id"), nil
}

// GetLevelMst is getLevelMst(level), the player progression at the given level
// (InitializeResp.progression, level 1 at index 0); false, with an error in the log,
// if it is missing or not ordered.
func GetLevelMst(level uint32) (packets.UserLevelMst, bool) {
	progression := theCache().InitializeResp().Progression
	if level == 0 || uint64(level) > uint64(len(progression)) {
		Logger().Error(fmt.Sprintf("Unable to find user level MST for level %d", level))
		return packets.UserLevelMst{}, false
	}
	mst := progression[level-1]
	// Identical to the C++: mst.level (int32_t) compared to level (uint32_t) as unsigned.
	if uint32(int32(mst.Level)) != level {
		Logger().Error(fmt.Sprintf("User level progression is not ordered at level %d", level))
		return packets.UserLevelMst{}, false
	}
	return mst, true
}

// AddDefaultDecks is addDefaultDecks(database, identity, starter_unit), squads 0 to 9
// with the starter unit as leader, if the player has no row yet.
func AddDefaultDecks(ctx context.Context, database db.Database, identity UserIdentity, starterUnit packets.UserUnitInfo) (db.InterfaceResult[struct{}], error) {
	if nilDatabase(database) || identity.UserID == "" || starterUnit.UserUnitID == 0 {
		Logger().Error(fmt.Sprintf("Invalid addDefaultDecks call: db=%d, user_id_empty=%d, user_unit_id=%d",
			b2i(!nilDatabase(database)), b2i(identity.UserID == ""), uint32(starterUnit.UserUnitID)))
		return db.InterfaceResult[struct{}]{}, invalidArgument("Invalid addDefaultDecks call")
	}

	result, err := database.Exec(ctx,
		"WITH RECURSIVE deck_nums(deck_num) AS ("+
			"SELECT 0 "+
			"UNION ALL "+
			"SELECT deck_num + 1 FROM deck_nums WHERE deck_num < 9"+
			") "+
			"INSERT INTO user_decks ("+
			"user_id, "+
			"user_unit_id, "+
			"deck_type, "+
			"deck_num, "+
			"member_type, "+
			"disp_order"+
			") "+
			"SELECT "+
			"$1, "+
			"$2, "+
			"1, "+
			"deck_nums.deck_num, "+
			// member_type 0: the squad leader.
			"0, "+
			"2 "+
			"FROM deck_nums "+
			"WHERE NOT EXISTS ("+
			"SELECT 1 "+
			"FROM user_decks "+
			"WHERE user_decks.user_id = $1"+
			");",
		identity.UserID,
		uint32(starterUnit.UserUnitID))
	if err != nil {
		return db.InterfaceResult[struct{}]{}, err
	}
	return db.InterfaceResult[struct{}]{Affected: result.AffectedRows()}, nil
}

// UpdateDecks is updateDecks(database, identity, decks); it replaces each squad sent
// by DeckEdit: its rows are deleted then reinserted.
func UpdateDecks(ctx context.Context, database db.Database, identity UserIdentity, decks []packets.UserPartyDeckInfo) (db.InterfaceResult[struct{}], error) {
	if nilDatabase(database) || identity.UserID == "" {
		Logger().Error(fmt.Sprintf("Invalid updateDecks call: db=%d, user_id_empty=%d",
			b2i(!nilDatabase(database)), b2i(identity.UserID == "")))
		return db.InterfaceResult[struct{}]{}, invalidArgument("Invalid updateDecks call")
	}

	// std::set<std::pair<int32_t, int32_t>>: sorted, no duplicates.
	type deckKey struct{ deckType, deckNum int32 }
	var affectedDecks []deckKey
	for _, deck := range decks {
		k := deckKey{int32(uint32(deck.DeckType)), int32(uint32(deck.DeckNum))}
		if !slices.Contains(affectedDecks, k) {
			affectedDecks = append(affectedDecks, k)
		}
	}
	slices.SortFunc(affectedDecks, func(a, b deckKey) int {
		if a.deckType != b.deckType {
			return cmpInt32(a.deckType, b.deckType)
		}
		return cmpInt32(a.deckNum, b.deckNum)
	})

	var affected int64
	for _, k := range affectedDecks {
		// Identical to the C++: the result of these deletions is not counted.
		if _, err := db.DatabaseInterface.Remove(ctx, database, "user_decks",
			db.Lookup("user_id", identity.UserID),
			db.Lookup("deck_type", k.deckType),
			db.Lookup("deck_num", k.deckNum)); err != nil {
			return db.InterfaceResult[struct{}]{}, err
		}
	}

	for _, deck := range decks {
		insert, err := db.PacketInterfaceFor[packets.UserPartyDeckInfo]{}.Insert(ctx, database, "user_decks",
			deck, db.Data("user_id", identity.UserID))
		if err != nil {
			return db.InterfaceResult[struct{}]{}, err
		}
		affected += insert.Affected
	}
	return db.InterfaceResult[struct{}]{Affected: affected}, nil
}

func cmpInt32(a, b int32) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// EnsurePublicFriendID is ensurePublicFriendId(database, userId), the public friend id
// (98WfKiyA), drawn when first needed: nine digits from std::random_device, a new draw
// on collision (UNIQUE index), eight attempts. "" without a user_info row.
func EnsurePublicFriendID(ctx context.Context, database db.Database, userID string) (string, error) {
	for range 8 {
		row, err := database.Exec(ctx, "SELECT friend_id FROM user_info WHERE id = $1;", userID)
		if err != nil {
			return "", err
		}
		if row.Empty() {
			return "", nil
		}
		if !row.At(0).IsNull("friend_id") {
			return row.At(0).String("friend_id"), nil
		}

		candidate := utoa(100000000 + RandomDevice()%900000000)
		// UNIQUE collision with another player's id: new draw.
		if _, err := tryDb(func() error {
			_, err := database.Exec(ctx,
				"UPDATE user_info SET friend_id = $1 WHERE id = $2 AND friend_id IS NULL;",
				candidate, userID)
			return err
		}); err != nil {
			return "", err
		}
	}
	return "", nil
}

// GetLoginInfo is getLoginInfo(database, identity), the login block (IKqx1Cn9) taken
// from user_info, with the global feature lock (a37D29iJ = 1), the public friend id
// and the client's scenario markers.
func GetLoginInfo(ctx context.Context, database db.Database, identity UserIdentity) (db.InterfaceResult[packets.LoginInfoResp], error) {
	result, err := db.PacketInterfaceFor[packets.LoginInfoResp]{}.Read(ctx, database, "user_info",
		db.Lookup("gumi_user_id", identity.GumiUserID),
		db.Lookup("id", identity.UserID))
	if err != nil {
		return db.InterfaceResult[packets.LoginInfoResp]{}, err
	}
	rows, err := result.NonEmpty()
	if err != nil {
		return db.InterfaceResult[packets.LoginInfoResp]{}, err
	}
	packet := rows[0]

	// THE SWITCH FOR ALL PADLOCKS (FeatureGatingHandler::setFeatureGate).
	packet.FeatureGate = 1

	if packet.FriendID, err = EnsurePublicFriendID(ctx, database, identity.UserID); err != nil {
		return db.InterfaceResult[packets.LoginInfoResp]{}, err
	}

	// The client's scenario markers, sent back so that a login returns them.
	markers, err := database.Exec(ctx,
		"SELECT scenario_info, special_scenario_info FROM user_info"+
			" WHERE gumi_user_id = $1 AND id = $2;",
		identity.GumiUserID, identity.UserID)
	if err != nil {
		return db.InterfaceResult[packets.LoginInfoResp]{}, err
	}
	if !markers.Empty() {
		scenario := markers.At(0).String("scenario_info")
		special := markers.At(0).String("special_scenario_info")
		packet.UserScenarioInfo = &scenario
		packet.UserSpecialScenarioInfo = &special
	}

	return db.InterfaceResult[packets.LoginInfoResp]{Data: packet, Affected: result.Affected}, nil
}

// OmitClientScenarioMarkers is omitClientScenarioMarkers(info); it removes the scenario
// markers (N4XVE1uA, 9yVsu21R) from a login block: an absent key is not read.
func OmitClientScenarioMarkers(info *packets.LoginInfoResp) {
	info.UserScenarioInfo = nil
	info.UserSpecialScenarioInfo = nil
}

// StoreClientScenarioMarkers is storeClientScenarioMarkers(database, identity,
// specialScenarioInfo, scenarioInfo); it saves the markers as sent; an empty value
// is ignored.
func StoreClientScenarioMarkers(ctx context.Context, database db.Database, identity UserIdentity, specialScenarioInfo, scenarioInfo string) error {
	if specialScenarioInfo != "" {
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET special_scenario_info = $1 WHERE id = $2;",
			specialScenarioInfo, identity.UserID); err != nil {
			return err
		}
	}
	if scenarioInfo != "" {
		if _, err := database.Exec(ctx,
			"UPDATE user_info SET scenario_info = $1 WHERE id = $2;",
			scenarioInfo, identity.UserID); err != nil {
			return err
		}
	}
	return nil
}

// KBaseUnitBoxSlots is kBaseUnitBoxSlots, the starting unit slots (add_unit_count).
const KBaseUnitBoxSlots int32 = 400

// KMaxFreeMaterialSlots is kMaxFreeMaterialSlots, at most 1000 slots granted to
// material units.
const KMaxFreeMaterialSlots int32 = 1000

var materialUnitIDsMemo cacheMemo[*util.SortedSet[int32]]

// MaterialUnitIDs is materialUnitIds(), the material units of UnitMst (kind 1 to 3,
// 10000, 10001, 10010 to 10019), computed once. Do not modify.
func MaterialUnitIDs() *util.SortedSet[int32] {
	return materialUnitIDsMemo.get(func(c *cache.ServerCache) *util.SortedSet[int32] {
		out := &util.SortedSet[int32]{}
		for _, unit := range c.UnitMst() {
			kind := int32(unit.Kind)
			if (kind >= 1 && kind <= 3) || kind == 10000 || kind == 10001 || (kind >= 10010 && kind <= 10019) {
				out.Insert(int32(unit.ID))
			}
		}
		return out
	})
}

// FreeMaterialSlots is freeMaterialSlots(database, userId), one slot per material
// unit owned, at most KMaxFreeMaterialSlots.
func FreeMaterialSlots(ctx context.Context, database db.Database, userID string) (int32, error) {
	rows, err := database.Exec(ctx, "SELECT unit_id FROM user_units WHERE user_id = $1;", userID)
	if err != nil {
		return 0, err
	}
	materials := MaterialUnitIDs()
	count := int32(0)
	for _, row := range rows.Rows() {
		if materials.Contains(row.Int32("unit_id")) {
			count++
		}
	}
	return min(count, KMaxFreeMaterialSlots), nil
}

// KBaseItemBoxSlots is kBaseItemBoxSlots, the starting item slots.
const KBaseItemBoxSlots int32 = 200

// PadWantGift is padWantGift(stored), want_gift brought to exactly three gifts that
// exist (otherwise the gifts screen crashes): the player's choices first, then the
// catalogue. Without a catalogue, the value as is.
func PadWantGift(stored string) string {
	catalogue := theCache().UserInfoResp().Gift
	if len(catalogue) == 0 {
		return stored
	}

	var wanted []string
	// Three wishes found: the rest is no longer needed (only the first three are
	// returned); same result as the full scan of the C++, without its cost (E6).
	for at := 0; at <= len(stored) && len(wanted) < 3; {
		comma := findFrom(stored, ',', at)
		piece := stored[at:]
		if comma >= 0 {
			piece = stored[at:comma]
		}
		piece = trimSpace(piece)

		// Only the ids the catalogue can resolve.
		if piece != "" && slices.ContainsFunc(catalogue, func(g packets.GiftItemMst) bool { return itoa(int32(g.ID)) == piece }) &&
			!slices.Contains(wanted, piece) {
			wanted = append(wanted, piece)
		}
		if comma < 0 {
			break
		}
		at = comma + 1
	}

	for _, row := range catalogue {
		if len(wanted) >= 3 {
			break
		}
		id := itoa(int32(row.ID))
		if !slices.Contains(wanted, id) {
			wanted = append(wanted, id)
		}
	}

	var out strings.Builder
	for i := 0; i < len(wanted) && i < 3; i++ {
		if out.Len() > 0 {
			out.WriteByte(',')
		}
		out.WriteString(wanted[i])
	}
	return out.String()
}

// GetTeamInfo is getTeamInfo(database, identity), the team summary (fEi17cnx) taken from
// user_info and completed: unit slots, want_gift, level progression, badges for gifts
// and chests, derived energy, purchased friend slots.
func GetTeamInfo(ctx context.Context, database db.Database, identity UserIdentity) (db.InterfaceResult[packets.UserTeamInfo], error) {
	fail := func(err error) (db.InterfaceResult[packets.UserTeamInfo], error) {
		return db.InterfaceResult[packets.UserTeamInfo]{}, err
	}
	result, err := db.PacketInterfaceFor[packets.UserTeamInfo]{}.Read(ctx, database, "user_info",
		db.Lookup("id", identity.UserID))
	if err != nil {
		return fail(err)
	}
	rows, err := result.NonEmpty()
	if err != nil {
		return fail(err)
	}
	packet := rows[0]

	packet.ReinforcementDeck = append(packet.ReinforcementDeck, 0, 0, 0)
	slots, err := FreeMaterialSlots(ctx, database, identity.UserID)
	if err != nil {
		return fail(err)
	}
	packet.AddUnitCount = packets.I32Str(KBaseUnitBoxSlots + slots)

	// WANT_GIFT MUST NAME EXACTLY THREE GIFTS, OTHERWISE THE SCREEN CRASHES.
	packet.WantGift = PadWantGift(packet.WantGift)

	levelMst, haveLevel := GetLevelMst(uint32(packet.Level))
	if haveLevel {
		packet.DeckCost = levelMst.DeckCost
		packet.MaxActionPoint = packets.I32Str(int32(uint32(levelMst.Energy)))
		packet.MaxFriendCount = levelMst.FriendCount
	}

	// The Rewards badges (presents, mystery chests).
	presents, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_presents WHERE user_id = $1 AND is_receipt = 0;",
		identity.UserID)
	if err != nil {
		return fail(err)
	}
	packet.PresentCount = packets.I32Str(presents.At(0).Int32("n"))
	boxes, err := database.Exec(ctx,
		"SELECT COUNT(*) AS n FROM user_mystery_boxes"+
			" WHERE user_id = $1 AND claimed = 0 AND expiry_ts > $2;",
		identity.UserID,
		systemSeconds())
	if err != nil {
		return fail(err)
	}
	packet.MysteryboxCount = packets.I32Int(boxes.At(0).Int32("n"))

	// The player's current energy.
	stored, err := db.DatabaseInterface.Read(ctx, database, "user_info",
		db.Data("energy_full_ts"),
		db.Data("max_friend_count"),
		db.Lookup("id", identity.UserID))
	if err != nil {
		return fail(err)
	}
	energyFullTs, err := db.Front[uint64](stored, "energy_full_ts")
	if err != nil {
		return fail(err)
	}
	energy := uint32(packet.Energy)
	packet.EnergyFullSeconds = packets.I32Str(int32(UserEnergy.Derive(uint32(packet.Level), energyFullTs, &energy)))
	packet.Energy = packets.U32Str(energy)

	// Friend slots: those of the level, plus those purchased (ShopUse type 7), capped
	// by add_friend_count of the level.
	if haveLevel {
		bought, err := db.Front[int32](stored, "max_friend_count")
		if err != nil {
			return fail(err)
		}
		packet.AddFriendCount = packets.I32Str(min(bought, int32(levelMst.AddFriendCount)))
	}

	return db.InterfaceResult[packets.UserTeamInfo]{Data: packet, Affected: result.Affected}, nil
}

// SessionError is gme::SessionError: the identity or session of the request is not
// valid (unknown Gumi user, missing or expired token). The dispatcher then closes
// the client (handlers.SessionFailure).
type SessionError struct{ What string }

func (e *SessionError) Error() string { return e.What }

// IsSessionError is the mark that internal/gme/handlers looks for (SessionFailure).
func (e *SessionError) IsSessionError() bool { return true }

// requireSessionToken is theServer()->cache().serverConfig().requireSessionToken; with
// no cache installed, the configuration default (true).
func requireSessionToken() bool {
	if c := cache.Instance(); c != nil {
		return c.ServerConfig().RequireSessionToken
	}
	return true
}

// GetUserIdentity is getUserIdentity(database, req, allowUnspecifiedUser = false,
// ignoreClientUserId = false); it resolves and checks the local identity of the request:
// the Gumi user must exist and, unless configured otherwise, the request must carry
// the token of its last guest login (*SessionError otherwise). The user_id sent must
// be the one in the database (std::runtime_error otherwise), except with
// ignoreClientUserId (Initialize: logged, the database wins); empty, it is accepted
// only with allowUnspecifiedUser (player creation).
//
// Almost all handlers call it like this:
//
//	res, err := gme.GetUserIdentity(ctx, d, req.LoginInfo, false, false)
//	if err != nil { return handlers.HandleResult{}, err }
//	identity, err := res.NonEmpty() // (…).nonEmpty()
func GetUserIdentity(ctx context.Context, database db.Database, req packets.LoginInfoReq, allowUnspecifiedUser, ignoreClientUserID bool) (db.InterfaceResult[UserIdentity], error) {
	fail := func(err error) (db.InterfaceResult[UserIdentity], error) {
		return db.InterfaceResult[UserIdentity]{}, err
	}
	if req.GumiLiveUserid == "" {
		Logger().Warn("GME request without a gumi user id")
		return fail(&SessionError{"Missing gumi user id"})
	}
	gumiUser, err := db.DatabaseInterface.Read(ctx, database, "gumi_live_users",
		db.Data("id"), db.Data("token_hash"), db.Lookup("id", req.GumiLiveUserid))
	if err != nil {
		return fail(err)
	}
	if gumiUser.Affected == 0 {
		Logger().Warn("GME request for unknown gumi user " + req.GumiLiveUserid)
		return fail(&SessionError{"Unknown gumi user"})
	}
	if requireSessionToken() {
		stored := gumiUser.Data.Front().Field("token_hash")
		if stored.IsNull() || req.GumiLiveToken == "" ||
			!account.ConstantTimeEquals(stored.String(), account.Sha256Hex(req.GumiLiveToken)) {
			Logger().Warn("Rejected GME request with an invalid session token for gumi user " + req.GumiLiveUserid)
			return fail(&SessionError{"Invalid session token"})
		}
	}
	gumiUserID := req.GumiLiveUserid

	// At player creation, the client has no user_id yet.
	if !allowUnspecifiedUser && req.UserID == "" {
		Logger().Error("Missing user_id; request did not include user_id")
		return fail(runtimeError("Missing user_id; request did not include user_id"))
	}

	user, err := db.DatabaseInterface.Read(ctx, database, "user_info",
		db.Data("id"),
		db.Lookup("gumi_user_id", gumiUserID))
	if err != nil {
		return fail(err)
	}
	var userID string
	if user.Affected > 0 {
		if userID, err = db.Front[string](user, "id"); err != nil {
			return fail(err)
		}
	}

	// The user_id sent must be the one in the database.
	switch {
	case req.UserID != "" && userID != req.UserID && ignoreClientUserID:
		Logger().Warn("User ID mismatch for Gumi Live user " + gumiUserID +
			": client sent " + req.UserID +
			", database has '" + userID + "'; answering with the database user" +
			" (expected after an account transfer that did not complete)")
	case req.UserID != "" && userID != req.UserID:
		Logger().Error("User ID mismatch for Gumi Live user " + gumiUserID +
			": client sent " + req.UserID +
			", database has " + userID)
		return fail(runtimeError("User ID mismatch for Gumi Live user " +
			gumiUserID + ": client sent " + req.UserID + ", database has " + userID))
	}

	identity := UserIdentity{GumiUserID: gumiUserID, UserID: userID}
	// Go extension (batch W2, activity.go): the request is noted in memory for the
	// admin; nothing is written and the response does not change.
	noteActivity(identity)
	return db.InterfaceResult[UserIdentity]{
		Data:     identity,
		Affected: user.Affected,
	}, nil
}

// clampNonNegative is the clamp lambda of accumulateBattleArchive, std::max(v, 0).
func clampNonNegative(v packets.I32Str) string { return itoa(max(int32(v), 0)) }

// AccumulateBattleArchive is accumulateBattleArchive(database, identity, battle); it adds
// the statistics of a battle (rXvA1E5y of MissionEnd) to the lifetime trophies
// (user_team_archive): five sums and six maximums, negative values brought to 0.
// A database error is logged and ignored.
func AccumulateBattleArchive(ctx context.Context, database db.Database, identity UserIdentity, battle packets.MissionBattleResultInfo) error {
	sql := "INSERT INTO user_team_archive (" +
		"user_id, b_crystal, h_crystal, battle_spark_cnt, battle_skill_cnt," +
		" quest_mimic_cnt, battle_turn_max_damage, battle_turn_max_spark," +
		" turn_max_unit_damage, b_crystal_max, h_crystal_max, spark_cnt_max) VALUES ('" +
		identity.UserID + "'," +
		clampNonNegative(battle.BattleCrystalNum) + "," +
		clampNonNegative(battle.HeartCrystalNum) + "," +
		clampNonNegative(battle.SparkCnt) + "," +
		clampNonNegative(battle.SkillUseCnt) + "," +
		clampNonNegative(battle.MimicCnt) + "," +
		clampNonNegative(battle.MaxTurnDamage) + "," +
		clampNonNegative(battle.MaxTurnSparkCnt) + "," +
		clampNonNegative(battle.OneAttackDamage) + "," +
		// Trophies 100290 / 100300: the BEST battle, not the total.
		clampNonNegative(battle.BattleCrystalNum) + "," +
		clampNonNegative(battle.HeartCrystalNum) + "," +
		// The best spark count of a quest.
		clampNonNegative(battle.SparkCnt) + ")" +
		" ON CONFLICT(user_id) DO UPDATE SET" +
		" b_crystal        = b_crystal        + excluded.b_crystal," +
		" h_crystal        = h_crystal        + excluded.h_crystal," +
		" battle_spark_cnt = battle_spark_cnt + excluded.battle_spark_cnt," +
		" battle_skill_cnt = battle_skill_cnt + excluded.battle_skill_cnt," +
		" quest_mimic_cnt  = quest_mimic_cnt  + excluded.quest_mimic_cnt," +
		" battle_turn_max_damage = MAX(battle_turn_max_damage, excluded.battle_turn_max_damage)," +
		" battle_turn_max_spark  = MAX(battle_turn_max_spark,  excluded.battle_turn_max_spark)," +
		" turn_max_unit_damage   = MAX(turn_max_unit_damage,   excluded.turn_max_unit_damage)," +
		" b_crystal_max          = MAX(b_crystal_max,          excluded.b_crystal_max)," +
		" h_crystal_max          = MAX(h_crystal_max,          excluded.h_crystal_max)," +
		" spark_cnt_max          = MAX(spark_cnt_max,          excluded.spark_cnt_max);"

	caught, err := tryDb(func() error {
		_, err := database.Exec(ctx, sql)
		return err
	})
	if err != nil {
		return err
	}
	if caught != nil {
		// Never a mission failure for a statistics row.
		Logger().Warn("accumulateBattleArchive: " + caught.Msg)
	}
	return nil
}

// ScaleUnitBaseStats is scaleUnitBaseStats(unit, level); it rewrites base_* along the
// UnitMst min..max curve over 1..max_lv; a unit without an MST row is not touched.
func ScaleUnitBaseStats(unit *packets.UserUnitInfo, level int) {
	id := int32(uint32(unit.UnitID))
	var mst *packets.UnitMst
	unitMst := theCache().UnitMst()
	for i := range unitMst {
		if int32(unitMst[i].ID) == id {
			mst = &unitMst[i]
			break
		}
	}
	if mst == nil {
		return
	}

	at := func(minV, maxV int) int32 {
		maxLv := int(int32(mst.MaxLv))
		if maxLv <= 1 || level <= 1 {
			return int32(minV)
		}
		if level >= maxLv {
			return int32(maxV)
		}
		return int32(minV + int(float64(int32(maxV-minV))*float64(level-1)/float64(maxLv-1)))
	}
	unit.BaseHp = packets.U32Str(uint32(at(int(mst.MinHp), int(mst.MaxHp))))
	unit.BaseAtk = packets.U32Str(uint32(at(int(mst.MinAtk), int(mst.MaxAtk))))
	unit.BaseDef = packets.U32Str(uint32(at(int(mst.MinDef), int(mst.MaxDef))))
	unit.BaseRec = packets.U32Str(uint32(at(int(mst.MinRec), int(mst.MaxRec))))
}

// TouchLoginStreak is touchLoginStreak(database, identity); it counts the day's login
// (trophies 100010 and 100020), once per LOCAL CALENDAR day (local midnight, mktime).
// A database error is logged and ignored.
func TouchLoginStreak(ctx context.Context, database db.Database, identity UserIdentity) error {
	now := systemSeconds()
	local := localTime(now)
	midnight := localMidnight(local)
	// Identical to the C++: mktime(&local) / 86400, division truncated toward zero.
	today := midnight / 86400

	caught, err := tryDb(func() error {
		if _, err := database.Exec(ctx,
			"INSERT INTO user_team_archive (user_id, login_cnt, serial_login_day, last_login_day)"+
				" VALUES ($1, 1, 1, $2)"+
				" ON CONFLICT(user_id) DO UPDATE SET"+
				"   login_cnt        = login_cnt + 1,"+
				"   serial_login_day = CASE WHEN last_login_day = $2 - 1"+
				"                          THEN serial_login_day + 1 ELSE 1 END,"+
				"   last_login_day   = $2"+
				" WHERE last_login_day <> $2;",
			identity.UserID, today); err != nil {
			return err
		}
		rows, err := database.Exec(ctx,
			"SELECT login_cnt, serial_login_day FROM user_team_archive WHERE user_id = $1;",
			identity.UserID)
		if err != nil {
			return err
		}
		if !rows.Empty() {
			Logger().Info(fmt.Sprintf("Login streak for %s: day %d consecutive, %d total",
				identity.UserID, rows.At(0).Int32("serial_login_day"), rows.At(0).Int32("login_cnt")))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if caught != nil {
		// A login never fails because of a trophy counter.
		Logger().Warn("touchLoginStreak: " + caught.Msg)
	}
	return nil
}

// LoadTeamArchive is loadTeamArchive(database, identity), the lifetime trophies
// (zI2tJB7R): always one row, zeroed when there is no record. A database error is
// logged.
func LoadTeamArchive(ctx context.Context, database db.Database, identity UserIdentity) ([]packets.UserTeamArchive, error) {
	var a packets.UserTeamArchive
	a.UserID = identity.UserID

	caught, err := tryDb(func() error {
		rows, err := database.Exec(ctx,
			"SELECT b_crystal, h_crystal, battle_spark_cnt, battle_skill_cnt,"+
				" quest_mimic_cnt, battle_turn_max_damage, battle_turn_max_spark,"+
				" turn_max_unit_damage, zel_get, karma_get, zel_use, karma_use,"+
				" zel_unit_sale, unit_mix_cnt, unit_mix_elem_cnt, unit_evo_cnt,"+
				" town_harvest_cnt, quest_challenge_cnt, quest_clear_cnt,"+
				" login_cnt, serial_login_day, zel_item_sale, unit_sum_cnt,"+
				" item_mix_cnt, item_mix_elem_cnt, sphere_mix_cnt,"+
				" b_crystal_max, h_crystal_max, quest_win_cnt,"+
				" friend_p_get, friend_p_use"+
				" FROM user_team_archive WHERE user_id = $1;",
			identity.UserID)
		if err != nil {
			return err
		}
		if rows.Empty() {
			return nil
		}
		row := rows.Front()
		i32 := func(col string) packets.I32Str { return packets.I32Str(row.Int32(col)) }
		i64 := func(col string) packets.I64Str { return packets.I64Str(row.Int64(col)) }
		a.BCrystal = i32("b_crystal")
		a.HCrystal = i32("h_crystal")
		a.BattleSparkCnt = i32("battle_spark_cnt")
		a.BattleSkillCnt = i32("battle_skill_cnt")
		a.QuestMimicCnt = i32("quest_mimic_cnt")
		a.BattleTurnMaxDamage = i32("battle_turn_max_damage")
		a.BattleTurnMaxSpark = i32("battle_turn_max_spark")
		a.TurnMaxUnitDamage = i32("turn_max_unit_damage")
		a.ZelGet = i64("zel_get")
		a.KarmaGet = i64("karma_get")
		a.ZelUse = i64("zel_use")
		a.KarmaUse = i64("karma_use")
		a.ZelUnitSale = i64("zel_unit_sale")
		a.UnitMixCnt = i32("unit_mix_cnt")
		a.UnitMixElemCnt = i32("unit_mix_elem_cnt")
		a.UnitEvoCnt = i32("unit_evo_cnt")
		a.TownHarvestCnt = i32("town_harvest_cnt")
		a.QuestChallengeCnt = i32("quest_challenge_cnt")
		a.QuestClearCnt = i32("quest_clear_cnt")
		a.LoginCnt = i32("login_cnt")
		a.SerialLoginDay = i32("serial_login_day")
		a.ZelItemSale = i64("zel_item_sale")
		a.UnitSumCnt = i32("unit_sum_cnt")
		a.ItemMixCnt = i32("item_mix_cnt")
		a.ItemMixElemCnt = i32("item_mix_elem_cnt")
		a.SphereMixCnt = i32("sphere_mix_cnt")
		a.BCrystalMax = i32("b_crystal_max")
		a.HCrystalMax = i32("h_crystal_max")
		a.QuestWinCnt = i32("quest_win_cnt")
		a.FriendPGet = i32("friend_p_get")
		a.FriendPUse = i32("friend_p_use")
		return nil
	})
	if err != nil {
		return nil, err
	}
	if caught != nil {
		Logger().Warn("loadTeamArchive: " + caught.Msg)
	}
	return []packets.UserTeamArchive{a}, nil
}

// CounterDelta is an element of std::vector<std::pair<std::string, int64_t>> deltas:
// a user_team_archive column and the amount to add.
type CounterDelta struct {
	Column string
	Delta  int64
}

// BumpArchiveCounters is bumpArchiveCounters(database, identity, deltas,
// propagateFailure = false); it adds to the cumulative counters of user_team_archive
// in a single upsert; negative or zero amounts are ignored. A database error is
// logged, and returned only with propagateFailure.
//
// The player and the amounts are bound ($n); the C++ writes them into the text. The
// text now depends only on the columns, which the code chooses: without this, almost
// every call (MissionEnd, sales, fusions…) made a new query, to prepare or to
// translate for PostgreSQL (review 127, 4-02). Same values written.
func BumpArchiveCounters(ctx context.Context, database db.Database, identity UserIdentity, deltas []CounterDelta, propagateFailure bool) error {
	var cols, vals, sets string
	args := []any{identity.UserID}
	for _, d := range deltas {
		delta := max(d.Delta, 0)
		if delta == 0 {
			continue
		}
		args = append(args, delta)
		cols += ", " + d.Column
		vals += ", $" + strconv.Itoa(len(args))
		if sets == "" {
			sets += " "
		} else {
			sets += ", "
		}
		sets += d.Column + " = " + d.Column + " + excluded." + d.Column
	}
	if sets == "" {
		return nil
	}

	caught, err := tryDb(func() error {
		_, err := database.Exec(ctx,
			"INSERT INTO user_team_archive (user_id"+cols+") VALUES ($1"+vals+") ON CONFLICT(user_id) DO UPDATE SET"+sets+";",
			args...)
		return err
	})
	if err != nil {
		return err
	}
	if caught != nil {
		Logger().Warn("bumpArchiveCounters: " + caught.Msg)
		if propagateFailure {
			return caught
		}
	}
	return nil
}

// ZeroedArenaInfo is zeroedArenaInfo(identity), a zeroed arena row (8jBJ7uKR): an
// empty array would make the client read uninitialised memory.
func ZeroedArenaInfo(identity UserIdentity) []packets.UserArenaInfo {
	return []packets.UserArenaInfo{{UserID: identity.UserID}}
}

// ZeroedArenaArchive is zeroedArenaArchive(identity), a zeroed arena archive
// (PQ56vbkI), for the same reason.
func ZeroedArenaArchive(identity UserIdentity) []packets.UserTeamArenaArchive {
	return []packets.UserTeamArenaArchive{{UserID: identity.UserID}}
}

// EvaluateFunctionReleases is evaluateFunctionReleases(cleared), the state of each
// feature of F_FUNCTION_RELEASE_MST (Dp0MjKAf). Only the condition "2:<mission>"
// (mission cleared) is decoded; the others stay locked.
func EvaluateFunctionReleases(cleared []packets.UserClearMissionInfo) []packets.UserReleaseInfo {
	done := map[int32]bool{}
	for _, row := range cleared {
		done[int32(row.MissionID)] = true
	}

	var out []packets.UserReleaseInfo
	for _, rule := range theCache().FunctionReleaseMst() {
		info := packets.UserReleaseInfo{FunctionID: packets.U32Str(uint32(int32(rule.FunctionID)))}
		released := false
		if colon := strings.IndexByte(rule.Condition, ':'); colon >= 0 {
			typ := rule.Condition[:colon]
			param := rule.Condition[colon+1:]
			if typ == "2" {
				if id, err := util.Stoi(param); err == nil {
					released = done[id]
				}
			}
		}
		info.Released = packets.BoolStr(released)
		// The NEW badge: nothing tracks it yet.
		info.NewFlg = false
		out = append(out, info)
	}
	return out
}

// GetClearedMissions is getClearedMissions(database, identity), the cleared missions
// (UT1SVg59), user_campaign_missions in state 2; the victory date is in LOCAL time
// ("YYYY-MM-DD hh:mm:ss").
func GetClearedMissions(ctx context.Context, database db.Database, identity UserIdentity) ([]packets.UserClearMissionInfo, error) {
	cleared := []packets.UserClearMissionInfo{}
	rows, err := database.Exec(ctx,
		"SELECT mission_id, clear_count, last_cleared_at"+
			" FROM user_campaign_missions WHERE user_id = $1 AND state = 2;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Rows() {
		var entry packets.UserClearMissionInfo
		entry.UserID = identity.UserID
		missionID, err := util.Stoi(row.String("mission_id"))
		if err != nil {
			continue
		}
		entry.MissionID = packets.I32Str(missionID)
		entry.ClearCnt = packets.I32Str(row.Int32("clear_count"))
		if epoch := row.Int64("last_cleared_at"); epoch > 0 {
			entry.ClearDate = formatTm(localTime(epoch))
		}
		cleared = append(cleared, entry)
	}
	return cleared, nil
}

// ClaimableKeyCount is claimableKeyCount(state), the number of keys claimable today
// (BadgeInfo.dungeon_key_num).
func ClaimableKeyCount(state []packets.UserDungeonKeyInfo) int32 {
	n := int32(0)
	for _, key := range state {
		if key.ReceiptPossibleFlg != 0 {
			n++
		}
	}
	return n
}
