// Package notifications is the "Notifications" module of the web admin
// (docs/web/notifications.md): the state of push notifications (UnifiedPush, ntfy), the
// counters, the registered players, sending a notification to one player or to all, and
// unregistering a player.
//
//	GET  /notifications                   write a notification (the address takes title, text,
//	                                      category, to), health of the relay, registered players
//	POST /notifications/send              op=check: the sentence, who it reaches, a test first;
//	                                      op=test: to one player, then the check again; without
//	                                      op: sent (to one player: forced; to all: confirm=1);
//	                                      a refusal shows the form again with what was typed
//	POST /notifications/unregister          clear a player's registration (sensitive mode)
package notifications

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/i18n"
	"bfserver/internal/push"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/news"
)

//go:embed templates/*.html
var templatesFS embed.FS

// catalogFR is the French catalog of the module's texts (templates and Go): English text ->
// French text.
//
//go:embed i18n_fr.json
var catalogFR []byte

// tr is the i18n domain of the module: also the namespace of its templates.
var tr = i18n.Domain("notifications")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	Log    *slog.Logger
	// Service is the active push module; nil (or returning nil): BF_PUSH disabled.
	Service func() *push.Service
}

type module struct {
	cfg Config
	mux *webadmin.Mux
}

const path = "/notifications"

// Module is the "Notifications" module, registered by cmd/bfserver/web_notifications.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg}
	if m.cfg.Log == nil {
		m.cfg.Log = slog.Default()
	}
	if m.cfg.Service == nil {
		m.cfg.Service = push.Current
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/notifications/templates"); err != nil {
			panic("notifications module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "notifications", Group: webadmin.GroupGame, Label: tr.N("Notifications"), Icon: "smartphone",
		Path: path, Order: 65, Perm: adminauth.PermView, Batch: "N6",
		Summary: []i18n.Msg{tr.N("Push notifications (UnifiedPush, ntfy): state and registered players"), tr.N("Sending to a player or to everyone")},
		Mount:   m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskTalk, Order: 15}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page(path, adminauth.PermView, m.index)
	mux.Action(path+"/send", adminauth.PermPlayersWrite, m.send)
	// A refused sending shows the page under the address of the form: opened again (a link, the
	// return from a re-authentication), it is the page.
	mux.Page(path+"/send", adminauth.PermView, func(w http.ResponseWriter, r *http.Request, _ *webadmin.Ctx) {
		http.Redirect(w, r, path, http.StatusSeeOther)
	})
	mux.Sensitive(path+"/unregister", adminauth.PermPlayersWrite, m.forget)
}

// StatRow holds the counters of one category.
type StatRow struct {
	Category string
	Counts   []int64
}

// Registered is a registered player.
type Registered struct {
	UserID, Name, Hash, Categories, Updated, LastOK, LastError string
	Failures                                                   int64
}

// Recipients of a sending (field "to").
const (
	toOne = "one"
	toAll = "all"
)

// sendForm is the send form: what was typed and, after a refusal, the field at fault.
type sendForm struct {
	To, Player, Category, Title, Text string
	Field, Err                        string
	Check                             bool   // the last step: read back, then send
	Test                              string // player of the test sending
	TestDone                          string // what became of the test
}

// ErrFor returns the error of a field, "" if it has none (template).
func (f sendForm) ErrFor(field string) string {
	if f.Field == field {
		return f.Err
	}
	return ""
}

type indexView struct {
	Enabled, CanWrite, Healthy  bool
	Public, Internal, HealthErr string
	VAPID                       string
	Count, Queue, Dropped       int64
	Results                     []string
	Stats                       []StatRow
	Players                     []Registered
	Kinds                       [][2]string
	Notice, Error               string
	Form                        sendForm
	Shown                       push.Notification // what the phones show
	Reach                       string
	Read, Button                string
	Receipt                     []string // what became of the last sending, per result
	Planned                     string   // notifications that leave with an announcement
	Script                      string
	Announce                    string // the announcement journey, with the text of the last sending
}

// done are the notices of ?done=.
var done = map[string]i18n.Msg{
	"unregistered": tr.N("Registration cleared."),
	"unknown":      tr.N("Unknown player."),
	"disabled":     tr.N("Push notifications disabled (BF_PUSH)."),
}

func (m *module) index(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	f := sendForm{To: toAll, Category: string(push.Event), Title: truncate(strings.TrimSpace(q.Get("title")), 79),
		Text: truncate(strings.TrimSpace(q.Get("text")), 499), Player: q.Get("player")}
	if cat, ok := push.ParseCategory(q.Get("category")); ok {
		f.Category = string(cat.Canonical())
	}
	if q.Get("to") == toOne || f.Player != "" {
		f.To = toOne
	}
	m.page(w, r, c, http.StatusOK, f)
}

// report reads the counts the receipt carries in its address.
func report(q url.Values) push.Report {
	rep := push.Report{}
	for _, key := range append([]string{"queued"}, push.Results...) {
		if n, err := strconv.Atoi(q.Get(key)); err == nil && n > 0 {
			rep[key] = n
		}
	}
	return rep
}

// page renders the module's page, with the send form f.
func (m *module) page(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, f sendForm) {
	s := m.cfg.Service()
	v := indexView{Form: f, Enabled: s != nil, CanWrite: c.Account.Can(adminauth.PermPlayersWrite), Results: push.Results,
		Kinds: news.Kinds(c.Lang), Script: news.AnnounceScript(), Shown: push.Notification{Title: f.Title, Body: f.Text}}
	if v.Shown.Title == "" {
		v.Shown.Title = "Brave Frontier"
	}
	q := r.URL.Query()
	if msg, ok := done[q.Get("done")]; ok {
		v.Notice = c.Text(msg)
	}
	if q.Get("done") == "sent" {
		if v.Receipt = news.ReportWords(c.Lang, report(q)); len(v.Receipt) == 0 {
			v.Receipt = []string{c.T("No phone was reached: nobody is registered.")}
		}
		// What was sent goes to the announcement; the form starts afresh, or it would go out twice.
		if f.Title+f.Text != "" {
			v.Announce = "/news/announce?" + url.Values{"title": {f.Title}, "text": {f.Text}, "category": {f.Category}}.Encode()
		}
		f.Title, f.Text, f.Player, f.To = "", "", "", toAll
		v.Form, v.Shown = f, push.Notification{Title: "Brave Frontier"}
	}
	line, mood := c.T("A phone that rings too often gets silenced: write to everyone only for what matters."), web.MoodNeutral
	if s != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		v.Public, v.Internal, v.VAPID = s.PublicURL().String(), s.InternalURL().String(), s.VAPIDPublicKey()
		if err := s.Health(ctx); err != nil {
			v.HealthErr = c.Localize(err)
			line, mood = c.T("The relay does not answer: wait before you send, nothing would arrive."), web.MoodWorried
		} else {
			v.Healthy = true
		}
		v.Queue, v.Dropped = int64(s.QueueLen()), s.Dropped()
		stats := s.Stats()
		for _, cat := range push.Categories {
			row := StatRow{Category: kindName(v.Kinds, string(cat))}
			for _, res := range push.Results {
				row.Counts = append(row.Counts, stats[cat][res])
			}
			v.Stats = append(v.Stats, row)
		}
		rows, err := push.List(ctx, s.DB())
		if err != nil {
			v.Error = c.T("Reading the registered players: %s", err)
		}
		v.Count = int64(len(rows))
		for _, e := range rows {
			var cats []string
			for _, cat := range push.Categories {
				if e.Categories&cat.Bit() != 0 {
					cats = append(cats, kindName(v.Kinds, string(cat)))
				}
			}
			v.Players = append(v.Players, Registered{UserID: e.UserID, Name: m.playerName(ctx, s, e.UserID), Hash: push.ShortHash(e.Endpoint),
				Categories: strings.Join(cats, ", "), Updated: web.PlainDateTime(c.Lang, e.UpdatedAt), LastOK: web.PlainDateTime(c.Lang, e.LastOKAt),
				LastError: e.LastError, Failures: e.Failures})
		}
		sort.Slice(v.Players, func(i, j int) bool { return v.Players[i].UserID < v.Players[j].UserID })
		cat, _ := push.ParseCategory(f.Category)
		if cat == "" {
			cat = push.Event
		}
		aud, err := s.Audience(ctx, cat)
		if err != nil {
			v.Error = c.T("Reading the registered players: %s", err)
		}
		v.Reach = news.ReachWords(c.Lang, aud)
		if f.Check {
			kind := kindName(v.Kinds, string(cat.Canonical()))
			if f.To == toOne {
				who := f.Player
				if name := m.playerName(ctx, s, f.Player); name != "" {
					who = name
				}
				v.Read, v.Reach = c.T("\"%s\" goes at once to the phone of %s, even if they are playing.", v.Shown.Title, who), ""
				v.Button = c.T("Send to %s", who)
			} else {
				v.Read = c.T("\"%s\" (%s) would reach nobody now.", v.Shown.Title, kind)
				if aud.Reach > 0 {
					v.Read = tr.Plural(c.Lang, aud.Reach, "\"%s\" (%s) goes at once to the phone of %d player.", "\"%s\" (%s) goes at once to the phones of %d players.", v.Shown.Title, kind, aud.Reach)
				}
				if aud.Reach > 0 {
					v.Button = tr.Plural(c.Lang, aud.Reach, "Send to %d player", "Send to %d players", aud.Reach)
				}
			}
			if mood != web.MoodWorried {
				line = c.T("Send it to yourself first: what looks fine here is sometimes cut on a phone.")
			}
		}
		if res, err := s.DB().Exec(ctx, "SELECT COUNT(*) AS n FROM admin_announcements WHERE push_state = 'scheduled';"); err == nil && !res.Empty() {
			if n := res.At(0).Int64("n"); n > 0 {
				v.Planned = tr.Plural(c.Lang, int(n), "%d notification is planned with an announcement.", "%d notifications are planned with announcements.", n)
			}
		}
	}
	p := m.mux.NewPage(r, c, c.T("Notifications"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Notifications")})
	p.Path = path
	p.Lead = c.T("A short message on the phones of your players, even when the game is closed.")
	if len(v.Receipt) > 0 {
		line, mood = c.T("It is on its way. The list says who gets it, and who does not."), web.MoodHappy
	}
	webadmin.Guide(p, line, mood)
	p.Problem = f.Err
	p.Data = v
	m.mux.Render(w, r, status, "notifications/index", p)
}

func kindName(kinds [][2]string, key string) string {
	for _, k := range kinds {
		if k[0] == key {
			return k[1]
		}
	}
	return key
}

func (m *module) playerName(ctx context.Context, s *push.Service, id string) string {
	res, err := s.DB().Exec(ctx, "SELECT username FROM user_info WHERE id=$1;", id)
	if err != nil || res.Empty() {
		return ""
	}
	return res.At(0).String("username")
}

func (m *module) back(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, path+"?done="+code, http.StatusSeeOther)
}

// audit logs an action; its summary is stored language-neutral (i18n.Encode) and shown in the
// language of the reader.
func (m *module) audit(r *http.Request, c *webadmin.Ctx, action, target string, summary i18n.Msg, after any) {
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: action, TargetKind: "push",
		TargetID: target, Summary: i18n.Encode(summary), After: after})
}

func (m *module) send(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.cfg.Service()
	if s == nil {
		m.back(w, r, "disabled")
		return
	}
	cat := push.Category(r.PostFormValue("category"))
	title := strings.TrimSpace(r.PostFormValue("title"))
	body := strings.TrimSpace(r.PostFormValue("text"))
	player := strings.TrimSpace(r.PostFormValue("player"))
	to := r.PostFormValue("to")
	op := r.PostFormValue("op")
	form := sendForm{To: to, Player: player, Category: string(cat.Canonical()), Title: title, Text: body}
	refuse := func(field string, msg i18n.Msg) {
		f := form
		f.Field, f.Err = field, c.Text(msg)
		m.page(w, r, c, http.StatusUnprocessableEntity, f)
	}
	if op == "edit" {
		m.page(w, r, c, http.StatusOK, form)
		return
	}
	switch {
	case to != toOne && to != toAll:
		refuse("to", tr.N("Pick the recipient: one player, or all registered players."))
		return
	case to == toOne && player == "":
		refuse("player", tr.N("One player: pick the player."))
		return
	case cat.Bit() == 0 || body == "" || len([]rune(body)) > 500 || len([]rune(title)) > 80:
		refuse("text", tr.N("Not sent: write a text (500 characters at most), a title of 80 at most, and choose a kind."))
		return
	}
	n := push.Notification{Category: cat, Title: title, Body: body, Tag: "admin"}
	ctx := r.Context()
	exists := func(id string) bool {
		res, err := s.DB().Exec(ctx, "SELECT id FROM user_info WHERE id=$1;", id)
		return err == nil && !res.Empty()
	}
	if to == toOne && !exists(player) {
		refuse("player", tr.N("Unknown player."))
		return
	}
	if op == "check" || op == "test" {
		form.Check = true
		status := http.StatusOK
		if op == "test" {
			form.Test = strings.TrimSpace(r.PostFormValue("test"))
			if !exists(form.Test) {
				form.Field, status = "test", http.StatusUnprocessableEntity
				form.Err = c.T("Pick the player who gets the test: you, for example.")
			} else {
				n.Force = true
				rep := s.Notify(ctx, []string{form.Test}, n)
				m.audit(r, c, "push.send", form.Test, tr.M("notification \"%s\": %s", string(cat), truncate(body, 120)),
					map[string]any{"category": cat, "title": title, "text": body, "report": rep, "test": true})
				form.TestDone = c.T("The test is on its way. Look at your phone, then send.")
				if rep["queued"] == 0 {
					form.TestDone = c.T("The test did not leave: this player has no registered phone, or turned this kind off.")
				}
			}
		}
		m.page(w, r, c, status, form)
		return
	}
	var rep push.Report
	target := "all"
	if to == toOne {
		n.Force, target = true, player
		rep = s.Notify(ctx, []string{player}, n)
	} else {
		if r.PostFormValue("confirm") != "1" {
			refuse("confirm", tr.N("Sending to all: check it first, then confirm."))
			return
		}
		// Every registered phone, and nothing takes it back: the password again, as for a
		// gift to everyone.
		if !m.mux.Reauth(w, r, c) {
			return
		}
		rep = s.Broadcast(ctx, n)
	}
	m.audit(r, c, "push.send", target, tr.M("notification \"%s\": %s", string(cat), truncate(body, 120)),
		map[string]any{"category": cat, "title": title, "text": body, "report": rep})
	q := url.Values{"done": {"sent"}, "category": {form.Category}}
	if to == toAll { // the receipt offers to say it in the news too
		q.Set("title", title)
		q.Set("text", body)
	}
	for k, n := range rep {
		q.Set(k, strconv.Itoa(n))
	}
	http.Redirect(w, r, path+"?"+q.Encode(), http.StatusSeeOther)
}

func (m *module) forget(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.cfg.Service()
	if s == nil {
		m.back(w, r, "disabled")
		return
	}
	id := strings.TrimSpace(r.PostFormValue("player"))
	if id == "" {
		m.back(w, r, "unknown")
		return
	}
	if err := push.Forget(r.Context(), s.DB(), id); err != nil {
		m.cfg.Log.Error("notifications: unregister", "player", id, "error", err)
		m.back(w, r, "unknown")
		return
	}
	m.audit(r, c, "push.registration.delete", id, tr.M("push registration cleared"), nil)
	m.back(w, r, "unregistered")
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
