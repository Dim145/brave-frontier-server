// Package backups is the "Backups" module of the web admin (docs/web/backups.md): the state of
// the off-machine backups made by the bfbackup agent (a separate container), their settings,
// the requests to the agent and the history of its runs. The server and the agent talk only
// through the backup tables (internal/backup).
//
//	GET  /backups            state, last backup and restore test, pending requests, history
//	GET  /backups/settings   the settings form (owner, sensitive mode)
//	POST /backups/settings   save (owner, sensitive mode); the recovery sheet, once, when the
//	                         repository password or the destination changed
//	POST /backups/request    "back up now", "test a restore now", "check the destination" (owner)
//
// Every save and every request is audited (backups.settings.update, backups.request.create);
// the secrets never appear in the log, only that they changed.
package backups

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/backup"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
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
var tr = i18n.Domain("backups")

func init() { i18n.MustRegisterJSON("fr", string(tr), catalogFR) }

// Config is what the module reads from the server.
type Config struct {
	Engine *web.Engine
	Store  *backup.Store
	// Monitor returns the server's monitor, read again after a save or a request (nil, or
	// returning nil: none).
	Monitor func() *backup.Monitor
	// SQLite: the game database is SQLite (the agent supports PostgreSQL only for now).
	SQLite bool
	Log    *slog.Logger
}

type module struct {
	cfg Config
	mux *webadmin.Mux
}

const (
	path    = "/backups"
	perPage = 20
)

// Module is the "Backups" module, registered by cmd/bfserver/web_backups.go.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg}
	if m.cfg.Log == nil {
		m.cfg.Log = slog.Default()
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/backups/templates"); err != nil {
			panic("backups module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "backups", Group: webadmin.GroupSystem, Label: tr.N("Backups"), Icon: "history",
		Path: path, Order: 35, Perm: adminauth.PermConfig, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskServer, Order: 20}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	mux.Page(path, adminauth.PermConfig, m.index)
	mux.Page(path+"/settings", adminauth.PermBackups, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		if mux.Reauth(w, r, c) { // the form only in sensitive mode: its save needs it
			m.settingsForm(w, r, c)
		}
	})
	mux.Sensitive(path+"/settings", adminauth.PermBackups, m.save)
	mux.Action(path+"/request", adminauth.PermBackups, m.request)
}

func (m *module) kick() {
	if m.cfg.Monitor != nil {
		m.cfg.Monitor().Kick()
	}
}

// ---- Labels ----------------------------------------------------------------------------------

var kindLabels = map[string]i18n.Msg{
	backup.KindBackup:      tr.N("Backup"),
	backup.KindRestoreTest: tr.N("Restore test"),
	backup.KindRepoCheck:   tr.N("Destination check"),
}

var causeLabels = map[string]i18n.Msg{
	backup.CauseSchedule: tr.N("scheduled##run"),
	backup.CauseManual:   tr.N("manual##run"),
}

var destLabels = map[string]i18n.Msg{
	backup.DestS3:    tr.N("S3 bucket (AWS or compatible)"),
	backup.DestREST:  tr.N("restic REST server"),
	backup.DestLocal: tr.N("Folder of the agent (/backup)"),
}

var itemLabels = map[string]i18n.Msg{
	"database": tr.N("Game database"),
	"overlay":  tr.N("Balance overlay (BF_BALANCE_ROOT)"),
	"files":    tr.N("Other game files"),
}

// label returns the label of a code, or the code itself.
func label(c *webadmin.Ctx, labels map[string]i18n.Msg, code string) string {
	if l, ok := labels[code]; ok {
		return c.Text(l)
	}
	return code
}

// every returns "every hour", "every 6 hours", "every 7 days".
func every(c *webadmin.Ctx, s int64) string {
	if s > 0 && s%backup.Day == 0 {
		n := s / backup.Day
		return tr.Plural(c.Lang, int(n), "every day", "every %d days", n)
	}
	n := s / 3600
	return tr.Plural(c.Lang, int(n), "every hour", "every %d hours", n)
}

// size returns a size in bytes, in SI units ("12.3 MB", "12,3 Mo").
func size(c *webadmin.Ctx, n int64) string {
	units := []string{c.T("B"), c.T("kB"), c.T("MB"), c.T("GB"), c.T("TB")}
	v, i := float64(n), 0
	for v >= 1000 && i < len(units)-1 {
		v /= 1000
		i++
	}
	if i == 0 {
		return i18n.Num(n).In(c.Lang) + " " + units[0]
	}
	s := strconv.FormatFloat(v, 'f', 1, 64)
	if c.Lang == "fr" {
		s = strings.Replace(s, ".", ",", 1)
	}
	return s + " " + units[i]
}

// duration returns "45 s", "3 min 20 s", "1 h 05 min".
func duration(s int64) string {
	switch {
	case s < 60:
		return strconv.FormatInt(s, 10) + " s"
	case s < 3600:
		return strconv.FormatInt(s/60, 10) + " min " + strconv.FormatInt(s%60, 10) + " s"
	}
	return strconv.FormatInt(s/3600, 10) + " h " + strconv.FormatInt((s%3600)/60, 10) + " min"
}

// ---- State page ------------------------------------------------------------------------------

// field is a line of a definition list.
type field struct {
	Label, Value string
	Mono         bool
}

// runView is a run, ready to show.
type runView struct {
	ID         int64
	Kind       string
	Cause      string
	StartedAt  int64
	FinishedAt int64
	Duration   string
	Status     string
	Pill       string
	Summary    string
	Error      string
	Facts      []string
	NoDetails  bool
}

type requestView struct {
	ID          int64
	Kind        string
	RequestedAt int64
}

type agentView struct {
	Seen, Fresh, Applied bool
	LastSeen             int64
	Version, Tools       string
	Sources              string
	RepoStatus, RepoPill string
	RepoError            string
	RepoCheckedAt        int64
	Revision             int64
}

type pager struct {
	Page, Pages, Total int
	Prev, Next         string
}

type indexView struct {
	CanManage    bool
	SQLite       bool
	Enabled      bool
	Configured   bool
	Destination  []field
	Items        []string
	Schedule     []field
	Agent        agentView
	LastBackup   *runView
	LastRestore  *runView
	Pending      []requestView
	Runs         []runView
	Pager        pager
	Warnings     []string
	CanBackup    bool
	CanRestore   bool
	CanCheck     bool
	UpdatedAt    int64
	SettingsLink bool
	// Verdict is the answer to "can this server be rebuilt?", in one sentence; Next the next run.
	Verdict  string
	Severity string // "", soon, urgent
	Why      string // the error of the last failure
	Next     int64
}

// done are the notices of ?done=.
var done = map[string]i18n.Msg{
	"saved":        tr.N("Settings saved."),
	"requested":    tr.N("Request recorded: the agent takes it at its next check."),
	"pending":      tr.N("A request of this kind is already waiting for the agent."),
	"disabled":     tr.N("Backups are disabled: enable them in the settings first."),
	"unconfigured": tr.N("Choose a destination in the settings first."),
	"unknown":      tr.N("Unknown request."),
}

func (m *module) index(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	ctx := r.Context()
	snap, err := m.cfg.Store.Read(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = min(max(page, 1), 1<<31/perPage) // beyond: the offset would overflow
	runs, total, err := m.cfg.Store.Runs(ctx, perPage, (page-1)*perPage)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	st := snap.Settings
	now := m.cfg.Store.Now().Unix()
	v := indexView{CanManage: c.Account.Can(adminauth.PermBackups), SQLite: m.cfg.SQLite, Enabled: st.Enabled,
		Configured: st.Configured(), UpdatedAt: st.UpdatedAt}
	v.SettingsLink = v.CanManage
	v.CanBackup = v.CanManage && st.Enabled && st.Configured()
	v.CanRestore = v.CanBackup
	v.CanCheck = v.CanManage && st.Configured()
	v.Destination = destination(c, st)
	for _, it := range st.Items() {
		v.Items = append(v.Items, label(c, itemLabels, it))
	}
	v.Schedule = schedule(c, st)
	a := snap.Agent
	v.Agent = agentView{Seen: a.Seen && a.LastSeen > 0, Fresh: snap.AgentSeen(now), LastSeen: a.LastSeen, Version: a.Version,
		Tools: a.Tools, Sources: a.Sources, RepoStatus: a.RepoStatus, RepoError: a.RepoError, RepoCheckedAt: a.RepoCheckedAt,
		Revision: a.SettingsRevision, Applied: a.SettingsRevision == st.Revision}
	switch a.RepoStatus {
	case "ok":
		v.Agent.RepoPill = "ok"
	case "error":
		v.Agent.RepoPill = "err"
	default:
		v.Agent.RepoPill = "info"
	}
	if snap.LastBackup.ID != 0 {
		rv := m.run(c, snap.LastBackup)
		v.LastBackup = &rv
	}
	if snap.LastRestore.ID != 0 {
		rv := m.run(c, snap.LastRestore)
		v.LastRestore = &rv
	}
	for _, q := range snap.Pending {
		v.Pending = append(v.Pending, requestView{ID: q.ID, Kind: label(c, kindLabels, q.Kind), RequestedAt: q.RequestedAt})
	}
	for _, run := range runs {
		v.Runs = append(v.Runs, m.run(c, run))
	}
	pages := int((total + perPage - 1) / perPage)
	v.Pager = pager{Page: page, Pages: pages, Total: int(total)}
	if page > 1 {
		v.Pager.Prev = path + "?page=" + strconv.Itoa(page-1)
	}
	if page < pages {
		v.Pager.Next = path + "?page=" + strconv.Itoa(page+1)
	}
	state := diag.BackupStateOf(snap, now)
	v.Verdict, v.Next = verdict(c, state), int64(state.Next)
	if m.cfg.SQLite && !state.Healthy {
		v.Verdict = c.T("Nothing is backed up by itself: the game database is SQLite, which the agent does not copy. Stop the server and copy its volume by hand.")
	}
	if !state.Healthy {
		v.Severity, v.Why = string(state.Verdict.Severity), state.Verdict.Facts.Message
	}
	for _, msg := range snap.Warnings(now) {
		v.Warnings = append(v.Warnings, c.Text(msg))
	}
	p := m.mux.NewPage(r, c, c.T("Backups"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Backups")})
	p.Path = path
	if msg, ok := done[r.URL.Query().Get("done")]; ok {
		p.Notice = c.Text(msg)
	}
	if m.cfg.SQLite {
		p.Banners = append(p.Banners, web.Banner{Kind: "info",
			Text: c.T("The game database is SQLite: the bfbackup agent supports PostgreSQL only for now.")})
	}
	p.Lead = c.T("Copies of the game database and of the overlay, kept off this machine: what brings the server back after an accident.")
	if state.Healthy {
		webadmin.Guide(p, c.T("All is well. A restore test from time to time proves that the copies can be read."), web.MoodHappy)
	} else {
		webadmin.Guide(p, c.T("A server without a recent copy can lose everything at once. Settle this first."), web.MoodWorried)
	}
	p.Data = v
	m.mux.Render(w, r, http.StatusOK, "backups/index", p)
}

// verdict says in one sentence whether the backups are good (diag.BackupStateOf).
func verdict(c *webadmin.Ctx, s diag.BackupState) string {
	when := web.Ago(c.Lang, int64(s.Last))
	old := c.T("There is no backup of this server.")
	if s.Last != 0 {
		old = c.T("The last good backup was made %s.", when)
	}
	switch s.Verdict.Code {
	case "backup.ok":
		var items []string
		for _, it := range s.Contains {
			items = append(items, label(c, itemWords, it))
		}
		return c.T("All is well: the last backup was made %s and contains %s.", when, strings.Join(items, ", "))
	case "backup.no_destination":
		return c.T("Nothing is backed up: no destination is chosen yet.")
	case "backup.disabled":
		return c.T("Backups are switched off.") + " " + old
	case "backup.agent_missing":
		return c.T("Backups are on, but the program that makes them has never connected: nothing is saved.")
	case "backup.agent_silent":
		return c.T("The program that makes the backups has not answered since %s: no backup will run.", web.DateOnly(c.Lang, int64(s.Verdict.Facts.At))) + " " + old
	case "backup.failed":
		return c.T("The last backup failed, %s.", web.Ago(c.Lang, int64(s.Verdict.Facts.At))) + " " + old
	case "backup.late":
		return c.T("Backups are late.") + " " + old
	case "backup.none_yet":
		return c.T("Backups are on; the first one has not finished yet.")
	}
	return c.T("The state of the backups could not be read.")
}

// itemWords are the items inside a sentence.
var itemWords = map[string]i18n.Msg{"database": tr.N("the database##item"), "overlay": tr.N("the overlay##item"), "files": tr.N("the other game files##item")}

// destination returns the destination without its secrets.
func destination(c *webadmin.Ctx, st backup.Settings) []field {
	if !st.Configured() {
		return nil
	}
	out := []field{{Label: c.T("Kind"), Value: label(c, destLabels, st.DestKind)}}
	switch st.DestKind {
	case backup.DestS3:
		out = append(out, field{c.T("Endpoint"), st.DestURL, true}, field{c.T("Bucket"), st.DestBucket, true})
		if st.DestPath != "" {
			out = append(out, field{c.T("Path"), st.DestPath, true})
		}
		out = append(out, field{c.T("Region"), st.DestRegion, true}, field{c.T("Bucket lookup"), st.DestBucketLookup, true},
			field{c.T("Access key ID"), st.DestUser, true})
	case backup.DestREST:
		out = append(out, field{c.T("Address"), st.DestURL, true})
		if st.DestUser != "" {
			out = append(out, field{c.T("User"), st.DestUser, true})
		}
	case backup.DestLocal:
		out = append(out, field{c.T("Folder"), "/backup/" + st.DestPath, true})
	}
	out = append(out, field{Label: c.T("Repository"), Value: st.Repository(), Mono: true})
	return out
}

// schedule returns the schedule and the retention.
func schedule(c *webadmin.Ctx, st backup.Settings) []field {
	keep := c.T("last %d, %d daily, %d weekly, %d monthly", st.KeepLast, st.KeepDaily, st.KeepWeekly, st.KeepMonthly)
	if st.KeepLast == 0 {
		keep = c.T("everything: the agent never deletes a snapshot (append-only destination)")
	}
	return []field{
		{Label: c.T("Backups"), Value: every(c, st.IntervalS)},
		{Label: c.T("Restore tests"), Value: c.T("%s, with %d %% of the data read back", every(c, st.RestoreIntervalS), st.CheckPercent)},
		{Label: c.T("Snapshots kept"), Value: keep},
	}
}

// run returns a run ready to show, with the key numbers of its details.
func (m *module) run(c *webadmin.Ctx, r backup.Run) runView {
	v := runView{ID: r.ID, Kind: label(c, kindLabels, r.Kind), Cause: label(c, causeLabels, r.Cause), StartedAt: r.StartedAt,
		FinishedAt: r.FinishedAt, Summary: r.Summary, Error: r.Error}
	switch r.Status {
	case backup.StatusOK:
		v.Status, v.Pill = c.T("ok"), "ok"
	case backup.StatusError:
		v.Status, v.Pill = c.T("failed"), "err"
	case backup.StatusRunning:
		v.Status, v.Pill = c.T("running"), "info"
	default:
		v.Status, v.Pill = r.Status, "info"
	}
	if r.FinishedAt != 0 {
		v.Duration = duration(r.Seconds())
	}
	d := r.Parsed()
	v.NoDetails = !d.Valid
	for _, it := range d.Items {
		switch it.Name {
		case "database":
			v.Facts = append(v.Facts, c.T("database: %s, %s tables, %s players", size(c, it.Bytes), i18n.Num(it.Tables), i18n.Num(it.Users)))
		case "overlay":
			v.Facts = append(v.Facts, c.T("overlay: %s files, %s", i18n.Num(it.Files), size(c, it.Bytes)))
		case "files":
			v.Facts = append(v.Facts, c.T("game files: %s files, %s", i18n.Num(it.Files), size(c, it.Bytes)))
		}
	}
	if d.HasRepo {
		switch {
		case d.RepoInitialized:
			v.Facts = append(v.Facts, c.T("repository created"))
		case d.RepoBytes >= 0:
			v.Facts = append(v.Facts, c.T("repository: %s snapshots, %s", i18n.Num(d.RepoSnapshots), size(c, d.RepoBytes)))
		default:
			v.Facts = append(v.Facts, c.T("repository: %s snapshots", i18n.Num(d.RepoSnapshots)))
		}
	}
	if db := d.Database; db != nil {
		v.Facts = append(v.Facts, c.T("database restored: %s of %s tables, %s of %s players",
			i18n.Num(db.Tables), i18n.Num(db.ExpectedTables), i18n.Num(db.Users), i18n.Num(db.ExpectedUsers)))
	}
	if ov := d.Overlay; ov != nil {
		v.Facts = append(v.Facts, c.T("overlay restored: %s of %s files", i18n.Num(ov.Files), i18n.Num(ov.ExpectedFiles)))
	}
	if ck := d.Check; ck != nil {
		state := c.T("ok")
		if !ck.OK {
			state = c.T("failed")
		}
		v.Facts = append(v.Facts, c.T("restic check, %d %% of the data read back: %s", ck.Percent, state))
	}
	return v
}

// ---- Requests --------------------------------------------------------------------------------

func (m *module) back(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, path+"?done="+code, http.StatusSeeOther)
}

func (m *module) request(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	kind := r.PostFormValue("kind")
	q, err := m.cfg.Store.Enqueue(r.Context(), kind, c.Account.ID)
	switch {
	case errors.Is(err, backup.ErrUnknownKind):
		m.back(w, r, "unknown")
	case errors.Is(err, backup.ErrPending):
		m.back(w, r, "pending")
	case errors.Is(err, backup.ErrDisabled):
		m.back(w, r, "disabled")
	case errors.Is(err, backup.ErrNotConfigured):
		m.back(w, r, "unconfigured")
	case err != nil:
		m.fail(w, r, c, err)
	default:
		m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "backups.request.create",
			TargetKind: "backup_request", TargetID: strconv.FormatInt(q.ID, 10),
			Summary: i18n.Encode(tr.M("backup request: %s", kindLabels[kind])), After: map[string]any{"kind": kind}})
		m.kick()
		m.back(w, r, "requested")
	}
}

// ---- Settings --------------------------------------------------------------------------------

// option is a choice of a select or a radio group.
type option struct {
	Value    string
	Label    string
	Selected bool
}

type formView struct {
	F               backup.Update
	Revision        int64
	Kinds           []option
	Intervals       []option
	Lookups         []option
	RestoreDays     int64
	MaxRestoreDays  int
	HasDestSecret   bool
	HasRepoPassword bool
	SecretHint      string
	Errors          map[string]string
	SQLite          bool
}

func (m *module) settingsForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	st, err := m.cfg.Store.Settings(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.renderForm(w, r, c, http.StatusOK, backup.UpdateFrom(st), st, nil, "")
}

// renderForm renders the settings form with the values f (never a secret), the stored state
// st (whether its secrets are set, its revision), the errors and a problem of the whole form.
func (m *module) renderForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, f backup.Update,
	st backup.Settings, errs map[string]string, problem string) {
	f.DestSecret, f.RepoPassword = "", ""
	v := formView{F: f, Revision: st.Revision, HasDestSecret: st.DestSecret != "" || st.HasDestSecret,
		HasRepoPassword: st.RepoPassword != "" || st.HasRepoPassword, Errors: errs, SQLite: m.cfg.SQLite,
		RestoreDays: f.RestoreIntervalS / backup.Day, MaxRestoreDays: backup.MaxRestoreDays}
	v.SecretHint = c.T("Not set. S3: secret access key; REST server: password (optional).")
	if v.HasDestSecret {
		v.SecretHint = c.T("Set. S3: secret access key; REST server: password. Leave empty to keep it.")
	}
	v.Kinds = append(v.Kinds, option{Value: "", Label: c.T("None (not configured)"), Selected: f.DestKind == ""})
	for _, k := range backup.DestKinds {
		v.Kinds = append(v.Kinds, option{Value: k, Label: label(c, destLabels, k), Selected: f.DestKind == k})
	}
	for _, s := range backup.Intervals {
		v.Intervals = append(v.Intervals, option{Value: strconv.FormatInt(s, 10), Label: every(c, s), Selected: f.IntervalS == s})
	}
	for _, l := range backup.BucketLookups {
		v.Lookups = append(v.Lookups, option{Value: l, Label: l, Selected: f.DestBucketLookup == l})
	}
	p := m.mux.NewPage(r, c, c.T("Backup settings"), web.Crumb{Label: c.T("Backups"), Href: path},
		web.Crumb{Label: c.T("Settings")})
	p.Lead = c.T("The bfbackup agent reads these settings from the database and applies them at its next check. Secret fields are never shown again: leave them empty to keep the stored value.")
	p.Path = path
	p.Problem = problem
	p.Data = v
	m.mux.Render(w, r, status, "backups/settings", p)
}

// readForm reads the submitted settings and the revision the form was built from.
func readForm(r *http.Request) (backup.Update, int64) {
	num := func(name string) int64 {
		n, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue(name)), 10, 64)
		if err != nil {
			return -1
		}
		return n
	}
	on := func(name string) bool { return r.PostFormValue(name) == "1" }
	in := backup.Update{Enabled: on("enabled"), DestKind: r.PostFormValue("dest_kind"), DestURL: r.PostFormValue("dest_url"),
		DestBucket: r.PostFormValue("dest_bucket"), DestPath: r.PostFormValue("dest_path"),
		DestRegion: r.PostFormValue("dest_region"), DestBucketLookup: r.PostFormValue("dest_bucket_lookup"),
		DestUser: r.PostFormValue("dest_user"), DestSecret: r.PostFormValue("dest_secret"),
		ClearDestSecret: on("clear_dest_secret"), RepoPassword: r.PostFormValue("repo_password"),
		NewRepoPassword: on("new_repo_password"), ItemDatabase: on("item_database"), ItemOverlay: on("item_overlay"),
		ItemFiles: on("item_files"), IntervalS: num("interval_s"), KeepLast: num("keep_last"), KeepDaily: num("keep_daily"),
		KeepWeekly: num("keep_weekly"), KeepMonthly: num("keep_monthly"), CheckPercent: num("check_percent")}
	if days := num("restore_days"); days >= 0 {
		in.RestoreIntervalS = days * backup.Day
	} else {
		in.RestoreIntervalS = -1
	}
	rev := num("revision")
	return in, rev
}

func (m *module) save(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	ctx := r.Context()
	st, err := m.cfg.Store.Settings(ctx)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	if err := r.ParseForm(); err != nil {
		m.renderForm(w, r, c, http.StatusBadRequest, backup.UpdateFrom(st), st, nil, c.T("Unreadable form."))
		return
	}
	in, rev := readForm(r)
	if rev < 0 {
		rev = st.Revision
	}
	res, err := m.cfg.Store.Save(ctx, c.Account.ID, rev, in)
	var ve *backup.ValidationError
	switch {
	case errors.As(err, &ve):
		errs := map[string]string{}
		for _, f := range ve.Fields {
			if _, seen := errs[f.Field]; !seen {
				errs[f.Field] = c.Text(f.Msg)
			}
		}
		m.renderForm(w, r, c, http.StatusUnprocessableEntity, in, st, errs, "")
		return
	case errors.Is(err, backup.ErrConflict):
		m.renderForm(w, r, c, http.StatusConflict, backup.UpdateFrom(st), st, nil,
			c.T("The settings were changed meanwhile, in another session: check them and save again."))
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	m.audit(r, c, res)
	m.kick()
	if res.RecoverySheet() {
		// The repository password is shown only here, in the response itself (never in a URL
		// or a cookie); the page is not cached (the admin's Cache-Control: no-store).
		p := m.mux.NewPage(r, c, c.T("Recovery sheet"), web.Crumb{Label: c.T("Backups"), Href: path},
			web.Crumb{Label: c.T("Recovery sheet")})
		p.Path = path
		p.Notice = c.T("Settings saved.")
		p.Data = sheet(c, res)
		m.mux.Render(w, r, http.StatusOK, "backups/sheet", p)
		return
	}
	m.back(w, r, "saved")
}

// audit logs a save: the columns that changed, the values of the others; a secret only by
// name.
func (m *module) audit(r *http.Request, c *webadmin.Ctx, res backup.SaveResult) {
	before, after := map[string]any{}, map[string]any{"changed": res.Changed}
	for _, col := range res.Changed {
		if slices.Contains(backup.Secrets, col) {
			continue
		}
		before[col], after[col] = res.Before.Value(col), res.After.Value(col)
	}
	if res.PasswordGenerated {
		after["generated"] = true
	}
	summary := tr.N("backup settings saved, no change")
	if len(res.Changed) > 0 {
		summary = tr.M("backup settings saved: %s", strings.Join(res.Changed, ", "))
	}
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "backups.settings.update",
		TargetKind: "backup_settings", TargetID: "1", Summary: i18n.Encode(summary), Before: before, After: after})
}

// ---- Recovery sheet --------------------------------------------------------------------------

type sheetView struct {
	Destination []field
	Repository  string
	Password    string
	Generated   bool
	Commands    string
	Local       bool
}

// shellQuote quotes a value for a POSIX shell.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// sheet returns the recovery sheet of a save: the destination, the repository password and
// the commands to read the backups with restic alone. The secret of the destination is not on
// it: the owner has it from the provider.
func sheet(c *webadmin.Ctx, res backup.SaveResult) sheetView {
	st := res.After
	v := sheetView{Destination: destination(c, st), Repository: st.Repository(), Password: st.RepoPassword,
		Generated: res.PasswordGenerated, Local: st.DestKind == backup.DestLocal}
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	line("export RESTIC_PASSWORD=" + shellQuote(st.RepoPassword))
	opt := ""
	switch st.DestKind {
	case backup.DestS3:
		line("export AWS_ACCESS_KEY_ID=" + shellQuote(st.DestUser))
		line("export AWS_SECRET_ACCESS_KEY=" + shellQuote(c.T("<your secret access key>")))
		line("export AWS_DEFAULT_REGION=" + shellQuote(st.DestRegion))
		if st.DestBucketLookup != "" && st.DestBucketLookup != "auto" {
			opt = " -o s3.bucket-lookup=" + st.DestBucketLookup
		}
	case backup.DestREST:
		if st.DestUser != "" {
			line("export RESTIC_REST_USERNAME=" + shellQuote(st.DestUser))
			line("export RESTIC_REST_PASSWORD=" + shellQuote(c.T("<your password>")))
		}
	}
	repo := "restic -r " + shellQuote(st.Repository()) + opt
	line(repo + " snapshots")
	line(repo + " dump --tag database latest /bf.dump > bf.dump")
	line(repo + " restore latest:/stage/overlay --tag overlay --target balance")
	if st.ItemFiles {
		line(repo + " restore latest:/stage/files --tag files --target game-files")
	}
	v.Commands = b.String()
	return v
}

// ---- Errors ----------------------------------------------------------------------------------

func (m *module) fail(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	m.cfg.Log.Error("backups: error", "request", c.RequestID, "error", err)
	p := m.mux.NewPage(r, c, c.T("Server error"), web.Crumb{Label: c.T("Backups"), Href: path})
	p.Path = path
	p.Problem = c.T("An error occurred (ref. %s). The details are in the server log.", c.RequestID)
	p.Data = nil
	m.mux.Render(w, r, http.StatusInternalServerError, "backups/error", p)
}
