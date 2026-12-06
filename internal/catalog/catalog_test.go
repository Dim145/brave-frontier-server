package catalog

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
)

func strp(s string) *string { return &s }

// Monday 2026-11-09 08:00 UTC, start of a game week.
var monday = time.Date(2026, 11, 9, 8, 0, 0, 0, time.UTC)

// testSources returns a small hand-written data set.
func testSources() Sources {
	open := int64(monday.Add(-24 * time.Hour).Unix())
	closeAt := int64(monday.Add(48 * time.Hour).Unix())
	return Sources{
		Now: func() time.Time { return monday },
		Units: []packets.UnitMst{
			{ID: 10017, UnitName: "Vargas", Rarity: 5, Element: 1, Cost: 12, MaxLv: 80, MaxHp: 4000, MaxAtk: 1500, MaxDef: 1200, MaxRec: 1000},
			{ID: 10017, UnitName: "Duplicate"}, // the first row of an id wins
			{ID: 860217, UnitName: "Vargas, Fire God", Rarity: 7, Element: 1},
			{ID: 20017, UnitName: "Sélena", Rarity: 5, Element: 2},
			{ID: 50605, UnitName: "Lucius", Rarity: 6, Element: 5},
			{ID: 0, UnitName: "empty"},
		},
		ArchiveUnits: map[uint32]bool{10017: true, 860217: true},
		Items: []packets.ItemMst{{ID: 20000, Name: "Cure", Thumbnail: "item_thum_1.png", Rarity: 1},
			{ID: 22400, Name: "Fire Idol", ItemType: 2}},
		Areas:    []packets.AreaMst{{AreaID: 100, Name: "Mistral", LandID: 1}},
		Dungeons: []packets.DungeonMst{{DungeonID: 1000, Name: "Adventurer's Prairie", AreaID: 100, LandID: 1}, {DungeonID: 9000, Name: "Temple", DungeonType: 100}, {DungeonID: 9001, Name: "Temple"}},
		Missions: []packets.MissionMst{{ID: 1001, NameKey: "Leaving Home", AreaID: 100, DungeonID: 1000, LandID: 1, EnergyUse: 3},
			{ID: 9001, NameKey: "Weekly Rush", DungeonID: 9000}},
		VortexMiss: map[int32]bool{9001: true},
		Gates: []GateSource{
			{Info: packets.GachaInfoMst{ID: 16920, Name: "Uprising Summon", Gems: 5, CaptionMsg: "[<color=1:2:3>Uprising</color>] text", Button: "btn.png"},
				Record: packets.GachaRecord{ID: 16920, Banner: strp("banner_16920.png"), Pool: []packets.GachaPull{
					{UnitID: 860217, Weight: 1, Name: "Vargas, Fire God"}, {UnitID: 10017, Weight: 2, Name: "Vargas"},
					{UnitID: 10017, Weight: 1, Name: "Vargas"}, {UnitID: 20017, Weight: 0}, {UnitID: 99999, Weight: 4, Name: "Mystery"}}}},
			{Info: packets.GachaInfoMst{ID: 1000, Name: "Honor Summon", FriendPoints: 200}, Record: packets.GachaRecord{ID: 1000}},
			{Info: packets.GachaInfoMst{ID: 11300, Name: "VA4 Earth"}, Record: packets.GachaRecord{ID: 11300}},
		},
		Tiles: []packets.GachaCategory{{ID: 2, DispOrder: 2, Img: "small_banner_03Honor.png", GachaIDList: "1000"},
			{ID: 1, DispOrder: 1, Img: "top.png", GachaIDList: "16920,1000,x"}},
		Rotation: summon.RotationConfig{FirstWeek: "2026-10-26", GraceSeconds: 900, DefaultArt: "default.png",
			SlotTiles: []int32{21, 22}, AfterTile: 3, Pool: []summon.RotationEntry{{Gate: 16920, Art: "rot_16920.png"}, {Gate: 11300}}},
		Events: events.EventRotationConfig{FirstWeek: "2026-10-26", GraceSeconds: 900, Events: []events.RotationEvent{
			{Name: "Gods", Token: 48, Payouts: []events.EventPayout{{Mission: 1001, Amount: 10, Mode: "each"}}, Offers: 2},
			{Name: "Summer", Token: 50},
		}},
		Tokens:        []packets.EventTokenInfo{{TokenID: 48, Name: "God Token"}},
		LoginCampaign: LoginCampaign{StartMs: monday.Add(-10*24*time.Hour).UnixMilli() + 1234, TotalDays: 25, Days: 25},
		Live: Live{
			FeaturedGates: func(week int64) []uint32 {
				if week%2 == 0 {
					return []uint32{16920, 11300}
				}
				return []uint32{11300, 16920}
			},
			FeaturedEvent: func(week int64) (int, bool) { return int(week % 2), true },
			VortexDay: func(day int) []int32 {
				if day == 0 {
					return []int32{9000, 9001, 4242}
				}
				return nil
			},
			VortexAlways: func() []int32 { return []int32{1000} },
			SelectorPool: func(week int64) []int32 { return []int32{50605, 777} },
			News: func(now int64) []News {
				return []News{{ID: 1, Title: "Maintenance", Start: now - 60}}
			},
			Schedules: func() []forge.ScheduleRule {
				return []forge.ScheduleRule{{ID: "halloween", Open: &open, Close: &closeAt, Message: "Over.",
					Targets: forge.Targets{Dungeons: []int32{1000}}},
					{ID: "past", Close: &open}}
			},
		},
	}
}

func TestBuild(t *testing.T) {
	s := Build(testSources())
	c := s.Counts()
	if c.Units != 4 || c.Items != 2 || c.Areas != 1 || c.Dungeons != 3 || c.Missions != 2 || c.Gates != 3 || c.Tiles != 2 || c.Events != 2 {
		t.Fatalf("sizes: %+v", c)
	}
	if !s.Built().Equal(monday) {
		t.Errorf("build time %v", s.Built())
	}
	u, ok := s.Unit(10017)
	if !ok || u.Name != "Vargas" || u.Element != "fire" || u.HP != 4000 || !u.InArchive || u.Thumb() != "unit/img/unit_ills_thum_10017.png" ||
		!slices.Equal(u.Gates, []int32{16920}) {
		t.Errorf("unit: %+v", u)
	}
	if u, _ := s.Unit(20017); u.InArchive || len(u.Gates) != 0 || u.Element != "water" {
		t.Errorf("Sélena: %+v", u)
	}
	if s.UnitName(1) != "#1" || s.ItemName(22400) != "Fire Idol" || s.MissionName(1001) != "Leaving Home" || s.TokenName(50) != "#50" {
		t.Error("names")
	}
	if it, _ := s.Item(20000); it.Thumb() != "item/item_thum_1.png" {
		t.Errorf("item thumbnail %q", it.Thumb())
	}
	if it, _ := s.Item(22400); it.Thumb() != "" {
		t.Errorf("item without a thumbnail %q", it.Thumb())
	}
	m, _ := s.Mission(1001)
	if m.AreaName != "Mistral" || m.DungeonName != "Adventurer's Prairie" || m.Energy != 3 || m.Vortex {
		t.Errorf("mission: %+v", m)
	}
	if m, _ := s.Mission(9001); !m.Vortex || m.DungeonType != 100 {
		t.Errorf("Vortex mission: %+v", m)
	}
	if d, _ := s.Dungeon(1000); !slices.Equal(d.Missions, []int32{1001}) {
		t.Errorf("dungeon: %+v", d)
	}

	// Gates: legend title, images under gacha/, pool and rates.
	g, ok := s.Gate(16920)
	if !ok || g.Title != "Uprising" || g.Button != "gacha/btn.png" || g.Banner != "gacha/banner_16920.png" ||
		!g.Rotating || g.RotationArt != "gacha/rot_16920.png" || g.TotalWeight != 8 || !slices.Equal(g.Tiles, []int32{1}) {
		t.Fatalf("gate: %+v", g)
	}
	// Vargas (2+1) and the unknown one (4); the zero weight is dropped.
	if len(g.Pool) != 3 || g.Pool[0].UnitID != 860217 || g.Pool[1].UnitID != 10017 || g.Pool[1].Weight != 3 ||
		g.Pool[2].UnitID != 99999 || g.Pool[2].Rarity != 0 {
		t.Fatalf("pool: %+v", g.Pool)
	}
	sum := 0.0
	for _, p := range g.Pool {
		sum += p.Percent
	}
	if math.Abs(sum-100) > 1e-9 || math.Abs(g.Pool[1].Percent-37.5) > 1e-9 {
		t.Errorf("rates: %+v (total %.6f)", g.Pool, sum)
	}
	if len(g.ByRarity) != 3 || g.ByRarity[0].Rarity != 7 || g.ByRarity[2].Rarity != 0 || math.Abs(g.ByRarity[1].Percent-37.5) > 1e-9 {
		t.Errorf("by rarity: %+v", g.ByRarity)
	}
	if g, _ := s.Gate(1000); g.Title != "Honor Summon" || g.Rotating || len(g.Tiles) != 2 {
		t.Errorf("gate without a caption: %+v", g)
	}
	if g, _ := s.Gate(11300); g.RotationArt != "gacha/default.png" {
		t.Errorf("default image: %+v", g)
	}
	if tl := s.Tiles(); tl[0].ID != 1 || !slices.Equal(tl[0].Gates, []int32{16920, 1000}) || tl[0].Art != "gacha/top.png" {
		t.Errorf("timeline: %+v", tl)
	}
	if r := s.Rotation(); r.FirstWeek != "2026-10-26" || !slices.Equal(r.Pool, []int32{16920, 11300}) {
		t.Errorf("rotation: %+v", r)
	}
	if ev := s.Events(); ev[0].TokenName != "God Token" || ev[0].Payouts[0].MissionName != "Leaving Home" || ev[0].Offers != 2 {
		t.Errorf("events: %+v", ev)
	}
}

func TestGachaArtRefusesTraversal(t *testing.T) {
	for _, bad := range []string{"", "../x.png", "a\\b.png"} {
		if got := gachaArt(bad); got != "" {
			t.Errorf("gachaArt(%q) = %q", bad, got)
		}
	}
}

func TestWeek(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	s := Build(testSources())
	now := monday.Add(3*time.Hour + 30*time.Minute) // Monday 11:30 UTC
	w := s.Week(now)
	week := gme.GameWeekAt(now.Unix())
	if w.Number != week || w.Starts != monday.Unix() || w.Ends != monday.Add(7*24*time.Hour).Unix() ||
		w.NextDaily != monday.Add(24*time.Hour).Unix() {
		t.Fatalf("week: %+v", w)
	}
	if len(w.Featured) != 2 || len(w.Next) != 2 || w.Featured[0].ID == w.Next[0].ID {
		t.Fatalf("featured: %+v / %+v", w.Featured, w.Next)
	}
	for _, g := range append(w.Featured, w.Next...) {
		if g.ID == 16920 && (g.Art != "gacha/rot_16920.png" || g.Gems != 5 || g.Units != 3) {
			t.Errorf("featured gate: %+v", g)
		}
	}
	if w.Event == nil || w.NextEvent == nil || w.Event.Token == w.NextEvent.Token || w.Event.Ends != w.Ends {
		t.Errorf("events: %+v %+v", w.Event, w.NextEvent)
	}
	// Monday (UTC): Temple once (two dungeons with the same name), an unknown one dropped.
	if w.Vortex.Day != 0 || len(w.Vortex.Dungeons) != 1 || w.Vortex.Dungeons[0].Name != "Temple" ||
		len(w.Vortex.Always) != 1 || w.Vortex.Always[0].ID != 1000 || w.Vortex.Next != monday.Add(16*time.Hour).Unix() || w.Vortex.Zone != "UTC" {
		t.Errorf("Vortex: %+v", w.Vortex)
	}
	// Selector: Friday at midnight in the server's time zone (here UTC−8: 08:00 UTC; the C++
	// server rotates at 00:00 UTC, intended deviation E44); an unknown unit keeps its id.
	friday := time.Date(2026, 11, 13, 8, 0, 0, 0, time.UTC).Unix()
	if w.Selector.Next != friday || len(w.Selector.Units) != 2 || w.Selector.Units[0].Rarity != 6 || w.Selector.Units[1].Name != "#777" {
		t.Errorf("selector: %+v", w.Selector)
	}
	if got := s.Week(time.Unix(friday, 0)); got.Selector.Week != w.Selector.Week+1 {
		t.Errorf("the selector rotates on Friday: %d -> %d", w.Selector.Week, got.Selector.Week)
	}
	// Shifted process time zone: the Vortex day follows local midnight.
	src := testSources()
	src.Live.Zone = func() *time.Location { return time.FixedZone("UTC-12", -12*3600) }
	if w := Build(src).Week(now); w.Vortex.Day != 6 || w.Vortex.Zone != "UTC-12" || len(w.Vortex.Dungeons) != 0 {
		t.Errorf("Vortex in UTC-12: %+v", w.Vortex)
	}
	// Weeks of a calendar.
	if ws := s.Weeks(week-1, week+2); len(ws) != 4 || ws[1].Number != week || ws[0].Ends != ws[1].Starts {
		t.Errorf("Weeks: %d weeks", len(ws))
	}
	if s.Weeks(5, 4) != nil || s.Weeks(0, 10_000) != nil {
		t.Error("Weeks: bounds")
	}
}

func TestAt(t *testing.T) {
	useCppZone(t) // C++ days: 08:00 UTC
	s := Build(testSources())
	now := monday.Add(-7 * time.Hour) // Monday 01:00 UTC: game week not rotated yet
	m := s.At(now)
	// The FH cycle is the game week (intended deviation E44; the C++ rotates Monday 00:00 UTC).
	fh := monday.Add(-7 * 24 * time.Hour).Unix()
	if m.Hunter.Starts != fh || m.Hunter.Ends != fh+7*86400 {
		t.Errorf("FH cycle: %+v", m.Hunter)
	}
	if m.Starts != monday.Add(-7*24*time.Hour).Unix() {
		t.Errorf("game week: %+v", m.Week)
	}
	if m.Colosseum.ID != "202611" || m.Colosseum.Title != "November 2026" ||
		m.Colosseum.Starts != time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC).Unix() ||
		m.Colosseum.Ends != time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC).Unix() {
		t.Errorf("season: %+v", m.Colosseum)
	}
	// On the 1st at 07:59 UTC, it is still the previous season.
	if m := s.At(time.Date(2026, 12, 1, 7, 59, 0, 0, time.UTC)); m.Colosseum.ID != "202611" {
		t.Errorf("day before the switch: %s", m.Colosseum.ID)
	}
	if m := s.At(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)); m.Colosseum.ID != "202612" {
		t.Errorf("switch: %s", m.Colosseum.ID)
	}
	start := monday.Add(-10*24*time.Hour).Unix() + 1
	if m.Login == nil || m.Login.Starts != start || m.Login.Ends != start+25*86400 || m.Login.Starts > now.Unix() {
		t.Errorf("campaign: %+v", m.Login)
	}
	if later := s.At(time.Unix(start+25*86400, 0)); later.Login.Starts != start+25*86400 || later.Login.Number != 1 {
		t.Errorf("next campaign: %+v", later.Login)
	}
	if len(m.News) != 1 || m.News[0].Title != "Maintenance" {
		t.Errorf("news: %+v", m.News)
	}
	if len(m.Windows) != 2 || !m.Windows[0].Open || m.Windows[0].Next != now.Unix() || !slices.Equal(m.Windows[0].Dungeons, []int32{1000}) ||
		m.Windows[1].Open || m.Windows[1].Next != 0 {
		t.Errorf("windows: %+v", m.Windows)
	}
	// Without a campaign.
	src := testSources()
	src.LoginCampaign = LoginCampaign{}
	if m := Build(src).At(now); m.Login != nil {
		t.Errorf("no campaign: %+v", m.Login)
	}
}

// With no data at all: nothing breaks, everything is empty.
func TestEmptySources(t *testing.T) {
	s := Build(Sources{})
	w := s.Week(monday)
	if len(w.Featured) != 0 || w.Event != nil || len(w.Vortex.Dungeons) != 0 || len(w.Selector.Units) != 0 {
		t.Errorf("empty week: %+v", w)
	}
	m := s.At(monday)
	if m.Login != nil || len(m.News) != 0 || len(m.Windows) != 0 {
		t.Errorf("empty moment: %+v", m)
	}
	if len(s.SearchUnits(ParseQuery("x"), 10)) != 0 {
		t.Error("search in an empty catalog")
	}
}

func TestSearch(t *testing.T) {
	s := Build(testSources())
	ids := func(us []Unit) (out []int32) {
		for _, u := range us {
			out = append(out, u.ID)
		}
		return out
	}
	for _, c := range []struct {
		q    string
		want []int32
	}{
		{"vargas", []int32{10017, 860217}},        // exact name first, then start of the name
		{"VARG", []int32{10017, 860217}},          // case
		{"fire god", []int32{860217}},             // words at the start of words
		{"selena", []int32{20017}},                // accents
		{"10017", []int32{10017}},                 // exact id
		{"#860217", []int32{860217}},              // id, hash sign
		{"1001", []int32{10017}},                  // start of id
		{"god fire", []int32{860217}},             // free word order
		{"argas", []int32{10017, 860217}},         // in the middle of a word
		{"zzz", nil},                              // nothing
		{"   ", nil},                              // empty
		{strings.Repeat("a", 200), nil},           // query too long, truncated
		{"vargas lucius", nil},                    // all the words must be in it
		{"Lucius", []int32{50605}},                // exact name
		{"luc", []int32{50605}},                   // start
		{"v", []int32{10017, 860217}},             // one letter
		{"fire-god", []int32{860217}},             // hyphen = space
		{"vargas,", []int32{860217}},              // the comma is part of the name
		{"Vargas, Fire God", []int32{860217}},     // full name
		{"vargas, fire god", []int32{860217}},     // case
		{"860", []int32{860217}},                  // start of id
		{"0", nil},                                // id 0: none
		{"-1", nil},                               // negative
		{"99999999999999999999", nil},             // out of int64 range
		{"Vargas Vargas", []int32{10017, 860217}}, // repeated word
	} {
		got := ids(s.SearchUnits(ParseQuery(c.q), 10))
		if !slices.Equal(got, c.want) {
			t.Errorf("SearchUnits(%q) = %v, want %v", c.q, got, c.want)
		}
	}
	if got := s.SearchUnits(ParseQuery("vargas"), 1); len(got) != 1 || got[0].ID != 10017 {
		t.Errorf("limit: %+v", got)
	}
	if got := s.SearchItems(ParseQuery("idol"), 10); len(got) != 1 || got[0].ID != 22400 {
		t.Errorf("items: %+v", got)
	}
	// Missions: by their name, then by the name of their dungeon or area.
	if got := s.SearchMissions(ParseQuery("prairie"), 10); len(got) != 1 || got[0].ID != 1001 {
		t.Errorf("missions by dungeon: %+v", got)
	}
	if got := s.SearchMissions(ParseQuery("leaving"), 10); len(got) != 1 || got[0].ID != 1001 {
		t.Errorf("missions by name: %+v", got)
	}
	if got := s.SearchGates(ParseQuery("upris"), 10); len(got) != 1 || got[0].ID != 16920 {
		t.Errorf("gates by title: %+v", got)
	}
	if got := s.SearchGates(ParseQuery("uprising summon"), 10); len(got) != 1 || got[0].ID != 16920 {
		t.Errorf("gates by name: %+v", got)
	}
	if Fold("  Élan_du-Cœur  ") != "elan du cœur" {
		t.Errorf("Fold = %q", Fold("  Élan_du-Cœur  "))
	}
}

func TestCurrentRefreshSet(t *testing.T) {
	calls := 0
	SetSources(func() Sources { calls++; return testSources() })
	t.Cleanup(func() { SetSources(nil); Set(nil) })
	Set(nil)
	a := Current()
	if b := Current(); a != b || calls != 1 {
		t.Fatalf("Current builds once: %d calls", calls)
	}
	r := Refresh(nil)
	if r == a || Current() != r || calls != 2 {
		t.Errorf("Refresh replaces the snapshot: %d calls", calls)
	}
	own := Build(Sources{})
	Set(own)
	if Current() != own {
		t.Error("Set")
	}
}
