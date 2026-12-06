package bounty

// Import and export of bounties as JSON. The document:
//
//	{"format": "bf-bounties", "version": 1, "bounties": [
//	  {"code": "COMBAT-1", "category": "battles", "state": "wanted", "priority": "high",
//	   "en": {"title": "…", "what": "…", "where": "…", "look": "…", "accept": "…", "found": "…"},
//	   "fr": {…}, "list": ["one entry per line", "…"],
//	   "links": [{"label": "…", "url": "https://…"}]}]}
//
// The document order is the page order (within each category). An import happens in two
// steps: Plan says, without writing anything, what each bounty would become (created,
// replaced, unchanged; deleted or kept for those the document does not mention); Import
// applies it in a transaction, after redoing the same computation on the current database. If
// the list has changed since the check (Plan.State), nothing is written; an import does not
// take the list beyond MaxNotices.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
)

// Format and version of the import and export document.
const (
	Format  = "bf-bounties"
	Version = 1
	// MaxImport is the size of an imported document.
	MaxImport = 4 << 20
)

type docNotice struct {
	Code     string   `json:"code"`
	Category string   `json:"category"`
	State    string   `json:"state"`
	Priority string   `json:"priority"`
	EN       *Text    `json:"en,omitempty"`
	FR       *Text    `json:"fr,omitempty"`
	List     []string `json:"list,omitempty"`
	Links    []Link   `json:"links,omitempty"`
}

type document struct {
	Format   string      `json:"format"`
	Version  int         `json:"version"`
	Bounties []docNotice `json:"bounties"`
}

func toDoc(n Notice) docNotice {
	d := docNotice{Code: n.Code, Category: n.Category, State: n.State, Priority: n.Priority, Links: n.Links}
	if !n.EN.Empty() {
		en := n.EN
		d.EN = &en
	}
	if !n.FR.Empty() {
		fr := n.FR
		d.FR = &fr
	}
	if n.List != "" {
		d.List = strings.Split(n.List, "\n")
	}
	return d
}

func fromDoc(d docNotice) Notice {
	n := Notice{Code: d.Code, Category: d.Category, State: d.State, Priority: d.Priority, Links: d.Links, List: strings.Join(d.List, "\n")}
	if d.EN != nil {
		n.EN = *d.EN
	}
	if d.FR != nil {
		n.FR = *d.FR
	}
	return n
}

// Export returns the JSON document of the given bounties, in their order, indented. It carries
// no date and no row id: reimported as is, it changes nothing.
func Export(notices []Notice) ([]byte, error) {
	doc := document{Format: Format, Version: Version, Bounties: make([]docNotice, 0, len(notices))}
	for _, n := range notices {
		doc.Bounties = append(doc.Bounties, toDoc(n))
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// ParseError is a rejected document; each line says what.
type ParseError struct{ Lines []i18n.Msg }

func (e *ParseError) Error() string { return strings.Join(e.In(i18n.Source), " ") }

// In returns the lines in lang.
func (e *ParseError) In(lang string) []string {
	out := make([]string, len(e.Lines))
	for i, l := range e.Lines {
		out[i] = l.In(lang)
	}
	return out
}

func parseError(m i18n.Msg) *ParseError { return &ParseError{[]i18n.Msg{m}} }

// maxParseLines: beyond it, the following rejections are counted without detail.
const maxParseLines = 20

// Parse reads and validates an import document, strictly (no unknown field): the formatted
// bounties, in document order. *ParseError: nothing can be imported.
func Parse(data []byte) ([]Notice, error) {
	if len(data) > MaxImport {
		return nil, parseError(tr.M("The document exceeds %d MiB.", MaxImport>>20))
	}
	var doc document
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, parseError(tr.M("Unreadable JSON, or unknown field: %s.", err.Error()))
	}
	if dec.More() {
		return nil, parseError(tr.N("The document has text after its JSON object."))
	}
	if doc.Format != Format || doc.Version != Version {
		return nil, parseError(tr.M("A document {\"format\": %q, \"version\": %d, \"bounties\": […]} is expected.", Format, Version))
	}
	if len(doc.Bounties) > MaxNotices {
		return nil, parseError(tr.M("The document has more than %d bounties.", MaxNotices))
	}
	var lines []i18n.Msg
	refused := 0
	refuse := func(line i18n.Msg) {
		if refused++; refused <= maxParseLines {
			lines = append(lines, line)
		}
	}
	out := make([]Notice, 0, len(doc.Bounties))
	seen := map[string]int{}
	for i, d := range doc.Bounties {
		n := fromDoc(d)
		n.Normalize()
		name := tr.M("Bounty %d", i+1)
		if n.Code != "" {
			name = tr.M("Bounty %d (%s)", i+1, n.Code)
		}
		for _, p := range n.Check() {
			refuse(tr.M("%s: %s", name, p.Msg))
		}
		if first, dup := seen[n.Code]; dup && n.Code != "" {
			refuse(tr.M("%s: the id is already that of bounty %d of the document.", name, first))
		} else {
			seen[n.Code] = i + 1
		}
		n.Order = i + 1
		out = append(out, n)
	}
	if refused > 0 {
		if refused > maxParseLines {
			lines = append(lines, tr.M("… and %d other rejection(s).", refused-maxParseLines))
		}
		return nil, &ParseError{lines}
	}
	return out, nil
}

// Actions of an import plan.
const (
	ActionCreate  = "created"
	ActionReplace = "replaced"
	ActionSame    = "unchanged"
	ActionDelete  = "deleted"
	ActionKeep    = "kept"
)

// PlanRow is what a bounty becomes.
type PlanRow struct {
	Code   string
	Title  string
	State  string
	Action string
}

// Plan is what an import would do.
type Plan struct {
	Rows []PlanRow
	// Replace: the bounties missing from the document are deleted (otherwise kept).
	Replace                                bool
	Created, Replaced, Same, Deleted, Kept int
	// Reordered: the page order changes.
	Reordered bool
	// State is the hash of the list on which the plan was computed (listState); Import refuses
	// to apply a plan whose list has changed since (batch 128, review 5-09).
	State string
}

// ErrChanged: the list of bounties changed between the check of an import and its
// application; nothing is written.
var ErrChanged = tr.Errorf("the list of bounties has changed since the import was checked")

// tooMany reports whether the import would take the list beyond MaxNotices, the bound Create
// holds (batch 128, review 5-08). A list already beyond it can still be rewritten, without
// growing.
func tooMany(current, final []Notice) bool {
	return len(final) > MaxNotices && len(final) > len(current)
}

// listState returns the hash of a list of bounties (id, rank, content and modification date
// of each).
func listState(notices []Notice) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for _, n := range notices {
		_ = enc.Encode(n)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Changes reports whether the import would write anything.
func (p Plan) Changes() bool { return p.Created+p.Replaced+p.Deleted > 0 || p.Reordered }

// Summary returns the plan in one sentence.
func (p Plan) Summary() i18n.Msg {
	s := tr.M("%d created, %d replaced, %d unchanged", p.Created, p.Replaced, p.Same)
	if p.Replace {
		s = tr.M("%s, %d deleted", s, p.Deleted)
	} else if p.Kept > 0 {
		s = tr.M("%s, %d kept outside the document", s, p.Kept)
	}
	if p.Reordered {
		s = tr.M("%s; the page order changes", s)
	}
	return s
}

// ActionLabel returns the name of a plan action (ActionCreate…) in the admin.
func ActionLabel(action string) i18n.Msg {
	switch action {
	case ActionCreate:
		return tr.N("created")
	case ActionReplace:
		return tr.N("replaced")
	case ActionSame:
		return tr.N("unchanged")
	case ActionDelete:
		return tr.N("deleted")
	case ActionKeep:
		return tr.N("kept")
	}
	return i18n.Msg{Domain: tr, ID: action} // not a msgid: shown as it is
}

// sameContent reports whether two bounties have the same content (apart from rank, dates and
// row id).
func sameContent(a, b Notice) bool {
	if a.Code != b.Code || a.Category != b.Category || a.State != b.State || a.Priority != b.Priority ||
		a.EN != b.EN || a.FR != b.FR || a.List != b.List || len(a.Links) != len(b.Links) {
		return false
	}
	for i := range a.Links {
		if a.Links[i] != b.Links[i] {
			return false
		}
	}
	return true
}

func title(n Notice) string {
	if n.FR.Title != "" {
		return n.FR.Title
	}
	return n.EN.Title
}

// change is a bounty of the document against the database.
type change struct {
	action string
	before Notice // the bounty in the database (replaced, unchanged, deleted, kept)
	after  Notice // the bounty of the document (created, replaced, unchanged)
}

// plan is the computation shared by Plan and Import. final: the bounties that remain, in
// page order after the import.
func plan(current, incoming []Notice, replace bool) (Plan, []change, []Notice) {
	p := Plan{Replace: replace}
	byCode := map[string]Notice{}
	for _, n := range current {
		byCode[n.Code] = n
	}
	var changes []change
	var final []Notice
	cited := map[string]bool{}
	for i, n := range incoming {
		cited[n.Code] = true
		n.Order = i + 1
		c := change{action: ActionCreate, after: n}
		if old, ok := byCode[n.Code]; ok {
			c.before, c.after.ID = old, old.ID
			if sameContent(old, n) {
				c.action = ActionSame
				p.Same++
			} else {
				c.action = ActionReplace
				p.Replaced++
			}
		} else {
			p.Created++
		}
		changes = append(changes, c)
		final = append(final, c.after)
		p.Rows = append(p.Rows, PlanRow{Code: n.Code, Title: title(n), State: n.State, Action: c.action})
	}
	for _, old := range current {
		if cited[old.Code] {
			continue
		}
		c := change{action: ActionKeep, before: old}
		if replace {
			c.action = ActionDelete
			p.Deleted++
		} else {
			p.Kept++
			kept := old
			kept.Order = len(final) + 1
			final = append(final, kept)
		}
		changes = append(changes, c)
		p.Rows = append(p.Rows, PlanRow{Code: old.Code, Title: title(old), State: old.State, Action: c.action})
	}
	sort.SliceStable(final, func(i, j int) bool { return Less(final[i], final[j]) })
	// Does the order change for the bounties that were already there?
	var was, will []string
	stays := map[string]bool{}
	for _, n := range final {
		if _, ok := byCode[n.Code]; ok {
			stays[n.Code] = true
			will = append(will, n.Code)
		}
	}
	for _, n := range current {
		if stays[n.Code] {
			was = append(was, n.Code)
		}
	}
	p.Reordered = strings.Join(was, " ") != strings.Join(will, " ")
	return p, changes, final
}

// Plan returns what the import of notices (returned by Parse) would do, without writing anything.
func (s *Store) Plan(ctx context.Context, notices []Notice, replace bool) (Plan, error) {
	current, err := s.List(ctx)
	if err != nil {
		return Plan{}, err
	}
	p, _, final := plan(current, notices, replace)
	p.State = listState(current)
	if tooMany(current, final) {
		return p, ErrFull
	}
	return p, nil
}

// Import applies the import of notices (returned by Parse) in a transaction: all or
// nothing. Each bounty created, replaced or deleted has its line in the log, and the import its
// own. state: the hash of the confirmed plan (Plan.State); if the list has changed since,
// nothing is written (ErrChanged). "": no check.
func (s *Store) Import(ctx context.Context, actor Actor, notices []Notice, replace bool, state string) (Plan, error) {
	var p Plan
	err := db.RunInTx(ctx, s.db, func(tx *db.Tx) error {
		var err error
		p, err = apply(ctx, tx, actor, notices, replace, s.now().Unix(), state)
		return err
	})
	return p, err
}

// apply runs the import in transaction tx, at instant at; state: see Import.
func apply(ctx context.Context, tx *db.Tx, actor Actor, notices []Notice, replace bool, at int64, state string) (Plan, error) {
	current, err := list(ctx, tx)
	if err != nil {
		return Plan{}, err
	}
	p, changes, final := plan(current, notices, replace)
	p.State = listState(current)
	if state != "" && state != p.State {
		return p, ErrChanged
	}
	if !p.Changes() {
		return p, nil
	}
	if tooMany(current, final) {
		return p, ErrFull
	}
	ids := map[string]int64{}
	var created, replaced, deleted []string
	for _, c := range changes {
		switch c.action {
		case ActionCreate:
			id, err := insert(ctx, tx, c.after, at, actor.ID)
			if err != nil {
				return p, err
			}
			ids[c.after.Code] = id
			created = append(created, c.after.Code)
			if _, err := audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "bounties.create", TargetKind: "bounty", TargetID: c.after.Code,
				Summary: i18n.Encode(tr.M("bounty %s created by import", c.after.Code)), After: snapshot(c.after)})); err != nil {
				return p, err
			}
		case ActionReplace:
			if err := update(ctx, tx, c.after, max(at, c.before.UpdatedAt+1), actor.ID); err != nil {
				return p, err
			}
			replaced = append(replaced, c.after.Code)
			if _, err := audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "bounties.update", TargetKind: "bounty", TargetID: c.after.Code,
				Summary: i18n.Encode(tr.M("bounty %s replaced by import", c.after.Code)), Before: snapshot(c.before), After: snapshot(c.after)})); err != nil {
				return p, err
			}
		case ActionDelete:
			if _, err := tx.Exec(ctx, "DELETE FROM web_bounties WHERE id = $1;", c.before.ID); err != nil {
				return p, err
			}
			deleted = append(deleted, c.before.Code)
			if _, err := audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "bounties.delete", TargetKind: "bounty", TargetID: c.before.Code,
				Summary: i18n.Encode(tr.M("bounty %s deleted by import", c.before.Code)), Before: snapshot(c.before)})); err != nil {
				return p, err
			}
		}
	}
	// The rank: that of the page after the import, for each bounty that does not already have
	// its own.
	byCode := map[string]Notice{}
	for _, n := range current {
		byCode[n.Code] = n
	}
	for i, n := range final {
		id, was := n.ID, -1
		if old, ok := byCode[n.Code]; ok {
			was = old.Order
		} else {
			id, was = ids[n.Code], n.Order
		}
		if was == i+1 {
			continue
		}
		if _, err := tx.Exec(ctx, "UPDATE web_bounties SET sort_order = $1 WHERE id = $2;", i+1, id); err != nil {
			return p, err
		}
	}
	summary := tr.M("import of %d bounties (merge: the bounties missing from the document are kept): %s", len(notices), p.Summary())
	if replace {
		summary = tr.M("import of %d bounties (replacement: the bounties missing from the document are deleted): %s", len(notices), p.Summary())
	}
	_, err = audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "bounties.import", TargetKind: "bounty", TargetID: "import",
		Summary: i18n.Encode(summary),
		After:   map[string]any{"created": created, "replaced": replaced, "deleted": deleted, "unchanged": p.Same, "kept": p.Kept}}))
	return p, err
}

// ---- Section of the full import and export -----------------------------------------------------

// RecordsSection is the name of the bounties section in the envelope of the full import and
// export (internal/overlay).
const RecordsSection = "web_bounties"

// ExportRecords returns the section as JSON: the list of bounties, in page order.
func ExportRecords(ctx context.Context, d db.Database) (json.RawMessage, error) {
	notices, err := list(ctx, d)
	if err != nil {
		return nil, err
	}
	out := make([]docNotice, 0, len(notices))
	for _, n := range notices {
		out = append(out, toDoc(n))
	}
	return json.Marshal(out)
}

func parseRecords(raw json.RawMessage) ([]Notice, error) {
	doc, err := json.Marshal(struct {
		Format   string          `json:"format"`
		Version  int             `json:"version"`
		Bounties json.RawMessage `json:"bounties"`
	}{Format, Version, raw})
	if err != nil {
		return nil, err
	}
	return Parse(doc)
}

// CheckRecords checks the imported section without writing anything (overlay.RecordSection.Check);
// returns a summary.
func CheckRecords(ctx context.Context, d db.Database, raw json.RawMessage) (i18n.Msg, error) {
	notices, err := parseRecords(raw)
	if err != nil {
		return i18n.Msg{}, err
	}
	current, err := list(ctx, d)
	if err != nil {
		return i18n.Msg{}, err
	}
	p, _, final := plan(current, notices, false)
	if tooMany(current, final) {
		return i18n.Msg{}, ErrFull
	}
	return tr.M("Bounties: %s.", p.Summary()), nil
}

// RecordsState returns the hash of the bounties in the database (overlay.RecordSection.State):
// the full import refuses to write the section if it has changed since its preview (batch 128,
// review 5-09).
func RecordsState(ctx context.Context, d db.Database) (string, error) {
	notices, err := list(ctx, d)
	if err != nil {
		return "", err
	}
	return listState(notices), nil
}

// ApplyRecords writes the section in the transaction of the full import: the bounties it
// gives are created or replaced, the others stay. The full import keeps its own log: the
// actor of the bounty lines is the system.
func ApplyRecords(ctx context.Context, tx *db.Tx, raw json.RawMessage, at int64) error {
	notices, err := parseRecords(raw)
	if err != nil {
		return err
	}
	_, err = apply(ctx, tx, Actor{Login: "full-import"}, notices, false, at, "")
	return err
}
