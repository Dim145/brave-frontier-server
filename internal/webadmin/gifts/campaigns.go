package gifts

// Gift campaigns: list, draft (gifts, target, start time, preview of the targeted players),
// detail page (progress, summary) and actions. Writes go through admincore (short
// transaction, game lock, audit); the sending itself is done by the scheduler, which the
// module wakes up.

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/gme"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// The form rows: 6 currencies, 2 units, 2 items, 2 other gifts with an id
// (admincore.MaxCampaignRewards in all).
const (
	unitRows  = 2
	itemRows  = 2
	otherRows = 2
)

// amountKinds are the gifts without an id, one field each.
var amountKinds = []string{"gems", "zel", "karma", "summon_ticket", "summoner_sp", "guild_tokens"}

// otherKinds are the gifts with an id that have no picker.
var otherKinds = []string{"dungeon_key", "medal", "summon_ticket_v2", "event_token", "selector_ticket", "summoner_arm"}

const localLayout = "2006-01-02T15:04" // datetime-local, entered in server time

// ---- List ----------------------------------------------------------------------------------

type campaignRow struct {
	admincore.Campaign
	Rewards string
	Target  string
	Pill    string
	When    int64 // the date that counts for the state
}

type listView struct {
	Tabs      []tab
	Rows      []campaignRow
	Models    []model
	CanWrite  bool
	Scheduler bool // the scheduler is running (scheduled campaigns possible)
}

func statePill(c admincore.Campaign) string {
	switch c.State {
	case admincore.CampaignScheduled:
		return "scheduled"
	case admincore.CampaignRunning:
		return "pending"
	case admincore.CampaignDone:
		return "ok"
	case admincore.CampaignFailed:
		return "err"
	case admincore.CampaignCancelled:
		return "off"
	}
	return "draft"
}

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	camps, err := m.core.ListCampaigns(r.Context(), 200)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := listView{Tabs: tabs(section), Models: models, CanWrite: c.Account.Can(adminauth.PermContentWrite), Scheduler: m.cfg.Kick != nil}
	for _, camp := range camps {
		row := campaignRow{Campaign: camp, Rewards: strings.Join(m.rewardLabels(c, camp.Rewards), ", "),
			Target: strings.Join(targetLines(c, camp.Target), c.T("; ##list")), Pill: statePill(camp), When: camp.CreatedAt}
		switch {
		case camp.FinishedAt > 0:
			row.When = camp.FinishedAt
		case camp.StartedAt > 0:
			row.When = camp.StartedAt
		case camp.State == admincore.CampaignScheduled:
			row.When = camp.ScheduledAt
		}
		v.Rows = append(v.Rows, row)
	}
	p := m.page(r, c, c.T("Gifts and bonuses"))
	p.Data = v
	m.render(w, r, http.StatusOK, "campaigns", p)
}

// upperFirst returns s with its first letter in upper case.
func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// rewardLabels returns labels such as "50 gems", "unit Vargas (10011) ×1"…, in the language
// of the request.
func (m *module) rewardLabels(c *webadmin.Ctx, rewards []admincore.CampaignReward) []string {
	out := make([]string, 0, len(rewards))
	for _, rw := range rewards {
		kind, ok := admincore.FindGiftKind(rw.Type)
		label := rw.Type
		if ok {
			label = c.Text(kind.Label)
		}
		if rw.ID == "" {
			out = append(out, web.Number(c.Lang, rw.Count)+" "+label)
			continue
		}
		name := ""
		switch rw.Type {
		case "unit":
			name = m.nameOf("unit", rw.ID)
		case "item", "material", "sphere":
			name = m.nameOf("item", rw.ID)
		}
		if name != "" {
			name += " "
		}
		out = append(out, label+" "+name+"("+rw.ID+") ×"+web.Number(c.Lang, rw.Count))
	}
	return out
}

// targetLines describes the target in sentences, in the language of the request.
func targetLines(c *webadmin.Ctx, t admincore.CampaignTarget) []string {
	var out []string
	if t.All {
		out = append(out, c.T("all players"))
	} else {
		if n := len(t.IDs); n > 0 {
			out = append(out, c.T("%d listed player(s)", n))
		}
		switch {
		case t.MinLevel > 0 && t.MaxLevel > 0:
			out = append(out, c.T("level %d to %d", t.MinLevel, t.MaxLevel))
		case t.MinLevel > 0:
			out = append(out, c.T("level %d at least", t.MinLevel))
		case t.MaxLevel > 0:
			out = append(out, c.T("level %d at most", t.MaxLevel))
		}
		if t.ActiveDays > 0 {
			out = append(out, c.T("active in the %d day(s) before the start", t.ActiveDays))
		}
		if t.RegisteredAfter > 0 {
			out = append(out, c.T("registered after %s", zoneText(c.Lang, t.RegisteredAfter)))
		}
		if t.RegisteredBefore > 0 {
			out = append(out, c.T("registered before %s", zoneText(c.Lang, t.RegisteredBefore)))
		}
		if t.WithAccount {
			out = append(out, c.T("with a username account"))
		}
	}
	if t.Sandbox {
		out = append(out, c.T("Sandbox mode included"))
	} else {
		out = append(out, c.T("Sandbox mode excluded"))
	}
	return out
}

// zoneText formats a date and time in lang followed by the abbreviation of the server time
// zone ("11/11/2026 09:00 CET" in French).
func zoneText(lang string, unix int64) string {
	abbr, _ := gme.ZoneAbbrev(unix)
	return web.PlainDateTime(lang, unix) + " " + abbr
}

// ---- Draft ---------------------------------------------------------------------------------

type amountField struct {
	Name, Label, Value, Hint string
	Max                      int64
}

type rewardRow struct {
	N     int
	Type  string
	ID    string
	Count string
}

// Rank is the row's rank, starting at 1.
func (r rewardRow) Rank() int { return r.N + 1 }

type formView struct {
	Tabs        []tab
	ID          int64 // 0: new draft
	Action      string
	Title       string
	Description string
	Amounts     []amountField
	Units       []rewardRow
	Items       []rewardRow
	Others      []rewardRow
	OtherKinds  []admincore.GiftKind
	All         bool
	IDs         string
	MinLevel    string
	MaxLevel    string
	ActiveDays  string
	RegAfter    string
	RegBefore   string
	WithAccount bool
	Sandbox     bool
	ScheduledAt string
	Repeat      string         // extension X28
	Repeats     []repeatOption // the choices of the Repeat field
	Now         int64
	Errors      errList
	Preview     *admincore.CampaignPreview
	Model       *model
	DefaultText string
	// Open folds: a filled row or an error does not stay hidden.
	UnitsOpen, ItemsOpen, OthersOpen, FiltersOpen bool
}

func show(n int64) string {
	if n == 0 {
		return ""
	}
	return itoa(n)
}

func localTime(unix int64) string {
	if unix == 0 {
		return ""
	}
	return web.InZone(unix).Format(localLayout)
}

// formOf is the form for an input.
func (m *module) formOf(c *webadmin.Ctx, in admincore.CampaignInput) formView {
	v := formView{Title: in.Title, Description: in.Description, All: in.Target.All, IDs: strings.Join(in.Target.IDs, "\n"),
		MinLevel: show(in.Target.MinLevel), MaxLevel: show(in.Target.MaxLevel), ActiveDays: show(in.Target.ActiveDays),
		RegAfter: localTime(in.Target.RegisteredAfter), RegBefore: localTime(in.Target.RegisteredBefore),
		WithAccount: in.Target.WithAccount, Sandbox: in.Target.Sandbox, ScheduledAt: localTime(in.ScheduledAt),
		Repeat: in.Repeat, Now: m.now().Unix(), DefaultText: admincore.DefaultGiftText}
	for _, r := range admincore.CampaignRepeats {
		v.Repeats = append(v.Repeats, repeatOption{Value: r, Label: c.Text(admincore.CampaignRepeatLabel(r))})
	}
	if v.Description == admincore.DefaultGiftText {
		v.Description = ""
	}
	amounts := map[string]int64{}
	for i := 0; i < unitRows; i++ {
		v.Units = append(v.Units, rewardRow{N: i})
	}
	for i := 0; i < itemRows; i++ {
		v.Items = append(v.Items, rewardRow{N: i})
	}
	for i := 0; i < otherRows; i++ {
		v.Others = append(v.Others, rewardRow{N: i})
	}
	place := func(rows []rewardRow, rw admincore.CampaignReward) {
		for i := range rows {
			if rows[i].ID == "" && rows[i].Count == "" {
				rows[i].Type, rows[i].ID, rows[i].Count = rw.Type, rw.ID, show(rw.Count)
				return
			}
		}
	}
	for _, rw := range in.Rewards {
		switch rw.Type {
		case "unit":
			place(v.Units, rw)
		case "item", "material", "sphere":
			place(v.Items, rw)
		default:
			if kind, ok := admincore.FindGiftKind(rw.Type); ok && !kind.NeedsID {
				amounts[rw.Type] += rw.Count
			} else {
				place(v.Others, rw)
			}
		}
	}
	for _, name := range amountKinds {
		kind, _ := admincore.FindGiftKind(name)
		label := upperFirst(c.Text(kind.Label))
		v.Amounts = append(v.Amounts, amountField{Name: name, Label: label, Value: show(amounts[name]), Max: kind.Max,
			Hint: c.T("%s at most", web.Number(c.Lang, kind.Max))})
	}
	for _, name := range otherKinds {
		kind, _ := admincore.FindGiftKind(name)
		v.OtherKinds = append(v.OtherKinds, kind)
	}
	return v
}

// parseForm reads the form input, its format errors, and the field of each gift (to attach
// admincore's rejections to it).
func (m *module) parseForm(r *http.Request, c *webadmin.Ctx) (in admincore.CampaignInput, errs errList, rewardFields []string) {
	get := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	in.Title, in.Description = get("title"), get("description")
	add := func(field string, rw admincore.CampaignReward) {
		in.Rewards = append(in.Rewards, rw)
		rewardFields = append(rewardFields, field)
	}
	number := func(field, label string) int64 {
		n, ok := wholeNumber(get(field))
		if !ok {
			errs.add(field, c.T("%s: a positive whole number.", label))
		}
		return n
	}
	for _, name := range amountKinds {
		kind, _ := admincore.FindGiftKind(name)
		if n := number(name, upperFirst(c.Text(kind.Label))); n > 0 {
			add(name, admincore.CampaignReward{Type: name, Count: n})
		}
	}
	cat := m.catalog()
	for i := 0; i < unitRows; i++ {
		p := "unit" + strconv.Itoa(i)
		id := picked(r, p)
		n := number(p+"_n", c.T("Unit %d quantity", i+1))
		if id == "" && n == 0 {
			continue
		}
		if n == 0 {
			n = 1
		}
		add(p+"_text", admincore.CampaignReward{Type: "unit", ID: id, Count: n})
	}
	for i := 0; i < itemRows; i++ {
		p := "item" + strconv.Itoa(i)
		id := picked(r, p)
		n := number(p+"_n", c.T("Item %d quantity", i+1))
		if id == "" && n == 0 {
			continue
		}
		if n == 0 {
			n = 1
		}
		// The gift type follows item_type: item, material or sphere.
		kind := "item"
		if num, err := strconv.ParseInt(id, 10, 32); err == nil && cat != nil {
			if it, ok := cat.Item(int32(num)); ok {
				kind = giftKindOfItem(it.Type)
			}
		}
		add(p+"_text", admincore.CampaignReward{Type: kind, ID: id, Count: n})
	}
	for i := 0; i < otherRows; i++ {
		p := "other" + strconv.Itoa(i)
		id, kind := get(p+"_id"), get(p+"_type")
		n := number(p+"_n", c.T("Other gift %d quantity", i+1))
		if id == "" && n == 0 {
			continue
		}
		if n == 0 {
			n = 1
		}
		add(p+"_id", admincore.CampaignReward{Type: kind, ID: id, Count: n})
	}
	t := &in.Target
	t.All = get("audience") != "selection"
	for _, id := range strings.FieldsFunc(r.PostFormValue("ids"), func(ch rune) bool { return ch == '\n' || ch == '\r' || ch == ',' || ch == ';' }) {
		if id = strings.TrimSpace(id); id != "" {
			t.IDs = append(t.IDs, id)
		}
	}
	t.MinLevel, t.MaxLevel = number("min_level", c.T("Minimum level")), number("max_level", c.T("Maximum level"))
	t.ActiveDays = number("active_days", c.T("Active since"))
	t.WithAccount, t.Sandbox = get("with_username") == "1", get("sandbox") == "1"
	when := func(field, label string) int64 {
		text := get(field)
		if text == "" {
			return 0
		}
		at, err := time.ParseInLocation(localLayout, text, gme.LocalZone())
		if err != nil {
			if at, err = time.ParseInLocation("2006-01-02T15:04:05", text, gme.LocalZone()); err != nil {
				errs.add(field, c.T("%s: a date and a time (server time).", label))
				return 0
			}
		}
		return at.Unix()
	}
	t.RegisteredAfter, t.RegisteredBefore = when("registered_after", c.T("Registered after")), when("registered_before", c.T("Registered before"))
	in.ScheduledAt = when("scheduled_at", c.T("Start time"))
	in.Repeat = strings.TrimSpace(r.PostFormValue("repeat"))
	return in, errs, rewardFields
}

// repeatOption is a choice of the Repeat field (extension X28).
type repeatOption struct{ Value, Label string }

// giftKindOfItem returns the gift type of an item by item_type (3 and 6: sphere; 2:
// material; otherwise item), like the gift to a player (batch W4).
func giftKindOfItem(t int32) string {
	switch t {
	case 3, 6:
		return "sphere"
	case 2:
		return "material"
	}
	return "item"
}

// problemField returns the form field of an admincore rejection.
func problemField(p admincore.FieldProblem, rewardFields []string) string {
	if rest, ok := strings.CutPrefix(p.Field, "reward-"); ok {
		if i, err := strconv.Atoi(rest); err == nil && i < len(rewardFields) {
			return rewardFields[i]
		}
		return "gems"
	}
	switch p.Field {
	case "target":
		return "target-all"
	case "registered":
		return "registered_after"
	}
	return p.Field
}

// campaignID returns the id from the route; false: 404 already rendered.
func (m *module) campaignID(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		m.notFound(w, r, c)
		return 0, false
	}
	return id, true
}

func (m *module) renderForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v formView) {
	title, crumbs := c.T("New campaign"), []web.Crumb{{Label: c.T("New campaign")}}
	v.Action = "/gifts/new"
	if v.ID != 0 {
		title = c.T("Edit the draft")
		v.Action = "/gifts/campaigns/" + itoa(v.ID) + "/edit"
		crumbs = []web.Crumb{{Label: c.T("Campaign %d", v.ID), Href: "/gifts/campaigns/" + itoa(v.ID)}, {Label: c.T("Edit")}}
	}
	v.Tabs = tabs(section)
	filled := func(rows []rewardRow) bool {
		for _, row := range rows {
			if row.ID != "" || row.Count != "" {
				return true
			}
		}
		return false
	}
	v.UnitsOpen, v.ItemsOpen, v.OthersOpen, v.FiltersOpen = filled(v.Units), filled(v.Items), filled(v.Others), !v.All
	for _, e := range v.Errors {
		switch {
		case strings.HasPrefix(e.Field, "unit"):
			v.UnitsOpen = true
		case strings.HasPrefix(e.Field, "item"):
			v.ItemsOpen = true
		case strings.HasPrefix(e.Field, "other"):
			v.OthersOpen = true
		case e.Field == "ids", e.Field == "min_level", e.Field == "max_level", e.Field == "active_days",
			e.Field == "registered_after", e.Field == "registered_before":
			v.FiltersOpen = true
		}
	}
	p := m.page(r, c, title, crumbs...)
	if len(v.Errors) > 0 {
		p.Problem = c.T("The draft is not saved: %d error(s) to fix.", len(v.Errors))
	}
	p.Data = v
	m.render(w, r, status, "form", p)
}

// form renders the form for a new draft (empty, or pre-filled from a template), or for an
// existing draft.
func (m *module) form(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if r.PathValue("id") == "" {
		in := admincore.CampaignInput{Target: admincore.CampaignTarget{All: true}}
		var applied *model
		if mod, ok := findModel(r.URL.Query().Get("template")); ok {
			in, applied = mod.input(c.Lang), &mod
		}
		v := m.formOf(c, in)
		v.Model = applied
		m.renderForm(w, r, c, http.StatusOK, v)
		return
	}
	id, ok := m.campaignID(w, r, c)
	if !ok {
		return
	}
	camp, err := m.core.Campaign(r.Context(), id)
	switch {
	case err == admincore.ErrNoCampaign:
		m.notFound(w, r, c)
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	case camp.State != admincore.CampaignDraft:
		http.Redirect(w, r, "/gifts/campaigns/"+itoa(id), http.StatusSeeOther)
		return
	}
	v := m.formOf(c, camp.CampaignInput)
	v.ID = id
	m.renderForm(w, r, c, http.StatusOK, v)
}

// save handles "Count players" (preview, nothing is written) or saving the draft.
func (m *module) save(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var id int64
	if r.PathValue("id") != "" {
		var ok bool
		if id, ok = m.campaignID(w, r, c); !ok {
			return
		}
	}
	in, errs, rewardFields := m.parseForm(r, c)
	checked, problems := admincore.CheckCampaign(in)
	for _, p := range problems {
		if field := problemField(p, rewardFields); errs.For(field) == "" {
			errs.add(field, c.Text(p.Msg))
		}
	}
	v := m.formOf(c, in)
	v.ID, v.Errors = id, errs
	if r.PostFormValue("op") == "count" {
		// The preview depends only on the target: the other errors do not prevent counting.
		preview, err := m.core.PreviewCampaign(r.Context(), checked.Target, 10)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Preview = &preview
		m.renderForm(w, r, c, statusOf(errs), v)
		return
	}
	if len(errs) > 0 {
		m.renderForm(w, r, c, http.StatusUnprocessableEntity, v)
		return
	}
	camp, err := m.core.SaveCampaign(r.Context(), actorOf(c), id, in)
	if err != nil {
		if e := admincore.AsError(err); e != nil {
			if e == admincore.ErrNoCampaign {
				m.notFound(w, r, c)
				return
			}
			v.Errors.add("title", c.Localize(e))
			m.renderForm(w, r, c, http.StatusConflict, v)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, "/gifts/campaigns/"+itoa(camp.ID)+"?done=draft", http.StatusSeeOther)
}

// ---- Detail page ---------------------------------------------------------------------------

type showView struct {
	Tabs        []tab
	C           admincore.Campaign
	Pill        string
	Rewards     []string
	Target      []string
	Preview     *admincore.CampaignPreview // draft, scheduled: the players targeted now
	Served      int64
	Remaining   int64
	Total       int64
	Percent     float64
	Stats       *admincore.CampaignStats
	CanWrite    bool
	CanSchedule bool // draft whose start time is in the future
	Late        bool // draft whose start time has passed
	Problem     string
	Live        bool // the page reloads (sending or withdrawal in progress)
	Now         int64
}

func (m *module) show(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.campaignID(w, r, c)
	if !ok {
		return
	}
	m.renderShow(w, r, c, id, http.StatusOK, "")
}

func (m *module) renderShow(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, id int64, status int, problem string) {
	camp, err := m.core.Campaign(r.Context(), id)
	if err == admincore.ErrNoCampaign {
		m.notFound(w, r, c)
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	now := m.now().Unix()
	v := showView{Tabs: tabs(section), C: camp, Pill: statePill(camp), Rewards: m.rewardLabels(c, camp.Rewards),
		Target: targetLines(c, camp.Target), CanWrite: c.Account.Can(adminauth.PermContentWrite), Problem: problem, Now: now}
	switch camp.State {
	case admincore.CampaignDraft, admincore.CampaignScheduled:
		preview, err := m.core.PreviewCampaign(r.Context(), camp.Target, 10)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Preview = &preview
		v.CanSchedule = camp.State == admincore.CampaignDraft && camp.ScheduledAt > now
		v.Late = camp.State == admincore.CampaignDraft && camp.ScheduledAt > 0 && camp.ScheduledAt <= now
	}
	if camp.Started() {
		if v.Served, v.Remaining, err = m.core.CampaignProgress(r.Context(), camp); err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Total = v.Served + v.Remaining
		v.Percent = 100
		if v.Total > 0 {
			v.Percent = float64(v.Served) * 100 / float64(v.Total)
		}
		stats, err := m.core.CampaignStats(r.Context(), id)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Stats = &stats
	}
	v.Live = camp.State == admincore.CampaignRunning || camp.Withdrawing()
	if v.Live && status == http.StatusOK {
		// Progress without script: the browser reloads the page as long as the sending (or
		// withdrawal) lasts.
		w.Header().Set("Refresh", "3; url=/gifts/campaigns/"+itoa(id))
	}
	p := m.page(r, c, camp.Title, web.Crumb{Label: c.T("Campaign %d", id)})
	if problem != "" {
		p.Problem = problem
	}
	p.Data = v
	m.render(w, r, status, "campaign", p)
}

// act handles launch, schedule, back to draft, cancel, resume.
func (m *module) act(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.campaignID(w, r, c)
	if !ok {
		return
	}
	ctx, actor := r.Context(), actorOf(c)
	var err error
	code := ""
	action := r.PathValue("action")
	if action == "" {
		action = "cancel" // the /cancel route, mounted separately in sensitive mode
	}
	// A start (immediate, scheduled, resumed) to all players or to filters is a mass send:
	// sensitive mode. A campaign limited to named players goes out without re-entry. The
	// target is validated inside the start's transaction (ErrNeedsReauth): a change made in
	// the meantime does not bypass it (batch 128, review 5-03). Rejected for lack of
	// re-entry: Reauth leads to /reauth, or, if the re-entry is recent, the start is
	// redone as is.
	run := func(fresh bool) error {
		var err error
		switch action {
		case "launch":
			_, err = m.core.LaunchCampaign(ctx, actor, id, fresh)
			code = "launched"
		case "schedule":
			_, err = m.core.ScheduleCampaign(ctx, actor, id, fresh)
			code = "scheduled"
		case "draft":
			_, err = m.core.UnscheduleCampaign(ctx, actor, id)
			code = "reverted"
		case "cancel":
			_, err = m.core.CancelCampaign(ctx, actor, id)
			code = "cancelled"
		case "resume":
			_, err = m.core.RetryCampaign(ctx, actor, id, fresh)
			code = "resumed"
		}
		return err
	}
	switch action {
	case "launch", "schedule", "draft", "cancel", "resume":
	default:
		m.notFound(w, r, c)
		return
	}
	err = run(false)
	if admincore.AsError(err) == admincore.ErrNeedsReauth {
		if !m.mux.Reauth(w, r, c) {
			return
		}
		err = run(true)
	}
	if err != nil {
		e := admincore.AsError(err)
		switch {
		case e == nil:
			m.fail(w, r, c, err)
		case e == admincore.ErrNoCampaign:
			m.notFound(w, r, c)
		case e == admincore.ErrCampaignState:
			m.renderShow(w, r, c, id, http.StatusConflict, c.T("The state of the campaign changed in the meantime: this action is no longer possible. The page shows the current state."))
		default:
			m.renderShow(w, r, c, id, http.StatusUnprocessableEntity, c.T("Rejected: %s.", c.Localize(e)))
		}
		return
	}
	m.kick() // the scheduler takes the campaign right away (sending, or withdrawal of the gifts)
	http.Redirect(w, r, "/gifts/campaigns/"+itoa(id)+"?done="+code, http.StatusSeeOther)
}
