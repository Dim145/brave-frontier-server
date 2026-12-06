package cache_test

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/config"
	"bfserver/internal/crypto"
	"bfserver/internal/db"
	"bfserver/internal/packets"
)

// oracleBootLogs are the lines that the oracle logged while loading this cache
// (docker compose -f docker/phase0/compose.yaml logs oracle, 2026-11-05).
var oracleBootLogs = []string{
	"balance: overlay root ./balance",
	"ServerCache: Frontier Hunter event 97 advertised as running (all 97 rows expired by 2022)",
	"homebrew units: 0 added, 0 ignored (./mst/unit_mst_homebrew.json)",
	"ServerCache: indexed 3433 missions across 1541 dungeons",
	"ServerCache: 203 quest dungeon(s) pay a clear Gem, covering 989 mission(s)",
	"ServerCache: Trial of the Gods permits — 3 area(s), 3 dungeon(s), 36 mission(s)",
	"ServerCache: Frontier Hunter permits — event 97, 1 land(s), 1 area(s), 1 dungeon(s), 4 mission(s)",
	"ServerCache: Grand Quest permits — 1 land(s), 5 area(s), 26 dungeon(s), 26 mission(s)",
	"ServerCache: Frontier Gate permits — 1 land(s), 1 area(s), 77 dungeon(s), 151 mission(s)",
	"ServerCache: Vortex — 74 nested area(s) above 200000 belong to a Vortex category",
	"ServerCache: Vortex tiles — 114 kept of 162 (9 empty, 18 untranslated, 21 duplicate, 6 kept as parent categories)",
	"ServerCache: serving 363 area(s) to the client, 3 with translated banner art",
	"ServerCache: Vortex permits — 1 land(s), 120 area(s), 155 always-open dungeon(s), 243 always-open mission(s)",
	"ServerCache: Vortex rotation Mon — 0 dungeon(s), 0 mission(s)",
	"ServerCache: Vortex rotation Tue — 0 dungeon(s), 0 mission(s)",
	"ServerCache: Vortex rotation Wed — 1 dungeon(s), 3 mission(s)",
	"ServerCache: Vortex rotation Thu — 1 dungeon(s), 3 mission(s)",
	"ServerCache: Vortex rotation Fri — 1 dungeon(s), 5 mission(s)",
	"ServerCache: Vortex rotation Sat — 0 dungeon(s), 0 mission(s)",
	"ServerCache: Vortex rotation Sun — 0 dungeon(s), 0 mission(s)",
}

// TestOracleBootLogs checks that, loaded on the same data, the cache logs exactly what the oracle
// logged (counts of the indexes and of the permits).
func TestOracleBootLogs(t *testing.T) {
	l := cachetest.Load(t)
	if !slices.Equal(l.Logs, oracleBootLogs) {
		t.Errorf("logs differ from the oracle:\n go  : %q\n c++ : %q", l.Logs, oracleBootLogs)
	}
}

// TestTableCounts checks a few counts and values, against the files and the C++ server.
func TestTableCounts(t *testing.T) {
	c := cachetest.Load(t).Cache
	for name, got := range map[string]int{
		"unit_mst":        len(c.UnitMst()),
		"item_mst":        len(c.ItemMst()),
		"mission_mst":     len(c.MissionMst()),
		"challenge_mst":   len(c.InitializeResp().Challenge),
		"skill_mst":       len(c.SkillMst()),
		"unit_evo_mst":    len(c.UnitEvoMst()),
		"area_mst":        len(c.AreaMst()),
		"client_area_mst": len(c.ClientAreaMst()),
		"unit_type_mst":   len(c.UnitTypeMst()),
	} {
		if got == 0 {
			t.Errorf("%s: empty table", name)
		}
	}
	if n := len(c.MissionMst()); n != 3433 {
		t.Errorf("mission_mst: %d rows, the oracle indexes 3433", n)
	}
	if n := len(c.InitializeResp().Challenge); n != 97 {
		t.Errorf("challenge_mst: %d rows, want 97", n)
	}
	if got := c.ActiveChallengeID(); got != 97 {
		t.Errorf("ActiveChallengeID = %d", got)
	}
	last := c.InitializeResp().Challenge[96]
	if last.StartData != 1420070400000 || last.RankEndData != 2145916800000 {
		t.Errorf("active challenge window: %+v", last)
	}
	if got := c.InitializeResp().Defines.ResetFeSkillDiaCount; got != 0 {
		t.Errorf("reset_fe_skill_dia_count = %d, want 0", got)
	}
	if lv := c.InitializeResp().Progression[0]; lv.FriendCount != 30 {
		t.Errorf("friend_count at level 1 = %d, want 10 + 20", lv.FriendCount)
	}
	cfg := c.ServerConfig()
	if cfg.FpsCap != 60 || cfg.VortexWeekendOpensAll || !cfg.RequireSessionToken ||
		cfg.TransferCodeTtlDays != 30 || cfg.TransferPbkdf2Iterations != 600000 ||
		cfg.TransferClaimTtlSeconds != 86400 || cfg.BalanceRoot != "./balance" ||
		!slices.Equal(cfg.VortexAlwaysOpenDungeons.Values(), []int32{100000, 100050, 100100, 100300}) {
		t.Errorf("ServerConfig : %+v", cfg)
	}
	// The Vortex rotation: Wednesday 100200, Thursday 100500, Friday 100400.
	for day, want := range map[int][]int32{2: {100200}, 3: {100500}, 4: {100400}} {
		if got := c.VortexDayPermits(day).Dungeons.Values(); !slices.Equal(got, want) {
			t.Errorf("rotation day %d: %v, want %v", day, got, want)
		}
	}
	if !c.VortexPermits().Dungeons.Contains(100300) || !c.VortexPermits().Dungeons.Contains(100100) {
		t.Error("100100 and 100300 must always be open")
	}
	// Parade Garden moved to the top.
	for _, a := range c.ClientAreaMst() {
		if a.AreaID == 100600 && a.DisplayOrder != 99999 {
			t.Errorf("Parade Garden : display_order %d", a.DisplayOrder)
		}
	}
	// Sorted indexes.
	for d, ids := range c.MissionsByDungeon().All() {
		if !slices.IsSorted(ids) {
			t.Fatalf("missions of dungeon %d not sorted", d)
		}
	}
}

// TestVortexDayPermitsOutOfRange checks that std::array::at out of bounds throws.
func TestVortexDayPermitsOutOfRange(t *testing.T) {
	c := cache.New()
	defer func() {
		if recover() == nil {
			t.Fatal("panic expected")
		}
	}()
	c.VortexDayPermits(7)
}

// TestDls checks that the /dls response, decrypted, is the one the oracle served (corpus:
// {"game", "resource", "mstv", "gumilive", "bgimage"}). The announced address is the public_host
// of the oracle's configuration (data/oracle/config.phase0.json), reloaded here: it depends on
// the machine.
func TestDls(t *testing.T) {
	l := cachetest.Load(t)
	c := l.Cache
	host, err := config.GetString(l.File.Server(), "public_host", l.File.BindHostname())
	if err != nil {
		t.Fatal(err)
	}
	resource, err := config.GetString(l.File.Server(), "resource_host", host)
	if err != nil {
		t.Fatal(err)
	}
	var sree packets.Sree
	if err := packets.UnmarshalStrict([]byte(c.Dls()), &sree); err != nil {
		t.Fatal(err)
	}
	plain, err := crypto.DecryptDLS(sree.Body)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"game":"` + host + `","resource":"` + resource + `","mstv":"21900","gumilive":"` + host +
		`/","bgimage":"/wallpaper/title_logo20151028.jpg"}`
	if string(plain) != want {
		t.Errorf("dls :\n go  : %s\n c++ : %s", plain, want)
	}
}

// corpusResponse returns the body (a3vSYuq2) of the oracle's first response to a request of this
// class, in data/corpus.
func corpusResponse(t *testing.T, reqClass string) map[string]json.RawMessage {
	t.Helper()
	path := filepath.Join(cachetest.Root(), "data/corpus/session-20261105-185025.jsonl")
	f, err := os.Open(path)
	if err != nil {
		t.Skipf("corpus absent : %v", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<28)
	for sc.Scan() {
		line := sc.Bytes()
		if !strings.Contains(string(line[:min(len(line), 400)]), reqClass) {
			continue
		}
		var rec struct {
			Kind     string `json:"kind"`
			ReqClass string `json:"req_class"`
			Response struct {
				Body map[string]json.RawMessage `json:"a3vSYuq2"`
			} `json:"response"`
		}
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		if rec.Kind == "game" && strings.HasPrefix(rec.ReqClass, reqClass) {
			return rec.Response.Body
		}
	}
	t.Skipf("no %s in the corpus", reqClass)
	return nil
}

// sameJSON compares two JSON documents by their content (the corpus is rewritten by Python:
// spaces and escapes differ, not the values).
func sameJSON(t *testing.T, a, b []byte) bool {
	t.Helper()
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		t.Fatal(err)
	}
	return reflect.DeepEqual(va, vb)
}

// marshalFields returns the JSON keys of a packet written by packets.Marshal.
func marshalFields(t *testing.T, p packets.Packet) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(packets.Marshal(p), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestInitializeAgainstOracle checks that the tables of the Initialize response that the handler
// copies from the cache untouched are those the oracle served.
func TestInitializeAgainstOracle(t *testing.T) {
	c := cachetest.Load(t).Cache
	oracle := corpusResponse(t, "InitializeRequest")
	ours := marshalFields(t, c.InitializeResp())
	keys := []string{
		"Bd29Pqw0", // login campaign, window moved forward to the startup time
		"bD18x9Ti", "YDv9bJ3s", "Lh1I3dGo", "d0EkJ4TB", "1y2JDv79", "9ekQ4tZq",
		"4NG79sX1", "6kWq78zx", "Pf97SzVw", "5Y4GJeo3", "VkoZ5t3K", "hV5vWu6C",
		"Pk5F1vhx", "z5U7utsm", "JYFGe9y6", "8f0bCciN", "6CTU8m2v", "1NTG2oVZ",
		"Ked15IpH", "5nBa3CAe", "9x4zZCeN", "5C9LuNrk", "At7Gny2V", "mQC4s5ka",
		"h09mEvDR", "5M8jI4cP", "zW1i02aG", "4C1Wt8sS", "dn0NfRy1", "nUmaEC41",
		"P8V71kbw", "B8lchAPr", "36Sd0Aub", "p283g07d", "mebW7mKD",
	}
	for _, k := range keys {
		want, ok := oracle[k]
		if !ok {
			t.Errorf("%s missing from the oracle response", k)
			continue
		}
		if !sameJSON(t, ours[k], want) {
			t.Errorf("Initialize %s differs from the oracle:\n go  : %.300s\n c++ : %.300s", k, ours[k], want)
		}
	}
}

// TestUserInfoAgainstOracle does the same for UserInfo, including the client's area table
// (3SG2wX0R: hidden Vortex areas, Parade Garden, _EN banners).
func TestUserInfoAgainstOracle(t *testing.T) {
	c := cachetest.Load(t).Cache
	oracle := corpusResponse(t, "GetUserInfoRequest")
	ours := marshalFields(t, c.UserInfoResp())
	for _, k := range []string{"hE1d083b", "da3qD39b", "8UawtzHw", "Md9gG3c0", "Bm1WNDQ0", "j129kD6r", "bpD29eiQ", "3aDk1xk7"} {
		if !sameJSON(t, ours[k], oracle[k]) {
			t.Errorf("UserInfo %s differs from the oracle:\n go  : %.300s\n c++ : %.300s", k, ours[k], oracle[k])
		}
	}
	areas := struct {
		AreaMst []packets.AreaMst `json:"3SG2wX0R"`
	}{c.ClientAreaMst()}
	b, err := json.Marshal(areas)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	_ = json.Unmarshal(b, &m)
	if !sameJSON(t, m["3SG2wX0R"], oracle["3SG2wX0R"]) {
		t.Errorf("UserInfo 3SG2wX0R (ClientAreaMst) differs from the oracle")
	}
}

// TestMigrationEnv checks the fields that the cache provides to the migrations.
func TestMigrationEnv(t *testing.T) {
	c := cachetest.Load(t).Cache
	var env db.MigrationEnv
	c.FillMigrationEnv(&env)
	trades := env.AchievementTradeMst()
	evos := env.UnitEvoMst()
	if len(trades) != len(c.AchievementTradeMst()) || len(evos) != len(c.UnitEvoMst()) || len(trades) == 0 || len(evos) == 0 {
		t.Fatalf("sizes: %d trades, %d evolutions", len(trades), len(evos))
	}
	if trades[0].ID != int32(c.AchievementTradeMst()[0].ID) || trades[0].Price != int32(c.AchievementTradeMst()[0].Price) {
		t.Errorf("trade[0] = %+v", trades[0])
	}
	if evos[0].UnitID != int32(c.UnitEvoMst()[0].UnitID) || evos[0].EvoUnitID != int32(c.UnitEvoMst()[0].EvoUnitID) {
		t.Errorf("evo[0] = %+v", evos[0])
	}
}

// TestMigrationsWithCache checks that the 124 migrations pass on a fresh database with the cache
// tables (AchievementTradeMst, UnitEvoMst); the G0 fields are replaced by fixed values.
func TestMigrationsWithCache(t *testing.T) {
	c := cachetest.Load(t)
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	env := db.MigrationEnv{
		UnixNow:             func() int64 { return cachetest.OracleBoot.Unix() },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
	}
	c.Cache.FillMigrationEnv(&env)
	if err := d.Migrate(context.Background(), &env); err != nil {
		t.Fatal(err)
	}
}
