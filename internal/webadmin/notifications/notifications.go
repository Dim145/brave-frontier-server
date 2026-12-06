// Package notifications is the "Notifications" module of the web admin
// (docs/web/notifications.md): the state of push notifications (UnifiedPush, ntfy), the
// counters, the registered players, sending a notification to one player or to all, and
// unregistering a player.
//
//	GET  /notifications                      state, counters, registered players, send form
//	POST /notifications/send              a notification (to one player: forced test; to all: checkbox)
//	POST /notifications/unregister          clear a player's registration (sensitive mode)
package notifications

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/i18n"
	"bfserver/internal/push"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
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
		Mount:   m.mount, Domain: tr}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page(path, adminauth.PermView, m.index)
	mux.Action(path+"/send", adminauth.PermPlayersWrite, m.send)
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

type indexView struct {
	Enabled, CanWrite, Healthy  bool
	Public, Internal, HealthErr string
	VAPID                       string
	Count, Queue, Dropped       int64
	Results                     []string
	Stats                       []StatRow
	Players                     []Registered
	Categories                  []string
	Notice, Error               string
}

// done are the notices of ?done=.
var done = map[string]i18n.Msg{
	"sent":         tr.N("Notification queued."),
	"unregistered": tr.N("Registration cleared."),
	"rejected":     tr.N("Sending rejected: category, text (1 to 500 characters) or title (80 at most)."),
	"confirm":      tr.N("Sending to all: tick the confirmation box."),
	"unknown":      tr.N("Unknown player."),
	"disabled":     tr.N("Push notifications disabled (BF_PUSH)."),
}

func (m *module) index(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.cfg.Service()
	v := indexView{Enabled: s != nil, CanWrite: c.Account.Can(adminauth.PermPlayersWrite), Results: push.Results}
	for _, cat := range push.Categories {
		v.Categories = append(v.Categories, string(cat))
	}
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		v.Notice = c.Text(msg)
	}
	if s != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		v.Public, v.Internal, v.VAPID = s.PublicURL().String(), s.InternalURL().String(), s.VAPIDPublicKey()
		if err := s.Health(ctx); err != nil {
			v.HealthErr = c.Localize(err)
		} else {
			v.Healthy = true
		}
		v.Queue, v.Dropped = int64(s.QueueLen()), s.Dropped()
		stats := s.Stats()
		for _, cat := range push.Categories {
			row := StatRow{Category: string(cat)}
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
					cats = append(cats, string(cat))
				}
			}
			name := ""
			if res, err := s.DB().Exec(ctx, "SELECT username FROM user_info WHERE id=$1;", e.UserID); err == nil && !res.Empty() {
				name = res.At(0).String("username")
			}
			v.Players = append(v.Players, Registered{UserID: e.UserID, Name: name, Hash: push.ShortHash(e.Endpoint),
				Categories: strings.Join(cats, ", "), Updated: web.PlainDateTime(c.Lang, e.UpdatedAt), LastOK: web.PlainDateTime(c.Lang, e.LastOKAt),
				LastError: e.LastError, Failures: e.Failures})
		}
		sort.Slice(v.Players, func(i, j int) bool { return v.Players[i].UserID < v.Players[j].UserID })
	}
	p := m.mux.NewPage(r, c, c.T("Notifications"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Notifications")})
	p.Path = path
	p.Data = v
	m.mux.Render(w, r, http.StatusOK, "notifications/index", p)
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
	if cat.Bit() == 0 || body == "" || len([]rune(body)) > 500 || len([]rune(title)) > 80 {
		m.back(w, r, "rejected")
		return
	}
	n := push.Notification{Category: cat, Title: title, Body: body, Tag: "admin"}
	ctx := r.Context()
	var rep push.Report
	target := "all"
	if player != "" {
		res, err := s.DB().Exec(ctx, "SELECT id FROM user_info WHERE id=$1;", player)
		if err != nil || res.Empty() {
			m.back(w, r, "unknown")
			return
		}
		n.Force, target = true, player
		rep = s.Notify(ctx, []string{player}, n)
	} else {
		if r.PostFormValue("confirm") != "1" {
			m.back(w, r, "confirm")
			return
		}
		rep = s.Broadcast(ctx, n)
	}
	m.audit(r, c, "push.send", target, tr.M("notification \"%s\": %s", string(cat), truncate(body, 120)),
		map[string]any{"category": cat, "title": title, "text": body, "report": rep})
	m.back(w, r, "sent")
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
