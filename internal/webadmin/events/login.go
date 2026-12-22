package events

// The login calendar: the days and their prizes (login_campaign.json, whole file:
// continuous days from 1 to n, known prizes), the campaign object (login_campaign_mst:
// displayed window, banner) and the day icons (login_campaign_reward_mst).

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// maxLoginDays: beyond it, the form becomes unreasonable (the server has no bound).
const maxLoginDays = 60

type prizeRow struct {
	Index   int // position in the form (all rows combined)
	Kind    string
	ID      int32
	Count   int32
	Name    string
	Target  catalog.Target
	NeedsID bool
	// Src and Icon are its picture; Label, its kind in the reader's language.
	Src, Icon, Label string
}

type dayView struct {
	Day    int32
	Prizes []prizeRow
	bad    bool // a form error concerns this day or one of its prizes
}

// weekView is seven days of the calendar, in a fold (<details>) of the list of every day.
type weekView struct {
	From, To int32 // first and last day
	Prizes   int
	Days     []dayView
}

type calendarView struct {
	Tabs        []tab
	CanWrite    bool
	Files       []fileView
	Pending     bool
	FromOverlay bool
	Problem     string
	Days        []dayView
	// Grid is the calendar as the players see it, with the day OpenDay open in the composer
	// (login_grid.go). Unfold: every day in a list instead, by week (Weeks).
	Grid    []gridDay
	Weeks   []weekView
	OpenDay int32
	Unfold  bool
	// Families are the kinds one can add; Tokens, those of the event tokens.
	Families    []prizeFamily
	Tokens      []tokenOption
	Review      *reviewView
	RepeatLabel i18n.Msg
	Extended    bool // a week has just been added
	CanExtend   bool
	InService   int
	// Repeat: the cycle of the draft (extension X26); ServedCycle: the one in service.
	Repeat      string
	ServedCycle i18n.Msg
	Window      *catalog.Cycle
	Base        string
	Dirty       bool
	Report      *overlay.Report
	Errors      errList
}

// defaultPrizeName returns the name written when the field is empty (the unit's, item's or
// token's, otherwise the kind's, in the words of the image's file).
func (m *module) defaultPrizeName(p overlay.LoginPrize) string {
	switch p.Kind {
	case "gem":
		return "Gem"
	case "zel":
		return "Zel"
	case "karma":
		return "Karma"
	case "honor":
		return "Honor Points"
	case "ticket":
		return "Summon Ticket"
	case "selector":
		return "Selector Ticket"
	}
	return m.catalog().LoginPrizeTarget(p.Kind, p.ID).Name.String()
}

// parseCalendar returns the calendar the form carries: "days" days, each prize placed in
// its day (pd).
func parseCalendar(r *http.Request) []overlay.LoginDay {
	n, _ := strconv.Atoi(r.PostFormValue("days"))
	n = max(0, min(n, maxLoginDays))
	days := make([]overlay.LoginDay, n)
	for i := range days {
		days[i].Day = int32(i + 1)
	}
	col := func(name string, i int) string {
		if v := r.PostForm[name]; i < len(v) {
			return strings.TrimSpace(v[i])
		}
		return ""
	}
	for i := range r.PostForm["pd"] {
		d, err := strconv.Atoi(col("pd", i))
		if err != nil || d < 1 || d > n {
			continue
		}
		id, _ := atoi32(col("pi", i))
		count, _ := atoi32(col("pc", i))
		days[d-1].Rewards = append(days[d-1].Rewards, overlay.LoginPrize{Kind: col("pk", i), Name: col("pn", i), ID: id, Count: count})
	}
	return days
}

// checkCalendar runs the loader's checks, in the language of the request: at least one prize
// per day, known kind, quantity of at least 1, unit, item or token present; an item known to
// the client (E41 fix).
func (m *module) checkCalendar(c *webadmin.Ctx, days []overlay.LoginDay) errList {
	var errs errList
	cat := m.catalog()
	if len(days) == 0 {
		errs.add("day-add", c.T("The calendar has at least one day."))
	}
	row := 0
	for _, d := range days {
		if len(d.Rewards) == 0 {
			errs.add("day-"+strconv.Itoa(int(d.Day)), c.T("Day %d has no prize.", d.Day))
		}
		for _, p := range d.Rewards {
			id := strconv.Itoa(row)
			row++
			if catalog.LoginKindLabel(p.Kind).IsZero() {
				errs.add("pk-"+id, c.T("Day %d: the kind \"%s\" does not exist.", d.Day, p.Kind))
				continue
			}
			if p.Count < 1 {
				errs.add("pc-"+id, c.T("Day %d: the quantity is at least 1.", d.Day))
			}
			if t := cat.LoginPrizeTarget(p.Kind, p.ID); !t.Known && p.ID == 0 {
				errs.add("pi-"+id, c.T("Day %d: choose what to give.", d.Day))
			} else if !t.Known {
				errs.add("pi-"+id, c.T("Day %d: %s %d is not in the game.", d.Day, strings.ToLower(c.Text(catalog.LoginKindLabel(p.Kind))), p.ID))
			} else if p.Kind == "item" {
				// E41 fix: an item the client does not know crashes their game.
				if err := admincore.CheckItemKnownToClient(int64(p.ID)); err != nil {
					errs.add("pi-"+id, c.T("Day %d: %s.", d.Day, c.Text(admincore.AsError(err).Msg)))
				}
			}
		}
	}
	return errs
}

func (m *module) calendarPage(r *http.Request, c *webadmin.Ctx, st overlay.LoginCalendarState, days []overlay.LoginDay, v calendarView) calendarView {
	v.Tabs, v.CanWrite = tabs(sectionLogin, "/login-calendar"), c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	v.Files, v.Pending = m.fileStates(r, overlay.PathLoginCampaign)
	v.FromOverlay, v.Problem, v.Base = st.FromOverlay, c.Text(st.Problem), st.SHA
	v.InService = len(events.LoginCampaignDays())
	v.ServedCycle = overlay.RepeatLabel(events.LoginCampaignRepeat())
	if v.Repeat == "" {
		v.Repeat = st.Repeat
	}
	cat := m.catalog()
	v.Window = cat.At(m.now()).Login
	row := 0
	for _, d := range days {
		dv := dayView{Day: d.Day}
		for _, p := range d.Rewards {
			pr := prizeRow{Index: row, Kind: p.Kind, ID: p.ID, Count: p.Count, Name: p.Name, Target: cat.LoginPrizeTarget(p.Kind, p.ID)}
			pr.Src, pr.Icon = m.prizeArt(p, pr.Target)
			pr.Label = c.Text(catalog.LoginKindLabel(p.Kind))
			for _, k := range catalog.LoginKinds {
				if k.Kind == p.Kind {
					pr.NeedsID = k.NeedsID
				}
			}
			id := strconv.Itoa(row)
			dv.bad = dv.bad || v.Errors.For("pk-"+id) != "" || v.Errors.For("pc-"+id) != "" || v.Errors.For("pi-"+id) != ""
			dv.Prizes = append(dv.Prizes, pr)
			row++
		}
		dv.bad = dv.bad || v.Errors.For("day-"+strconv.Itoa(int(d.Day))) != ""
		v.Days = append(v.Days, dv)
	}
	for i := 0; v.Unfold && i < len(v.Days); i += weekDays {
		wk := weekView{Days: v.Days[i:min(i+weekDays, len(v.Days))]}
		wk.From, wk.To = wk.Days[0].Day, wk.Days[len(wk.Days)-1].Day
		for _, d := range wk.Days {
			wk.Prizes += len(d.Prizes)
		}
		v.Weeks = append(v.Weeks, wk)
	}
	m.gridOf(r, c, &v, days)
	v.Dirty = v.Repeat != st.Repeat ||
		!slices.EqualFunc(days, st.Days, func(a, b overlay.LoginDay) bool { return a.Day == b.Day && slices.Equal(a.Rewards, b.Rewards) })
	return v
}

func (m *module) calendar(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	st, err := m.s.LoginCalendar()
	if err != nil {
		m.fail(w, r, c, sectionLogin, err)
		return
	}
	v := calendarView{Unfold: r.URL.Query().Get("expand") != ""}
	v.OpenDay, _ = atoi32(r.URL.Query().Get("day"))
	m.renderCalendar(w, r, c, http.StatusOK, m.calendarPage(r, c, st, st.Days, v), "")
}

// calendarBack returns the calendar after a write, folds kept unfolded if they were.
func calendarBack(code string, unfold bool) string {
	if unfold {
		return "/login-calendar?done=" + code + "&expand=1"
	}
	return "/login-calendar?done=" + code
}

func (m *module) renderCalendar(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v calendarView, problem string) {
	p := m.page(r, c, sectionLogin, c.T("Login calendar"))
	p.Lead = c.T("One gift for each day a player logs in, at their own pace.")
	p.Problem = problem
	line, mood := v.guide(c)
	webadmin.Guide(p, line, mood)
	p.Data = v
	m.render(w, r, status, "calendar", p)
}

func (m *module) saveCalendar(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c, sectionLogin) {
		return
	}
	st, err := m.s.LoginCalendar()
	if err != nil {
		m.fail(w, r, c, sectionLogin, err)
		return
	}
	if r.PostFormValue("base") != st.SHA {
		m.renderCalendar(w, r, c, http.StatusConflict, m.calendarPage(r, c, st, st.Days, calendarView{}), staleMsg(c))
		return
	}
	days := parseCalendar(r)
	op := r.PostFormValue("op")
	verb, arg, _ := strings.Cut(op, ":")
	n, convErr := strconv.Atoi(arg)
	if convErr != nil {
		n = -1
	}
	// "expand" and "collapse" redraw the draft as a list or as a grid without losing any of it;
	// the day an action touches is the one open.
	v := calendarView{Unfold: r.PostFormValue("expand") != "", Repeat: r.PostFormValue("repeat")}
	v.OpenDay, _ = atoi32(r.PostFormValue("open"))
	moved := true
	switch verb {
	case "expand":
		v.Unfold = true
	case "collapse":
		v.Unfold = false
	case "day": // n: the day to open
		v.OpenDay = int32(n)
	case "add": // arg: the kind, for the open day
		open, _ := strconv.Atoi(r.PostFormValue("open"))
		if open >= 1 && open <= len(days) && !catalog.LoginKindLabel(arg).IsZero() {
			days[open-1].Rewards = append(days[open-1].Rewards, overlay.LoginPrize{Kind: arg, Count: 1})
			v.OpenDay = int32(open)
		}
	case "extend": // one more week, like the last one
		if last := days[max(0, len(days)-weekDays):]; len(days)+len(last) <= maxLoginDays && len(last) > 0 {
			v.OpenDay, v.Extended = int32(len(days)+1), true
			for _, d := range slices.Clone(last) {
				days = append(days, overlay.LoginDay{Day: int32(len(days) + 1), Rewards: slices.Clone(d.Rewards)})
			}
		} else {
			v.Errors.add("day-add", c.T("The form stops at %d days; beyond that, use expert mode.", maxLoginDays))
		}
	case "batch-add": // n: the day
		if n >= 1 && n <= len(days) {
			days[n-1].Rewards = append(days[n-1].Rewards, overlay.LoginPrize{Kind: "gem", Name: "Gem", Count: 1})
			v.OpenDay = int32(n)
		}
	case "batch-remove": // n: the place of the prize in the form
		row := 0
		for i := range days {
			for j := range days[i].Rewards {
				if row == n {
					days[i].Rewards = slices.Delete(days[i].Rewards, j, j+1)
					v.OpenDay = days[i].Day
					row = -1 << 30
					break
				}
				row++
			}
		}
	case "day-add":
		if len(days) < maxLoginDays {
			days = append(days, overlay.LoginDay{Day: int32(len(days) + 1), Rewards: []overlay.LoginPrize{{Kind: "gem", Name: "Gem", Count: 1}}})
		} else {
			v.Errors.add("day-add", c.T("The form stops at %d days; beyond that, use expert mode.", maxLoginDays))
		}
		v.OpenDay = int32(len(days))
	case "day-remove":
		if len(days) > 1 {
			days = days[:len(days)-1]
		}
		v.OpenDay = int32(len(days))
	case "image":
		rep, problem, code, err := m.commit(r, c, true, tr.N("login calendar: back to the image"),
			[]overlay.Change{{Path: overlay.PathLoginCampaign, Delete: true, BaseSHA: st.SHA}})
		if err != nil {
			m.fail(w, r, c, sectionLogin, err)
			return
		}
		if code != "" {
			if code == "saved" {
				code = "image"
			}
			http.Redirect(w, r, calendarBack(code, v.Unfold), http.StatusSeeOther)
			return
		}
		v.Report = rep
		m.renderCalendar(w, r, c, http.StatusConflict, m.calendarPage(r, c, st, days, v), problem)
		return
	default:
		moved = false
	}
	if moved {
		m.renderCalendar(w, r, c, statusOf(v.Errors), m.calendarPage(r, c, st, days, v), "")
		return
	}
	for i := range days {
		for j, p := range days[i].Rewards {
			if p.Name == "" {
				days[i].Rewards[j].Name = m.defaultPrizeName(p)
			}
		}
	}
	v.Errors = m.checkCalendar(c, days)
	if v.Repeat == "" {
		v.Repeat = st.Repeat
	}
	if !slices.Contains(events.LoginCampaignRepeats, v.Repeat) {
		v.Errors.add("repeat", c.T("Choose a calendar cycle."))
		v.Repeat = st.Repeat
	}
	if len(v.Errors) > 0 {
		m.renderCalendar(w, r, c, http.StatusUnprocessableEntity, m.calendarPage(r, c, st, days, v), "")
		return
	}
	change, err := m.s.LoginCalendarChange(days, v.Repeat, st.SHA)
	if err != nil {
		m.fail(w, r, c, sectionLogin, err)
		return
	}
	rep, problem, code, err := m.commit(r, c, op == "save", tr.M("login calendar: %d day(s)", len(days)), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, sectionLogin, err)
		return
	}
	if code != "" {
		http.Redirect(w, r, calendarBack(code, v.Unfold), http.StatusSeeOther)
		return
	}
	v.Report = rep
	status := http.StatusOK
	if problem != "" {
		status = http.StatusConflict
	}
	m.renderCalendar(w, r, c, status, m.calendarPage(r, c, st, days, v), problem)
}

// ---- Displayed window, banner, icons ---------------------------------------------------

type iconRow struct {
	Day   int32
	Image string
	Src   string // its picture; "": not in the game
}

type campaignView struct {
	Tabs       []tab
	CanWrite   bool
	Files      []fileView
	Pending    bool
	Problem    string
	Start      string // YYYY-MM-DDTHH:MM, server time zone
	StartUnix  int64
	TotalDays  string
	Image      string
	ImageThumb string
	Ends       int64 // end of the written window (start + total_days days)
	Icons      []iconRow
	Days       int // days of the written calendar
	BaseMst    string
	BaseIcons  string
	Overridden bool
	Report     *overlay.Report
	Errors     errList
}

const startLayout = "2006-01-02T15:04"

// contentImage reports whether the image "/logincampaign/x.png" exists in the content.
func (m *module) contentImage(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.HasSuffix(path, "/") && m.has(strings.TrimPrefix(path, "/"))
}

func (m *module) campaignPage(r *http.Request, c *webadmin.Ctx, v campaignView, w overlay.LoginWindow, icons []overlay.LoginIcon) campaignView {
	v.Tabs, v.CanWrite = tabs(sectionLogin, "/login-calendar/campaign"), c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	v.Files, v.Pending = m.fileStates(r, overlay.PathLoginMst, overlay.PathLoginIcons)
	if v.Start == "" {
		v.Start = web.InZone(w.Start).Format(startLayout)
	}
	if v.TotalDays == "" {
		v.TotalDays = strconv.Itoa(int(w.TotalDays))
	}
	v.StartUnix, v.Image, v.Ends = w.Start, w.Image, w.Start+int64(w.TotalDays)*86400
	if m.cfg.HasContent != nil && m.contentImage(w.Image) {
		v.ImageThumb = strings.TrimPrefix(w.Image, "/")
	}
	for _, ic := range icons {
		row := iconRow{Day: ic.Day, Image: ic.Image}
		if m.cfg.HasContent != nil && m.contentImage(ic.Image) {
			row.Src = "/content" + ic.Image
		}
		v.Icons = append(v.Icons, row)
	}
	return v
}

// campaignState returns the window, the icons per day of the written calendar (one line per
// day, empty if the icon is missing), and the fingerprints.
func (m *module) campaignState() (overlay.LoginWindowState, []overlay.LoginIcon, overlay.LoginIconsState, int, error) {
	ws, err := m.s.LoginWindow()
	if err != nil {
		return ws, nil, overlay.LoginIconsState{}, 0, err
	}
	is, err := m.s.LoginIcons(ws.Campaign)
	if err != nil {
		return ws, nil, is, 0, err
	}
	cal, err := m.s.LoginCalendar()
	if err != nil {
		return ws, nil, is, 0, err
	}
	byDay := map[int32]string{}
	for _, ic := range is.Icons {
		byDay[ic.Day] = ic.Image
	}
	icons := make([]overlay.LoginIcon, 0, len(cal.Days))
	for d := 1; d <= len(cal.Days); d++ {
		icons = append(icons, overlay.LoginIcon{Day: int32(d), Image: byDay[int32(d)]})
	}
	return ws, icons, is, len(cal.Days), nil
}

func (m *module) campaign(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	ws, icons, is, days, err := m.campaignState()
	if err != nil {
		m.fail(w, r, c, sectionLogin, err)
		return
	}
	v := campaignView{BaseMst: ws.SHA, BaseIcons: is.SHA, Days: days, Overridden: ws.Overridden || is.SHA != "",
		Problem: firstNonEmpty(c.Text(ws.Problem), c.Text(is.Problem))}
	m.renderCampaign(w, r, c, http.StatusOK, m.campaignPage(r, c, v, ws.Window, icons), "")
}

func (m *module) renderCampaign(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v campaignView, problem string) {
	p := m.page(r, c, sectionLogin, c.T("Campaign window and icons"), webCrumb(c.T("Window and icons")))
	p.Lead = c.T("What the game shows around the calendar: its countdown, its banner and the picture of each day.")
	missing := 0
	for _, ic := range v.Icons {
		if ic.Src == "" {
			missing++
		}
	}
	switch {
	case len(v.Errors) > 0:
		webadmin.Guide(p, c.T("One thing at a time: the first line to fix is just below."), web.MoodWorried)
	case v.ImageThumb == "" && m.cfg.HasContent != nil:
		webadmin.Guide(p, c.T("The banner is not among the files of the game: players may see an empty one. Choose another."), web.MoodWorried)
	case missing > 0 && m.cfg.HasContent != nil:
		webadmin.Guide(p, tr.Plural(c.Lang, missing, "%d day has no picture yet.", "%d days have no picture yet.", missing), web.MoodWorried)
	default:
		webadmin.Guide(p, c.T("Every day has its picture. The gifts themselves are chosen in the calendar."), web.MoodHappy)
	}
	p.Problem = problem
	p.Data = v
	m.render(w, r, status, "campaign", p)
}

func (m *module) saveCampaign(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c, sectionLogin) {
		return
	}
	ws, icons, is, days, err := m.campaignState()
	if err != nil {
		m.fail(w, r, c, sectionLogin, err)
		return
	}
	v := campaignView{BaseMst: ws.SHA, BaseIcons: is.SHA, Days: days, Overridden: ws.Overridden || is.SHA != "",
		Problem: firstNonEmpty(c.Text(ws.Problem), c.Text(is.Problem))}
	if r.PostFormValue("base_mst") != ws.SHA || r.PostFormValue("base_icons") != is.SHA {
		m.renderCampaign(w, r, c, http.StatusConflict, m.campaignPage(r, c, v, ws.Window, icons), staleMsg(c))
		return
	}
	op := r.PostFormValue("op")
	win := ws.Window
	var changes []overlay.Change
	summary := tr.N("login campaign: window and icons")
	if op == "image" {
		changes = []overlay.Change{{Path: overlay.PathLoginMst, Delete: true, BaseSHA: ws.SHA}, {Path: overlay.PathLoginIcons, Delete: true, BaseSHA: is.SHA}}
		summary = tr.N("login campaign: back to the image")
	} else {
		v.Start, v.TotalDays = strings.TrimSpace(r.PostFormValue("start")), strings.TrimSpace(r.PostFormValue("total_days"))
		win.Image = strings.TrimSpace(r.PostFormValue("image"))
		if t, err := time.ParseInLocation(startLayout, v.Start, gme.LocalZone()); err == nil && t.Unix() > 0 {
			win.Start = t.Unix()
		} else {
			v.Errors.add("start", c.T("The start of the window is a date and a time, in server time."))
		}
		if n, ok := atoi32(v.TotalDays); ok && n >= 1 && n <= 3650 {
			win.TotalDays = n
		} else {
			v.Errors.add("total_days", c.T("The length of the window is 1 to 3,650 days."))
		}
		if !m.contentImage(win.Image) {
			v.Errors.add("image", c.T("The banner is a file of the content, for example /logincampaign/BraveBurst2026_login_banner.png."))
		}
		given := r.PostForm["icon"]
		for i := range icons {
			if i < len(given) {
				icons[i].Image = strings.TrimSpace(given[i])
			}
			if !m.contentImage(icons[i].Image) {
				v.Errors.add("icon-"+strconv.Itoa(int(icons[i].Day)), c.T("Day %d: the icon is a file of the content, for example /logincampaign/Feb2022_login_icon_day%d.png.", icons[i].Day, icons[i].Day))
			}
		}
		if len(v.Errors) > 0 {
			m.renderCampaign(w, r, c, http.StatusUnprocessableEntity, m.campaignPage(r, c, v, win, icons), "")
			return
		}
		ch1, err1 := m.s.LoginWindowChange(win, ws.SHA)
		ch2, err2 := m.s.LoginIconsChange(ws.Campaign, icons, is.SHA)
		if err := firstErr(err1, err2); err != nil {
			m.fail(w, r, c, sectionLogin, err)
			return
		}
		changes = []overlay.Change{ch1, ch2}
	}
	rep, problem, code, err := m.commit(r, c, op == "save" || op == "image", summary, changes)
	if err != nil {
		m.fail(w, r, c, sectionLogin, err)
		return
	}
	if code != "" {
		if op == "image" && code == "saved" {
			code = "image"
		}
		http.Redirect(w, r, "/login-calendar/campaign?done="+code, http.StatusSeeOther)
		return
	}
	v.Report = rep
	status := http.StatusOK
	if problem != "" {
		status = http.StatusConflict
	}
	m.renderCampaign(w, r, c, status, m.campaignPage(r, c, v, win, icons), problem)
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
