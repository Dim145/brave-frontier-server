package events

// Port of gme/common/EventRotation.hpp and EventRotation.cpp: the event featured each
// game week (Monday 08:00 UTC, GameWeek): only the event of the week pays its token and
// opens its Bazaar. No stored state: the event is a pure function of the week number,
// the pool of archive/event_rotation.json in a fixed order, each week taking the next one.
//
// Payouts (PayFeaturedEventTokens, MissionEnd won): "each" on every run, "daily" on the
// first run of the game day, "run" on the first of each featured week; the last two are
// recorded in user_exchange_purchases under the shop "event-claim". Bazaar purchases are
// counted under "event@<week>".

import (
	"context"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/util"
)

// EventPayout is struct EventPayout, a payout: finishing Mission pays Amount of the token.
type EventPayout struct {
	Mission uint32 // mission
	Amount  int32  // amount
	// Mode is the mode, "each", "daily" or "run".
	Mode string
}

// rotationEvent is struct RotationEvent, an event of the pool.
type rotationEvent struct {
	name    string
	token   int32
	payouts []EventPayout
	// offers: token_id may be omitted, it is always the event's token.
	offers []ExchangeOffer
}

// eventRotationFile is struct EventRotationFile (archive/event_rotation.json).
type eventRotationFile struct {
	about string
	// firstWeek is "YYYY-MM-DD", a Monday: the week starting that day at 08:00 UTC
	// features pool[0].
	firstWeek string
	// graceSeconds is how long after Monday 08:00 the event of the past week still pays
	// and sells.
	graceSeconds int64
	// pool: THE ORDER IS THE CALENDAR.
	pool []rotationEvent
}

type payoutEntry struct {
	index  int
	payout EventPayout
}

var (
	gRotation     eventRotationFile
	gFirstWeek    int64
	gOffers       []ExchangeOffer
	gPayouts      = map[uint32]payoutEntry{} // mission -> the event and its payout
	gEventOfToken = map[int32]int{}
	gTokenDungeon = map[int32]string{}
	// gFromForge: the forge's event_rotation.json is in service (gForgeSha for a later
	// fallback).
	gFromForge bool
	gForgeSha  string
)

func (f *eventRotationFile) read(r *forge.GlzReader) {
	r.Object([]forge.GlzField{
		{Key: "about", Required: true, Read: func(r *forge.GlzReader) { r.String(&f.about) }},
		{Key: "first_week", Required: true, Read: func(r *forge.GlzReader) { r.String(&f.firstWeek) }},
		{Key: "grace_seconds", Required: true, Read: func(r *forge.GlzReader) { r.Int64(&f.graceSeconds) }},
		{Key: "pool", Required: true, Read: func(r *forge.GlzReader) {
			readVector(r, &f.pool, func() rotationEvent { return rotationEvent{} }, (*rotationEvent).read)
		}},
	})
}

func (e *rotationEvent) read(r *forge.GlzReader) {
	r.Object([]forge.GlzField{
		{Key: "name", Required: true, Read: func(r *forge.GlzReader) { r.String(&e.name) }},
		{Key: "token", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&e.token) }},
		{Key: "payouts", Required: true, Read: func(r *forge.GlzReader) {
			readVector(r, &e.payouts, func() EventPayout { return EventPayout{} }, (*EventPayout).read)
		}},
		{Key: "offers", Required: true, Read: func(r *forge.GlzReader) {
			readVector(r, &e.offers, NewExchangeOffer, readExchangeOffer)
		}},
	})
}

func (p *EventPayout) read(r *forge.GlzReader) {
	r.Object([]forge.GlzField{
		{Key: "mission", Required: true, Read: func(r *forge.GlzReader) { r.Uint32(&p.Mission) }},
		{Key: "amount", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&p.Amount) }},
		{Key: "mode", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.Mode) }},
	})
}

// featuredIndex is featuredIndex(week), the index of the pool featured in a week;
// false before first_week or with no rotation loaded.
func featuredIndex(week int64) (int, bool) {
	if len(gRotation.pool) == 0 || week < gFirstWeek {
		return 0, false
	}
	return int((week - gFirstWeek) % int64(len(gRotation.pool))), true
}

// isFeatured is featuredIndex(week) == index (an empty optional equals nothing).
func isFeatured(week int64, index int) bool {
	i, ok := featuredIndex(week)
	return ok && i == index
}

// failRotation is fail(why), the std::runtime_error of a data error.
func failRotation(why string) error {
	return runtimeError("event_rotation.json: " + why)
}

func resetRotation() {
	gRotation = eventRotationFile{}
	gFirstWeek = 0
	gOffers = nil
	gPayouts = map[uint32]payoutEntry{}
	gEventOfToken = map[int32]int{}
	gTokenDungeon = map[int32]string{}
}

// loadBaseRotation loads the image's file, as before the forge: a read error means no
// featured event, a data error stops startup (error returned).
func loadBaseRotation(archiveRoot string) error {
	resetRotation()
	file, err := loadRotationFile(archiveRoot)
	if err != nil {
		logError("EventRotation: failed to load event_rotation.json, no featured event: " + exceptionWhat(err))
		return nil
	}
	gRotation = file
	return indexRotation()
}

// loadRotationFile is LoadJson<EventRotationFile>(archiveRoot, "event_rotation.json").
func loadRotationFile(archiveRoot string) (eventRotationFile, error) {
	path := util.JoinRoot(archiveRoot, "event_rotation.json")
	data, err := util.LoadJSONBytes(path)
	if err != nil {
		return eventRotationFile{}, err
	}
	var file eventRotationFile
	r := forge.NewGlzReader(data, kReadJSONOpts)
	if err := r.Read(file.read); err != nil {
		return eventRotationFile{}, &util.LoadError{Path: path, Err: err}
	}
	return file, nil
}

// exceptionWhat is the e.what() of a returned error.
func exceptionWhat(err error) string {
	if ex, ok := err.(*util.Exception); ok {
		return ex.What
	}
	return err.Error()
}

// loadForgeRotation loads the forge's override when it passes every check on which the
// base would throw; false (reported) otherwise.
func loadForgeRotation() bool {
	gFromForge = false
	overlay, ok := forge.ReadFileOverlay("event_rotation.json")
	if !ok {
		return false
	}
	gForgeSha = overlay.Sha256
	why := ""
	var file eventRotationFile
	if missing, has := forge.MissingTopKey(overlay.Bytes, []string{"first_week", "grace_seconds", "pool"}); has {
		why = missing
	} else if err := forge.NewGlzReader(overlay.Bytes, kReadJSONOpts).Read(file.read); err != nil {
		why = "The file does not read: " + forge.PlainReadError(err, overlay.Bytes)
	} else {
		resetRotation()
		gRotation = file
		if err := indexRotation(); err != nil {
			why = exceptionWhat(err)
		}
	}
	forge.RecordFileOverlay("event_rotation.json", overlay.Sha256, why == "", why)
	if why != "" {
		resetRotation()
		return false
	}
	gFromForge = true
	return true
}

// LoadEventRotation is loadEventRotation(archiveRoot), archive/event_rotation.json (or
// its forge override). Reads the mission -> dungeon index of the cache. To be called
// before LoadExchangeArchive, which merges and checks the pool's offers. A returned error
// stops startup, like the C++ exception.
func LoadEventRotation(archiveRoot string) error {
	if loadForgeRotation() {
		return nil
	}
	return loadBaseRotation(archiveRoot)
}

// EventRotationFromForge is eventRotationFromForge(), the forge's override is the
// rotation in service.
func EventRotationFromForge() bool { return gFromForge }

// FallBackToBaseEventRotation is fallBackToBaseEventRotation(archiveRoot, why): the
// forge's rotation was accepted on its own but its Bazaar offers fail the catalogue
// checks: say so and load the image's file.
func FallBackToBaseEventRotation(archiveRoot, why string) error {
	forge.RecordFileOverlay("event_rotation.json", gForgeSha, false, why)
	gFromForge = false
	return loadBaseRotation(archiveRoot)
}

// indexRotation checks gRotation and builds its indexes; a data error is returned
// (fail).
func indexRotation() error {
	firstWeek, ok := gme.GameWeekOfDate(gRotation.firstWeek)
	if !ok {
		return failRotation("first_week \"" + gRotation.firstWeek + "\" is not a YYYY-MM-DD Monday")
	}
	gFirstWeek = firstWeek

	dungeonOf := map[int32]int32{}
	for dungeon, missions := range theCache().MissionsByDungeon().All() {
		for _, mission := range missions {
			if _, seen := dungeonOf[mission]; !seen {
				dungeonOf[mission] = dungeon
			}
		}
	}

	// Each check below is a data error that would otherwise give a token the client
	// cannot name, a payout nobody can obtain or a mission that pays two currencies.
	for index := range gRotation.pool {
		event := &gRotation.pool[index]
		token := itoa(event.token)
		if !IsKnownEventToken(token) {
			return failRotation("token " + token + " is not in event_token_mst")
		}
		if _, dup := gEventOfToken[event.token]; dup {
			return failRotation("token " + token + " belongs to two events")
		}
		gEventOfToken[event.token] = index

		var dungeons util.SortedSet[int32]
		for _, payout := range event.payouts {
			mission := itoa(payout.Mission)
			if payout.Amount <= 0 || (payout.Mode != "each" && payout.Mode != "daily" && payout.Mode != "run") {
				return failRotation("mission " + mission + " needs a positive amount and mode each, daily or run")
			}
			dungeon, ok := dungeonOf[int32(payout.Mission)]
			if !ok {
				return failRotation("mission " + mission + " is not in mission_mst")
			}
			if _, dup := gPayouts[payout.Mission]; dup {
				return failRotation("mission " + mission + " pays twice")
			}
			gPayouts[payout.Mission] = payoutEntry{index, payout}
			dungeons.Insert(dungeon)
		}

		var list strings.Builder
		for _, dungeon := range dungeons.Values() {
			if list.Len() > 0 {
				list.WriteByte(',')
			}
			list.WriteString(itoa(dungeon))
		}
		gTokenDungeon[event.token] = list.String()

		for _, offer := range event.offers {
			offer.TokenID = event.token
			gOffers = append(gOffers, offer)
		}
	}

	logInfo("EventRotation: " + itoa(len(gRotation.pool)) + " event(s), " +
		itoa(len(gPayouts)) + " paying mission(s), " + itoa(len(gOffers)) +
		" Bazaar offer(s), first week " + gRotation.firstWeek)
	return nil
}

// RotationOffers is rotationOffers(), every Bazaar offer of every event of the pool,
// for LoadExchangeArchive.
func RotationOffers() []ExchangeOffer { return gOffers }

// IsRotatingToken is isRotatingToken(tokenId), a token of an event of the pool (shown
// and sold only during its weeks).
func IsRotatingToken(tokenID int32) bool {
	_, ok := gEventOfToken[tokenID]
	return ok
}

// IsDailyPayoutMission is isDailyPayoutMission(missionId), a mission with a "daily"
// payout of an event of the pool (Daily Tan, Training Grounds…).
func IsDailyPayoutMission(missionID uint32) bool {
	it, ok := gPayouts[missionID]
	return ok && it.payout.Mode == "daily"
}

// FeaturedRunWeek is featuredRunWeek(tokenId, now), the game week whose featured event
// owns the token: this week, or the previous one if the week turned less than the grace
// delay ago. False for a token that is not featured, or outside the pool.
func FeaturedRunWeek(tokenID int32, now int64) (int64, bool) {
	event, ok := gEventOfToken[tokenID]
	if !ok {
		return 0, false
	}
	week := gme.GameWeekAt(now)
	if isFeatured(week, event) {
		return week, true
	}
	if now-gme.GameWeekStart(week) < gRotation.graceSeconds && isFeatured(week-1, event) {
		return week - 1, true
	}
	return 0, false
}

// FeaturedSecondsLeft is featuredSecondsLeft(tokenId, now), the seconds until the end
// of the token's featured week, 0 if it is not featured.
func FeaturedSecondsLeft(tokenID int32, now int64) int64 {
	event, ok := gEventOfToken[tokenID]
	week := gme.GameWeekAt(now)
	if !ok || !isFeatured(week, event) {
		return 0
	}
	return gme.GameWeekStart(week+1) - now
}

// RotationTokenDungeons is rotationTokenDungeons(tokenId), the dungeons that pay the
// token, as a "," list for EventTokenInfo.dungeon_ids.
func RotationTokenDungeons(tokenID int32) string { return gTokenDungeon[tokenID] }

// EventShopFor is eventShopFor(tokenId, now), the shop of a token's Bazaar purchase
// register: "event" outside the pool, "event@<week>" for a featured token, false for a
// pool token that is not featured (Bazaar closed).
func EventShopFor(tokenID int32, now int64) (string, bool) {
	if !IsRotatingToken(tokenID) {
		return "event", true
	}
	run, ok := FeaturedRunWeek(tokenID, now)
	if !ok {
		return "", false
	}
	return "event@" + itoa(run), true
}

// PayFeaturedEventTokens is payFeaturedEventTokens(database, identity, missionId, now):
// pays the featured event's token for a won mission. True if a token was paid (the
// caller then sends back the balances).
func PayFeaturedEventTokens(ctx context.Context, database db.Database, identity gme.UserIdentity, missionID uint32, now int64) (bool, error) {
	it, ok := gPayouts[missionID]
	if !ok {
		return false, nil
	}
	token := gRotation.pool[it.index].token
	run, ok := FeaturedRunWeek(token, now)
	if !ok {
		return false, nil
	}

	if it.payout.Mode != "each" {
		// One row per game day or per featured week: the primary key makes a
		// second run in the same period insert nothing.
		period := "@w" + itoa(run)
		if it.payout.Mode == "daily" {
			period = "@d" + itoa(gme.GameDayAt(now))
		}
		claimed, err := database.Exec(ctx,
			"INSERT INTO user_exchange_purchases(user_id,shop,offer_id,count) VALUES($1,'event-claim',$2,1)"+
				" ON CONFLICT(user_id,shop,offer_id) DO NOTHING RETURNING count;",
			identity.UserID, itoa(missionID)+period)
		if err != nil {
			return false, err
		}
		if claimed.Empty() {
			return false, nil
		}
	}

	if err := GrantEventToken(ctx, database, identity, itoa(token), it.payout.Amount); err != nil {
		return false, err
	}
	return true, nil
}

// ---------------------------------------------------------------------------
// Typed views (Go extension, batch W2): what eventRotation.php shows, as structures, for
// the web interface catalogue, and the loaded rotation, read-only. The page text is drawn
// from them word for word (JSON), byte for byte as before (event_rotation_ref_test.go): no
// response changes.

// ScheduledEvent is a featured event.
type ScheduledEvent struct {
	Name  string
	Token int32 // event_token_mst
	At    int64 // end of the displayed week (next Monday 08:00 UTC)
}

// EventSchedule is the events of a game week and the Vortex, those of
// eventRotation.php.
type EventSchedule struct {
	Week      int64
	Starts    int64           // Monday 08:00 UTC
	Ends      int64           // next Monday 08:00 UTC
	Event     *ScheduledEvent // nil: none (before first_week, or with no rotation)
	NextEvent *ScheduledEvent
	EveryDay  []string    // Vortex dungeons open every day (names)
	Vortex    [7][]string // Vortex dungeons per day, Monday first (names)
	Today     int         // the Vortex day served now, 0 = Monday (LOCAL midnight)
	NextDay   int64       // the next local midnight
}

// EventScheduleAt returns the events of now's game week, the Vortex and its day.
func EventScheduleAt(now int64) EventSchedule {
	week := gme.GameWeekAt(now)
	v := EventSchedule{Week: week, Starts: gme.GameWeekStart(week), Ends: gme.GameWeekStart(week + 1)}
	scheduleEvent := func(index int) *ScheduledEvent {
		event := &gRotation.pool[index]
		return &ScheduledEvent{Name: event.name, Token: event.token, At: v.Ends}
	}
	if index, ok := featuredIndex(week); ok {
		v.Event = scheduleEvent(index)
	}
	if index, ok := featuredIndex(week + 1); ok {
		v.NextEvent = scheduleEvent(index)
	}

	c := theCache()
	names := map[int32]string{}
	for _, dungeon := range c.DungeonMst() {
		if _, seen := names[int32(dungeon.DungeonID)]; !seen {
			names[int32(dungeon.DungeonID)] = dungeon.Name
		}
	}
	named := func(ids []int32) []string {
		list := []string{}
		for _, id := range ids {
			name, ok := names[id]
			if !ok {
				continue
			}
			dup := false
			for _, n := range list {
				if n == name {
					dup = true
					break
				}
			}
			if !dup {
				list = append(list, name)
			}
		}
		return list
	}
	v.EveryDay = named(c.ServerConfig().VortexAlwaysOpenDungeons.Values())
	for day := 0; day < 7; day++ {
		v.Vortex[day] = named(c.VortexDayPermits(day).Dungeons.Values())
	}

	// The day of the week that PermitPlace serves: the server's local day, Monday
	// first.
	local := time.Unix(now, 0).In(gme.LocalZone())
	v.Today = (int(local.Weekday()) + 6) % 7
	// Intended deviation E44: the server's next midnight, daylight saving time included; the
	// C++ adds 86,400 s to the day's midnight (one hour off on a clock-change day).
	v.NextDay = gme.NextGameDayStart(now)
	return v
}

// JSON returns the text of eventRotation.php.
func (v EventSchedule) JSON() string {
	var b strings.Builder
	b.WriteString(`{"week":` + strconv.FormatInt(v.Week, 10))
	b.WriteString(`,"starts":` + strconv.FormatInt(v.Starts, 10))
	b.WriteString(`,"ends":` + strconv.FormatInt(v.Ends, 10))
	scheduleEvent := func(key string, event *ScheduledEvent) {
		b.WriteString(`,"` + key + `":{"name":` + glazeString(event.Name) +
			`,"token":` + itoa(event.Token) + `,"at":` + strconv.FormatInt(event.At, 10) + `}`)
	}
	if v.Event != nil {
		scheduleEvent("event", v.Event)
	}
	if v.NextEvent != nil {
		scheduleEvent("next_event", v.NextEvent)
	}
	writeList := func(list []string) {
		b.WriteByte('[')
		for i, name := range list {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(glazeString(name))
		}
		b.WriteByte(']')
	}
	b.WriteString(`,"every_day":`)
	writeList(v.EveryDay)
	b.WriteString(`,"vortex":[`)
	for day := 0; day < 7; day++ {
		if day > 0 {
			b.WriteByte(',')
		}
		writeList(v.Vortex[day])
	}
	b.WriteByte(']')
	b.WriteString(`,"today":` + strconv.Itoa(v.Today))
	b.WriteString(`,"next_day":` + strconv.FormatInt(v.NextDay, 10) + `}`)
	return b.String()
}

// EventScheduleJSON is eventScheduleJson(now), the events of the week for the weekly
// message of the Discord bot (/bf/gme/eventRotation.php):
//
//	{"week","starts","ends","event":{"name","token","at"},"next_event":{...},
//	 "every_day":[names],"vortex":[[Monday]..[Sunday]],"today","next_day"}
//
// The Vortex day turns at the server's LOCAL midnight (PermitPlace); today is 0 for
// Monday.
func EventScheduleJSON(now int64) string { return EventScheduleAt(now).JSON() }

// RotationEvent is an event of the pool, read-only.
type RotationEvent struct {
	Name    string
	Token   int32
	Payouts []EventPayout
	Offers  int // offers of its Bazaar
}

// EventRotationConfig is the event rotation in service (event_rotation.json or its
// override), read-only, for the catalogue and the calendar.
type EventRotationConfig struct {
	FirstWeek    string // first_week, "YYYY-MM-DD", a Monday
	FirstWeekNum int64  // its game week
	GraceSeconds int64
	FromForge    bool            // the forge's override is in service
	Events       []RotationEvent // THE ORDER IS THE CALENDAR
}

// EventRotation returns a copy of the rotation in service; empty with no rotation.
func EventRotation() EventRotationConfig {
	if len(gRotation.pool) == 0 {
		return EventRotationConfig{}
	}
	cfg := EventRotationConfig{FirstWeek: gRotation.firstWeek, FirstWeekNum: gFirstWeek,
		GraceSeconds: gRotation.graceSeconds, FromForge: gFromForge, Events: make([]RotationEvent, 0, len(gRotation.pool))}
	for _, event := range gRotation.pool {
		cfg.Events = append(cfg.Events, RotationEvent{Name: event.name, Token: event.token,
			Payouts: append([]EventPayout(nil), event.payouts...), Offers: len(event.offers)})
	}
	return cfg
}

// FeaturedEventIndex returns the index (in EventRotation().Events) of the event featured
// in a game week; false before first_week or with no rotation.
func FeaturedEventIndex(week int64) (int, bool) { return featuredIndex(week) }
