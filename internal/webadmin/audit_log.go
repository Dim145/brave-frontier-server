package webadmin

// Audit log: filters (who, what, target, result, period), detail with the values before
// and after, CSV or JSON export (audited: data leaves), purge of entries older than N days
// (owner, re-authentication, audited).

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
)

const auditLogPageSize = 50

// minPurgeDays is the number of days the purge always keeps, at least.
const minPurgeDays = 30

// auditLogFilter is the filter as typed (GET form).
type auditLogFilter struct {
	Actor      string
	Action     string
	TargetKind string
	TargetID   string
	Result     string
	From       string // YYYY-MM-DD (server time zone)
	To         string // YYYY-MM-DD (server time zone), inclusive
	Page       int
}

// parseDay returns the start (midnight, server time zone) of the day "YYYY-MM-DD" and that
// of the next day (a day with a clock change lasts 23 or 25 h).
func parseDay(s string) (start, next int64, ok bool) {
	t, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(s), gme.LocalZone())
	if err != nil {
		return 0, 0, false
	}
	return t.Unix(), t.AddDate(0, 0, 1).Unix(), true
}

func readAuditLogFilter(q url.Values) (auditLogFilter, audit.Filter, []i18n.Msg) {
	clip := func(s string) string {
		s = strings.TrimSpace(s)
		if len(s) > 64 {
			s = s[:64]
		}
		// A character cut in two, or bytes that are no text: PostgreSQL refuses them.
		return strings.ToValidUTF8(s, "")
	}
	// A bookmarked filter or an export request with a former action code, domain or target kind
	// reads as the new one (audit.LegacyAction: one release).
	jf := auditLogFilter{Actor: clip(q.Get("actor")), Action: audit.LegacyAction(clip(q.Get("action"))),
		TargetKind: audit.LegacyTargetKind(clip(q.Get("target_kind"))),
		TargetID:   clip(q.Get("target_id")), Result: clip(q.Get("result")), From: clip(q.Get("from")), To: clip(q.Get("to"))}
	jf.Page, _ = strconv.Atoi(q.Get("page"))
	if jf.Page < 1 {
		jf.Page = 1
	}
	f := audit.Filter{Actor: jf.Actor, Action: jf.Action, TargetKind: jf.TargetKind, TargetID: jf.TargetID, Result: jf.Result}
	var problems []i18n.Msg
	if jf.From != "" {
		if t, _, ok := parseDay(jf.From); ok {
			f.From = t
		} else {
			problems = append(problems, tr.N("invalid start date (YYYY-MM-DD)"))
		}
	}
	if jf.To != "" {
		if _, next, ok := parseDay(jf.To); ok {
			f.To = next
		} else {
			problems = append(problems, tr.N("invalid end date (YYYY-MM-DD)"))
		}
	}
	return jf, f, problems
}

// query returns the filter's query string (pagination and export links).
func (jf auditLogFilter) query(page int) string {
	v := url.Values{}
	set := func(k, val string) {
		if val != "" {
			v.Set(k, val)
		}
	}
	set("actor", jf.Actor)
	set("action", jf.Action)
	set("target_kind", jf.TargetKind)
	set("target_id", jf.TargetID)
	set("result", jf.Result)
	set("from", jf.From)
	set("to", jf.To)
	if page > 1 {
		v.Set("page", strconv.Itoa(page))
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// pager is the pagination of a list.
type pager struct {
	Page, Pages int
	Total       int64
	Prev, Next  string
}

// auditLogView is the log list.
type auditLogView struct {
	F         auditLogFilter
	Records   []audit.Record
	Pager     pager
	ExportCSV string
	ExportJS  string
	CanPurge  bool
	MinPurge  int
	Actions   []string
	Filtered  bool
	Chips     []chip
	More      bool // a filter the chips do not show: the form is open
}

// chip is a filter in one click.
type chip struct {
	Label, Href string
	Current     bool
}

// auditChips are the questions asked most often of the log.
var auditChips = []struct {
	Label          i18n.Msg
	Action, Result string
	Days           int
}{
	{tr.N("Everything##chip"), "", "", 0}, {tr.N("Today##chip"), "", "", 1}, {tr.N("Last 7 days##chip"), "", "", 7},
	{tr.N("Refused##chip"), "", "refused", 0}, {tr.N("Sign-ins##chip"), "auth", "", 0}, {tr.N("Players##chip"), "players", "", 0},
	{tr.N("Gifts##chip"), "gifts", "", 0}, {tr.N("Overlay and files##chip"), "overlay", "", 0}, {tr.N("Restarts##chip"), "server.restart", "", 0},
	{tr.N("Accounts##chip"), "accounts", "", 0},
}

func chips(c *Ctx, jf auditLogFilter, now time.Time) (out []chip, any bool) {
	jf.Page = 0
	for _, x := range auditChips {
		f := auditLogFilter{Action: x.Action, Result: x.Result}
		if x.Days > 0 {
			f.From = now.In(gme.LocalZone()).AddDate(0, 0, 1-x.Days).Format("2006-01-02")
		}
		k := chip{Label: c.Text(x.Label), Href: "/audit-log" + f.query(1), Current: f == jf}
		any = any || k.Current
		out = append(out, k)
	}
	return out, any
}

// knownActions lists the domains offered by the filter (an exact action can also be typed):
// the codes are <module>.<object>.<verb> (docs/web.md § Audit log).
var knownActions = []string{"auth", "auth.login", "auth.logout", "auth.reauth", "auth.password", "auth.two_factor",
	"auth.session", "auth.csrf", "auth.permission", "accounts", "audit", "overlay", "server.restart"}

func (s *Server) auditLog(w http.ResponseWriter, r *http.Request, c *Ctx) {
	jf, f, problems := readAuditLogFilter(r.URL.Query())
	f.Limit = auditLogPageSize
	f.Offset = (jf.Page - 1) * auditLogPageSize
	ctx := r.Context()
	total, err := audit.Count(ctx, s.auth.DB(), f)
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	recs, err := audit.List(ctx, s.auth.DB(), f)
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	pages := int((total + auditLogPageSize - 1) / auditLogPageSize)
	if pages < 1 {
		pages = 1
	}
	pg := pager{Page: jf.Page, Pages: pages, Total: total}
	if jf.Page > 1 {
		pg.Prev = "/audit-log" + jf.query(jf.Page-1)
	}
	if jf.Page < pages {
		pg.Next = "/audit-log" + jf.query(jf.Page+1)
	}
	q := jf.query(1)
	v := auditLogView{F: jf, Records: recs, Pager: pg, ExportCSV: "/audit-log/export.csv" + q, ExportJS: "/audit-log/export.json" + q,
		CanPurge: c.Account.Can("audit.purge"), MinPurge: minPurgeDays, Actions: knownActions, Filtered: q != ""}
	chosen := false
	v.Chips, chosen = chips(c, jf, s.auth.Now())
	v.More = !chosen
	p := s.page(r, c, c.T("Audit log"), web.Crumb{Label: c.T("Dashboard"), Href: "/"}, web.Crumb{Label: c.T("Audit log##menu")})
	if len(problems) > 0 {
		texts := make([]string, len(problems))
		for i, m := range problems {
			texts[i] = c.Text(m)
		}
		p.Problem = c.T("Filter partly ignored: %s.", strings.Join(texts, ", "))
	}
	p.Lead = c.T("Who did what, and when: every change, every refusal, every sign-in and every export. Never a password.")
	p.Data = v
	s.render(w, r, http.StatusOK, "audit-log", p)
}

func (s *Server) auditLogEntry(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id, ok := idParam(r, "id")
	if !ok {
		s.renderError(w, r, c, http.StatusNotFound, c.T("Entry not found"), c.T("This log entry does not exist."))
		return
	}
	rec, err := audit.Get(r.Context(), s.auth.DB(), id)
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	if rec == nil {
		s.renderError(w, r, c, http.StatusNotFound, c.T("Entry not found"), c.T("This log entry does not exist."))
		return
	}
	p := s.page(r, c, c.T("Entry %d", id), web.Crumb{Label: c.T("Dashboard"), Href: "/"},
		web.Crumb{Label: c.T("Audit log##menu"), Href: "/audit-log"}, web.Crumb{Label: c.T("Entry %d", id)})
	p.Lead = c.T("One line of the log: who acted, on what, and the values before and after.")
	p.Data = entryView{R: rec, Diff: diffJSON(rec.BeforeJSON, rec.AfterJSON)}
	s.render(w, r, http.StatusOK, "audit-log-entry", p)
}

// entryView is the detail of an entry.
type entryView struct {
	R    *audit.Record
	Diff []diffLine
}

// diffLine is a line of the differences between before and after (top-level keys).
type diffLine struct {
	Sym, Key, Before, After string
	Kind                    string // add, del, mod
}

func diffJSON(before, after string) []diffLine {
	var b, a map[string]any
	if before != "" {
		_ = json.Unmarshal([]byte(before), &b)
	}
	if after != "" {
		_ = json.Unmarshal([]byte(after), &a)
	}
	if b == nil && a == nil {
		return nil
	}
	keys := map[string]bool{}
	for k := range b {
		keys[k] = true
	}
	for k := range a {
		keys[k] = true
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	show := func(v any) string {
		out, _ := json.Marshal(v)
		return string(out)
	}
	var out []diffLine
	for _, k := range sorted {
		bv, inB := b[k]
		av, inA := a[k]
		switch {
		case inB && !inA:
			out = append(out, diffLine{Sym: "−", Key: k, Before: show(bv), Kind: "del"})
		case !inB && inA:
			out = append(out, diffLine{Sym: "+", Key: k, After: show(av), Kind: "add"})
		case show(bv) != show(av):
			out = append(out, diffLine{Sym: "~", Key: k, Before: show(bv), After: show(av), Kind: "mod"})
		}
	}
	return out
}

// csvSafe returns a cell that a spreadsheet will not interpret as a formula.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func (s *Server) auditLogExport(w http.ResponseWriter, r *http.Request, c *Ctx) {
	_, f, _ := readAuditLogFilter(r.URL.Query())
	f.Limit, f.Offset = 10000, 0
	recs, err := audit.List(r.Context(), s.auth.DB(), f)
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	asJSON := strings.HasSuffix(r.URL.Path, ".json")
	format := "csv"
	if asJSON {
		format = "json"
	}
	s.auth.WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "audit.export", TargetKind: "audit_log",
		Summary: i18n.Encode(tr.M("%s export of %d entry(ies)", format, len(recs))),
		After:   map[string]any{"actor": f.Actor, "action": f.Action, "target_kind": f.TargetKind, "target_id": f.TargetID, "result": f.Result, "from": f.From, "to": f.To}})
	stamp := s.auth.Now().UTC().Format("20060102-150405")
	if asJSON {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="audit-log-`+stamp+`.json"`)
		type row struct {
			ID         int64           `json:"id"`
			Date       string          `json:"date"`
			ActorKind  string          `json:"actor_kind"`
			ActorID    string          `json:"actor_id"`
			Actor      string          `json:"actor"`
			IP         string          `json:"ip"`
			Action     string          `json:"action"`
			TargetKind string          `json:"target_kind"`
			TargetID   string          `json:"target_id"`
			Result     string          `json:"result"`
			Summary    string          `json:"summary"`
			Error      string          `json:"error"`
			Before     json.RawMessage `json:"before,omitempty"`
			After      json.RawMessage `json:"after,omitempty"`
		}
		rows := make([]row, 0, len(recs))
		for _, rec := range recs {
			rw := row{ID: rec.ID, Date: time.Unix(rec.CreatedAt, 0).UTC().Format(time.RFC3339), ActorKind: rec.ActorKind,
				ActorID: rec.ActorID, Actor: rec.ActorName, IP: rec.IP, Action: rec.Action, TargetKind: rec.TargetKind,
				TargetID: rec.TargetID, Result: rec.Result, Summary: i18n.Decode(i18n.Source, rec.Summary), Error: i18n.Decode(i18n.Source, rec.Error)}
			if json.Valid([]byte(rec.BeforeJSON)) {
				rw.Before = json.RawMessage(rec.BeforeJSON)
			}
			if json.Valid([]byte(rec.AfterJSON)) {
				rw.After = json.RawMessage(rec.AfterJSON)
			}
			rows = append(rows, rw)
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(rows)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="audit-log-`+stamp+`.csv"`)
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"id", "date", "actor_kind", "actor_id", "actor", "ip", "action", "target_kind", "target_id",
		"result", "summary", "error", "before", "after"})
	for _, rec := range recs {
		_ = cw.Write([]string{strconv.FormatInt(rec.ID, 10), time.Unix(rec.CreatedAt, 0).UTC().Format(time.RFC3339),
			csvSafe(rec.ActorKind), csvSafe(rec.ActorID), csvSafe(rec.ActorName), csvSafe(rec.IP), csvSafe(rec.Action),
			csvSafe(rec.TargetKind), csvSafe(rec.TargetID), csvSafe(rec.Result), csvSafe(i18n.Decode(i18n.Source, rec.Summary)), csvSafe(i18n.Decode(i18n.Source, rec.Error)),
			csvSafe(rec.BeforeJSON), csvSafe(rec.AfterJSON)})
	}
	cw.Flush()
}

func (s *Server) auditLogPurge(w http.ResponseWriter, r *http.Request, c *Ctx) {
	days, err := strconv.Atoi(strings.TrimSpace(r.PostFormValue("days")))
	if err != nil || days < minPurgeDays || days > 36500 {
		s.auth.WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "audit.purge", Result: audit.ResultRefused,
			TargetKind: "audit_log", Error: i18n.Encode(tr.N("invalid number of days"))})
		s.renderError(w, r, c, http.StatusUnprocessableEntity, c.T("Purge rejected"),
			c.T("Give a number of days between %d and 36500: the older entries will be deleted.", minPurgeDays))
		return
	}
	before := s.auth.Now().Unix() - int64(days)*86400
	n, err := audit.Purge(r.Context(), s.auth.DB(), before)
	if err != nil {
		s.fail(w, r, c, err)
		return
	}
	s.auth.WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "audit.purge", TargetKind: "audit_log",
		Summary: i18n.Encode(tr.M("%d entry(ies) older than %d days deleted", n, days)),
		After:   map[string]any{"days": days, "deleted": n}})
	redirect(w, r, "/audit-log?ok=purge")
}
