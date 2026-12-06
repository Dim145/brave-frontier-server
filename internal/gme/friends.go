package gme

// Port of gme/common/Friends.hpp and Friends.cpp: the NPC friend list (several
// Summoners to borrow a helper from), developer encounters and suggested
// strangers. EVERYTHING IS A POLICY CHOSEN BY THE SERVER: identities, seeds
// and scaling rule. The seeded draws (std::hash + seed_seq + mt19937) give the
// exact numbers of libstdc++.

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// DevFriend is a developer identity (friends.json).
type DevFriend struct {
	Name       string // name
	BaseUnitID int32  // base_unit_id
	Unit       string // unit
}

// FriendRow is a row of the friend list, as stored.
type FriendRow struct {
	FriendID   string // friend_id
	HandleName string // handle_name
	BaseUnitID int32  // base_unit_id
	IsDev      int32  // is_dev
	Favorite   int32  // favorite
	// Sphere1, Sphere2: the STORED spheres; 0 = not drawn yet.
	Sphere1 int32 // sphere_1
	Sphere2 int32 // sphere_2
}

// KSeedFriendCount is kSeedFriendCount, the friends of a new list.
const KSeedFriendCount int32 = 5

// KFriendLevelSpread is kFriendLevelSpread, the level spread of a friend around the player.
const KFriendLevelSpread int32 = 5

// KDevEncounterOneIn is kDevEncounterOneIn: one day in N has an encounter.
const KDevEncounterOneIn int32 = 45

// KEncounterUnitID is kEncounterUnitId, the reserved user_unit_id of an encounter.
const KEncounterUnitID int32 = 990900

// KSuggestionCount is kSuggestionCount, the strangers suggested in the helper picker.
const KSuggestionCount int32 = 10

// KStrangerUnitIDBase is kStrangerUnitIdBase, the first reserved user_unit_id of a stranger.
const KStrangerUnitIDBase int32 = 991000

// KSecondSphereRarity is kSecondSphereRarity, the rarity at which the second sphere opens.
const KSecondSphereRarity int32 = 7

// FriendSpheres are a friend's equipped spheres (item ids, 0 for an empty slot).
type FriendSpheres struct {
	First  int32
	Second int32
}

// KFriendUnitIDBase is kFriendUnitIdBase, the first reserved user_unit_id of a friend.
const KFriendUnitIDBase int32 = 990000

// PlayerPeak is how far the player has gone, the yardstick for each friend.
type PlayerPeak struct {
	Rarity int32
	Level  int32
}

// NewPlayerPeak is the C++ PlayerPeak{}, whose members default to 1 (the Go zero
// value is 0/0).
func NewPlayerPeak() PlayerPeak { return PlayerPeak{Rarity: 1, Level: 1} }

// FriendUnit is the unit fielded by a friend, derived, not stored.
type FriendUnit struct {
	UnitID     int32
	Level      int32
	Rarity     int32
	Element    int32
	UnitTypeID int32
	BaseHp     int32
	BaseAtk    int32
	BaseDef    int32
	BaseRec    int32
	BbID       int32
	BbLvl      int32
	SbbID      int32
	SbbLvl     int32
}

// HelperLeader is the unit that led a borrowed helper.
type HelperLeader struct {
	UnitID       int32  // unit_id; 0 with no helper or for an id that names nobody
	FeSkillInfo  string // user_units.fe_skill_info, '' if none
	ElgifSkillID int32  // user_units.extra_passive_skill_id2, 0 if none
}

// The state loaded by LoadFriendArchive (at startup, before requests).
var (
	gDevs        []DevFriend
	gChainBases  []int32
	gSphereIndex []sphereRow
)

// sphereRow is SphereRow, an equippable sphere indexed at startup.
type sphereRow struct {
	id         int32
	sphereType int32
	rarity     int32
}

// hasJapanese is hasJapanese(text), a string that carries CJK (scan for UTF-8 lead
// bytes 0xE3 to 0xE9 followed by a continuation byte).
func hasJapanese(text string) bool {
	for i := 0; i+2 < len(text); i++ {
		a, b := text[i], text[i+1]
		if a >= 0xE3 && a <= 0xE9 && b >= 0x80 && b <= 0xBF {
			return true
		}
	}
	return false
}

// buildSphereIndex is buildSphereIndex(), every sphere of ItemMst (non-zero sphere_type)
// that has an English name, sorted by id.
func buildSphereIndex() {
	gSphereIndex = nil
	untranslated := 0
	for _, m := range theCache().ItemMst() {
		if m.SphereType <= 0 {
			continue
		}
		// A HELPER DOES NOT SHOW A SPHERE IT CANNOT NAME.
		if hasJapanese(m.Name) {
			untranslated++
			continue
		}
		gSphereIndex = append(gSphereIndex, sphereRow{int32(m.ID), int32(m.SphereType), int32(m.Rarity)})
	}
	util.Sort(gSphereIndex, func(a, b sphereRow) bool { return a.id < b.id })
	Logger().Info(fmt.Sprintf("Friends: %d equippable sphere(s) indexed (%d skipped for having no English name)",
		len(gSphereIndex), untranslated))
}

// archivedUnit is archivedUnit(id), the archived unit with no error in the log; false for
// an id <= 0 or missing.
func archivedUnit(id int32) (*packets.UnitRecord, bool) {
	if id <= 0 {
		return nil, false
	}
	unit, ok := archive.UnitArchiverInstance().All()[uint32(id)]
	if !ok {
		return nil, false
	}
	return &unit, true
}

// buildChainBases is buildChainBases(), every evolution line base (a form whose id-1 is
// not the rarity just below), sorted.
func buildChainBases() {
	gChainBases = nil
	for id, unit := range archive.UnitArchiverInstance().All() {
		if unit.Rarity == 0 {
			continue
		}
		prev, ok := archivedUnit(int32(id) - 1)
		if ok && uint32(prev.Rarity) == uint32(unit.Rarity)-1 {
			continue
		}
		gChainBases = append(gChainBases, int32(id))
	}
	// Sorted: the order of an unordered_map is not reproducible.
	slices.Sort(gChainBases)
	Logger().Info(fmt.Sprintf("Friends: %d evolution-chain bases", len(gChainBases)))
}

// LoadFriendArchive is loadFriendArchive(archiveRoot): the developer identities
// (archive_root/friends.json), then the evolution line bases and the sphere index. After
// UnitArchiver.Setup (GimuServer::initAndStart). archiveRoot is the already resolved path
// (config.File.Resolve, the chdir of the C++ server).
func LoadFriendArchive(archiveRoot string) {
	if archiveRoot == "" {
		Logger().Warn("Friends: archive_root is empty, no developer identities loaded")
		return
	}

	if devs, err := loadFriendArchiveFile(util.JoinRoot(archiveRoot, "friends.json")); err != nil {
		Logger().Error("Friends: failed to load friends.json: " + err.Error())
	} else {
		gDevs = devs
	}

	buildChainBases()
	buildSphereIndex()
	Logger().Info(fmt.Sprintf("Friends: %d developer identit(ies) loaded", len(gDevs)))
}

// loadFriendArchiveFile is LoadJson<FriendArchive>(path).devs. As in glaze, an unknown
// key is an error and a missing key keeps its default value.
func loadFriendArchiveFile(path string) ([]DevFriend, error) {
	data, err := util.LoadJSONBytes(path)
	if err != nil {
		return nil, err
	}
	var devs []DevFriend
	r := util.NewJSONReader(data)
	err = r.Object(func(key []byte) error {
		if string(key) != "devs" {
			return r.UnknownKey()
		}
		// glaze reads an array back into the existing elements (repeated key), then truncates.
		read := 0
		err := r.Array(func() error {
			if read == len(devs) {
				devs = append(devs, DevFriend{})
			}
			dev := &devs[read]
			read++
			return r.Object(func(key []byte) error {
				var err error
				switch string(key) {
				case "name":
					dev.Name, err = r.String()
				case "base_unit_id":
					dev.BaseUnitID, err = r.Int32()
				case "unit":
					dev.Unit, err = r.String()
				default:
					err = r.UnknownKey()
				}
				return err
			})
		})
		if err == nil {
			devs = devs[:read]
		}
		return err
	})
	if err != nil {
		return nil, &util.LoadError{Path: path, Err: err}
	}
	return devs, nil
}

// DevFriends is devFriends(), the developer identities (empty before the archive).
func DevFriends() []DevFriend { return gDevs }

// ChainTopRarity is chainTopRarity(baseUnitId), the highest rarity of the evolution line
// (consecutive ids whose rarity goes up by one); 0 for an unknown id.
func ChainTopRarity(baseUnitID int32) int32 {
	unit, ok := archivedUnit(baseUnitID)
	if !ok {
		return 0
	}
	id := baseUnitID
	rarity := int32(uint32(unit.Rarity))
	for {
		next, ok := archivedUnit(id + 1)
		if !ok || int32(uint32(next.Rarity)) != rarity+1 {
			return rarity
		}
		id++
		rarity = int32(uint32(next.Rarity))
	}
}

// ChainFormAtRarity is chainFormAtRarity(baseUnitId, rarity), the form of the evolution
// line at this rarity, or its top; 0 for an unknown id.
func ChainFormAtRarity(baseUnitID, rarity int32) int32 {
	unit, ok := archivedUnit(baseUnitID)
	if !ok {
		return 0
	}
	id := baseUnitID
	at := int32(uint32(unit.Rarity))
	for at < rarity {
		next, ok := archivedUnit(id + 1)
		if !ok || int32(uint32(next.Rarity)) != at+1 {
			break // the evolution line stops before
		}
		id++
		at = int32(uint32(next.Rarity))
	}
	return id
}

// seedRoster is seedRoster(database, identity, limit), a new list, deterministic per
// player: evolution line bases that reach at least rarity 5, named after their
// base form.
func seedRoster(ctx context.Context, database db.Database, identity UserIdentity, limit int32) error {
	if len(gChainBases) == 0 {
		Logger().Warn("Friends: no chain bases; roster cannot be seeded")
		return nil
	}

	rng := seededEngine(hash32(identity.UserID))

	var chosen []int32
	wanted := min(KSeedFriendCount, limit)
	for i := int32(0); i < KSeedFriendCount*4 && int32(len(chosen)) < wanted; i++ {
		base := gChainBases[pickIndex(rng, len(gChainBases))]
		if slices.Contains(chosen, base) {
			continue
		}
		// Only evolution lines that can still grow a little.
		if ChainTopRarity(base) < 5 {
			continue
		}
		chosen = append(chosen, base)
	}

	for i, base := range chosen {
		unit, ok := archivedUnit(base)
		if !ok {
			continue
		}
		// Reserved synthetic ids: "DCF" and five digits.
		n := itoa(i + 1)
		friendID := "DCF" + strings.Repeat("0", 5-min(5, len(n))) + n
		if _, err := database.Exec(ctx,
			"INSERT OR IGNORE INTO user_friends"+
				" (user_id, friend_id, handle_name, base_unit_id, is_dev, favorite, added_day)"+
				" VALUES ($1, $2, $3, $4, 0, 0, date('now'));",
			identity.UserID, friendID, unit.Name, base); err != nil {
			return err
		}
	}

	Logger().Info(fmt.Sprintf("Friends: seeded %d friend(s) for %s", len(chosen), identity.UserID))
	return nil
}

// seedRosterOnce is seedRosterOnce(database, identity), the NPC list seeded on the first
// read only (friends_seeded flag taken by a conditional UPDATE), into the free
// places.
func seedRosterOnce(ctx context.Context, database db.Database, identity UserIdentity) error {
	claimed, err := database.Exec(ctx,
		"UPDATE user_info SET friends_seeded = 1 WHERE id = $1 AND friends_seeded = 0;",
		identity.UserID)
	if err != nil {
		return err
	}
	if claimed.AffectedRows() == 0 {
		return nil
	}

	capacity, err := FriendCapacity(ctx, database, identity.UserID)
	if err != nil {
		return err
	}
	count, err := FriendCount(ctx, database, identity.UserID)
	if err != nil {
		return err
	}
	if room := capacity - count; room > 0 {
		return seedRoster(ctx, database, identity, room)
	}
	return nil
}

// unitIDOfRow returns the unit id of a user_units row ("10011" or "10011_x"): std::stoi of
// the prefix before "_"; false if stoi throws.
func unitIDOfRow(raw string) (int32, bool) {
	if sep := strings.IndexByte(raw, '_'); sep >= 0 {
		raw = raw[:sep]
	}
	id, err := util.Stoi(raw)
	return id, err == nil
}

// GetPlayerPeak is playerPeak(database, identity), the player's strongest unit, by
// rarity then level; 1/1 with no unit. (Renamed: the PlayerPeak type already has this name.)
func GetPlayerPeak(ctx context.Context, database db.Database, identity UserIdentity) (PlayerPeak, error) {
	peak := NewPlayerPeak()
	rows, err := database.Exec(ctx,
		"SELECT unit_id, unit_lvl FROM user_units WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return peak, err
	}
	for _, row := range rows.Rows() {
		id, ok := unitIDOfRow(row.String("unit_id"))
		if !ok {
			continue
		}
		unit, ok := archivedUnit(id)
		if !ok {
			continue
		}
		rarity := int32(uint32(unit.Rarity))
		level := row.Int32("unit_lvl")
		if rarity > peak.Rarity || (rarity == peak.Rarity && level > peak.Level) {
			peak.Rarity = rarity
			peak.Level = max(level, 1)
		}
	}
	return peak, nil
}

// FriendUnitFor is friendUnitFor(row, peak), what a friend fields: the form of its
// evolution line at the player's rarity (or its top), at a level drawn within ±5 of the
// player's (deterministic per friend and player level), stats interpolated on UnitMst.
func FriendUnitFor(row FriendRow, peak PlayerPeak) FriendUnit {
	out := FriendUnit{Level: 1, Rarity: 1, Element: 1, UnitTypeID: 1, BbLvl: 1, SbbLvl: 1}

	out.UnitID = ChainFormAtRarity(row.BaseUnitID, peak.Rarity)
	if out.UnitID == 0 {
		return out
	}

	catalogue := theCache().UnitMst()
	idx := slices.IndexFunc(catalogue, func(u packets.UnitMst) bool { return int32(u.ID) == out.UnitID })
	if idx < 0 {
		// With no MST row: the id and a level, never made-up stats.
		out.Level = max(peak.Level, 1)
		return out
	}
	mst := &catalogue[idx]

	out.Rarity = int32(mst.Rarity)
	out.Element = int32(mst.Element)

	// A level close to the player's, fixed by (friend, player level).
	rng := seededEngine(hash32(row.FriendID), uint32(peak.Level), uint32(peak.Rarity))
	jitter := util.UniformInt(rng, -KFriendLevelSpread, KFriendLevelSpread)

	maxLv := max(int32(mst.MaxLv), 1)
	out.Level = min(max(peak.Level+jitter, 1), maxLv) // std::clamp(…, 1, maxLv)

	// The same min..max interpolation as scaleUnitBaseStats.
	at := func(minV, maxV int32) int32 {
		if maxLv <= 1 || out.Level <= 1 {
			return minV
		}
		if out.Level >= maxLv {
			return maxV
		}
		return minV + int32(float64(maxV-minV)*float64(out.Level-1)/float64(maxLv-1))
	}
	out.BaseHp = at(int32(mst.MinHp), int32(mst.MaxHp))
	out.BaseAtk = at(int32(mst.MinAtk), int32(mst.MaxAtk))
	out.BaseDef = at(int32(mst.MinDef), int32(mst.MaxDef))
	out.BaseRec = at(int32(mst.MinRec), int32(mst.MaxRec))

	// UnitMst.skill_id IS THE BRAVE BURST.
	out.BbID = int32(mst.SkillID)
	out.SbbID = int32(mst.ExtraSkillID)
	out.BbLvl = 10
	if out.SbbID != 0 {
		out.SbbLvl = 10
	} else {
		out.SbbLvl = 0
	}
	return out
}

// LoadFriendRoster is loadFriendRoster(database, identity, forPicker), the friend list
// (seeded on the first read), spheres drawn and saved if they are missing. For the
// helper picker (forPicker), friends whose evolution line does not reach the player's
// rarity are removed from the result (not from the table).
func LoadFriendRoster(ctx context.Context, database db.Database, identity UserIdentity, forPicker bool) ([]FriendRow, error) {
	var roster []FriendRow

	if err := seedRosterOnce(ctx, database, identity); err != nil {
		return nil, err
	}

	// The player's rarity, the yardstick for each friend.
	bestRarity := int32(1)
	best, err := database.Exec(ctx, "SELECT unit_id FROM user_units WHERE user_id = $1;", identity.UserID)
	if err != nil {
		return nil, err
	}
	for _, row := range best.Rows() {
		id, ok := unitIDOfRow(row.String("unit_id"))
		if !ok {
			continue
		}
		if unit, ok := archivedUnit(id); ok && int32(uint32(unit.Rarity)) > bestRarity {
			bestRarity = int32(uint32(unit.Rarity))
		}
	}

	rows, err := database.Exec(ctx,
		"SELECT friend_id, handle_name, base_unit_id, is_dev, favorite, sphere_1, sphere_2"+
			" FROM user_friends WHERE user_id = $1 ORDER BY favorite DESC, friend_id;",
		identity.UserID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Rows() {
		entry := FriendRow{
			FriendID:   row.String("friend_id"),
			HandleName: row.String("handle_name"),
			BaseUnitID: row.Int32("base_unit_id"),
			IsDev:      row.Int32("is_dev"),
			Favorite:   row.Int32("favorite"),
			Sphere1:    row.Int32("sphere_1"),
			Sphere2:    row.Int32("sphere_2"),
		}

		// BACKFILL: a kit is fixed as soon as the friend exists, drawn once here.
		if entry.Sphere1 == 0 {
			rolled := RollFriendSpheres(entry.FriendID, ChainTopRarity(entry.BaseUnitID))
			if rolled.First != 0 {
				if _, err := database.Exec(ctx,
					"UPDATE user_friends SET sphere_1 = $1, sphere_2 = $2"+
						" WHERE user_id = $3 AND friend_id = $4;",
					rolled.First, rolled.Second, identity.UserID, entry.FriendID); err != nil {
					return nil, err
				}
				entry.Sphere1 = rolled.First
				entry.Sphere2 = rolled.Second
			}
		}

		// STALE: its evolution line does not catch up with the player; hidden from the helper
		// picker.
		if forPicker && ChainTopRarity(entry.BaseUnitID) < bestRarity {
			Logger().Debug(fmt.Sprintf("Friends: %s tops out at r%d below the player's r%d; hidden from the picker",
				entry.HandleName, ChainTopRarity(entry.BaseUnitID), bestRarity))
			continue
		}
		roster = append(roster, entry)
	}
	return roster, nil
}

// DevFriendID is devFriendId(dev), the stable id of a developer: "DEV" then the
// ASCII alphanumeric characters of the name in upper case, 16 characters at most.
func DevFriendID(dev DevFriend) string {
	id := []byte("DEV")
	for i := 0; i < len(dev.Name); i++ {
		c := dev.Name[i]
		switch {
		case c >= 'a' && c <= 'z':
			id = append(id, c-'a'+'A')
		case c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			id = append(id, c)
		}
	}
	return string(id[:min(len(id), 16)])
}

// DevEncounterFor is devEncounterFor(alreadyFriends, userId, day), the developer met
// today, if any: deterministic draw per (player, day), one day in
// KDevEncounterOneIn; a developer already on the list is no longer suggested.
func DevEncounterFor(alreadyFriends []FriendRow, userID, day string) (DevFriend, bool) {
	if len(gDevs) == 0 {
		return DevFriend{}, false
	}

	var available []*DevFriend
	for i := range gDevs {
		id := DevFriendID(gDevs[i])
		have := slices.ContainsFunc(alreadyFriends, func(row FriendRow) bool { return row.FriendID == id })
		if !have {
			available = append(available, &gDevs[i])
		}
	}
	if len(available) == 0 {
		return DevFriend{}, false
	}

	rng := seededEngine(hash32(userID), hash32(day))
	if gate := util.UniformInt(rng, int32(1), KDevEncounterOneIn); gate != 1 {
		return DevFriend{}, false // most days, nobody
	}
	return *available[pickIndex(rng, len(available))], true
}

// StrangerFriendID is strangerFriendId(baseUnitId), "NEW" then the evolution line base on
// eight digits: the id carries the evolution line.
func StrangerFriendID(baseUnitID int32) string {
	digits := itoa(baseUnitID)
	if len(digits) < 8 {
		digits = strings.Repeat("0", 8-len(digits)) + digits
	}
	return "NEW" + digits
}

// strangerChainBase is strangerChainBase(friendId), the evolution line behind a stranger
// id, 0 if it is not one.
func strangerChainBase(friendID string) int32 {
	if len(friendID) != 11 || !strings.HasPrefix(friendID, "NEW") {
		return 0
	}
	for i := 3; i < len(friendID); i++ {
		if !util.IsDigit(friendID[i]) {
			return 0
		}
	}
	v, err := util.Stoi(friendID[3:])
	if err != nil {
		return 0
	}
	return v
}

// claimedChains is claimedChains(roster), the evolution lines the player can no longer be
// offered: those of ordinary friends (developers take none).
func claimedChains(roster []FriendRow) []int32 {
	var claimed []int32
	for _, row := range roster {
		if row.IsDev == 0 && row.BaseUnitID > 0 {
			claimed = append(claimed, row.BaseUnitID)
		}
	}
	return claimed
}

// StrangerSuggestions is strangerSuggestions(roster, userId, day, peak), the strangers of
// the helper picker, deterministic per (player, day): never an evolution line already
// taken, never an evolution line that does not reach the player's rarity.
func StrangerSuggestions(roster []FriendRow, userID, day string, peak PlayerPeak) []FriendRow {
	var out []FriendRow
	if len(gChainBases) == 0 {
		return out
	}

	claimed := claimedChains(roster)

	rng := seededEngine(hash32(userID), hash32(day))

	// Bounded tries rather than a shuffle of the 847 evolution lines.
	for tries := int32(0); tries < KSuggestionCount*20 && int32(len(out)) < KSuggestionCount; tries++ {
		base := gChainBases[pickIndex(rng, len(gChainBases))]

		if slices.Contains(claimed, base) {
			continue
		}
		if slices.ContainsFunc(out, func(r FriendRow) bool { return r.BaseUnitID == base }) {
			continue
		}
		// Never suggest someone who is stale as soon as added.
		if ChainTopRarity(base) < peak.Rarity {
			continue
		}
		unit, ok := archivedUnit(base)
		if !ok {
			continue
		}
		out = append(out, FriendRow{FriendID: StrangerFriendID(base), HandleName: unit.Name, BaseUnitID: base})
	}
	return out
}

// RecruitFriend is recruitFriend(database, identity, friendId): accepts a request on
// behalf of the other Summoner (developer encounter or stranger). Rejected when the
// list is full or the evolution line already represented; true when a row is written.
func RecruitFriend(ctx context.Context, database db.Database, identity UserIdentity, friendID string) (bool, error) {
	// Intended deviation (E19): the count of places and the insert form one transaction
	// (see SendRequest).
	recruited := false
	err := withTransaction(ctx, database, func(tx *db.Tx) error {
		var err error
		recruited, err = recruitFriend(ctx, tx, identity, friendID)
		return err
	})
	return recruited, err
}

// recruitFriend is the body of RecruitFriend, inside its transaction.
func recruitFriend(ctx context.Context, database db.Database, identity UserIdentity, friendID string) (bool, error) {
	// The capacity the client shows ("5 / 20"), as getTeamInfo.
	info, err := database.Exec(ctx,
		"SELECT level, max_friend_count FROM user_info WHERE id = $1;", identity.UserID)
	if err != nil {
		return false, err
	}
	if !info.Empty() {
		if levelMst, ok := GetLevelMst(info.At(0).Uint32("level")); ok {
			capacity := int32(levelMst.FriendCount) +
				min(info.At(0).Int32("max_friend_count"), int32(levelMst.AddFriendCount))
			// Real friends share the same places (FriendCount).
			held, err := FriendCount(ctx, database, identity.UserID)
			if err != nil {
				return false, err
			}
			if held >= capacity {
				Logger().Info(fmt.Sprintf("Friends: %s is at %d/%d friends; %s not added",
					identity.UserID, held, capacity, friendID))
				return false, nil
			}
		}
	}

	var handleName, flavour string
	var baseUnitID, isDev int32

	devIdx := slices.IndexFunc(gDevs, func(d DevFriend) bool { return DevFriendID(d) == friendID })
	if devIdx >= 0 {
		dev := gDevs[devIdx]
		handleName = dev.Name
		baseUnitID = dev.BaseUnitID
		isDev = 1
		flavour = dev.Unit
	} else if base := strangerChainBase(friendID); base != 0 {
		// Only a real evolution line base that the list has not already taken.
		if _, found := slices.BinarySearch(gChainBases, base); !found {
			Logger().Warn(fmt.Sprintf("Friends: %s names %d, which is not a chain base; ignored", friendID, base))
			return false, nil
		}
		held, err := database.Exec(ctx,
			"SELECT COUNT(*) AS n FROM user_friends"+
				" WHERE user_id = $1 AND is_dev = 0 AND base_unit_id = $2;",
			identity.UserID, base)
		if err != nil {
			return false, err
		}
		if held.At(0).Int32("n") > 0 {
			Logger().Info(fmt.Sprintf("Friends: chain %d is already on %s's roster; %s not added",
				base, identity.UserID, friendID))
			return false, nil
		}

		unit, ok := archivedUnit(base)
		if !ok {
			return false, nil
		}
		handleName = unit.Name
		baseUnitID = base
		flavour = unit.Name
	} else {
		return false, nil
	}

	// THE KIT IS FIXED HERE, once and for all.
	spheres := RollFriendSpheres(friendID, ChainTopRarity(baseUnitID))

	// INSERT OR IGNORE: a resent request duplicates nobody.
	result, err := database.Exec(ctx,
		"INSERT OR IGNORE INTO user_friends"+
			" (user_id, friend_id, handle_name, base_unit_id, is_dev, favorite, added_day,"+
			"  sphere_1, sphere_2)"+
			" VALUES ($1, $2, $3, $4, $5, 0, date('now'), $6, $7);",
		identity.UserID, friendID, handleName, baseUnitID, isDev,
		spheres.First, spheres.Second)
	if err != nil {
		return false, err
	}

	if result.AffectedRows() > 0 {
		dev := ""
		if isDev != 0 {
			dev = " [dev]"
		}
		Logger().Info(fmt.Sprintf("Friends: %s recruited %s (%s)%s", identity.UserID, handleName, flavour, dev))
	}
	return result.AffectedRows() > 0, nil
}

// RollFriendSpheres is rollFriendSpheres(seedKey, maxRarity), a drawn sphere kit
// (deterministic per seedKey) among those of rarity <= maxRarity (or <= 1 as a fallback);
// the second of another category (sphere_type) than the first, 64 tries at most.
func RollFriendSpheres(seedKey string, maxRarity int32) FriendSpheres {
	var out FriendSpheres
	if len(gSphereIndex) == 0 {
		return out
	}

	var eligible []*sphereRow
	for i := range gSphereIndex {
		if gSphereIndex[i].rarity <= maxRarity {
			eligible = append(eligible, &gSphereIndex[i])
		}
	}
	if len(eligible) == 0 {
		for i := range gSphereIndex {
			if gSphereIndex[i].rarity <= 1 {
				eligible = append(eligible, &gSphereIndex[i])
			}
		}
	}
	if len(eligible) == 0 {
		return out
	}

	// Rarity is NOT in the seed: a kit does not change when its friend evolves.
	rng := seededEngine(hash32(seedKey))

	first := eligible[pickIndex(rng, len(eligible))]
	out.First = first.id

	// ANOTHER CATEGORY for the second.
	for range 64 {
		second := eligible[pickIndex(rng, len(eligible))]
		if second.sphereType != first.sphereType {
			out.Second = second.id
			break
		}
	}
	return out
}

// SocialList is socialList(roster, peak), the social list (tojMy68W) of an already read
// list: everyone, stale or not. friend_type is 1 (existTypeOK).
func SocialList(roster []FriendRow, peak PlayerPeak) []packets.FriendInfo {
	var out []packets.FriendInfo
	// ISO C++: static_cast<int32_t>(std::time(nullptr)), an instant and not a duration.
	loginTimestamp := int32(systemSeconds())

	for _, mate := range roster {
		unit := FriendUnitFor(mate, peak)
		if unit.UnitID == 0 {
			Logger().Warn(fmt.Sprintf("Friends: %s has unknown chain base %d; left off the Social list rather than sent half-built",
				mate.HandleName, mate.BaseUnitID))
			continue
		}

		var fi packets.FriendInfo
		fi.UserID = mate.FriendID
		fi.HandleName = mate.HandleName
		fi.TeamLv = 999
		// MUST be 1: existTypeOK accepts nothing else.
		fi.FriendType = 1
		fi.LastLoginDate = packets.I32Str(loginTimestamp)
		fi.UnitID = packets.I32Str(unit.UnitID)
		fi.UnitLv = packets.I32Str(unit.Level)
		fi.BaseHp = packets.I32Str(unit.BaseHp)
		fi.BaseAtk = packets.I32Str(unit.BaseAtk)
		fi.BaseDef = packets.I32Str(unit.BaseDef)
		fi.BaseHeal = packets.I32Str(unit.BaseRec)
		fi.SkillID = itoa(unit.BbID)
		fi.SkillLv = packets.I32Str(unit.BbLvl)
		fi.ExtraSkillID = itoa(unit.SbbID)
		fi.ExtraSkillLv = packets.I32Str(unit.SbbLvl)
		fi.UnitTypeID = packets.I32Str(unit.UnitTypeID)
		fi.Element = packets.I32Str(unit.Element)
		// Ge8Yo32T / mZA7fH2v: the helper's SPHERES, stored and fixed.
		fi.EquipitemID = itoa(mate.Sphere1)
		// The second slot exists from 7 stars.
		if unit.Rarity >= KSecondSphereRarity {
			fi.EquipitemId2 = itoa(mate.Sphere2)
		} else {
			fi.EquipitemId2 = itoa(int32(0))
		}
		fi.FriendID = mate.FriendID
		if mate.IsDev != 0 {
			fi.FriendMessage = "decompfrontier"
		} else {
			fi.FriendMessage = "GG WP"
		}
		fi.Favorite = packets.I32Str(mate.Favorite)
		// Three wishes or the gift sending screen crashes.
		fi.WantGift = PadWantGift("")
		fi.Priority = 1
		fi.DeckNo = 0
		fi.GuildID = 0 // NPC friends have no guild
		fi.AbilityInfo = "0"
		out = append(out, fi)
	}
	return out
}

// GetHelperLeader is helperLeader(database, identity, helperId), the unit that led the
// borrowed helper, the same one the picker offered. (Renamed: the HelperLeader type
// already has this name.)
func GetHelperLeader(ctx context.Context, database db.Database, identity UserIdentity, helperID string) (HelperLeader, error) {
	if helperID == "" || helperID == "0" {
		return HelperLeader{}, nil
	}

	// A real player lends their CURRENT leader, the card that FriendGet drew.
	isReal, err := IsRealPlayer(ctx, database, helperID)
	if err != nil {
		return HelperLeader{}, err
	}
	if isReal {
		card, ok, err := LoadPlayerCard(ctx, database, helperID)
		if err != nil || !ok {
			return HelperLeader{}, err
		}
		return HelperLeader{UnitID: card.UnitID, FeSkillInfo: card.FeSkillInfo, ElgifSkillID: card.ElgifSkillID}, nil
	}

	base := int32(0)
	roster, err := LoadFriendRoster(ctx, database, identity, false)
	if err != nil {
		return HelperLeader{}, err
	}
	if i := slices.IndexFunc(roster, func(r FriendRow) bool { return r.FriendID == helperID }); i >= 0 {
		base = roster[i].BaseUnitID
	} else if j := slices.IndexFunc(gDevs, func(d DevFriend) bool { return DevFriendID(d) == helperID }); j >= 0 {
		base = gDevs[j].BaseUnitID
	} else {
		base = strangerChainBase(helperID)
	}
	if base == 0 {
		return HelperLeader{}, nil
	}

	peak, err := GetPlayerPeak(ctx, database, identity)
	if err != nil {
		return HelperLeader{}, err
	}
	return HelperLeader{UnitID: FriendUnitFor(FriendRow{FriendID: helperID, BaseUnitID: base}, peak).UnitID}, nil
}

// IsFriend is isFriend(database, identity, friendId): this id is a friend (NPC list or
// real relation in state 1); decides the Honor rate of a mission.
func IsFriend(ctx context.Context, database db.Database, identity UserIdentity, friendID string) (bool, error) {
	if friendID == "" {
		return false, nil
	}
	row, err := database.Exec(ctx,
		"SELECT (SELECT COUNT(*) FROM user_friends WHERE user_id = $1 AND friend_id = $2)"+
			" + (SELECT COUNT(*) FROM user_relations WHERE user_id = $1 AND other_id = $2 AND state = 1)"+
			" AS n;",
		identity.UserID, friendID)
	if err != nil {
		return false, err
	}
	return row.At(0).Int32("n") > 0, nil
}

// RemoveFriend is removeFriend(database, identity, friendId): removes a friend from the
// NPC list; true when a row was deleted.
func RemoveFriend(ctx context.Context, database db.Database, identity UserIdentity, friendID string) (bool, error) {
	if friendID == "" {
		return false, nil
	}
	result, err := database.Exec(ctx,
		"DELETE FROM user_friends WHERE user_id = $1 AND friend_id = $2;",
		identity.UserID, friendID)
	if err != nil {
		return false, err
	}
	return result.AffectedRows() > 0, nil
}
