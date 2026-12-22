package bounties

// Two-step import of the bounties (internal/bounty/transfer.go). The check reads the
// document, validates it and says what each bounty would become, without writing anything: the
// validated document and its plan are kept in memory under a single-use token, tied to the
// account. The application, in sensitive mode, replays the computation in a transaction on the
// current database, and refuses if the list has changed since the check.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"bfserver/internal/bounty"
	"bfserver/internal/db"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

type planRow struct {
	bounty.PlanRow
	StateLabel string
	ActionText string // the name of the action
	Pill       string // pill kind of the action
	Icon       string
}

type importView struct {
	Text    string
	Replace bool
	Errors  []fieldErr
	// Plan is the plan of a checked import; Token is its token, if something is left to write.
	Plan    *bounty.Plan
	Rows    []planRow
	Summary string
	Token   string
	Expired bool
}

func (m *module) renderImport(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v importView) {
	p := m.page(r, c, c.T("Import bounties"), web.Crumb{Label: c.T("Import##noun")})
	p.Lead = c.T("Copy the bounties of another server, or bring back a copy of yours. You see what would change before anything is written.")
	p.Data = v
	m.render(w, r, status, "import", p)
}

// actionPill returns the pill of a plan action.
func actionPill(action string) (kind, icon string) {
	switch action {
	case bounty.ActionCreate:
		return "ok", "plus"
	case bounty.ActionReplace:
		return "info", "pencil"
	case bounty.ActionDelete:
		return "err", "trash-2"
	}
	return "off", "circle-dot"
}

func planView(c *webadmin.Ctx, p bounty.Plan, token string) importView {
	v := importView{Plan: &p, Replace: p.Replace, Summary: c.Text(p.Summary())}
	for _, row := range p.Rows {
		pr := planRow{PlanRow: row, StateLabel: c.Text(bounty.StateLabel(row.State)), ActionText: c.Text(bounty.ActionLabel(row.Action))}
		pr.Pill, pr.Icon = actionPill(row.Action)
		v.Rows = append(v.Rows, pr)
	}
	if p.Changes() {
		v.Token = token
	}
	return v
}

// importForm is the upload form. If the account has a checked import waiting for its
// application, the page shows its plan: after re-entering the password (sensitive mode),
// coming back to this page finds it again. "?new=1" shows the empty form.
func (m *module) importForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	if r.URL.Query().Get("new") == "" {
		if token, imp, ok := m.pending.latest(c.Account.ID); ok {
			m.renderImport(w, r, c, http.StatusOK, planView(c, imp.plan, token))
			return
		}
	}
	m.renderImport(w, r, c, http.StatusOK, importView{})
}

// readImport returns the uploaded file, or the pasted text.
func readImport(r *http.Request) ([]byte, error) {
	if f, _, err := r.FormFile("file"); err == nil {
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, bounty.MaxImport+1))
		if err != nil {
			return nil, err
		}
		if len(bytes.TrimSpace(data)) > 0 {
			return data, nil
		}
	}
	return []byte(r.PostFormValue("text")), nil
}

// importCheck is the dry-run check. Nothing is written to the database: the validated
// document and its plan wait for the application under a token.
func (m *module) importCheck(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	data, err := readImport(r)
	replace := r.PostFormValue("replace") == "1"
	refuse := func(lines ...string) {
		v := importView{Replace: replace}
		if text := r.PostFormValue("text"); len(text) <= 64<<10 {
			v.Text = text
		}
		for _, l := range lines {
			v.Errors = append(v.Errors, fieldErr{"import-file", l})
		}
		m.renderImport(w, r, c, http.StatusUnprocessableEntity, v)
	}
	if err != nil {
		refuse(c.T("The document could not be read."))
		return
	}
	if len(bytes.TrimSpace(data)) == 0 {
		refuse(c.T("Choose a file, or paste the exported JSON."))
		return
	}
	notices, err := bounty.Parse(data)
	var bad *bounty.ParseError
	switch {
	case errors.As(err, &bad):
		lines := make([]string, 0, len(bad.Lines))
		for _, l := range bad.Lines {
			lines = append(lines, c.Text(l))
		}
		refuse(lines...)
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	plan, err := m.store.Plan(r.Context(), notices, replace)
	if errors.Is(err, bounty.ErrFull) {
		refuse(fullMessage(c))
		return
	}
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	// Nothing to write: nothing to keep either.
	token := ""
	if plan.Changes() {
		token = m.pending.put(c.Account.ID, pendingImport{notices: notices, replace: replace, plan: plan})
	}
	m.renderImport(w, r, c, http.StatusOK, planView(c, plan, token))
}

// fullMessage is the rejection of an import that would take the list beyond its bound.
func fullMessage(c *webadmin.Ctx) string {
	return c.T("After this import, the list would hold more than %s bounties: delete some, or import in replace mode.",
		web.Number(c.Lang, bounty.MaxNotices))
}

// importApply applies a checked import (sensitive mode), all or nothing.
func (m *module) importApply(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.noDB(w, r, c) {
		return
	}
	imp, ok := m.pending.take(r.PostFormValue("token"), c.Account.ID)
	if !ok {
		m.renderImport(w, r, c, http.StatusGone, importView{Expired: true, Errors: []fieldErr{{"import-file",
			c.T("This check has expired or was already applied: upload the document again.")}}})
		return
	}
	plan, err := m.store.Import(r.Context(), actorOf(c), imp.notices, imp.replace, imp.plan.State)
	switch {
	case errors.Is(err, bounty.ErrChanged):
		m.renderImport(w, r, c, http.StatusConflict, importView{Replace: imp.replace, Errors: []fieldErr{{"import-file",
			c.T("Nothing was imported: the list of bounties changed since the check. Upload the document again for an up-to-date plan.")}}})
		return
	case errors.Is(err, bounty.ErrFull):
		m.renderImport(w, r, c, http.StatusConflict, importView{Replace: imp.replace, Errors: []fieldErr{{"import-file", fullMessage(c)}}})
		return
	case err != nil:
		m.fail(w, r, c, err)
		return
	}
	if !plan.Changes() {
		http.Redirect(w, r, "/bounties?done=nothing", http.StatusSeeOther)
		return
	}
	m.invalidate()
	http.Redirect(w, r, "/bounties?done=import", http.StatusSeeOther)
}

// section is the "web_bounties" section of the full import and export: a full import writes
// or replaces the bounties it gives and keeps the others.
func (m *module) section() overlay.RecordSection {
	return overlay.RecordSection{
		Label:  tr.N("Bounties"),
		Export: bounty.ExportRecords,
		Check:  bounty.CheckRecords,
		State:  bounty.RecordsState,
		Apply: func(ctx context.Context, tx *db.Tx, raw json.RawMessage) error {
			if err := bounty.ApplyRecords(ctx, tx, raw, m.now().Unix()); err != nil {
				return err
			}
			// The site reloads the bounties after the import's transaction is committed: at
			// most 30 seconds later, or at once through "Clear the site cache".
			return nil
		},
	}
}

// ---- Checked imports (single-use token) ---------------------------------------------------

type pendingImport struct {
	notices []bounty.Notice
	replace bool
	plan    bounty.Plan
}

type pendingEntry struct {
	account int64
	imp     pendingImport
	expires time.Time
	seq     int64 // arrival rank: the last one checked is the one the page finds again
}

// pendingStore holds a checked import, kept 30 minutes, tied to the account, consumed on
// application (a double submission replays nothing).
type pendingStore struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[string]pendingEntry
	seq int64
}

const pendingTTL = 30 * time.Minute

// pendingPerAccount is the number of checked imports kept per account; beyond it, the oldest
// go (each carries the whole document: without a bound, repeated uploads would fill the
// server's memory).
const pendingPerAccount = 4

func newPendingStore(now func() time.Time) *pendingStore {
	return &pendingStore{now: now, m: map[string]pendingEntry{}}
}

func (p *pendingStore) put(account int64, imp pendingImport) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	token := hex.EncodeToString(b[:])
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	for k, e := range p.m {
		if now.After(e.expires) {
			delete(p.m, k)
		}
	}
	for {
		var oldest string
		var first int64
		n := 0
		for k, e := range p.m {
			if e.account != account {
				continue
			}
			n++
			if oldest == "" || e.seq < first {
				oldest, first = k, e.seq
			}
		}
		if n < pendingPerAccount {
			break
		}
		delete(p.m, oldest)
	}
	p.seq++
	p.m[token] = pendingEntry{account: account, imp: imp, expires: now.Add(pendingTTL), seq: p.seq}
	return token
}

// latest returns the account's last checked import still waiting, and its token.
func (p *pendingStore) latest(account int64) (token string, imp pendingImport, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	var last int64
	for k, e := range p.m {
		if e.account != account || now.After(e.expires) {
			continue
		}
		if !ok || e.seq > last {
			token, imp, last, ok = k, e.imp, e.seq, true
		}
	}
	return token, imp, ok
}

// take returns the checked import under this token, consumed.
func (p *pendingStore) take(token string, account int64) (pendingImport, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.m[token]
	if !ok || e.account != account || p.now().After(e.expires) {
		return pendingImport{}, false
	}
	delete(p.m, token)
	return e.imp, true
}
