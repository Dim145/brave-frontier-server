package news

// "Announce something" (docs/web/news.md): one journey, what → where → when → check → and now?
// Each step writes the draft (internal/announce), so that it can be left and taken up again;
// players see nothing before the last button.

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/announce"
	"bfserver/internal/diag"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/push"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const announcePath = "/news/announce"

//go:embed announce.js
var announceJS []byte

var announceJSURL = func() string {
	sum := sha256.Sum256(announceJS)
	return announcePath + "/announce.js?v=" + hex.EncodeToString(sum[:4])
}()

// AnnounceScript is the address of the script, for the page of the notifications too.
func AnnounceScript() string { return announceJSURL }

func (m *module) announceScript(w http.ResponseWriter, _ *http.Request, _ *webadmin.Ctx) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write(announceJS)
}

// model is a text to start from, in English and in French: each player reads the one of their
// game, and the operator corrects both.
type model struct {
	Key         string
	Label, Note i18n.Msg
	Icon        string
	Title, Body i18n.Msg
	Category    push.Category
	Push        bool
}

var models = []model{
	{"maintenance", tr.N("Maintenance"), tr.N("The server stops for a while"), "timer", tr.N("Scheduled maintenance"),
		tr.N("The server will be down for maintenance.\n\n- **Start:** \n- **Expected end:** \n\nFinish your quest before it starts. Thank you for your patience!"), push.Server, true},
	{"event", tr.N("New event"), tr.N("A dungeon or an event opens"), "flag", tr.N("A new event is open"),
		tr.N("A new event awaits you in the Vortex!\n\n- **Until:** \n- **Rewards:** \n\nGood luck, Summoners!"), push.Event, false},
	{"gate", tr.N("New summon gate"), tr.N("Units to summon, for some days"), "sparkles", tr.N("New summon gate##announcement"),
		tr.N("A new gate has opened.\n\n- **Featured units:** \n- **Until:** "), push.Event, false},
	{"gift", tr.N("Gift for everyone"), tr.N("Something waits in the present box"), "gift", tr.N("A gift for you"),
		tr.N("A gift is waiting for you in your Presents box.\n\nThank you for playing with us!"), push.Gift, true},
}

// kind is a kind of notification, as the player finds it in the settings of the phone.
type kind struct {
	Key   string
	Label i18n.Msg
}

// Kinds returns the kinds of notification with their name in the reader's language.
func Kinds(lang string) (out [][2]string) {
	for _, k := range kinds {
		out = append(out, [2]string{k.Key, k.Label.In(lang)})
	}
	return out
}

var kinds = []kind{{string(push.Event), tr.N("Event")}, {string(push.Gift), tr.N("Gift##notification")}, {string(push.Server), tr.N("Server (maintenance)")},
	{string(push.Raid), tr.N("Raid")}, {string(push.Friend), tr.N("Friends")}}

type announceView struct {
	Step     string // what, where, when, check, done
	Steps    []web.Step
	A        *announce.Announcement
	N        push.Notification // what the phones show
	Path     string            // the draft's address ("" while it is new)
	Script   string
	Models   []model
	Kinds    []kind
	Start    string // datetime-local
	End      string
	Later    bool // starts at a date
	StartMin string
	Errors   []fieldErr
	Problem  string
	CanPush  bool // the account may write to players
	HasGame  bool
	Src      string // address of the picture ("": none, or missing)

	Reach    *diag.Reach
	ReachSum string
	Read     string
	ReadPush string
	Checks   []web.Check
	Ready    bool
	Seen     string // fingerprint of what the check page reads back
	Button   string
	Effect   string
	Counts   []string // what became of the notification, per result
	PushLine string
	Live     bool
	Next     []nextTask
	PushFR   push.Text  // the French words of the notification, given or taken from the news
	NotifFR  *push.Text // what the phones show to a player whose game is in French; nil: the English
	InFrench bool       // the news have a French version
	FROpen   bool       // the French fields are unfolded
}

// nextTask is a link of "And now?" (template c-task).
type nextTask struct{ Href, Icon, Title, Text string }

// nextTasks lead on from a published announcement, each journey filled in with its text.
func (m *module) nextTasks(c *webadmin.Ctx, a *announce.Announcement) []nextTask {
	out := []nextTask{{"/news", "megaphone", c.T("See it among the news"), c.T("Drafts, planned, online and ended")}}
	n := a.Notification()
	switch {
	case !a.News || a.Push || !m.canPush(c):
	case a.Start > m.now().Unix():
		q := url.Values{"again": {strconv.FormatInt(a.ID, 10)}, "news": {"0"}, "push": {"1"}, "start": {inputOf(a.Start)}}
		out = append(out, nextTask{announcePath + "?" + q.Encode(), "smartphone", c.T("Plan a notification"), c.T("Same text, at the time it appears")})
	case n.Texts != nil: // the page of the notifications writes only one language
		q := url.Values{"again": {strconv.FormatInt(a.ID, 10)}, "news": {"0"}, "push": {"1"}}
		out = append(out, nextTask{announcePath + "?" + q.Encode(), "smartphone", c.T("Notify the phones"), c.T("The title and the text are carried over")})
	default:
		q := url.Values{"title": {n.Title}, "text": {n.Body}, "category": {a.PushCategory}, "to": {"all"}}
		out = append(out, nextTask{"/notifications?" + q.Encode(), "smartphone", c.T("Notify the phones"), c.T("The title and the text are carried over")})
	}
	gift := url.Values{"title": {a.Title}, "message": {a.Title}}
	if a.TitleFR != "" {
		gift.Set("title_fr", a.TitleFR)
		gift.Set("message_fr", a.TitleFR)
	}
	return append(out, nextTask{"/gifts/new?" + gift.Encode(), "gift", c.T("Add a gift"), c.T("Something in every Presents box, with the title as its message")},
		nextTask{"/calendar", "calendar-days", c.T("See the calendar"), c.T("Everything that is planned")},
		nextTask{announcePath + "?again=" + strconv.FormatInt(a.ID, 10), "copy", c.T("Write one like it"), c.T("Same text, new dates")})
}

// ErrFor returns the error of the field field ("": none).
func (v announceView) ErrFor(field string) string { return errFor(v.Errors, field) }

// ---- Dates ------------------------------------------------------------------------------

var weekDays = [7]i18n.Msg{tr.N("Sun##day"), tr.N("Mon##day"), tr.N("Tue##day"), tr.N("Wed##day"), tr.N("Thu##day"), tr.N("Fri##day"), tr.N("Sat##day")}

// instant writes "Sat 26 Dec at 18:00", server time, with the year when it is not this one.
func (m *module) instant(lang string, unix int64) string {
	t := gme.GameTime(unix)
	day := weekDays[t.Weekday()].In(lang) + " " + i18n.DayMonth(t).In(lang)
	if t.Year() != gme.GameTime(m.now().Unix()).Year() {
		day += " " + strconv.Itoa(t.Year())
	}
	return tr.T(lang, "%s at %s##instant", day, t.Format("15:04"))
}

func zoneOf(unix int64) string {
	abbr, _ := gme.ZoneAbbrev(unix)
	return abbr
}

func inputOf(unix int64) string {
	if unix == 0 {
		return ""
	}
	return web.InZone(unix).Format("2006-01-02T15:04")
}

// instantOf reads a date field; 0 for an empty one.
func instantOf(s string) (int64, bool) {
	text, ok := parseInputTime(s)
	if !ok || text == "" {
		return 0, ok
	}
	return gmeboot.ParseNewsTime(text), true
}

// ---- Reading the form -------------------------------------------------------------------

func (m *module) readWhat(q url.Values, a *announce.Announcement) {
	a.Title = strings.TrimSpace(q.Get("title"))
	a.Body = strings.ReplaceAll(q.Get("body"), "\r\n", "\n")
	if a.Body == "" {
		a.Body = strings.ReplaceAll(q.Get("text"), "\r\n", "\n")
	}
	a.TitleFR = strings.TrimSpace(q.Get("title_fr"))
	a.BodyFR = strings.ReplaceAll(q.Get("body_fr"), "\r\n", "\n")
	if a.BodyFR == "" {
		a.BodyFR = strings.ReplaceAll(q.Get("text_fr"), "\r\n", "\n")
	}
	a.Link, a.Image = strings.TrimSpace(q.Get("link")), strings.TrimPrefix(strings.TrimSpace(q.Get("image")), "content/")
}

func (m *module) readWhere(q url.Values, a *announce.Announcement) {
	a.News, a.Push = q.Get("news") == "1", q.Get("push") == "1"
	a.PushTitle, a.PushText = strings.TrimSpace(q.Get("push_title")), strings.TrimSpace(q.Get("push_text"))
	a.PushTitleFR, a.PushTextFR = strings.TrimSpace(q.Get("push_title_fr")), strings.TrimSpace(q.Get("push_text_fr"))
	a.PushCategory = q.Get("category")
}

func (m *module) readWhen(q url.Values, a *announce.Announcement, l string) (errs []fieldErr) {
	var ok bool
	a.Start, a.End = 0, 0
	if q.Get("when") != "now" {
		if a.Start, ok = instantOf(q.Get("start")); !ok {
			errs = append(errs, fieldErr{"start", tr.T(l, "This date cannot be read: give a day and a time.")})
		} else if a.Start == 0 && q.Get("when") == "at" {
			errs = append(errs, fieldErr{"start", tr.T(l, "Give the day and the time it appears, or choose \"Now\".")})
		}
	}
	if a.End, ok = instantOf(q.Get("end")); !ok {
		errs = append(errs, fieldErr{"end", tr.T(l, "This date cannot be read: give a day and a time, or nothing.")})
	} else if a.End != 0 && a.End <= max(a.Start, m.now().Unix()) {
		errs = append(errs, fieldErr{"end", tr.T(l, "The end must come after the start, and must not be over already.")})
	}
	return errs
}

// ---- Pages ------------------------------------------------------------------------------

func (m *module) announceNew(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	q := r.URL.Query()
	a := &announce.Announcement{News: true, PushCategory: string(push.Event)}
	for _, x := range models {
		if x.Key == q.Get("model") {
			a.Title, a.Body, a.PushCategory, a.Push = x.Title.In(i18n.Source), x.Body.In(i18n.Source), string(x.Category), x.Push
			a.TitleFR, a.BodyFR = x.Title.In("fr"), x.Body.In("fr")
		}
	}
	if id, ok := parseID(q.Get("copy")); ok {
		if f, _, err := m.s.News(); err == nil {
			if p, ok := f.Post(id); ok {
				a.Title, a.Body, a.TitleFR, a.BodyFR = p.Title, p.Body, p.TitleFR, p.BodyFR
			}
		}
		if old := m.byPost(r)[id]; old != nil {
			a.Image, a.Push, a.PushTitle, a.PushText, a.PushCategory = old.Image, old.Push, old.PushTitle, old.PushText, old.PushCategory
			a.PushTitleFR, a.PushTextFR = old.PushTitleFR, old.PushTextFR
		}
	} else if id, _ := strconv.ParseInt(q.Get("again"), 10, 64); id > 0 {
		if old, err := m.ann.Get(r.Context(), id); err == nil {
			*a = *old
			a.ID, a.PostID, a.State, a.PushState, a.Start, a.End = 0, 0, "", "", 0, 0
		}
	}
	// What another page gives wins over the model, whose French says something else.
	given := *a
	m.readWhat(q, &given)
	if given.Title != "" {
		a.TitleFR = ""
	}
	if given.Body != "" {
		a.BodyFR = ""
	}
	for _, f := range []struct{ to, from *string }{{&a.Title, &given.Title}, {&a.Body, &given.Body}, {&a.TitleFR, &given.TitleFR},
		{&a.BodyFR, &given.BodyFR}, {&a.Link, &given.Link}, {&a.Image, &given.Image}} {
		if *f.from != "" {
			*f.to = *f.from
		}
	}
	if q.Has("push") {
		a.Push = q.Get("push") == "1"
	}
	if q.Has("news") {
		a.News = q.Get("news") != "0"
	}
	if cat, ok := push.ParseCategory(q.Get("category")); ok {
		a.PushCategory = string(cat.Canonical())
	}
	// A date that cannot be read is left out: the third step asks for it.
	if t, ok := instantOf(q.Get("start")); ok && t > m.now().Unix() {
		a.Start = t
	}
	if t, ok := instantOf(q.Get("end")); ok && t > m.now().Unix() {
		a.End = t
	}
	m.announcePage(w, r, c, http.StatusOK, announceView{Step: "what", A: a})
}

// announceCreate writes the first step of a new draft.
func (m *module) announceCreate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	a := &announce.Announcement{}
	_ = r.ParseForm()
	m.readWhat(r.PostForm, a)
	m.readWhere(r.PostForm, a)
	// The dates another page gave travel with the form.
	a.Start, _ = instantOf(r.PostFormValue("start"))
	a.End, _ = instantOf(r.PostFormValue("end"))
	m.saveStep(w, r, c, "what", a, nil)
}

// draft reads the draft of the address; false: the answer is already written.
func (m *module) draft(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (*announce.Announcement, bool) {
	if m.disabled(w, r, c) {
		return nil, false
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	a, err := m.ann.Get(r.Context(), id)
	switch {
	case errors.Is(err, announce.ErrNotFound):
		m.message(w, r, c, http.StatusNotFound, messageView{Icon: "circle-x", Title: c.T("Announcement not found"),
			Text: c.T("This draft was deleted. The announcements that remain are in the list."), Href: "/news", Link: c.T("Back to the announcements")})
		return nil, false
	case err != nil:
		m.fail(w, r, c, err)
		return nil, false
	}
	return a, true
}

func (m *module) announceStep(step string) webadmin.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		a, ok := m.draft(w, r, c)
		if !ok {
			return
		}
		if (a.State == announce.Published) != (step == "done") {
			to := draftPath(a.ID)
			if a.State == announce.Published {
				to += "/done"
			}
			http.Redirect(w, r, to, http.StatusSeeOther)
			return
		}
		m.announcePage(w, r, c, http.StatusOK, announceView{Step: step, A: a})
	}
}

func draftPath(id int64) string { return announcePath + "/" + strconv.FormatInt(id, 10) }

// nextStep is the address after each step.
var nextStep = map[string]string{"what": "/where", "where": "/when", "when": "/check"}

func stepPath(id int64, step string) string { return draftPath(id) + "/" + step }

func (m *module) announceSave(step string) webadmin.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		a, ok := m.draft(w, r, c)
		if !ok {
			return
		}
		if a.State != announce.Draft {
			http.Redirect(w, r, draftPath(a.ID)+"/done", http.StatusSeeOther)
			return
		}
		_ = r.ParseForm()
		var errs []fieldErr
		switch step {
		case "what":
			m.readWhat(r.PostForm, a)
		case "where":
			m.readWhere(r.PostForm, a)
			if !a.News && !a.Push {
				errs = append(errs, fieldErr{"news", c.T("Choose at least one place.")})
			}
		case "when":
			errs = m.readWhen(r.PostForm, a, c.Lang)
		}
		m.saveStep(w, r, c, step, a, errs)
	}
}

// saveStep writes the draft, then goes where op says: the next step, the same one ("stay", for
// the preview) or the list ("leave").
func (m *module) saveStep(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, step string, a *announce.Announcement, errs []fieldErr) {
	op := r.PostFormValue("op")
	if step == "what" && a.Title == "" && op != "leave" {
		errs = append(errs, fieldErr{"title", c.T("Give a title: it is what players see first.")})
	}
	if !m.canPush(c) {
		a.Push = false
	}
	if len(errs) == 0 {
		id, err := m.ann.Save(r.Context(), actorOf(c), a)
		var refused *announce.Error
		switch {
		case errors.As(err, &refused):
			errs = append(errs, fieldErr{refused.Field, c.Localize(refused)})
		case err != nil:
			m.fail(w, r, c, err)
			return
		default:
			to := draftPath(id) + nextStep[step]
			switch op {
			case "leave":
				to = "/news?done=draft"
			case "stay":
				to = stepPath(id, step)
			}
			http.Redirect(w, r, to, http.StatusSeeOther)
			return
		}
	}
	m.announcePage(w, r, c, http.StatusUnprocessableEntity, announceView{Step: step, A: a, Errors: errs,
		Start: r.PostFormValue("start"), End: r.PostFormValue("end"), Later: r.PostFormValue("when") == "at"})
}

func (m *module) canPush(c *webadmin.Ctx) bool { return c.Account.Can(adminauth.PermPlayersWrite) }

func (m *module) announcePublish(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	a, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	problem := ""
	// The check page sends back what it showed; a request without it has read nothing.
	if a.State == announce.Draft && r.PostFormValue("seen") != fingerprint(a) {
		problem = c.T("This announcement changed since you read it. Nothing was published: read it again, then confirm.")
	} else if a.Push && !m.canPush(c) {
		problem = c.T("Your account may not write to the players: take the notification out, or ask an owner to publish.")
	} else {
		// Its notification goes to every registered phone and nothing takes it back: the
		// password again, as for a gift to everyone.
		if a.Push && !m.mux.Reauth(w, r, c) {
			return
		}
		_, err := m.ann.PublishSeen(r.Context(), actorOf(c), a)
		var refused *announce.Error
		switch {
		case err == nil || errors.Is(err, announce.ErrBusy):
			http.Redirect(w, r, draftPath(a.ID)+"/done", http.StatusSeeOther)
			return
		case errors.As(err, &refused):
			problem = c.T("Nothing was published: %s.", c.Localize(refused))
			if errors.Is(err, announce.ErrChanged) {
				if now, err := m.ann.Get(r.Context(), a.ID); err == nil {
					a = now // the page reads back the new content
				}
			}
		default:
			var conflict *overlay.ConflictError
			if errors.As(err, &conflict) {
				problem = c.T("Someone else changed the news at the same moment. Nothing was published: try again.")
			} else if writeError(c.Lang, err) != "" {
				problem = c.T("The server refused the news file. Nothing was published: the reason is in expert mode.")
			} else {
				m.fail(w, r, c, err)
				return
			}
		}
	}
	m.announcePage(w, r, c, http.StatusConflict, announceView{Step: "check", A: a, Problem: problem})
}

// fingerprint identifies what the check page reads back: an announcement changed since then (another
// tab, another account) is read again before it is published.
func fingerprint(a *announce.Announcement) string {
	b, _ := json.Marshal([]any{a.Title, a.Body, a.Image, a.Link, a.News, a.Push, a.PushTitle, a.PushText, a.PushCategory, a.Start, a.End,
		a.TitleFR, a.BodyFR, a.PushTitleFR, a.PushTextFR})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func (m *module) announceDelete(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	a, ok := m.draft(w, r, c)
	if !ok {
		return
	}
	if err := m.ann.Delete(r.Context(), actorOf(c), a.ID); err != nil && !errors.Is(err, announce.ErrNotFound) {
		m.fail(w, r, c, err)
		return
	} else if err != nil {
		if _, err := m.ann.Get(r.Context(), a.ID); err == nil { // published in the meantime: still there
			http.Redirect(w, r, draftPath(a.ID)+"/done", http.StatusSeeOther)
			return
		}
	}
	http.Redirect(w, r, "/news?done=draft-deleted", http.StatusSeeOther)
}

var stepNames = []struct {
	key  string
	name i18n.Msg
}{{"what", tr.N("What to say")}, {"where", tr.N("Where")}, {"when", tr.N("When")}, {"check", tr.N("Check##step")}}

func (m *module) announcePage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v announceView) {
	a, now := v.A, m.now().Unix()
	v.N, v.Script, v.Models, v.Kinds = a.Notification(), announceJSURL, models, kinds
	v.HasGame, v.CanPush, v.StartMin = m.cfg.Game != nil, m.canPush(c), inputOf(now)
	if len(v.Errors) == 0 {
		v.Later, v.Start, v.End = a.Start > now, "", inputOf(a.End)
		if v.Later {
			v.Start = inputOf(a.Start)
		}
	}
	if a.ID != 0 {
		v.Path = draftPath(a.ID)
	}
	if fr, ok := v.N.Texts["fr"]; ok {
		v.NotifFR = &fr
	}
	v.PushFR, v.InFrench = a.FrenchPush(), a.News && a.French()
	v.FROpen = a.TitleFR+a.BodyFR+a.PushTitleFR+a.PushTextFR != ""
	if a.Image != "" && (m.cfg.HasContent == nil || m.cfg.HasContent(a.Image)) {
		v.Src = "/content/" + a.Image
	}
	reached := false
	for _, s := range stepNames {
		st := web.Step{Name: c.Text(s.name), Current: s.key == v.Step, Done: !reached && s.key != v.Step}
		reached = reached || st.Current
		if a.ID != 0 && v.Step != "done" && (st.Done || a.Title != "") {
			st.Href = stepPath(a.ID, s.key)
		}
		if v.Step == "done" {
			st.Done = true
		}
		v.Steps = append(v.Steps, st)
	}
	v.Effect = web.EffectNow
	if v.Step == "where" && a.Push {
		if reach, err := m.reach(r, a); err == nil {
			v.Reach, v.ReachSum = reach, reachText(c.Lang, reach)
		}
	}
	title := c.T("Announce something")
	line, mood := "", web.MoodNeutral
	switch v.Step {
	case "what":
		line = c.T("Start with the title: on a phone, it is often the only thing people read.")
	case "where":
		line = c.T("The news waits for players in the game. A notification calls them back: keep it for what matters.")
	case "when":
		line = c.T("Think of an end date: an old announcement hides the new ones.")
	case "check":
		if err := m.checkStep(r, c, &v); err != nil {
			m.fail(w, r, c, err)
			return
		}
		line, mood = c.T("Read the sentence aloud. If it says what you want, you can go."), web.MoodNeutral
		if !v.Ready {
			line, mood = c.T("Something stands in the way: the marked line says what, and leads to it."), web.MoodWorried
		}
	case "done":
		m.doneStep(c, &v)
		v.Next = m.nextTasks(c, a)
		line, mood = c.T("Well said! Your players will see it word for word."), web.MoodHappy
		if a.PushState == announce.PushFailed {
			line, mood = c.T("The notification did not go out. The reason is below."), web.MoodWorried
		}
	}
	p := m.page(r, c, title, web.Crumb{Label: title})
	p.Lead = c.T("One text, in the game's news, on the public site and on the phones.")
	p.Problem = v.Problem
	p.Data = v
	webadmin.Guide(p, line, mood)
	m.render(w, r, status, "announce-"+v.Step, p)
}

func (m *module) reach(r *http.Request, a *announce.Announcement) (*diag.Reach, error) {
	if m.cfg.Diag == nil {
		return nil, errors.New("no diagnostics")
	}
	return m.cfg.Diag.PushAudience(r.Context(), a.Notification().Category, m.now())
}

func reachText(lang string, x *diag.Reach) string {
	if !x.Enabled {
		return tr.T(lang, "The notifications are off on this server: nothing will be sent. The owner of the server turns them on (BF_PUSH).")
	}
	return ReachWords(lang, x.Audience)
}

// ReachWords says who a notification reaches: "12 players have registered a phone. 9 would get
// this notification now. Not the others: 2 are playing, 1 turned this kind off."
func ReachWords(lang string, x push.Audience) string {
	if x.Registered == 0 {
		return tr.T(lang, "No player has registered a phone yet: nobody will get it.")
	}
	s := tr.Plural(lang, x.Registered, "%d player has registered a phone.", "%d players have registered a phone.", x.Registered) + " " +
		tr.Plural(lang, x.Reach, "%d would get this notification now.##one", "%d would get this notification now.", x.Reach)
	var out []string
	if x.InGame > 0 {
		out = append(out, tr.Plural(lang, x.InGame, "%d is playing", "%d are playing", x.InGame))
	}
	if x.Limited > 0 {
		out = append(out, tr.Plural(lang, x.Limited, "%d already got enough this hour##one", "%d already got enough this hour", x.Limited))
	}
	if x.TurnedOff > 0 {
		out = append(out, tr.Plural(lang, x.TurnedOff, "%d turned this kind off##one", "%d turned this kind off", x.TurnedOff))
	}
	if len(out) > 0 {
		s += " " + tr.T(lang, "Not the others: %s.", strings.Join(out, ", "))
	}
	return s
}

// checkStep writes the sentence, the checks and the button.
func (m *module) checkStep(r *http.Request, c *webadmin.Ctx, v *announceView) error {
	a, now := v.A, m.now().Unix()
	d := m.cfg.Diag
	if d == nil {
		d = diag.New(diag.Config{DB: m.cfg.DB, Overlay: func() *overlay.Service { return m.s }, HasFile: m.cfg.HasContent, Log: m.log})
	}
	rev, err := d.AnnouncementReview(r.Context(), a, 0, m.now())
	if err != nil {
		return err
	}
	v.Ready, v.Reach, v.Seen = rev.Ready, rev.Reach, fingerprint(a)
	v.Read, v.ReadPush = m.sentence(c, a, now, rev.Reach)
	reach := 0
	if rev.Reach != nil {
		reach, v.ReachSum = rev.Reach.Reach, reachText(c.Lang, rev.Reach)
	}
	switch {
	case a.Start > now:
		v.Button = c.T("Schedule##verb")
	case a.News && a.Push:
		v.Button = tr.Plural(c.Lang, reach, "Publish and notify %d player", "Publish and notify %d players", reach)
	case a.Push:
		v.Button = tr.Plural(c.Lang, reach, "Send to %d player", "Send to %d players", reach)
	default:
		v.Button = c.T("Publish now")
	}
	v.Checks = m.checks(c, a, rev.Findings)
	v.Later = a.Start > now
	return nil
}

// sentence reads the announcement back: where, when, until when; then the notification.
func (m *module) sentence(c *webadmin.Ctx, a *announce.Announcement, now int64, reach *diag.Reach) (read, notify string) {
	later := a.Start > now
	at := ""
	if later {
		at = m.instant(c.Lang, a.Start) + " (" + zoneOf(a.Start) + ")"
	}
	if a.News {
		read = c.T("\"%s\" will be published at once, in the game's news and on the public site", a.Title)
		if later {
			read = c.T("\"%s\" will be published on %s, in the game's news and on the public site", a.Title, at)
		}
		if a.End != 0 {
			read = c.T("%s, until %s (%s).", read, m.instant(c.Lang, a.End), zoneOf(a.End))
		} else {
			read = c.T("%s, until you withdraw it.", read)
		}
	}
	if !a.Push {
		return read, ""
	}
	n := 0
	if reach != nil {
		n = reach.Reach
	}
	if n == 0 {
		if read != "" {
			return read, c.T("A notification is asked too, but nobody would get it today.")
		}
		return c.T("\"%s\" is meant for the phones, but nobody would get it today.", a.Notification().Title), ""
	}
	switch {
	case later && a.News:
		notify = tr.Plural(c.Lang, n, "A notification goes out at the same time; %d player would get it today.", "A notification goes out at the same time; %d players would get it today.", n)
	case later:
		notify = tr.Plural(c.Lang, n, "\"%s\" goes to the phones on %s; %d player would get it today.", "\"%s\" goes to the phones on %s; %d players would get it today.", a.Notification().Title, at, n)
	case a.News:
		notify = tr.Plural(c.Lang, n, "A notification goes at once to the %d player it can reach.", "A notification goes at once to the %d players it can reach.", n)
	default:
		notify = tr.Plural(c.Lang, n, "\"%s\" goes at once to the phone of %d player.", "\"%s\" goes at once to the phones of %d players.", a.Notification().Title, n)
	}
	if read == "" {
		return notify, ""
	}
	return read, notify
}

// checks groups the findings under the points a reader looks at.
func (m *module) checks(c *webadmin.Ctx, a *announce.Announcement, found []diag.Finding) []web.Check {
	points := []struct {
		label i18n.Msg
		show  bool
		codes []string
	}{
		{tr.N("A title and a text"), true, []string{"announce.title_missing", "announce.text_missing"}},
		{tr.N("A place where players see it"), true, []string{"announce.nowhere", "announce.news_off"}},
		{tr.N("Dates that hold"), true, []string{"announce.end_past", "announce.end_before_start", "announce.no_end", "announce.night"}},
		{tr.N("Room in the news, and said only once"), a.News, []string{"announce.duplicate", "announce.page_full"}},
		{tr.N("The language of each player"), a.TitleFR+a.BodyFR+a.PushTitleFR+a.PushTextFR != "" || hasCode(found, "announce.french_missing"),
			[]string{"announce.french_missing", "announce.french_partial"}},
		{tr.N("The picture is among the game's files"), a.Image != "", []string{"announce.image_missing"}},
		{tr.N("Phones that can be reached"), a.Push, []string{"push.off", "push.unreachable", "push.nobody_registered", "push.nobody_reached", "push.some_missed"}},
	}
	var out []web.Check
	for _, p := range points {
		if !p.show {
			continue
		}
		ck := web.Check{Label: c.Text(p.label), OK: true}
		for _, f := range found {
			if !slices.Contains(p.codes, f.Code) {
				continue
			}
			if text := m.findingText(c, f); ck.Note == "" {
				ck.Note = text
			} else {
				ck.Note += " " + text
			}
			if f.Severity != diag.Info {
				ck.OK = false
				if f.Action != nil && ck.Href == "" {
					ck.Href = f.Action.Path
				}
			}
		}
		out = append(out, ck)
	}
	return out
}

func hasCode(found []diag.Finding, code string) bool {
	return slices.ContainsFunc(found, func(f diag.Finding) bool { return f.Code == code })
}

// frenchFields are the French fields of an announcement, as the reader finds them.
var frenchFields = map[string]i18n.Msg{"title_fr": tr.N("the title##french field"), "body_fr": tr.N("the text##french field"),
	"push_title_fr": tr.N("the title of the notification##french field"), "push_text_fr": tr.N("the text of the notification##french field")}

// findingText says a finding in the reader's language.
func (m *module) findingText(c *webadmin.Ctx, f diag.Finding) string {
	x := f.Facts
	switch f.Code {
	case "announce.title_missing":
		return c.T("The title is missing.")
	case "announce.text_missing":
		return c.T("There is no text: players will only read the title.")
	case "announce.nowhere":
		return c.T("No place is chosen.")
	case "announce.news_off":
		return c.T("The news cannot be written: the overlay is off on this server (BF_BALANCE_ROOT).")
	case "announce.end_past":
		return c.T("The end, %s, is already over.", m.instant(c.Lang, int64(x.Until)))
	case "announce.end_before_start":
		return c.T("The end comes before the start.")
	case "announce.no_end":
		return c.T("No end date: it stays until you withdraw it.")
	case "announce.night":
		return c.T("The notification goes out at %s: it may wake people up.", gme.GameTime(int64(x.At)).Format("15:04"))
	case "announce.duplicate":
		return c.T("Announcement %s already has this title at the same dates.", x.ID)
	case "announce.page_full":
		return c.T("The game shows %d announcements at most, and %d will be online: the oldest ones disappear.", x.Total, x.Count)
	case "announce.image_missing":
		return c.T("The file %s does not exist.", strings.Join(x.Paths, ", "))
	case "announce.french_missing":
		return tr.Plural(c.Lang, int(x.Count), "%d player has the game in French and will read this one in English.", "%d players have the game in French and will read this one in English.", x.Count)
	case "announce.french_partial":
		names := make([]string, 0, len(x.Items))
		for _, i := range x.Items {
			names = append(names, c.Text(frenchFields[i.ID]))
		}
		return c.T("The French is not complete: a game in French shows the English where it is missing. Still to write: %s.", strings.Join(names, ", "))
	case "push.off":
		return c.T("The notifications are off on this server.")
	case "push.unreachable":
		return c.T("The notification relay does not answer: nothing will arrive.")
	case "push.nobody_registered":
		return c.T("No player has registered a phone.")
	case "push.nobody_reached":
		return c.T("Nobody would get it now.")
	case "push.some_missed":
		return tr.Plural(c.Lang, int(x.Count), "%d registered player would not get it now.", "%d registered players would not get it now.", x.Count)
	}
	return f.Text
}

// doneStep says what happened, and what became of the notification.
func (m *module) doneStep(c *webadmin.Ctx, v *announceView) {
	a, now := v.A, m.now().Unix()
	if a.News {
		end := c.T("until you withdraw it")
		if a.End != 0 {
			end = c.T("until %s", m.instant(c.Lang, a.End))
		}
		if a.Start > now {
			v.Read = c.T("\"%s\" is scheduled for %s (%s), %s.", a.Title, m.instant(c.Lang, a.Start), zoneOf(a.Start), end)
		} else {
			v.Read, v.Live = c.T("\"%s\" is online in the game's news and on the public site, %s.", a.Title, end), true
		}
	}
	v.PushLine = m.pushLine(c, a)
	if v.Read == "" {
		v.Read, v.PushLine = v.PushLine, ""
	}
	if a.PushState == announce.PushSent {
		v.Counts = ReportWords(c.Lang, a.PushReport)
	}
}

// pushLine says where the notification of an announcement stands ("": none).
func (m *module) pushLine(c *webadmin.Ctx, a *announce.Announcement) string {
	at := ""
	if a.PushAt != 0 {
		at = m.instant(c.Lang, a.PushAt)
	}
	switch a.PushState {
	case announce.PushScheduled, announce.PushSending:
		return c.T("The notification goes out on %s (%s).", at, zoneOf(a.PushAt))
	case announce.PushSent:
		return c.T("The notification went out on %s.", at)
	case announce.PushCancelled:
		return c.T("The notification was cancelled with the announcement.")
	case announce.PushFailed:
		switch a.PushError {
		case announce.WhyOff:
			return c.T("The notification did not go out: the notifications are off on this server.")
		case announce.WhyLate:
			return c.T("The notification did not go out: the server was stopped at that time.")
		}
		return c.T("The server stopped while it was sending the notification: some players may have got it.")
	}
	return ""
}

// ReportWords says the counts of a sending in words, those that are not zero.
func ReportWords(lang string, rep push.Report) []string {
	n := func(key string) int { return rep[key] }
	var out []string
	add := func(key, text string) {
		if rep[key] > 0 {
			out = append(out, text)
		}
	}
	add("queued", tr.Plural(lang, n("queued"), "%d phone is being notified", "%d phones are being notified", n("queued")))
	add("in_game", tr.Plural(lang, n("in_game"), "%d player is in the game: not disturbed", "%d players are in the game: not disturbed", n("in_game")))
	add("filtered", tr.Plural(lang, n("filtered"), "%d player turned this kind off", "%d players turned this kind off", n("filtered")))
	add("limited", tr.Plural(lang, n("limited"), "%d player already got enough this hour", "%d players already got enough this hour", n("limited")))
	add("not_registered", tr.Plural(lang, n("not_registered"), "%d player has no registered phone", "%d players have no registered phone", n("not_registered")))
	add("failed", tr.Plural(lang, n("failed"), "%d sending failed (details in the server log)", "%d sendings failed (details in the server log)", n("failed")))
	return out
}

// byPost returns the announcements of the admin by their entry in the news.
func (m *module) byPost(r *http.Request) map[int32]*announce.Announcement {
	out := map[int32]*announce.Announcement{}
	list, err := m.ann.List(r.Context())
	if err != nil {
		m.log.Error("news: announcements", "error", err)
	}
	for _, a := range list {
		if a.PostID != 0 {
			out[a.PostID] = a
		}
	}
	return out
}

// sync moves or cancels the planned notifications after a change of the news.
func (m *module) sync(r *http.Request) {
	if err := m.ann.Sync(r.Context()); err != nil {
		m.log.Error("news: planned notifications", "error", err) // the scheduler does it again
	}
}

// draftFile is the news as it would be with the draft of a preview key ("draft-12").
func (m *module) draftFile(r *http.Request, key string) (*overlay.NewsFile, int64) {
	id, err := strconv.ParseInt(strings.TrimPrefix(key, "draft-"), 10, 64)
	if err != nil {
		return nil, 0
	}
	a, err := m.ann.Get(r.Context(), id)
	if err != nil {
		return nil, 0
	}
	f, _, err := m.s.News()
	if err != nil {
		f, _ = overlay.ParseNews(nil)
	}
	shown := *a
	shown.End = 0
	if shown.Title == "" {
		shown.Title = "…"
	}
	post := m.ann.PostOf(&shown, f.NextID())
	post.Priority = 1<<31 - 1 // on top, whatever the others
	f.Posts = append(f.Posts, post)
	return f, max(a.Start, m.now().Unix())
}

// endingSoon: an announcement that ends within this time is "ending soon".
const endingSoon = 48 * time.Hour
