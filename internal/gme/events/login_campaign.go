package events

// Port of gme/common/LoginCampaign.hpp and LoginCampaign.cpp: the home screen's login
// calendar, which pays a prize for each distinct day the player logs in. The client's
// slot is only an animation: the server decides when a day turns, pays the prize
// (Presents box) and tells the client which slot to light and whether to play the
// animation (first_for_the_day, true only once per day).

import (
	"context"
	"slices"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// LoginCampaignPrizeRow is struct LoginCampaignPrizeRow, a prize as written in
// archive/login_campaign.json.
type LoginCampaignPrizeRow struct {
	Kind  string // kind
	Name  string // name
	ID    int32  // id
	Count int32  // count
}

// LoginCampaignDayRow is struct LoginCampaignDayRow, a slot of the calendar.
type LoginCampaignDayRow struct {
	Day     int32                   // day
	Rewards []LoginCampaignPrizeRow // rewards
}

// LoginCampaignState is struct LoginCampaignState, where the player stands and whether
// this call moved them forward.
type LoginCampaignState struct {
	CurrentDay     int32
	TotalDays      int32
	FirstForTheDay bool
}

// KLoginCampaignID is kLoginCampaignId, the campaign the MST declares
// (login_campaign_mst.json, id 1).
const KLoginCampaignID int32 = 1

var gDays []LoginCampaignDayRow

// What the calendar does after its last cell (Go extension X26). The image's calendar,
// and an override written as a plain array of days, stop there.
const (
	RepeatStop    = "stop"    // the grid stays lit and nothing more is paid
	RepeatLoop    = "loop"    // the next login day after the last cell pays day 1 again
	RepeatWeekly  = "weekly"  // the first login of a new game week starts again at day 1
	RepeatMonthly = "monthly" // the first login of a new month starts again at day 1
)

// LoginCampaignRepeats lists the repeat modes, the default first.
var LoginCampaignRepeats = []string{RepeatStop, RepeatLoop, RepeatWeekly, RepeatMonthly}

var gRepeat = RepeatStop

func (d *LoginCampaignDayRow) read(r *forge.GlzReader) {
	r.Object([]forge.GlzField{
		{Key: "day", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&d.Day) }},
		{Key: "rewards", Required: true, Read: func(r *forge.GlzReader) {
			readVector(r, &d.Rewards, func() LoginCampaignPrizeRow { return LoginCampaignPrizeRow{} },
				(*LoginCampaignPrizeRow).read)
		}},
	})
}

func (p *LoginCampaignPrizeRow) read(r *forge.GlzReader) {
	r.Object([]forge.GlzField{
		{Key: "kind", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.Kind) }},
		{Key: "name", Required: true, Read: func(r *forge.GlzReader) { r.String(&p.Name) }},
		{Key: "id", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&p.ID) }},
		{Key: "count", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&p.Count) }},
	})
}

func readCalendar(r *forge.GlzReader, days *[]LoginCampaignDayRow) {
	readVector(r, days, func() LoginCampaignDayRow { return LoginCampaignDayRow{} }, (*LoginCampaignDayRow).read)
}

// forgeCalendarProblem runs the checks of the forge's calendar: what the loader and
// grantLoginCampaignDay would skip with a warning (unknown kind, quantity below 1, day
// with no slot) rejects the whole file.
func forgeCalendarProblem(days []LoginCampaignDayRow) (string, bool) {
	if len(days) == 0 {
		return "The calendar has no days.", true
	}
	kinds := map[string]bool{"gem": true, "zel": true, "karma": true, "honor": true, "unit": true,
		"item": true, "ticket": true, "selector": true, "token": true}
	c := theCache()
	units, items, selectors := map[int32]bool{}, map[int32]bool{}, map[int32]bool{}
	for _, u := range c.UnitMst() {
		units[int32(u.ID)] = true
	}
	for _, i := range c.ItemMst() {
		items[int32(i.ID)] = true
	}
	for _, s := range c.UnitSelectorGacha() {
		selectors[int32(s.SelectorID)] = true
	}
	seen := map[int32]bool{}
	for _, d := range days {
		day := "Day " + itoa(d.Day)
		if d.Day < 1 {
			return day + ": days are numbered from 1.", true
		}
		if seen[d.Day] {
			return day + " is listed twice.", true
		}
		seen[d.Day] = true
		if len(d.Rewards) == 0 {
			return day + " has no rewards.", true
		}
		for _, r := range d.Rewards {
			if !kinds[r.Kind] {
				return day + " has a reward of kind \"" + r.Kind +
					"\"; the kinds are gem, zel, karma, honor, unit, item, ticket, selector and token.", true
			}
			if r.Count < 1 {
				return day + "'s " + r.Kind + " reward must count at least 1.", true
			}
			if r.Kind == "unit" && !units[r.ID] {
				return day + "'s unit " + itoa(r.ID) + " is not in the game.", true
			}
			if r.Kind == "item" && !items[r.ID] {
				return day + "'s item " + itoa(r.ID) + " is not in the game.", true
			}
			if r.Kind == "selector" && !selectors[r.ID] {
				return day + "'s selector ticket " + itoa(r.ID) + " is not in the game.", true
			}
			if r.Kind == "token" && !IsKnownEventToken(itoa(r.ID)) {
				return day + "'s event token " + itoa(r.ID) + " is not in the game.", true
			}
		}
	}
	for day := int32(1); day <= int32(len(days)); day++ {
		if !seen[day] {
			return "Days must run 1, 2, 3, ... with no gap: day " + itoa(day) + " is missing.", true
		}
	}
	return "", false
}

// sortDays is std::sort by day (not stable, like libstdc++).
func sortDays(days []LoginCampaignDayRow) {
	util.Sort(days, func(a, b LoginCampaignDayRow) bool { return a.Day < b.Day })
}

// readForgeCalendar reads the override: the image's form (an array of days) or, extension
// X26, {"format": 1, "repeat": "<mode>", "days": [...]}. err: the text does not read;
// problem: it reads but would be rejected.
func readForgeCalendar(b []byte) (days []LoginCampaignDayRow, repeat string, problem string, err error) {
	repeat = RepeatStop
	r := forge.NewGlzReader(b, kStrictOpts)
	if !startsWithObject(b) {
		err = r.Read(func(r *forge.GlzReader) { readCalendar(r, &days) })
		return days, repeat, "", err
	}
	var format int32
	err = r.Read(func(r *forge.GlzReader) {
		r.Object([]forge.GlzField{
			{Key: "format", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&format) }},
			{Key: "repeat", Required: true, Read: func(r *forge.GlzReader) { r.String(&repeat) }},
			{Key: "days", Required: true, Read: func(r *forge.GlzReader) { readCalendar(r, &days) }},
		})
	})
	switch {
	case err != nil:
	case format != 1:
		problem = "\"format\" must be 1."
	case !slices.Contains(LoginCampaignRepeats, repeat):
		problem = "\"repeat\" is \"" + repeat + "\"; it is stop, loop, weekly or monthly."
	}
	return days, repeat, problem, err
}

// startsWithObject: the first character after any white space is "{".
func startsWithObject(b []byte) bool {
	for _, c := range b {
		switch c {
		case ' ', '\t', '\n', '\r':
			continue
		}
		return c == '{'
	}
	return false
}

// loadForgeCalendar loads <balance_root>/server/archive/login_campaign.json, the
// override that replaces the whole file; false, with the reason in forgeStatus.php,
// when there is none or it does not pass.
func loadForgeCalendar() bool {
	overlay, ok := forge.ReadFileOverlay("login_campaign.json")
	if !ok {
		return false
	}
	days, repeat, why := checkForgeCalendar(overlay.Bytes)
	forge.RecordFileOverlay("login_campaign.json", overlay.Sha256, why == "", why)
	if why != "" {
		return false
	}
	sortDays(days)
	gDays, gRepeat = days, repeat
	logInfo("LoginCampaign: " + itoa(len(gDays)) + " calendar day(s) loaded (overlay, after the last day: " + repeat + ")")
	return true
}

// LoadLoginCampaignArchive is loadLoginCampaignArchive(archiveRoot), the calendar
// (forge override, otherwise archive/login_campaign.json). A read error is logged: the
// calendar stays empty and pays nothing.
func LoadLoginCampaignArchive(archiveRoot string) {
	gDays, gRepeat = nil, RepeatStop
	if loadForgeCalendar() {
		return
	}
	if archiveRoot == "" {
		logWarn("LoginCampaign: archive_root is empty, calendar not loaded")
		return
	}

	path := util.JoinRoot(archiveRoot, "login_campaign.json")
	data, err := util.LoadJSONBytes(path)
	if err == nil {
		var days []LoginCampaignDayRow
		r := forge.NewGlzReader(data, kReadJSONOpts)
		if rerr := r.Read(func(r *forge.GlzReader) { readCalendar(r, &days) }); rerr != nil {
			err = &util.LoadError{Path: path, Err: rerr}
		} else {
			gDays = days
		}
	}
	if err != nil {
		// LoadJson is STRICT on unknown keys: an annotation key prevents
		// loading, and the calendar then pays nothing.
		gDays = nil
		logError("LoginCampaign: failed to load login_campaign.json: " + err.Error())
		return
	}

	sortDays(gDays)
	logInfo("LoginCampaign: " + itoa(len(gDays)) + " calendar day(s) loaded")
}

// LoginCampaignDays is loginCampaignDays(), the written calendar, empty before the
// archive is loaded.
func LoginCampaignDays() []LoginCampaignDayRow { return gDays }

// LoginCampaignRepeat is what the calendar in service does after its last cell (X26).
func LoginCampaignRepeat() string { return gRepeat }

// checkForgeCalendar returns the override's calendar, or why it is rejected.
func checkForgeCalendar(b []byte) ([]LoginCampaignDayRow, string, string) {
	days, repeat, problem, err := readForgeCalendar(b)
	if err != nil {
		return nil, RepeatStop, "The file does not read: " + forge.PlainReadError(err, b)
	}
	if problem != "" {
		return nil, RepeatStop, problem
	}
	if problem, bad := forgeCalendarProblem(days); bad {
		return nil, RepeatStop, problem
	}
	return days, repeat, ""
}

// calendarPeriod is the game week (weekly) or the month (monthly) of a day key
// ("YYYY-MM-DD", gme.GiftToday); false if the key does not read.
func calendarPeriod(repeat, key string) (int64, bool) {
	t, err := time.Parse("2006-01-02", key)
	if err != nil {
		return 0, false
	}
	if repeat == RepeatWeekly {
		// Weeks open on Monday; day 4 since the epoch is Monday 1970-01-05.
		return gme.FloorDiv(t.Unix()/gme.KSecondsPerDay-4, 7), true
	}
	return int64(t.Year())*12 + int64(t.Month()) - 1, true
}

// startsAgain says whether this new login day starts the calendar again at day 1
// (extension X26): loop, after the last cell; weekly and monthly, on the first login
// of a new period, wherever the player stands.
func startsAgain(currentDay, finalCell int32, lastDay, today string) bool {
	switch gRepeat {
	case RepeatLoop:
		return currentDay >= finalCell
	case RepeatWeekly, RepeatMonthly:
		if lastDay == "" || currentDay == 0 {
			return false
		}
		before, ok1 := calendarPeriod(gRepeat, lastDay)
		now, ok2 := calendarPeriod(gRepeat, today)
		return ok1 && ok2 && before != now
	}
	return false
}

// grantLoginCampaignDay pays a day's prizes, all through the PRESENTS BOX, except
// Honor (the box cannot carry it), credited directly like the Honor of MissionEnd
// reinforcements.
func grantLoginCampaignDay(ctx context.Context, database db.Database, identity gme.UserIdentity, row *LoginCampaignDayRow) error {
	for _, prize := range row.Rewards {
		if prize.Count <= 0 {
			continue
		}

		if prize.Kind == "honor" {
			// Capped at KMaxHonorPoints like the other Honor credits (review 127,
			// 3-7), without lowering a balance already above it.
			if _, err := database.Exec(ctx,
				"UPDATE user_info SET friend_points = MAX(friend_points, MIN(friend_points + $1, $2)) WHERE id = $3;",
				prize.Count, gme.KMaxHonorPoints, identity.UserID); err != nil {
				return err
			}
			continue
		}

		// present_type, following the dispatch of Present.cpp. An unknown kind is
		// skipped loudly rather than paid as a slot the box cannot pay.
		var presentType int32
		var targetID string
		switch prize.Kind {
		case "gem":
			presentType = 8
		case "zel":
			presentType = 3
		case "karma":
			presentType = 11
		case "unit":
			presentType, targetID = 6, itoa(prize.ID)
		case "item":
			presentType, targetID = 4, itoa(prize.ID)
		case "ticket":
			presentType = 8000
		case "token":
			// An event token (8004, target = the token id, e.g. 61 the Burst
			// Token): Present.cpp pays it into user_event_tokens.
			presentType, targetID = 8004, itoa(prize.ID)
		case "selector":
			// The target of an 8005 is the id of the SELECTOR, not a unit.
			presentType, targetID = 8005, itoa(prize.ID)
		default:
			logWarn("LoginCampaign: day " + itoa(row.Day) + " has unknown kind '" + prize.Kind + "'; skipped")
			continue
		}

		// A unit present carries ONE unit and is repeated: the box pays target_cnt
		// copies of a currency but a single unit per slot.
		if presentType == 6 {
			for i := int32(0); i < prize.Count; i++ {
				if err := gme.AddUserPresent(ctx, database, identity, presentType, targetID, 1, 0,
					"Login Bonus Day "+itoa(row.Day), 0); err != nil {
					return err
				}
			}
		} else {
			note := "Login Bonus Day " + itoa(row.Day)
			if presentType == 8005 {
				note = "This ticket can be used to select from a weekly refreshing" +
					" (Friday at 0:00 Server Time) list of 10 heroes"
			}
			if err := gme.AddUserPresent(ctx, database, identity, presentType, targetID, prize.Count, 0, note, 0); err != nil {
				return err
			}
		}
	}

	logInfo("LoginCampaign: granted day " + itoa(row.Day) + " to " + identity.UserID +
		" (" + itoa(len(row.Rewards)) + " prize(s))")
	return nil
}

// AdvanceLoginCampaign is advanceLoginCampaign(database, identity): moves the calendar
// forward if it is a new day (giftToday: 08:00 UTC) and pays that day's prizes.
// Idempotent within the day: later calls return the same slot, FirstForTheDay false,
// paying nothing; a day recorded later than today is held the same way, never rewound.
// THE CALENDAR STOPS AT THE LAST SLOT, unless the override says it starts again (X26).
func AdvanceLoginCampaign(ctx context.Context, database db.Database, identity gme.UserIdentity) (LoginCampaignState, error) {
	var state LoginCampaignState
	state.TotalDays = int32(len(gDays))

	if len(gDays) == 0 {
		return state, nil
	}

	today := gme.GiftToday()

	rows, err := database.Exec(ctx,
		"SELECT current_day, last_day FROM user_login_campaign WHERE user_id = $1;",
		identity.UserID)
	if err != nil {
		return state, err
	}

	var currentDay int32
	var lastDay string
	if !rows.Empty() {
		currentDay = rows.At(0).Int32("current_day")
		lastDay = rows.At(0).String("last_day")
	}

	finalCell := gDays[len(gDays)-1].Day

	// FORWARD ONLY: the keys sort like dates, and a day recorded LATER than
	// today is held as today.
	if lastDay != "" && today < lastDay {
		logWarn("LoginCampaign: " + identity.UserID + " is stored on " + lastDay +
			", ahead of today's " + today + "; holding the calendar")
	}

	if lastDay != "" && today <= lastDay {
		// Already counted today: same slot, nothing paid.
		state.CurrentDay = currentDay
		state.FirstForTheDay = false
		return state, nil
	}

	restart := startsAgain(currentDay, finalCell, lastDay, today)

	if currentDay >= finalCell && !restart {
		// The run is over: the grid stays lit, nothing more is paid, and the
		// day is still recorded so this point is reached only once.
		if _, err := database.Exec(ctx,
			"INSERT INTO user_login_campaign (user_id, current_day, last_day) VALUES ($1, $2, $3)"+
				" ON CONFLICT(user_id) DO UPDATE SET last_day = excluded.last_day"+
				" WHERE user_login_campaign.last_day < excluded.last_day;",
			identity.UserID, currentDay, today); err != nil {
			return state, err
		}
		state.CurrentDay = currentDay
		state.FirstForTheDay = false
		return state, nil
	}

	nextDay := currentDay + 1
	if restart {
		nextDay = 1
		logInfo("LoginCampaign: " + identity.UserID + " starts the calendar again at day 1 (" + gRepeat + ")")
	}

	// Write BEFORE paying, and only on the row read: only the call that really
	// moved the calendar forward pays.
	moved, err := database.Exec(ctx,
		"INSERT INTO user_login_campaign (user_id, current_day, last_day) VALUES ($1, $2, $3)"+
			" ON CONFLICT(user_id) DO UPDATE SET current_day = excluded.current_day,"+
			" last_day = excluded.last_day"+
			" WHERE user_login_campaign.last_day < excluded.last_day"+
			" AND user_login_campaign.current_day = $4;",
		identity.UserID, nextDay, today, currentDay)
	if err != nil {
		return state, err
	}
	if moved.AffectedRows() == 0 {
		stored, err := database.Exec(ctx,
			"SELECT current_day FROM user_login_campaign WHERE user_id = $1;", identity.UserID)
		if err != nil {
			return state, err
		}
		state.CurrentDay = currentDay
		if !stored.Empty() {
			state.CurrentDay = stored.At(0).Int32("current_day")
		}
		state.FirstForTheDay = false
		return state, nil
	}

	cell := -1
	for i := range gDays {
		if gDays[i].Day == nextDay {
			cell = i
			break
		}
	}
	if cell >= 0 {
		if err := grantLoginCampaignDay(ctx, database, identity, &gDays[cell]); err != nil {
			return state, err
		}
	} else {
		logWarn("LoginCampaign: no authored cell for day " + itoa(nextDay))
	}

	state.CurrentDay = nextDay
	state.FirstForTheDay = true
	return state, nil
}

// LoginCampaignInfo is loginCampaignInfo(state), the 3da6bd0a block (a singleton on
// both sides).
func LoginCampaignInfo(state LoginCampaignState) packets.UserLoginCampaignInfo {
	return packets.UserLoginCampaignInfo{
		ID:             packets.I32Str(KLoginCampaignID),
		CurrentDay:     packets.I32Int(state.CurrentDay),
		TotalDays:      packets.I32Str(state.TotalDays),
		FirstForTheDay: packets.BoolInt(state.FirstForTheDay),
	}
}
