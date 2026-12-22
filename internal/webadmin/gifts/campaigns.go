package gifts

// Gift campaigns: list, page of a campaign (what became of it, progress, summary) and actions;
// journey.go prepares them. Writes go through admincore (short
// transaction, game lock, audit); the sending itself is done by the scheduler, which the
// module wakes up.

import (
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const localLayout = "2006-01-02T15:04" // datetime-local, entered in server time

// ---- List ----------------------------------------------------------------------------------

// listed is how many campaigns the list goes back to.
const listed = 200

// modelsBack is how many campaigns the models are looked for in: each sending of a series is a
// campaign, so a model is soon older than those of the list.
const modelsBack = 10000

type campaignRow struct {
	admincore.Campaign
	Rewards string
	Target  string
	Every   string // "Every week"; "" for a single sending
	Chip    string // web.StateDraft…
	When    int64  // the date that counts for the state
}

type listView struct {
	Tabs      []tab
	Rows      []campaignRow
	Models    []modelCard
	CanWrite  bool
	Scheduler bool // the scheduler is running (scheduled campaigns possible)
}

// chipOf returns the state of the shared vocabulary (c-state) that says the state of c.
func chipOf(c admincore.Campaign, now int64) string {
	switch c.State {
	case admincore.CampaignScheduled:
		return web.StateScheduled
	case admincore.CampaignRunning:
		return web.StateLive
	case admincore.CampaignDone, admincore.CampaignCancelled:
		return web.StateEnded
	case admincore.CampaignFailed:
		return web.StateFix
	}
	if !c.Target.Model && c.ScheduledAt > 0 && c.ScheduledAt <= now {
		return web.StateFix // a draft whose date has passed
	}
	return web.StateDraft
}

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	camps, err := m.core.ListCampaigns(r.Context(), listed)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := listView{Tabs: tabs(section), CanWrite: c.Account.Can(adminauth.PermContentWrite), Scheduler: m.cfg.Kick != nil}
	if v.Models, err = m.modelCards(r, c, "/gifts/new", ""); err != nil {
		m.fail(w, r, c, err)
		return
	}
	fix := 0
	for _, camp := range camps {
		if camp.Target.Model { // among the models above; deleted: cancelled
			continue
		}
		row := campaignRow{Campaign: camp, Rewards: m.giftsWords(c, camp.Rewards), Target: audienceName(c, camp.Target), Chip: chipOf(camp, m.now().Unix()), When: camp.CreatedAt}
		if camp.Repeat != admincore.CampaignOnce {
			row.Every = upperFirst(c.Text(admincore.CampaignRepeatLabel(camp.Repeat)))
		}
		if row.Chip == web.StateFix {
			fix++
		}
		switch {
		case camp.FinishedAt > 0:
			row.When = camp.FinishedAt
		case camp.StartedAt > 0:
			row.When = camp.StartedAt
		case camp.ScheduledAt > 0:
			row.When = camp.ScheduledAt
		}
		v.Rows = append(v.Rows, row)
	}
	p := m.page(r, c, c.T("Gifts and campaigns"))
	p.Lead = c.T("A gift to all players or to some of them, now or on a date. It arrives in the Presents box of the game.")
	if fix > 0 {
		webadmin.Guide(p, tr.Plural(c.Lang, fix, "One campaign needs you: open it to finish it.", "%d campaigns need you: open them to finish them.", fix), web.MoodWorried)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "campaigns", p)
}

// upperFirst returns s with its first letter in upper case.
func upperFirst(s string) string {
	if s == "" {
		return s
	}
	_, n := utf8.DecodeRuneInString(s)
	return strings.ToUpper(s[:n]) + s[n:]
}

// targetLines describes the target in sentences, in the language of the request.
func targetLines(c *webadmin.Ctx, t admincore.CampaignTarget) []string {
	var out []string
	if t.Undecided {
		return []string{c.T("Not chosen yet")}
	}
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
		if t.InactiveDays > 0 {
			out = append(out, c.T("not seen for %d day(s)", t.InactiveDays))
		}
		if t.NewDays > 0 {
			out = append(out, c.T("registered in the %d day(s) before the start", t.NewDays))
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
	for i := range out {
		out[i] = upperFirst(out[i])
	}
	return out
}

// zoneText formats a date and time in lang followed by the abbreviation of the server time
// zone ("11/11/2026 09:00 CET" in French).
func zoneText(lang string, unix int64) string {
	abbr, _ := gme.ZoneAbbrev(unix)
	return web.PlainDateTime(lang, unix) + " " + abbr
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

// campaignID returns the id from the route; false: 404 already rendered.
func (m *module) campaignID(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		m.notFound(w, r, c)
		return 0, false
	}
	return id, true
}

// ---- Detail page ---------------------------------------------------------------------------

type showView struct {
	Tabs     []tab
	C        admincore.Campaign
	Chip     string
	Gifts    []phoneGift
	Target   []string
	Read     i18n.Msg                   // scheduled: the sentence
	Seen     string                     // scheduled: its fingerprint, sent back by "Send without waiting"
	Preview  *admincore.CampaignPreview // draft, scheduled: the players targeted now
	Verdict  verdict
	Percent  float64
	Progress string // "128 / 340"
	Stats    *admincore.CampaignStats
	CanWrite bool
	Late     bool // draft whose start time has passed
	Live     bool // the page reloads (sending or withdrawal in progress)
}

// verdict is what became of a campaign, in one sentence.
type verdict struct {
	Kind, Icon string // of c-note: "ok", "warn", "err", "info"
	Title      string
	Text       string
	Again      string // label of "send again", "" without
}

// verdictOf reads the diagnosis of the campaign (diag.CampaignReview, the MCP tool
// campaign_review).
func (m *module) verdictOf(r *http.Request, c *webadmin.Ctx, camp admincore.Campaign, served, left int64, st admincore.CampaignStats) (verdict, error) {
	n := func(v int64) i18n.Value { return i18n.Num(v) }
	all := served + left
	received := func() string {
		if all == 1 && served == 1 {
			return c.T("The player received it.")
		}
		return c.T("%s of %s players received it.", n(served), n(all))
	}
	v := verdict{Kind: "info", Icon: "hourglass"}
	switch camp.State {
	case admincore.CampaignDone:
		v = verdict{Kind: "ok", Icon: "circle-check", Title: received(), Text: c.T("%s of the %s gifts have been claimed so far; the others wait in the Presents box.", n(st.Claimed), n(st.Presents))}
		if st.Presents > 0 && st.Claimed == st.Presents {
			v.Text = c.T("All the gifts have been claimed.")
		}
	case admincore.CampaignFailed:
		v = verdict{Kind: "err", Icon: "octagon-alert", Title: received(), Text: c.T("Nobody was left out."), Again: c.T("Finish the sending")}
		if left > 0 {
			v.Text = tr.Plural(c.Lang, int(left), "1 player got nothing: the sending stopped on an error. Nobody is served twice.", "%s players got nothing: the sending stopped on an error. Nobody is served twice.", n(left))
			v.Again = tr.Plural(c.Lang, int(left), "Send again to this player", "Send again to these %s players", n(left))
		}
	case admincore.CampaignCancelled:
		v = verdict{Kind: "info", Icon: "ban", Title: c.T("Cancelled before it went out. Nobody received anything.")}
		if camp.Started() {
			v.Title = tr.Plural(c.Lang, int(st.Claimed), "Cancelled. 1 gift had been claimed: it stays with its player.", "Cancelled. %s gifts had been claimed: they stay with the players.", n(st.Claimed))
			v.Text = c.T("The gifts not claimed yet left the Presents boxes.")
		}
		if camp.Withdrawing() {
			v = verdict{Kind: "info", Icon: "hourglass", Title: c.T("Withdrawal in progress."), Text: c.T("The gifts not claimed yet leave the Presents boxes. This page reloads every 3 seconds.")}
		}
	case admincore.CampaignRunning:
		v.Title = c.T("Sending in progress: %s of %s players have it.", n(served), n(all))
		v.Text = c.T("This page reloads every 3 seconds.")
	case admincore.CampaignDraft:
		return verdict{Kind: "info", Icon: "pencil", Title: c.T("Nothing has gone out."), Text: c.T("This draft waits for you: resume it where you stopped.")}, nil
	case admincore.CampaignScheduled:
		v = verdict{Kind: "ok", Icon: "clock", Title: c.T("Everything is ready. It goes out by itself."), Text: c.T("You can cancel until %s.", shortDate(c, camp.ScheduledAt))}
	}
	rv, err := m.diag.CampaignReview(r.Context(), camp.ID, m.now())
	if err != nil {
		return v, err
	}
	for _, f := range rv.Findings {
		switch f.Code {
		case "gift.late":
			v = verdict{Kind: "warn", Icon: "triangle-alert", Title: c.T("It should have gone out on %s.", shortDate(c, camp.ScheduledAt)), Text: c.T("The server sends campaigns by itself while it runs: check that it is running.")}
		case "gift.stalled":
			v.Kind, v.Icon, v.Text = "warn", "triangle-alert", c.T("Nothing has moved for a while: the server resumes the sending when it restarts.")+" "+c.T("This page reloads every 3 seconds.")
		}
	}
	return v, nil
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
	v := showView{Tabs: tabs(section), C: camp, Chip: chipOf(camp, now), Gifts: m.phone(c, camp.CampaignInput).Gifts,
		Target: targetLines(c, camp.Target), CanWrite: c.Account.Can(adminauth.PermContentWrite)}
	switch camp.State {
	case admincore.CampaignDraft, admincore.CampaignScheduled:
		if camp.Target.Undecided || camp.Target.Model {
			break
		}
		preview, err := m.core.PreviewCampaign(r.Context(), camp.Target, 10)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Preview = &preview
		v.Late = camp.State == admincore.CampaignDraft && camp.ScheduledAt > 0 && camp.ScheduledAt <= now
		if camp.State == admincore.CampaignScheduled {
			a, err := m.audience(r, camp.Target)
			if err != nil {
				m.fail(w, r, c, err)
				return
			}
			v.Read, v.Seen = m.readback(c, camp.CampaignInput, a), fingerprint(camp.CampaignInput)
		}
	}
	var served, left int64
	var stats admincore.CampaignStats
	if camp.Started() {
		if served, left, err = m.core.CampaignProgress(r.Context(), camp); err != nil {
			m.fail(w, r, c, err)
			return
		}
		if camp.State == admincore.CampaignFailed { // those the stopped sending did not reach
			if left, err = m.core.CampaignPending(r.Context(), camp); err != nil {
				m.fail(w, r, c, err)
				return
			}
		}
		v.Percent = 100
		if served+left > 0 {
			v.Percent = float64(served) * 100 / float64(served+left)
		}
		v.Progress = web.Number(c.Lang, served) + " / " + web.Number(c.Lang, served+left)
		if stats, err = m.core.CampaignStats(r.Context(), id); err != nil {
			m.fail(w, r, c, err)
			return
		}
		v.Stats = &stats
	}
	if !camp.Target.Model {
		if v.Verdict, err = m.verdictOf(r, c, camp, served, left, stats); err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	v.Live = camp.State == admincore.CampaignRunning || camp.Withdrawing()
	if v.Live && status == http.StatusOK {
		// Progress without script: the browser reloads the page as long as the sending (or
		// withdrawal) lasts.
		w.Header().Set("Refresh", "3; url=/gifts/campaigns/"+itoa(id))
	}
	p := m.page(r, c, camp.Title, web.Crumb{Label: c.T("Campaign %d", id)})
	p.Lead = c.T("What it gives, to whom, and how far it has gone.")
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
		case "schedule":
			_, err = m.core.ScheduleCampaign(ctx, actor, id, fresh)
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
	// The check page, and the page of a scheduled campaign, send what they read back: a campaign
	// changed since then is read again first.
	// A request without it has read nothing, and is answered the same way. A campaign in another
	// state, or a draft without an audience (it has no check page), is refused by the service
	// below.
	starts := action == "launch" || action == "schedule"
	if starts {
		seen := r.PostFormValue("seen")
		camp, err := m.core.Campaign(ctx, id)
		switch {
		case err != nil:
		case action == "launch" && camp.State == admincore.CampaignScheduled:
			if fingerprint(camp.CampaignInput) != seen {
				m.renderShow(w, r, c, id, http.StatusConflict, c.T("This campaign changed since you read it: read the new sentence, then confirm."))
				return
			}
		case camp.State == admincore.CampaignDraft && !camp.Target.Model && !camp.Target.Undecided:
			draft, ok := m.draft(w, r, c)
			if !ok {
				return
			}
			if fingerprint(draft.CampaignInput) != seen {
				m.renderCheck(w, r, c, http.StatusConflict, draft, c.T("This campaign changed since you read it: read the new sentence, then confirm."), "")
				return
			}
		}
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
			problem := c.T("Rejected: %s.", c.Localize(e))
			if camp, err := m.core.Campaign(ctx, id); starts && err == nil && camp.State == admincore.CampaignDraft && !camp.Target.Model && !camp.Target.Undecided {
				m.renderCheck(w, r, c, http.StatusUnprocessableEntity, camp, problem, "")
				return
			}
			m.renderShow(w, r, c, id, http.StatusUnprocessableEntity, problem)
		}
		return
	}
	m.kick() // the scheduler takes the campaign right away (sending, or withdrawal of the gifts)
	if starts {
		http.Redirect(w, r, basePath(id)+"/next", http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, basePath(id)+"?done="+code, http.StatusSeeOther)
}
