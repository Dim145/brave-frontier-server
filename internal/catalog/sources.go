package catalog

// Sources: what the catalog reads from the server. ServerSources takes the data loaded at
// startup; the tests write others by hand.

import (
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
)

// GateSource is a gate of gacha.json, its populated GachaInfoMst row (gacha_mst and the
// record's overrides) and its record (pool, visuals).
type GateSource struct {
	Info   packets.GachaInfoMst
	Record packets.GachaRecord
}

// LoginCampaign is the displayed window of the login campaign (login_campaign_mst, moved
// forward at startup to end in the future) and the written days.
type LoginCampaign struct {
	StartMs   int64 // start_date, in milliseconds
	TotalDays int32
	Days      int // calendar days (login_campaign.json)
}

// News is a visible announcement (news/posts.json).
type News struct {
	ID       int32
	Title    string
	Start    int64 // UTC, Unix seconds
	End      int64 // 0: no end
	Priority int32
}

// Live is the game functions that say what is active at a date. The server's by default
// (ServerSources); a missing function means "nothing".
type Live struct {
	FeaturedGates func(week int64) []uint32    // summon.FeaturedGates
	FeaturedEvent func(week int64) (int, bool) // events.FeaturedEventIndex
	VortexDay     func(weekday int) []int32    // Vortex dungeons on that day (Monday = 0)
	VortexAlways  func() []int32               // Vortex dungeons open every day
	SelectorWeek  func(now int64) int64        // summon.SelectorWeekIndex
	SelectorPool  func(week int64) []int32     // summon.WeeklySelectorPool
	News          func(now int64) []News       // visible announcements (reloaded live)
	Schedules     func() []forge.ScheduleRule  // windows of rules.json (reloaded live)
	Zone          func() *time.Location        // time zone of the process (Vortex day)
}

func (l *Live) fill() {
	if l.FeaturedGates == nil {
		l.FeaturedGates = func(int64) []uint32 { return nil }
	}
	if l.FeaturedEvent == nil {
		l.FeaturedEvent = func(int64) (int, bool) { return 0, false }
	}
	if l.VortexDay == nil {
		l.VortexDay = func(int) []int32 { return nil }
	}
	if l.VortexAlways == nil {
		l.VortexAlways = func() []int32 { return nil }
	}
	if l.SelectorWeek == nil {
		l.SelectorWeek = summon.SelectorWeekIndex
	}
	if l.SelectorPool == nil {
		l.SelectorPool = func(int64) []int32 { return nil }
	}
	if l.News == nil {
		l.News = func(int64) []News { return nil }
	}
	if l.Schedules == nil {
		l.Schedules = func() []forge.ScheduleRule { return nil }
	}
	if l.Zone == nil {
		l.Zone = func() *time.Location { return time.UTC }
	}
}

// Sources is the data of a snapshot.
type Sources struct {
	Now func() time.Time // build time (time.Now)

	Units        []packets.UnitMst // effective unit_mst (balance overlay applied)
	ArchiveUnits map[uint32]bool   // units of the archive (those a gift can give)
	Items        []packets.ItemMst
	Areas        []packets.AreaMst
	Dungeons     []packets.DungeonMst
	Missions     []packets.MissionMst
	VortexMiss   map[int32]bool // Vortex missions

	Gates    []GateSource
	Tiles    []packets.GachaCategory // static rail (gacha_category_mst)
	Rotation summon.RotationConfig
	// TutorialGate: the tutorial gate (summon.KTutorialGachaID; 0: none). The game removes
	// it from the rail, tile and GachaInfo row, once the tutorial is done (HideTutorialGacha).
	TutorialGate int32

	Events events.EventRotationConfig
	Tokens []packets.EventTokenInfo

	LoginCampaign LoginCampaign

	// Trades and Achievements: the Merit Shop and the achievements, for the alternate
	// artworks they give (alt_arts.go).
	Trades       []packets.AchievementTradeMst
	Achievements []packets.AchievementSubjectMst

	Live Live
}

// ServerSources returns the data the server loaded at startup.
func ServerSources() Sources {
	c := cache.Instance()
	if c == nil {
		c = cache.New()
	}
	src := Sources{
		Units:    c.UnitMst(),
		Items:    c.ItemMst(),
		Areas:    c.AreaMst(),
		Dungeons: c.DungeonMst(),
		Missions: c.MissionMst(),
		Tiles:    c.GachaListRsp().GachaCategories,
		Rotation: summon.SummonRotation(),
		Events:   events.EventRotation(),
		Tokens:   c.EventTokenMst(),
		Trades:   c.AchievementTradeMst(),

		Achievements: c.AchievementSubjectMst(),
		LoginCampaign: LoginCampaign{StartMs: int64(c.InitializeResp().LoginCampagin.StartDate),
			TotalDays: int32(c.InitializeResp().LoginCampagin.TotalDays), Days: len(events.LoginCampaignDays())},
	}
	src.TutorialGate = int32(summon.KTutorialGachaID)
	src.ArchiveUnits = map[uint32]bool{}
	// Givable: entries added by server/client_units.json included (extension X10).
	for id := range archive.UnitArchiverInstance().Givable() {
		src.ArchiveUnits[uint32(id)] = true
	}
	src.VortexMiss = map[int32]bool{}
	for _, m := range c.VortexMissions().Values() {
		src.VortexMiss[m] = true
	}
	ga := archive.GachaArchiverInstance()
	for _, info := range ga.PopulateAllPackets() {
		rec, ok := ga.Lookup(uint32(int32(info.ID)))
		if !ok {
			continue
		}
		src.Gates = append(src.Gates, GateSource{Info: info, Record: rec})
	}
	src.Live = Live{
		FeaturedGates: summon.FeaturedGates,
		FeaturedEvent: events.FeaturedEventIndex,
		VortexDay: func(day int) []int32 {
			if day < 0 || day > 6 {
				return nil
			}
			return c.VortexDayPermits(day).Dungeons.Values()
		},
		VortexAlways: func() []int32 { return c.ServerConfig().VortexAlwaysOpenDungeons.Values() },
		SelectorWeek: summon.SelectorWeekIndex,
		SelectorPool: summon.WeeklySelectorPool,
		News: func(now int64) []News {
			_, posts := gmeboot.NewsBoard(uint64(max(now, 0)))
			out := make([]News, 0, len(posts))
			for _, p := range posts {
				n := News{ID: p.ID, Title: p.Title, Start: gmeboot.ParseNewsTime(p.Start), Priority: p.Priority}
				if p.End != "" {
					n.End = gmeboot.ParseNewsTime(p.End)
				}
				out = append(out, n)
			}
			return out
		},
		Schedules: func() []forge.ScheduleRule { return forge.Rules().Schedules },
		Zone:      gme.LocalZone,
	}
	return src
}
