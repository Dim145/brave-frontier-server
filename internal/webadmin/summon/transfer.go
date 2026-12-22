package summon

// Import and export of a gate (plan § 4.13): the bf-web-export envelope of domain "portail"
// carries its gacha_mst row, its gacha.json record and the tiles that name it, each in the
// forge format. The import merges them by key into the overlay files (the other rows and
// records stay), shows the preview (verdicts, differences, effects) then writes all or
// nothing. The rotation is exported as a whole file; it is reimported through Overlay › Import
// (a single file is recognized there by its content).

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// exportDomain is the domain of a gate's envelope (unknown to Overlay › Import, which would
// replace the whole files: it is only imported here, by merge). legacyExportDomain: its id
// before 2026-12-06, which the envelopes exported then carry: accepted on import for good.
const (
	exportDomain       = "gate"
	legacyExportDomain = "portail"
)

func webCrumb(label string) web.Crumb { return web.Crumb{Label: label} }

// indent returns JSON indented by two spaces, without escaping < > &.
func indent(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(v)
	return b.Bytes(), err
}

func (m *module) download(w http.ResponseWriter, name string, data []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	_, _ = w.Write(data)
}

func (m *module) exportGate(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id, ok := gateID(r)
	if !ok {
		m.notFound(w, r, c, c.T("This gate does not exist."))
		return
	}
	gates, err := m.s.SummonGates()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	g, ok := gates.Gate(id)
	if !ok {
		m.notFound(w, r, c, c.T("Gate %d does not exist.", id))
		return
	}
	files := map[string]json.RawMessage{}
	add := func(path string, v any) error {
		b, err := json.Marshal(v)
		files[path] = b
		return err
	}
	var errs []error
	if g.Row != nil {
		errs = append(errs, add(overlay.PathGachaMst, map[string]any{"format": 1, "table": "gacha_mst.json", "rows": []any{g.Row}}))
	}
	errs = append(errs, add(overlay.PathGacha, map[string]any{"format": 1, "file": "gacha.json", "records": []any{g.Record}}))
	idText := strconv.FormatUint(uint64(id), 10)
	var tileIDs []string
	if tiles, err := m.s.SummonTable("gacha_category_mst.json"); err == nil {
		var rows []any
		for _, t := range tiles.Rows {
			if slices.Contains(strings.Split(t.Text(overlay.ColTileGates), ","), idText) {
				rows = append(rows, t)
				tileIDs = append(tileIDs, t.Text(overlay.ColTileID))
			}
		}
		if len(rows) > 0 {
			errs = append(errs, add(overlay.PathGachaCategory, map[string]any{"format": 1, "table": "gacha_category_mst.json", "rows": rows}))
		}
	}
	for _, err := range errs {
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
	}
	env := overlay.Envelope{Format: overlay.ExportFormat, Version: overlay.ExportVersion, ExportedAt: m.now().UTC().Format(time.RFC3339),
		ServerCommit: forge.ServerCommit(), Domain: exportDomain, Files: files, Records: map[string]json.RawMessage{}}
	data, err := indent(env)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "gates.export", TargetKind: "gate", TargetID: idText,
		Result: audit.ResultOK, Summary: i18n.Encode(tr.M("export of gate %s", idText)), After: map[string]any{"tiles": tileIDs, "bytes": len(data)}})
	m.download(w, "gate-"+idText+"-"+m.now().UTC().Format("20060102-150405")+".json", data)
}

func (m *module) exportRotation(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	st, err := m.s.SummonRotation()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	data, err := indent(st.Rotation)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	origin := tr.N("image")
	if st.FromOverlay {
		origin = tr.N("overlay")
	}
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "gates.export", TargetKind: "file", TargetID: overlay.PathRotation,
		Result: audit.ResultOK, Summary: i18n.Encode(tr.M("export of the gate rotation (%s)", origin)), After: map[string]any{"bytes": len(data)}})
	m.download(w, "summon_rotation-"+m.now().UTC().Format("20060102-150405")+".json", data)
}

// ---- Import -------------------------------------------------------------------------------

type importView struct {
	Tabs    []tab
	Text    string
	Errors  []fieldErr
	Report  *overlay.Report
	Token   string
	Gates   []string
	Blocked bool
	Words   *importWords
}

func (m *module) importForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	m.renderImport(w, r, c, http.StatusOK, importView{})
}

func (m *module) renderImport(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v importView) {
	v.Tabs = m.tabs(c, "/gates/import")
	p := m.page(r, c, c.T("Import a gate"), webCrumb(c.T("Import##tab")))
	p.Path = "/gates/import"
	p.Lead = c.T("Bring in a gate exported from another server: its name, its price, its units, its texts and its tiles.")
	switch {
	case v.Token != "":
		webadmin.Guide(p, c.T("Nothing is written yet. Here is what this file changes."), web.MoodNeutral)
	case len(v.Errors) > 0 || v.Blocked:
		webadmin.Guide(p, c.T("This file cannot be taken as it is. The reason is just below."), web.MoodWorried)
	case v.Report != nil || v.Words != nil:
		webadmin.Guide(p, c.T("This server already has everything the file contains."), web.MoodHappy)
	default:
		webadmin.Guide(p, c.T("Choose the file: I tell you what it changes before anything is written."), web.MoodNeutral)
	}
	if v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c.Lang, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	p.Data = v
	m.render(w, r, status, "import", p)
}

// readImport returns the uploaded file, or the pasted text.
func readImport(r *http.Request) ([]byte, error) {
	if f, _, err := r.FormFile("file"); err == nil {
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, overlay.MaxImport+1))
		if err != nil {
			return nil, err
		}
		if len(data) > overlay.MaxImport {
			return nil, tr.Errorf("the file exceeds 16 MiB")
		}
		if len(bytes.TrimSpace(data)) > 0 {
			return data, nil
		}
	}
	text := r.PostFormValue("text")
	if len(text) > overlay.MaxImport {
		return nil, tr.Errorf("the text exceeds 16 MiB")
	}
	return []byte(text), nil
}

// parsePortal returns the rows and records of a "portail" envelope, strictly.
func parsePortal(data []byte) (rows map[string][]overlay.Row, records []overlay.GachaRecord, err error) {
	var env overlay.Envelope
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&env); err != nil {
		return nil, nil, tr.Errorf("unreadable envelope: %v", err)
	}
	if env.Format != overlay.ExportFormat || env.Version != overlay.ExportVersion {
		return nil, nil, tr.Errorf("a %s envelope, version %d, is expected", overlay.ExportFormat, overlay.ExportVersion)
	}
	if env.Domain != exportDomain && env.Domain != legacyExportDomain {
		return nil, nil, tr.Errorf("this envelope is of the domain \"%s\": it replaces whole files and is imported through Overlay › Import", env.Domain)
	}
	if len(env.Records) > 0 {
		return nil, nil, tr.Errorf("a gate's envelope carries no records section")
	}
	rows = map[string][]overlay.Row{}
	paths := make([]string, 0, len(env.Files))
	for p := range env.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		raw := env.Files[p]
		switch p {
		case overlay.PathGachaMst, overlay.PathGachaCategory, overlay.PathSummonTickets:
			table := strings.TrimPrefix(p, "server/mst/")
			var f struct {
				Format int               `json:"format"`
				Table  string            `json:"table"`
				Rows   []json.RawMessage `json:"rows"`
			}
			d := json.NewDecoder(bytes.NewReader(raw))
			d.DisallowUnknownFields()
			if err := d.Decode(&f); err != nil || f.Format != 1 || f.Table != table {
				return nil, nil, tr.Errorf("%s: {\"format\": 1, \"table\": %q, \"rows\": [...]} expected", p, table)
			}
			for i, rr := range f.Rows {
				row, err := overlay.DecodeRow(rr)
				if err != nil {
					return nil, nil, tr.Errorf("%s: row %d unreadable", p, i+1)
				}
				rows[table] = append(rows[table], row)
			}
		case overlay.PathGacha:
			var f struct {
				Format  int                   `json:"format"`
				File    string                `json:"file"`
				Records []overlay.GachaRecord `json:"records"`
			}
			d := json.NewDecoder(bytes.NewReader(raw))
			d.DisallowUnknownFields()
			if err := d.Decode(&f); err != nil || f.Format != 1 || f.File != "gacha.json" {
				return nil, nil, tr.Errorf("%s: {\"format\": 1, \"file\": \"gacha.json\", \"records\": [...]} expected (%v)", p, err)
			}
			records = append(records, f.Records...)
		default:
			return nil, nil, tr.Errorf("%s: this file is replaced whole; import it through Overlay › Import", p)
		}
	}
	if len(rows) == 0 && len(records) == 0 {
		return nil, nil, tr.Errorf("the envelope holds no gate")
	}
	return rows, records, nil
}

func (m *module) importUpload(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	data, err := readImport(r)
	v := importView{}
	if err == nil && len(bytes.TrimSpace(data)) == 0 {
		err = tr.Errorf("choose a file, or paste the exported JSON")
	}
	var rows map[string][]overlay.Row
	var records []overlay.GachaRecord
	if err == nil {
		rows, records, err = parsePortal(data)
	}
	if err != nil {
		v.Errors = []fieldErr{{"import-file", c.T("Import failed: %s.", err)}}
		m.renderImport(w, r, c, http.StatusUnprocessableEntity, v)
		return
	}
	var changes []overlay.Change
	tables := make([]string, 0, len(rows))
	for t := range rows {
		tables = append(tables, t)
	}
	sort.Strings(tables)
	for _, t := range tables {
		cur, err := m.s.SummonTable(t)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		ch, err := m.s.MstChange(t, overlay.MstEdit{Upsert: rows[t]}, cur.SHA)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		changes = append(changes, ch)
		if t == "gacha_mst.json" {
			for _, row := range rows[t] {
				v.Gates = append(v.Gates, row.Text(overlay.ColGachaID))
			}
		}
	}
	gates, err := m.s.SummonGates()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	words := m.importWords(r, c, gates, rows, records)
	v.Words = &words
	if len(records) > 0 {
		ch, err := m.s.GachaChange(records, nil, gates.SHA)
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		changes = append(changes, ch)
		for _, rec := range records {
			v.Gates = append(v.Gates, strconv.FormatUint(uint64(rec.ID), 10))
		}
	}
	v.Gates = sortedUnique(v.Gates)
	rep, err := m.s.Validate(r.Context(), changes)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	var ids []uint32
	for _, rec := range records {
		ids = append(ids, rec.ID)
	}
	v.Errors = ownRejections(c.Lang, rep, ids)
	v.Report, v.Blocked = rep, rep.Blocked || rep.Conflict || len(v.Errors) > 0
	if !v.Blocked && !words.Nothing && len(rep.Changed()) > 0 {
		v.Token = m.pending.put(c.Account.ID, pendingImport{changes: changes, gates: v.Gates})
	}
	m.renderImport(w, r, c, http.StatusOK, v)
}

func (m *module) importApply(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	imp, ok := m.pending.take(r.PostFormValue("token"), c.Account.ID)
	if !ok {
		m.renderImport(w, r, c, http.StatusGone, importView{Errors: []fieldErr{{"import-file",
			c.T("This preview has expired or was already applied: upload the file again.")}}})
		return
	}
	summary := i18n.Encode(tr.M("import of gate %s", strings.Join(imp.gates, ", ")))
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginImport, summary, imp.changes)
	if err != nil {
		if msg := writeError(c.Lang, err); msg != "" {
			v := importView{Report: rep, Blocked: true, Gates: imp.gates, Errors: []fieldErr{{"import-file", msg}}}
			m.renderImport(w, r, c, http.StatusConflict, v)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	var paths []string
	for _, x := range results {
		paths = append(paths, x.Path)
	}
	q := url.Values{"gates": {strings.Join(imp.gates, ",")}, "files": {strings.Join(paths, ",")}}
	http.Redirect(w, r, "/gates/import/done?"+q.Encode(), http.StatusSeeOther)
}

// ---- Prepared operations (single-use token) -----------------------------------------------

type pendingImport struct {
	changes []overlay.Change
	gates   []string
	// The undo of a change of the rotation (board.go): its summary, the planned return to cancel
	// with it (0: none) and what the receipt says about it.
	summary  i18n.Msg
	schedule int64
	note     i18n.Msg
}

type pendingEntry struct {
	account int64
	imp     pendingImport
	expires time.Time
}

// pendingStore holds a checked import, kept 30 minutes, tied to the account, consumed on
// application (a double submission replays nothing).
type pendingStore struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[string]pendingEntry
}

const pendingTTL = 30 * time.Minute

// pendingPerAccount is the number of pending imports kept per account; beyond it, the oldest go
// (each carries the full content of the merged files: unbounded, repeated submissions would
// fill the server's memory).
const pendingPerAccount = 8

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
		var at time.Time
		n := 0
		for k, e := range p.m {
			if e.account != account {
				continue
			}
			n++
			if oldest == "" || e.expires.Before(at) {
				oldest, at = k, e.expires
			}
		}
		if n < pendingPerAccount {
			break
		}
		delete(p.m, oldest)
	}
	p.m[token] = pendingEntry{account: account, imp: imp, expires: now.Add(pendingTTL)}
	return token
}

// peek returns a prepared operation without consuming it.
func (p *pendingStore) peek(token string, account int64) (pendingImport, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.m[token]
	return e.imp, ok && e.account == account && !p.now().After(e.expires)
}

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
