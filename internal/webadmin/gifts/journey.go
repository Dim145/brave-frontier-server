package gifts

// The journey that prepares a gift campaign, in four steps (docs/web/gifts.md § "Preparing a
// campaign"). Each step is a page of its own and saves the draft (admincore.SaveCampaign); the
// last one shows the sentence to read back, then schedules or sends with the same functions as
// the campaign page and the MCP server.
//
//	GET, POST /gifts/new                    What, before there is a draft
//	GET, POST /gifts/campaigns/{id}/edit    What
//	GET, POST /gifts/campaigns/{id}/who     Who
//	GET, POST /gifts/campaigns/{id}/when    When
//	GET       /gifts/campaigns/{id}/check   Check
//	POST      /gifts/campaigns/{id}/test    the gifts to one player, to try
//	POST      /gifts/campaigns/{id}/keep    kept as a model
//	POST      /gifts/campaigns/{id}/launch, …/schedule   send now, or schedule (campaigns.go)
//	GET       /gifts/campaigns/{id}/next    "And now?"
//	GET       /gifts/campaigns/{id}/resume  to the first step that is not done

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed journey.js
var journeyJS []byte

var journeyJSURL = func() string {
	sum := sha256.Sum256(journeyJS)
	return "/gifts/journey.js?v=" + hex.EncodeToString(sum[:4])
}()

func (m *module) script(w http.ResponseWriter, _ *http.Request, _ *webadmin.Ctx) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write(journeyJS)
}

func (m *module) mountJourney(mux *webadmin.Mux) {
	write := adminauth.PermContentWrite
	mux.Page("/gifts/journey.js", adminauth.PermView, m.script)
	mux.Page("/gifts/new", write, m.what)
	mux.Action("/gifts/new", write, m.saveWhat)
	mux.Page("/gifts/campaigns/{id}/edit", write, m.what)
	mux.Action("/gifts/campaigns/{id}/edit", write, m.saveWhat)
	mux.Page("/gifts/campaigns/{id}/who", write, m.who)
	mux.Action("/gifts/campaigns/{id}/who", write, m.saveWho)
	mux.Page("/gifts/campaigns/{id}/when", write, m.when)
	mux.Action("/gifts/campaigns/{id}/when", write, m.saveWhen)
	mux.Page("/gifts/campaigns/{id}/check", write, m.check)
	mux.Action("/gifts/campaigns/{id}/test", write, m.sendTest)
	mux.Action("/gifts/campaigns/{id}/keep", write, m.keep)
	mux.Page("/gifts/campaigns/{id}/next", adminauth.PermView, m.next)
	mux.Page("/gifts/campaigns/{id}/resume", write, m.resume)
}

// ---- What the steps share ------------------------------------------------------------------

const (
	stepWhat = iota
	stepWho
	stepWhen
	stepCheck
)

var stepPaths = [4]string{"/edit", "/who", "/when", "/check"}

// journeyView is what each step shows around its own fields.
type journeyView struct {
	Base   string // "/gifts/campaigns/3"; "" before there is a draft
	Action string
	Back   string
	Steps  []web.Step
	Script string
	Read   i18n.Msg // the sentence
	Errors errList
	Phone  phoneView
	// Instant: the start, for the hint in the reader's own time (journey.js); 0: none.
	Instant instant
}

// instant is a moment and what the server's clock shows then.
type instant struct {
	Unix   int64
	Server string // as localLayout
}

func instantOf(unix int64) instant { return instant{unix, localTime(unix)} }

// phoneView is the Presents box as the player will see it.
type phoneView struct {
	Background string
	Text       string
	TextFR     string // what a game in French shows instead; "": the same
	Gifts      []phoneGift
}

type phoneGift struct{ Src, Icon, Words string }

func basePath(id int64) string { return "/gifts/campaigns/" + itoa(id) }

func (m *module) journey(c *webadmin.Ctx, id int64, in admincore.CampaignInput, a audience, step int) journeyView {
	v := journeyView{Action: "/gifts/new", Script: journeyJSURL, Read: m.readback(c, in, a), Phone: m.phone(c, in)}
	if id != 0 {
		v.Base = basePath(id)
		v.Action = v.Base + stepPaths[step]
		if step > 0 {
			v.Back = v.Base + stepPaths[step-1]
		}
	}
	notes := [4]string{}
	if id != 0 {
		notes[stepWhat] = tr.Plural(c.Lang, len(in.Rewards), "1 gift per player", "%d gifts per player", len(in.Rewards))
	}
	if a.Known {
		notes[stepWho] = c.T("%s: %s##audience", audienceName(c, in.Target), i18n.Num(a.N))
		if a.Name != "" {
			notes[stepWho] = a.Name
		}
	}
	switch {
	case in.ScheduledAt > 0:
		notes[stepWhen] = shortDate(c, in.ScheduledAt)
	case step > stepWhen:
		notes[stepWhen] = c.T("Right away")
	}
	for i, name := range []i18n.Msg{tr.N("What##step"), tr.N("Who##step"), tr.N("When##step"), tr.N("Check##step")} {
		s := web.Step{Name: c.Text(name), Note: notes[i], Current: i == step, Done: i < step}
		if s.Current {
			s.Note = c.T("Current step")
		}
		if id != 0 && (i <= stepWho || a.Known) {
			s.Href = v.Base + stepPaths[i]
		}
		v.Steps = append(v.Steps, s)
	}
	return v
}

func (m *module) phone(c *webadmin.Ctx, in admincore.CampaignInput) phoneView {
	p := phoneView{Background: m.picture("common/base2.jpg"), Text: strings.TrimSpace(in.Description),
		TextFR: strings.TrimSpace(in.DescriptionFR)}
	if p.Text == "" {
		p.Text = admincore.DefaultGiftText
	}
	for _, r := range in.Rewards {
		g := phoneGift{Words: c.Text(m.rewardWords(r))}
		g.Src, g.Icon = m.rewardArt(r.Type, r.ID)
		p.Gifts = append(p.Gifts, g)
	}
	return p
}

// draft returns the draft of the route; ok false: the answer is already written. A campaign
// that is no longer a draft, or a model, has its own page.
func (m *module) draft(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (camp admincore.Campaign, ok bool) {
	id, ok := m.campaignID(w, r, c)
	if !ok {
		return camp, false
	}
	camp, err := m.core.Campaign(r.Context(), id)
	switch {
	case err == admincore.ErrNoCampaign:
		m.notFound(w, r, c)
	case err != nil:
		m.fail(w, r, c, err)
	case camp.State != admincore.CampaignDraft || camp.Target.Model:
		http.Redirect(w, r, basePath(id), http.StatusSeeOther)
	default:
		if camp.Description == admincore.DefaultGiftText {
			camp.Description = "" // the field shows it as its placeholder
		}
		return camp, true
	}
	return camp, false
}

// renderStep shows a step.
func (m *module) renderStep(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, name string, v journeyView, data any, line string) {
	p := m.page(r, c, c.T("Give a gift"), web.Crumb{Label: c.T("Give a gift")})
	p.Lead = c.T("A campaign in four steps. You read it back before it goes out.")
	mood := web.MoodNeutral
	if len(v.Errors) > 0 {
		p.Problem = tr.Plural(c.Lang, len(v.Errors), "Not saved yet: 1 point to fix.", "Not saved yet: %d points to fix.", len(v.Errors))
		mood = web.MoodWorried
	}
	webadmin.Guide(p, line, mood)
	p.Data = data
	m.render(w, r, status, name, p)
}

// store saves the draft and leads to its step to.
func (m *module) store(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, id int64, in admincore.CampaignInput, to string) {
	camp, err := m.core.SaveCampaign(r.Context(), actorOf(c), id, in)
	switch e := admincore.AsError(err); {
	case err == nil:
		http.Redirect(w, r, basePath(camp.ID)+to, http.StatusSeeOther)
	case e == admincore.ErrNoCampaign:
		m.notFound(w, r, c)
	case e != nil && id != 0:
		m.renderShow(w, r, c, id, http.StatusConflict, c.T("Rejected: %s.", c.Localize(e)))
	default:
		m.fail(w, r, c, err)
	}
}

// reading reports whether the form only asks to be shown again, nothing saved: the script asks
// for the sentence, or a row is added or removed.
func reading(op string) bool {
	return op == "read" || strings.HasPrefix(op, "add:") || strings.HasPrefix(op, "remove:")
}

// ---- What ----------------------------------------------------------------------------------

// families are the gifts offered first; moreFamilies, behind "More".
var families = []string{"gems", "zel", "karma", "unit", "item", "summon_ticket", "event_token"}

var moreFamilies = []string{"summoner_sp", "guild_tokens", "dungeon_key", "medal", "summon_ticket_v2", "selector_ticket", "summoner_arm"}

// familyLabels name a family and the kind of its picker (KINDS of admin.js; "": no id).
var familyLabels = map[string]struct {
	Label i18n.Msg
	Pick  string
	Ask   i18n.Msg // the label of the id field
}{
	"gems": {Label: tr.N("Gems")}, "zel": {Label: tr.N("Zel##currency")}, "karma": {Label: tr.N("Karma##currency")},
	"unit":             {tr.N("Unit"), "units", tr.N("Which unit? Name or id")},
	"item":             {tr.N("Item or sphere"), "items", tr.N("Which item? Name or id")},
	"material":         {tr.N("Material"), "items", tr.N("Which item? Name or id")},
	"sphere":           {tr.N("Sphere"), "items", tr.N("Which item? Name or id")},
	"summon_ticket":    {Label: tr.N("Summon ticket")},
	"event_token":      {tr.N("Event token"), "tokens", tr.N("Id of the token")},
	"summoner_sp":      {Label: tr.N("Summoner SP")},
	"guild_tokens":     {Label: tr.N("Guild tokens")},
	"dungeon_key":      {tr.N("Dungeon key"), "keys", tr.N("Id of the key")},
	"medal":            {tr.N("Medal"), "medals", tr.N("Id of the medal")},
	"summon_ticket_v2": {tr.N("Special summon ticket"), "tickets", tr.N("Id of the ticket")},
	"selector_ticket":  {tr.N("Selector ticket"), "selectors", tr.N("Id of the ticket")},
	"summoner_arm":     {tr.N("Summoner weapon"), "arms", tr.N("Id of the weapon")},
}

type family struct{ Name, Label, Src, Icon string }

func (m *module) families(c *webadmin.Ctx, names []string) []family {
	out := make([]family, 0, len(names))
	for _, n := range names {
		f := family{Name: n, Label: c.Text(familyLabels[n].Label)}
		f.Src, f.Icon = m.rewardArt(n, "")
		out = append(out, f)
	}
	return out
}

// lot is a row of the reward composer.
type lot struct {
	N         int
	Type      string
	ID        string
	Count     string
	Max       int64
	Name      string // of the thing, or of its family
	Sub       string // its family, when the row has a name of its own
	Src, Icon string
	Pick, Ask string // the picker of a row whose thing is not chosen; "" otherwise
	Total     string // for the whole audience, "" when it is not chosen
	Focus     bool
}

func (l lot) Field(name string) string { return "lot" + strconv.Itoa(l.N) + "_" + name }

type modelCard struct {
	Href, Name, Text, Src, Icon string
	Current                     bool
}

type whatView struct {
	journeyView
	Models       []modelCard
	Template     string // the model the draft starts from, carried to its saving
	Lots         []lot
	Families     []family
	MoreFamilies []family
	Title        string
	Description  string
	TitleFR      string
	TextFR       string
	DefaultText  string
	Who          string // "for 340 players"
	Player       string // the player another page chose, carried to the first saving
}

// lotRows is how many rows the form is read for.
const lotRows = admincore.MaxCampaignRewards + 4

// parseLots reads the rows of the composer, as numbered from now on; drop is the row to leave
// out (-1: none).
func (m *module) parseLots(form url.Values, c *webadmin.Ctx, drop int, errs *errList) (rewards []admincore.CampaignReward, counts []string) {
	for i := 0; i < lotRows; i++ {
		get := func(name string) string {
			return strings.TrimSpace(form.Get("lot" + strconv.Itoa(i) + "_" + name))
		}
		kind, ok := admincore.FindGiftKind(get("type"))
		if !ok || i == drop {
			continue
		}
		rw := admincore.CampaignReward{Type: kind.Name}
		n := len(rewards)
		field := func(name string) string { return "lot" + strconv.Itoa(n) + "_" + name }
		if kind.NeedsID {
			rw.ID = m.resolve(kind.Name, get("id"))
			if rw.ID == "" {
				errs.add(field("id"), c.T("Gift %d: choose what to give, or remove the row.", n+1))
			}
			switch kind.Name {
			case "item", "material", "sphere":
				if num, err := strconv.ParseInt(rw.ID, 10, 32); err == nil && m.catalog() != nil {
					if it, ok := m.catalog().Item(int32(num)); ok {
						rw.Type = giftKindOfItem(it.Type)
					}
				}
			}
		}
		count := get("n")
		v, ok := wholeNumber(count)
		if count == "" {
			v = 1
		}
		if !ok || v < 1 || v > kind.Max {
			errs.add(field("n"), c.T("Gift %d: a quantity from 1 to %s.", n+1, i18n.Num(kind.Max)))
			v = 0
		}
		rw.Count = v
		rewards, counts = append(rewards, rw), append(counts, count)
	}
	return rewards, counts
}

// resolve returns the id typed, or the one of the only unit or item that bears the name typed;
// a text that names nothing is returned as it is when it can be an id.
func (m *module) resolve(kind, text string) string {
	if text == "" {
		return ""
	}
	k, _ := admincore.FindGiftKind(kind)
	if admincore.ValidGiftID(k, text) {
		return text
	}
	cat := m.catalog()
	if cat == nil {
		return ""
	}
	var found []int32
	switch kind {
	case "unit":
		for _, u := range cat.Units() {
			if strings.EqualFold(u.Name, text) {
				found = append(found, u.ID)
			}
		}
	case "item", "material", "sphere":
		for _, it := range cat.Items() {
			if strings.EqualFold(it.Name, text) {
				found = append(found, it.ID)
			}
		}
	}
	if len(found) != 1 {
		return ""
	}
	return strconv.Itoa(int(found[0]))
}

func (m *module) lots(c *webadmin.Ctx, rewards []admincore.CampaignReward, counts []string, a audience) []lot {
	out := make([]lot, 0, len(rewards))
	for i, rw := range rewards {
		kind, _ := admincore.FindGiftKind(rw.Type)
		fam := familyLabels[rw.Type]
		l := lot{N: i, Type: rw.Type, ID: rw.ID, Count: show(rw.Count), Max: kind.Max, Name: c.Text(fam.Label)}
		if counts != nil {
			l.Count = counts[i]
		}
		l.Src, l.Icon = m.rewardArt(rw.Type, rw.ID)
		switch {
		case kind.NeedsID && rw.ID == "":
			l.Pick, l.Ask = fam.Pick, c.Text(fam.Ask)
		case kind.NeedsID:
			if name := m.rewardName(rw.Type, rw.ID); name != "" {
				l.Sub, l.Name = l.Name, name
			} else {
				l.Sub = c.T("no. %s", rw.ID)
			}
		}
		if a.Known && rw.Count > 0 {
			l.Total = web.Number(c.Lang, rw.Count*int64(a.N))
		}
		out = append(out, l)
	}
	return out
}

// startOf returns the campaign a new one starts from: a template ("outage"), a model kept or a
// former campaign ("42"), or nothing.
func (m *module) startOf(r *http.Request, c *webadmin.Ctx, from string) (in admincore.CampaignInput, key string) {
	name := tr.M("Gift of %s", i18n.Date(gme.GameTime(m.now().Unix())))
	in = admincore.CampaignInput{Title: name.In(i18n.Source), TitleFR: name.In("fr"), Target: admincore.CampaignTarget{Undecided: true}}
	if mod, ok := findModel(from); ok {
		return mod.input(), mod.ID
	}
	if id, err := strconv.ParseInt(from, 10, 64); err == nil && id > 0 {
		if camp, err := m.core.Campaign(r.Context(), id); err == nil {
			out := camp.CampaignInput
			out.ScheduledAt, out.Repeat, out.Target.Model = 0, "", false
			if out.Description == admincore.DefaultGiftText {
				out.Description = ""
			}
			return out, from
		}
	}
	return in, ""
}

func (m *module) modelCards(r *http.Request, c *webadmin.Ctx, path, current string) ([]modelCard, error) {
	var out []modelCard
	for _, mod := range models {
		card := modelCard{Href: path + "?template=" + mod.ID, Name: c.Text(mod.Card), Text: c.Text(mod.Short), Icon: mod.Icon, Current: mod.ID == current}
		if mod.Art != "" {
			card.Src = m.picture(mod.Art)
		}
		out = append(out, card)
	}
	all, err := m.core.ListCampaigns(r.Context(), modelsBack)
	if err != nil {
		return nil, err
	}
	for _, camp := range all {
		if camp.Target.Model && camp.State == admincore.CampaignDraft {
			id := itoa(camp.ID)
			out = append(out, modelCard{Href: path + "?template=" + id, Name: camp.Title, Text: c.T("Your model"), Icon: "star", Current: id == current})
		}
	}
	return out, nil
}

func (m *module) renderWhat(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, id int64, in admincore.CampaignInput, counts []string, errs errList, template string, focus int) {
	a, err := m.audience(r, in.Target)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	player := ""
	if id == 0 && len(in.Target.IDs) == 1 {
		player = in.Target.IDs[0]
	}
	if id == 0 && template == "" && player == "" {
		a = audience{}
	}
	v := whatView{journeyView: m.journey(c, id, in, a, stepWhat), Template: template, Lots: m.lots(c, in.Rewards, counts, a),
		Families: m.families(c, families), MoreFamilies: m.families(c, moreFamilies), Title: in.Title, Description: in.Description,
		TitleFR: in.TitleFR, TextFR: in.DescriptionFR, DefaultText: admincore.DefaultGiftText, Player: player}
	v.Errors = errs
	if a.Known {
		v.Who = c.T("for %s", a.words(c))
	}
	if focus >= 0 && focus < len(v.Lots) {
		v.Lots[focus].Focus = true
	}
	path := "/gifts/new"
	if id != 0 {
		path = basePath(id) + "/edit"
	}
	if v.Models, err = m.modelCards(r, c, path, template); err != nil {
		m.fail(w, r, c, err)
		return
	}
	if player != "" { // a model changes the gifts, not the player
		for i := range v.Models {
			v.Models[i].Href += "&player=" + url.QueryEscape(player)
		}
	}
	m.renderStep(w, r, c, status, "what", v.journeyView, v, c.T("Start from a model, then change what you like. Nothing goes out before the last step."))
}

func (m *module) what(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	from := q.Get("template")
	if r.PathValue("id") == "" {
		if from == "" {
			from = q.Get("model")
		}
		in, key := m.startOf(r, c, from)
		counts, errs := m.prefill(r, c, &in)
		m.renderWhat(w, r, c, http.StatusOK, 0, in, counts, errs, key, -1)
		return
	}
	camp, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	in, key := camp.CampaignInput, ""
	if from != "" {
		// The model replaces the gifts and the words; the players and the date already chosen stay.
		start, k := m.startOf(r, c, from)
		if k != "" {
			key, in.Title, in.Description, in.Rewards = k, start.Title, start.Description, start.Rewards
			in.TitleFR, in.DescriptionFR = start.TitleFR, start.DescriptionFR
			if in.Target.Undecided {
				in.Target = start.Target
			}
		}
	}
	m.renderWhat(w, r, c, http.StatusOK, camp.ID, in, nil, nil, key, -1)
}

// giftAliases are the short names other pages may give a kind of gift.
var giftAliases = map[string]string{"ticket": "summon_ticket_v2", "selector": "selector_ticket", "token": "event_token", "key": "dungeon_key", "weapon": "summoner_arm"}

// prefill puts in the first step what another page gives in the address (docs/web/gifts.md
// § "Opening the journey filled in"): a gift (kind, id or ticket, count), title, message (or
// text), their French (title_fr, message_fr), player. The gift replaces those of the model, the
// rest its words and its players;
// nothing is written. What does not hold shows as an error next to its field.
func (m *module) prefill(r *http.Request, c *webadmin.Ctx, in *admincore.CampaignInput) (counts []string, errs errList) {
	q := r.URL.Query()
	get := func(names ...string) string {
		for _, n := range names {
			if v := strings.TrimSpace(q.Get(n)); v != "" {
				return v
			}
		}
		return ""
	}
	kind, id := get("kind"), get("id", "ticket")
	if a, ok := giftAliases[kind]; ok {
		kind = a
	}
	if _, ok := admincore.FindGiftKind(kind); ok {
		in.Rewards, counts = m.parseLots(url.Values{"lot0_type": {kind}, "lot0_id": {id}, "lot0_n": {get("count")}}, c, -1, &errs)
		if counts[0] == "" {
			counts[0] = "1"
		}
	}
	// A title or a message given in English alone also sets aside the French of the model, which
	// says something else.
	if v := get("title"); v != "" {
		in.Title, in.TitleFR = web.Shorten(79, v), ""
	}
	if v := get("message", "text"); v != "" {
		in.Description, in.DescriptionFR = web.Shorten(199, v), ""
	}
	if v := get("title_fr"); v != "" {
		in.TitleFR = web.Shorten(79, v)
	}
	if v := get("message_fr", "text_fr"); v != "" {
		in.DescriptionFR = web.Shorten(199, v)
	}
	if t, ok := m.onePlayer(r, get("player")); ok {
		in.Target = t
	}
	return counts, errs
}

// onePlayer returns the target that names player id, Sandbox included when they are in that
// mode; false: nobody has this id, and the second step will ask.
func (m *module) onePlayer(r *http.Request, id string) (admincore.CampaignTarget, bool) {
	if id = strings.TrimSpace(id); id == "" || len(id) > 64 {
		return admincore.CampaignTarget{}, false
	}
	for _, sandbox := range []bool{false, true} {
		t := admincore.CampaignTarget{IDs: []string{id}, Sandbox: sandbox}
		if p, err := m.core.PreviewCampaign(r.Context(), t, 0); err == nil && p.Total == 1 {
			return t, true
		}
	}
	return admincore.CampaignTarget{}, false
}

func (m *module) saveWhat(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	var id int64
	in, template := m.startOf(r, c, r.PostFormValue("template"))
	if r.PathValue("id") != "" {
		camp, ok := m.draft(w, r, c)
		if !ok {
			return
		}
		id = camp.ID
		if !camp.Target.Undecided {
			in.Target = camp.Target
		}
		in.ScheduledAt, in.Repeat = camp.ScheduledAt, camp.Repeat
	}
	if t, ok := m.onePlayer(r, r.PostFormValue("player")); ok && id == 0 {
		in.Target = t
	}
	op, drop := r.PostFormValue("op"), -1
	if n, ok := strings.CutPrefix(op, "remove:"); ok {
		drop, _ = strconv.Atoi(n)
	}
	var errs errList
	in.Title, in.Description = strings.TrimSpace(r.PostFormValue("title")), strings.TrimSpace(r.PostFormValue("description"))
	in.TitleFR, in.DescriptionFR = strings.TrimSpace(r.PostFormValue("title_fr")), strings.TrimSpace(r.PostFormValue("description_fr"))
	var counts []string
	in.Rewards, counts = m.parseLots(r.PostForm, c, drop, &errs)
	if reading(op) {
		focus := -1
		if name, ok := strings.CutPrefix(op, "add:"); ok {
			in.Rewards, counts, focus = addLot(in.Rewards, counts, name)
			if focus < 0 {
				errs = errList{{"add-gift", c.T("A campaign carries %d gifts at most.", admincore.MaxCampaignRewards)}}
			} else {
				errs = nil
			}
		} else {
			errs = nil
		}
		m.renderWhat(w, r, c, http.StatusOK, id, in, counts, errs, template, focus)
		return
	}
	_, problems := admincore.CheckCampaign(in)
	for _, p := range problems {
		field := p.Field
		if rest, ok := strings.CutPrefix(field, "reward-"); ok {
			field = "add-gift"
			if len(in.Rewards) > 0 && len(in.Rewards) <= admincore.MaxCampaignRewards {
				if errs.For("lot"+rest+"_id") != "" || errs.For("lot"+rest+"_n") != "" {
					continue
				}
				field = "lot" + rest + "_n"
			}
		}
		if errs.For(field) == "" {
			errs.add(field, c.Text(p.Msg))
		}
	}
	if len(errs) > 0 {
		m.renderWhat(w, r, c, http.StatusUnprocessableEntity, id, in, counts, errs, template, -1)
		return
	}
	m.store(w, r, c, id, in, "/who")
}

// addLot adds a row; a currency already there is not added twice, its row is returned. -1: the
// campaign is full.
func addLot(rewards []admincore.CampaignReward, counts []string, name string) ([]admincore.CampaignReward, []string, int) {
	kind, ok := admincore.FindGiftKind(name)
	if !ok {
		return rewards, counts, len(rewards) - 1
	}
	for i, rw := range rewards {
		if rw.Type == name && !kind.NeedsID {
			return rewards, counts, i
		}
	}
	if len(rewards) >= admincore.MaxCampaignRewards {
		return rewards, counts, -1
	}
	n := int64(1)
	if name == "zel" || name == "karma" {
		n = 10000
	}
	return append(rewards, admincore.CampaignReward{Type: name, Count: n}), append(counts, itoa(n)), len(rewards)
}

// ---- Who -----------------------------------------------------------------------------------

const (
	weekDays = 7
	awayDays = 30
)

// audiences are the ready-made ones.
var audiences = []struct {
	ID          string
	Label, Note i18n.Msg
	Target      admincore.CampaignTarget
}{
	{"all", tr.N("All players"), i18n.Msg{}, admincore.CampaignTarget{All: true}},
	{"active", tr.N("Active this week"), tr.N("Seen in the game in the last 7 days"), admincore.CampaignTarget{ActiveDays: weekDays}},
	{"new", tr.N("New players"), tr.N("Registered less than 7 days ago"), admincore.CampaignTarget{NewDays: weekDays}},
	{"away", tr.N("Away for 30 days"), tr.N("Not seen in the game for 30 days"), admincore.CampaignTarget{InactiveDays: awayDays}},
	{"one", tr.N("One player"), tr.N("By name or id"), admincore.CampaignTarget{}},
	{"list", tr.N("A list of players"), tr.N("Ids or Friend IDs, one per line"), admincore.CampaignTarget{}},
	{"filters", tr.N("By criteria"), tr.N("Level, activity, registration, account"), admincore.CampaignTarget{}},
}

// choiceOf returns the choice of the page that says target t; "": not chosen yet.
func choiceOf(t admincore.CampaignTarget) string {
	bare := t
	bare.Sandbox, bare.Model, bare.IDs = false, false, nil
	plain := func(a admincore.CampaignTarget) bool {
		x, _ := json.Marshal(a)
		y, _ := json.Marshal(bare)
		return string(x) == string(y)
	}
	switch {
	case t.Undecided:
		return ""
	case len(t.IDs) == 1 && plain(admincore.CampaignTarget{}):
		return "one"
	case len(t.IDs) > 0 && plain(admincore.CampaignTarget{}):
		return "list"
	case len(t.IDs) == 0:
		for _, a := range audiences[:4] {
			if plain(a.Target) {
				return a.ID
			}
		}
	}
	return "filters"
}

type audienceCard struct {
	ID, Label, Note string
	Counted         bool
	N               int
	Checked         bool
}

type whoView struct {
	journeyView
	Cards                         []audienceCard
	Player, IDs                   string
	MinLevel, MaxLevel            string
	ActiveDays, InactiveDays, New string
	RegAfter, RegBefore           string
	WithAccount, Sandbox          bool
	Unknown                       []string
}

func (m *module) renderWho(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, camp admincore.Campaign, choice string, typed url.Values, errs errList) {
	t := camp.Target
	a, err := m.audience(r, t)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := whoView{journeyView: m.journey(c, camp.ID, camp.CampaignInput, a, stepWho), IDs: strings.Join(t.IDs, "\n"), MinLevel: show(t.MinLevel),
		MaxLevel: show(t.MaxLevel), ActiveDays: show(t.ActiveDays), InactiveDays: show(t.InactiveDays), New: show(t.NewDays), RegAfter: localTime(t.RegisteredAfter),
		RegBefore: localTime(t.RegisteredBefore), WithAccount: t.WithAccount, Sandbox: t.Sandbox, Unknown: a.Unknown}
	if len(t.IDs) == 1 {
		v.Player = t.IDs[0]
	}
	if typed != nil { // as typed, errors included
		v.Player, v.IDs, v.MinLevel, v.MaxLevel = typed.Get("player"), typed.Get("ids"), typed.Get("min_level"), typed.Get("max_level")
		v.ActiveDays, v.InactiveDays, v.New = typed.Get("active_days"), typed.Get("inactive_days"), typed.Get("new_days")
		v.RegAfter, v.RegBefore = typed.Get("registered_after"), typed.Get("registered_before")
		v.WithAccount, v.Sandbox = typed.Get("with_username") == "1", typed.Get("sandbox") == "1"
	}
	v.Errors = errs
	if choice == "" {
		choice = "all"
	}
	for i, x := range audiences {
		card := audienceCard{ID: x.ID, Label: c.Text(x.Label), Note: c.Text(x.Note), Checked: x.ID == choice}
		if i < 4 {
			target := x.Target
			target.Sandbox = v.Sandbox
			p, err := m.core.PreviewCampaign(r.Context(), target, 0)
			if err != nil {
				m.fail(w, r, c, err)
				return
			}
			card.Counted, card.N = true, p.Total
		}
		v.Cards = append(v.Cards, card)
	}
	m.renderStep(w, r, c, status, "who", v.journeyView, v, c.T("The numbers are those of right now. The server counts again when the gift goes out."))
}

func (m *module) who(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	camp, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	choice := choiceOf(camp.Target)
	if choice == "" {
		camp.Target = admincore.CampaignTarget{All: true}
	}
	m.renderWho(w, r, c, http.StatusOK, camp, choice, nil, nil)
}

func (m *module) saveWho(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	camp, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	_ = r.ParseForm()
	choice := r.PostFormValue("audience")
	target, errs := parseTarget(r, c, choice)
	camp.Target = target
	checked, problems := admincore.CheckCampaign(camp.CampaignInput)
	for _, p := range problems {
		field := p.Field
		switch {
		case field == "target":
			field = "aud-" + choice
			switch choice {
			case "one":
				field, p.Msg = "player", tr.N("Choose the player.")
			case "list":
				field, p.Msg = "ids", tr.N("Type at least one id.")
			case "filters":
				p.Msg = tr.N("Fill in at least one criterion.")
			default:
				p.Msg = tr.N("Choose who receives the gift.")
				field = "aud-all"
			}
		case field == "registered":
			field = "registered_after"
		case field == "ids" && choice == "one":
			field = "player"
		}
		if errs.For(field) == "" {
			errs.add(field, c.Text(p.Msg))
		}
	}
	if reading(r.PostFormValue("op")) {
		if camp.Target = checked.Target; slices.ContainsFunc(problems, func(p admincore.FieldProblem) bool { return p.Field == "target" }) {
			camp.Target = admincore.CampaignTarget{Undecided: true} // nothing filled in yet: not everyone
		}
		m.renderWho(w, r, c, http.StatusOK, camp, choice, r.PostForm, nil)
		return
	}
	if len(errs) == 0 && choice == "one" {
		if p, err := m.core.PreviewCampaign(r.Context(), checked.Target, 0); err != nil {
			m.fail(w, r, c, err)
			return
		} else if len(p.Unknown) > 0 {
			errs.add("player", c.T("No player has this id."))
		} else if p.Total == 0 {
			errs.add("player", c.T("This player is in Sandbox mode: tick the box below to include them."))
		}
	}
	if len(errs) > 0 {
		m.renderWho(w, r, c, http.StatusUnprocessableEntity, camp, choice, r.PostForm, errs)
		return
	}
	m.store(w, r, c, camp.ID, camp.CampaignInput, "/when")
}

// parseTarget reads the target of the choice made; the fields of the other choices do not count.
func parseTarget(r *http.Request, c *webadmin.Ctx, choice string) (t admincore.CampaignTarget, errs errList) {
	get := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	for _, a := range audiences[:4] {
		if a.ID == choice {
			t = a.Target
		}
	}
	t.Sandbox = get("sandbox") == "1"
	if choice == "one" {
		if id := get("player"); id != "" {
			t.IDs = []string{id}
		}
		return t, errs
	}
	if choice != "list" && choice != "filters" {
		return t, errs
	}
	for _, id := range strings.FieldsFunc(r.PostFormValue("ids"), func(ch rune) bool { return ch == '\n' || ch == '\r' || ch == ',' || ch == ';' }) {
		if id = strings.TrimSpace(id); id != "" {
			t.IDs = append(t.IDs, id)
		}
	}
	if choice == "list" {
		return t, errs
	}
	number := func(field string) int64 {
		n, ok := wholeNumber(get(field))
		if !ok {
			errs.add(field, c.T("A whole number, or nothing."))
		}
		return n
	}
	t.MinLevel, t.MaxLevel = number("min_level"), number("max_level")
	t.ActiveDays, t.InactiveDays, t.NewDays = number("active_days"), number("inactive_days"), number("new_days")
	t.WithAccount = get("with_username") == "1"
	date := func(field string) int64 {
		text := get(field)
		if text == "" {
			return 0
		}
		at, err := time.ParseInLocation(localLayout, text, gme.LocalZone())
		if err != nil {
			errs.add(field, c.T("A date and a time, or nothing."))
			return 0
		}
		return at.Unix()
	}
	t.RegisteredAfter, t.RegisteredBefore = date("registered_after"), date("registered_before")
	return t, errs
}

// ---- When ----------------------------------------------------------------------------------

type whenView struct {
	journeyView
	Rhythm     string // now, once, series
	Day, Time  string
	Every      string
	Times      string
	Dates      []string
	More       string // what follows the dates listed
	Zone       string // "CET"
	RhythmList []rhythmCard
	EveryList  []choice
}

type rhythmCard struct {
	ID, Label, Note string
	Checked         bool
}

type choice struct {
	Value, Label string
	Selected     bool
}

func (m *module) renderWhen(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, camp admincore.Campaign, rhythm string, typed url.Values, errs errList) {
	a, err := m.audience(r, camp.Target)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := whenView{journeyView: m.journey(c, camp.ID, camp.CampaignInput, a, stepWhen), Rhythm: rhythm}
	v.Zone, _ = gme.ZoneAbbrev(max(camp.ScheduledAt, m.now().Unix()))
	v.Instant = instantOf(camp.ScheduledAt)
	v.Day, v.Time = localParts(camp.ScheduledAt)
	s := seriesOf(camp.ScheduledAt, camp.Repeat)
	v.Every = s.Every
	if s.Total > 0 {
		v.Times = strconv.Itoa(s.Total)
	}
	if camp.ScheduledAt == 0 {
		// A proposal: tomorrow at 18:00.
		v.Day, v.Time = gme.GameTime(m.now().Unix()).AddDate(0, 0, 1).Format(time.DateOnly), "18:00"
	}
	if typed != nil {
		v.Day, v.Time, v.Every, v.Times = typed.Get("day"), typed.Get("time"), typed.Get("every"), typed.Get("times")
	}
	if v.Every == "" {
		v.Every = admincore.CampaignWeekly
	}
	for _, d := range s.Dates {
		v.Dates = append(v.Dates, upperFirst(m.longDate(c, d)))
	}
	switch rest := s.Total - len(s.Dates); {
	case len(s.Dates) == 0:
	case s.Total == 0:
		v.More = c.T("and so on, until you stop the series")
	case rest > 0:
		v.More = c.T("and %d more, the last one %s", rest, m.longDate(c, s.Last))
	default:
		v.More = c.T("then it stops")
	}
	for _, x := range []struct {
		id          string
		label, note i18n.Msg
	}{{"now", tr.N("Right away"), tr.N("When you confirm, at the next step")}, {"once", tr.N("Once##rhythm"), tr.N("On the date you choose")},
		{"series", tr.N("As a series"), tr.N("Every day, week or month, with an end or not")}} {
		v.RhythmList = append(v.RhythmList, rhythmCard{ID: x.id, Label: c.Text(x.label), Note: c.Text(x.note), Checked: x.id == rhythm})
	}
	for _, e := range []struct {
		value string
		label i18n.Msg
	}{{admincore.CampaignDaily, tr.N("Day")}, {admincore.CampaignWeekly, tr.N("Week")}, {admincore.CampaignMonthly, tr.N("Month")}} {
		v.EveryList = append(v.EveryList, choice{e.value, c.Text(e.label), e.value == v.Every})
	}
	v.Errors = errs
	m.renderStep(w, r, c, status, "when", v.journeyView, v, c.T("The hours are those of the server. Yours show next to them."))
}

func rhythmOf(in admincore.CampaignInput) string {
	switch {
	case in.ScheduledAt == 0:
		return "now"
	case in.Repeat == admincore.CampaignOnce:
		return "once"
	}
	return "series"
}

func (m *module) when(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	camp, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	if camp.Target.Undecided {
		http.Redirect(w, r, basePath(camp.ID)+"/who", http.StatusSeeOther)
		return
	}
	m.renderWhen(w, r, c, http.StatusOK, camp, rhythmOf(camp.CampaignInput), nil, nil)
}

func (m *module) saveWhen(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	camp, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	_ = r.ParseForm()
	rhythm := r.PostFormValue("rhythm")
	var errs errList
	camp.ScheduledAt, camp.Repeat, errs = m.parseWhen(r, c, rhythm)
	if len(errs) == 0 {
		if _, problems := admincore.CheckCampaign(camp.CampaignInput); len(problems) > 0 {
			errs.add("day", c.Text(problems[0].Msg))
		}
	}
	if reading(r.PostFormValue("op")) {
		if len(errs) > 0 {
			camp.Repeat = ""
		}
		m.renderWhen(w, r, c, http.StatusOK, camp, rhythm, r.PostForm, nil)
		return
	}
	if len(errs) > 0 {
		m.renderWhen(w, r, c, http.StatusUnprocessableEntity, camp, rhythm, r.PostForm, errs)
		return
	}
	m.store(w, r, c, camp.ID, camp.CampaignInput, "/check")
}

func (m *module) parseWhen(r *http.Request, c *webadmin.Ctx, rhythm string) (at int64, repeat string, errs errList) {
	get := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	switch rhythm {
	case "now":
		return 0, "", nil
	case "once", "series":
	default:
		errs.add("rhythm-now", c.T("Choose when the gift goes out."))
		return 0, "", errs
	}
	day, err := time.ParseInLocation(time.DateOnly, get("day"), gme.LocalZone())
	if err != nil {
		errs.add("day", c.T("Choose the day."))
	}
	clock, err2 := time.Parse("15:04", get("time"))
	if err2 != nil {
		errs.add("time", c.T("Choose the hour."))
	}
	if len(errs) > 0 {
		return 0, "", errs
	}
	at = time.Date(day.Year(), day.Month(), day.Day(), clock.Hour(), clock.Minute(), 0, 0, gme.LocalZone()).Unix()
	if at <= m.now().Unix() {
		errs.add("day", c.T("This date has passed: choose a later one, or send right away."))
	}
	if rhythm == "once" {
		return at, "", errs
	}
	every := get("every")
	switch every {
	case admincore.CampaignDaily, admincore.CampaignWeekly, admincore.CampaignMonthly:
	default:
		errs.add("every", c.T("Choose a day, a week or a month."))
		return at, "", errs
	}
	n, ok := wholeNumber(get("times"))
	if !ok || n > seriesMax || (n == 0 && get("times") != "") {
		errs.add("times", c.T("A number from 1 to %d, or nothing for a series without an end.", seriesMax))
		return at, every, errs
	}
	if n > 0 {
		return at, admincore.CampaignRepeatUntil(every, lastOf(at, every, int(n))), errs
	}
	return at, every, errs
}

// ---- Check ---------------------------------------------------------------------------------

// warning is a finding of the review, in plain words, with its choices.
type warning struct {
	Urgent      bool
	Info        bool // good to know, nothing to fix
	Title, Text string
	Fix, FixTo  string
	Keep        string // address of "It is intended"; "": no such choice
}

type totalCard struct{ Src, Icon, Label, Total string }

type checkView struct {
	journeyView
	ID         int64
	Seen       string // what the page shows: the sending is refused if the draft changed since
	Warnings   []warning
	Blocked    *warning // what prevents the sending
	Totals     []totalCard
	Total      int
	Scheduled  bool
	Label      string // of the only filled button
	Note       string
	Tested     string // name of the player who has just received the test
	TestGifts  int
	Player     string
	TestError  string
	Kept       bool
	EffectNote string
}

// fingerprint is what the page read back, to refuse a draft changed since.
func fingerprint(in admincore.CampaignInput) string {
	if in.Description == admincore.DefaultGiftText { // as in draft
		in.Description = ""
	}
	b, _ := json.Marshal(in)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// review calls the diagnostics (internal/diag), the same as the MCP tool campaign_review.
func (m *module) review(r *http.Request, in admincore.CampaignInput) (diag.CampaignReview, error) {
	return m.diag.CampaignInputReview(r.Context(), in, m.now())
}

func (m *module) warnings(c *webadmin.Ctx, base string, rv diag.CampaignReview, ok []string) (out []warning) {
	for _, f := range rv.Findings {
		w := warning{Urgent: f.Severity == diag.Urgent, Info: f.Severity == diag.Info}
		switch f.Code {
		case "campaign.no_audience":
			w.Title, w.Text = c.T("Nobody would receive it"), c.T("No player matches your choice right now.")
			w.Fix, w.FixTo = c.T("Change the players"), base+"/who"
		case "campaign.start_past":
			w.Title, w.Text = c.T("The date has passed"), c.T("It was set for %s.", m.longDate(c, int64(f.Facts.At)))
			w.Fix, w.FixTo = c.T("Change the date"), base+"/when"
		case "campaign.unknown_players":
			ids := make([]string, 0, len(f.Facts.Items))
			for _, x := range f.Facts.Items[:min(len(f.Facts.Items), 10)] {
				ids = append(ids, x.ID)
			}
			w.Title = tr.Plural(c.Lang, int(f.Facts.Count), "1 id of the list matches nobody", "%d ids of the list match nobody", f.Facts.Count)
			w.Text = c.T("They will be left out: %s.", strings.Join(ids, ", "))
			w.Fix, w.FixTo = c.T("Fix the list"), base+"/who"
		case "campaign.above_usual":
			id := ""
			if len(f.Facts.Items) > 0 {
				id = f.Facts.Items[0].ID
			}
			key := f.Facts.Reason + ":" + id
			if slices.Contains(ok, key) {
				continue
			}
			name := strings.ToLower(c.Text(familyLabels[f.Facts.Reason].Label))
			if n := m.rewardName(f.Facts.Reason, id); n != "" {
				name = n
			}
			w.Title = c.T("%s times the usual amount: %s", i18n.Num(int64(f.Facts.Factor+0.5)), name)
			w.Text = c.T("This campaign gives %s in all. Your past ones gave about %s.", i18n.Num(f.Facts.Count), i18n.Num(f.Facts.Total))
			w.Fix, w.FixTo = c.T("Change the quantity"), base+"/edit"
			w.Keep = base + "/check?" + url.Values{"ok": append(append([]string(nil), ok...), key)}.Encode()
		case "campaign.invalid":
			w.Title = c.T("The server would refuse it") // the reasons are added by renderCheck
			w.Fix, w.FixTo = c.T("Fix the gifts"), base+"/edit"
		case "campaign.french_missing", "campaign.french_partial":
			w.Title = tr.Plural(c.Lang, int(f.Facts.Count), "1 of these players has the game in French", "%d of these players have the game in French", f.Facts.Count)
			switch {
			case f.Code == "campaign.french_missing":
				w.Text = c.T("They will read the message and the title in English.")
			case len(f.Facts.Items) > 0 && f.Facts.Items[0].ID == "title_fr":
				w.Text = c.T("They will read the message in French, and the title of the notification in English.")
			default:
				w.Text = c.T("They will read the title of the notification in French, and the message in English.")
			}
			w.Fix, w.FixTo = c.T("Write the French"), base+"/edit"
		default:
			continue
		}
		out = append(out, w)
	}
	return out
}

func (m *module) renderCheck(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, camp admincore.Campaign, problem string, testError string) {
	a, err := m.audience(r, camp.Target)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	rv, err := m.review(r, camp.CampaignInput)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	q := r.URL.Query()
	base := basePath(camp.ID)
	v := checkView{journeyView: m.journey(c, camp.ID, camp.CampaignInput, a, stepCheck), ID: camp.ID, Seen: fingerprint(camp.CampaignInput),
		Total: a.N, Scheduled: camp.ScheduledAt > 0, Player: q.Get("tested"), TestError: testError, Kept: q.Get("kept") == "1"}
	v.Instant = instantOf(camp.ScheduledAt)
	for _, x := range m.warnings(c, base, rv, q["ok"]) {
		if x.Text == "" { // campaign.invalid: the reasons, in the reader's language
			_, problems := admincore.CheckCampaign(camp.CampaignInput)
			why := make([]string, 0, len(problems))
			for _, p := range problems {
				why = append(why, c.Text(p.Msg))
			}
			x.Text = strings.Join(why, " ")
		}
		if x.Urgent && v.Blocked == nil {
			b := x
			v.Blocked = &b
		}
		v.Warnings = append(v.Warnings, x)
	}
	for _, t := range rv.Totals {
		card := totalCard{Label: c.Text(familyLabels[t.Type].Label), Total: web.Number(c.Lang, t.Total)}
		if n := m.rewardName(t.Type, t.ID); n != "" {
			card.Label = n
		}
		card.Src, card.Icon = m.rewardArt(t.Type, t.ID)
		v.Totals = append(v.Totals, card)
	}
	if v.Player != "" {
		if name, err := m.core.PlayerName(r.Context(), v.Player); err == nil {
			if v.Tested = name; name == "" {
				v.Tested = v.Player
			}
		}
	}
	if testError != "" {
		v.Player = strings.TrimSpace(r.PostFormValue("player"))
	}
	switch {
	case !v.Scheduled:
		v.Label = c.T("Send now to %s", a.words(c))
		v.Note = c.T("Once sent, you can only take back the gifts not claimed yet.")
		v.EffectNote = c.T("The gift goes to the Presents box right away, without a restart. A player already in the game sees it at their next login.")
	case camp.Repeat != admincore.CampaignOnce:
		v.Label = c.T("Schedule the series from %s", shortDate(c, camp.ScheduledAt))
	default:
		v.Label = c.T("Schedule for %s", shortDate(c, camp.ScheduledAt))
	}
	if v.Scheduled {
		v.Note = c.T("You can cancel until %s.", shortDate(c, camp.ScheduledAt))
		v.EffectNote = c.T("The gift goes out on time, without a restart. A player already in the game sees it at their next login.")
	}
	line, mood := c.T("Read the sentence word for word: it is exactly what will happen."), web.MoodNeutral
	if slices.ContainsFunc(v.Warnings, func(w warning) bool { return !w.Info }) {
		line, mood = c.T("One point deserves a look before it goes out."), web.MoodWorried
	}
	p := m.page(r, c, c.T("Give a gift"), web.Crumb{Label: c.T("Give a gift")})
	p.Lead, p.Problem = c.T("A campaign in four steps. You read it back before it goes out."), problem
	webadmin.Guide(p, line, mood)
	p.Data = v
	m.render(w, r, status, "check", p)
}

func (m *module) check(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	camp, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	if camp.Target.Undecided {
		http.Redirect(w, r, basePath(camp.ID)+"/who", http.StatusSeeOther)
		return
	}
	m.renderCheck(w, r, c, http.StatusOK, camp, "", "")
}

func (m *module) sendTest(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	camp, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	player := strings.TrimSpace(r.PostFormValue("player"))
	if player == "" {
		m.renderCheck(w, r, c, http.StatusUnprocessableEntity, camp, "", c.T("Choose the player who receives the test."))
		return
	}
	res, err := m.core.SendCampaignTest(r.Context(), actorOf(c), camp.ID, player)
	switch e := admincore.AsError(err); {
	case err == nil:
		http.Redirect(w, r, basePath(camp.ID)+"/check?tested="+url.QueryEscape(res.PlayerID), http.StatusSeeOther)
	case e == admincore.ErrNoPlayer:
		m.renderCheck(w, r, c, http.StatusUnprocessableEntity, camp, "", c.T("No player has this id."))
	case e != nil:
		m.renderCheck(w, r, c, http.StatusUnprocessableEntity, camp, "", c.T("Rejected: %s.", c.Localize(e)))
	default:
		m.fail(w, r, c, err)
	}
}

// keep saves a copy of the campaign as a model: a draft marked so, that is never sent.
func (m *module) keep(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := m.campaignID(w, r, c)
	if !ok {
		return
	}
	camp, err := m.core.Campaign(r.Context(), id)
	if err == admincore.ErrNoCampaign {
		m.notFound(w, r, c)
		return
	}
	if err == nil && !camp.Target.Model {
		in := camp.CampaignInput
		in.ScheduledAt, in.Repeat, in.Target.Model = 0, "", true
		_, err = m.core.SaveCampaign(r.Context(), actorOf(c), 0, in)
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	to := "/next"
	if camp.State == admincore.CampaignDraft {
		to = "/check"
	}
	http.Redirect(w, r, basePath(id)+to+"?kept=1", http.StatusSeeOther)
}

func (m *module) resume(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	camp, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	to := "/check"
	switch {
	case camp.Target.Undecided:
		to = "/who"
	case camp.ScheduledAt <= m.now().Unix(): // no date yet, or one that has passed
		to = "/when"
	}
	http.Redirect(w, r, basePath(camp.ID)+to, http.StatusSeeOther)
}

// ---- And now? ------------------------------------------------------------------------------

// task is a link of "And now?" (template c-task).
type task struct{ Href, Icon, Title, Text string }

// tellTasks lead to the announcement and to the notification of a campaign, already written
// from it. The name of the campaign stays out: players do not see it.
func (m *module) tellTasks(c *webadmin.Ctx, camp admincore.Campaign, one string) []task {
	what := m.giftsWords(c, camp.Rewards)
	title, text := c.T("A gift for you"), c.T("A gift is waiting for you: %s. Open your Presents box to claim it!", what)
	if one == "" && !camp.Target.All {
		text = c.T("Some of you have a gift waiting: %s. Open your Presents box to see if you are among them!", what)
	}
	q := url.Values{"title": {title}, "text": {text}}
	later := camp.State == admincore.CampaignScheduled
	if later {
		q.Set("start", localTime(camp.ScheduledAt))
	}
	link := func(path string, more ...string) string {
		x := url.Values{}
		for k, v := range q {
			x[k] = v
		}
		for i := 0; i < len(more); i += 2 {
			x.Set(more[i], more[i+1])
		}
		return path + "?" + x.Encode()
	}
	news, push := c.Account.Can(adminauth.PermContentWrite), c.Account.Can(adminauth.PermPlayersWrite)
	var out []task
	if one != "" {
		if push { // a notification to one player cannot be planned
			q.Del("start")
			t := task{link("/notifications", "category", "gift", "to", "one", "player", camp.Target.IDs[0]), "smartphone", c.T("Send them a notification"), c.T("The text is already written. It goes to their phone only.")}
			if later {
				t.Text = c.T("The text is already written. Send it once the gift has gone out: a notification leaves at once.")
			}
			out = append(out, t)
		}
		return out
	}
	if news {
		t := task{link("/news/announce", "model", "gift", "push", "0"), "megaphone", c.T("Announce it in the news"), c.T("The text is already written: read it, then publish it.")}
		if later {
			t.Text = c.T("The text is already written, and the date is the same.")
		}
		out = append(out, t)
	}
	switch {
	case later && news && push:
		out = append(out, task{link("/news/announce", "model", "gift", "news", "0", "push", "1"), "smartphone", c.T("Plan a notification"), c.T("On the phones of your players, when the gift goes out")})
	case !later && push:
		out = append(out, task{link("/notifications", "category", "gift", "to", "all"), "smartphone", c.T("Send a notification"), c.T("To the phones of your players")})
	}
	return out
}

type nextView struct {
	ID        int64
	Base      string
	Scheduled bool
	Read      i18n.Msg
	Sent      i18n.Msg
	Note      string
	CanWrite  bool
	Kept      bool
	Tasks     []task
	Phone     phoneView
	Instant   instant
	Script    string
}

func (m *module) next(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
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
	case camp.State != admincore.CampaignScheduled && camp.State != admincore.CampaignRunning && camp.State != admincore.CampaignDone:
		http.Redirect(w, r, basePath(id), http.StatusSeeOther)
		return
	}
	a, err := m.audience(r, camp.Target)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := nextView{ID: id, Base: basePath(id), Scheduled: camp.State == admincore.CampaignScheduled, CanWrite: c.Account.Can(adminauth.PermContentWrite),
		Kept: r.URL.Query().Get("kept") == "1", Phone: m.phone(c, camp.CampaignInput), Script: journeyJSURL}
	one := ""
	if choiceOf(camp.Target) == "one" {
		one = a.words(c)
	}
	v.Tasks = append(m.tellTasks(c, camp, one), task{"/calendar", "calendar-days", c.T("See the calendar"), c.T("Everything that goes on around it")})
	if v.CanWrite {
		v.Tasks = append(v.Tasks, task{"/gifts/new?template=" + itoa(id), "copy", c.T("Give the same again"), c.T("A new draft with these gifts and this message")})
	}
	title := c.T("Your gift is on its way")
	if v.Scheduled {
		title, v.Instant = c.T("Your gift is scheduled"), instantOf(camp.ScheduledAt)
		v.Read = m.readback(c, camp.CampaignInput, a)
		v.Note = c.T("You can cancel until %s. The server sends it by itself: you have nothing more to do.", shortDate(c, camp.ScheduledAt))
	} else {
		v.Sent = tr.M("<strong>%s</strong> to <strong>%s</strong>.", m.giftsWords(c, camp.Rewards), a.words(c))
		v.Note = c.T("Gifts already claimed stay with the players. The others can still be taken back from the page of the campaign.")
	}
	p := m.page(r, c, title, web.Crumb{Label: camp.Title, Href: v.Base}, web.Crumb{Label: c.T("And now?")})
	line := c.T("Well done! Tell the players, so that they open their Presents box.")
	if one != "" {
		line = c.T("Well done! The Presents box of %s is where it lands.", one)
	}
	webadmin.Guide(p, line, web.MoodHappy)
	p.Data = v
	m.render(w, r, http.StatusOK, "next", p)
}
