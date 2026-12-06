package bounty

// Bounties in the database (table web_bounties). Each write goes through a transaction that
// also carries its audit log line: the change and its trace succeed or fail together. The
// SQL is in the SQLite dialect; internal/db translates it for PostgreSQL.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
)

// Actor is the admin account that writes; zero ID: the server itself (full import).
type Actor struct {
	ID    int64
	Login string
	IP    string
	// MCPKey is the MCP server key that acts (batch 131), 0: the account itself; the log then
	// gives the actor "mcp", with this key as id and Login as name ("mcp:<name>").
	MCPKey int64
}

func (a Actor) entry(e audit.Entry) audit.Entry {
	e.ActorKind, e.ActorID, e.ActorName, e.IP = audit.ActorAdmin, strconv.FormatInt(a.ID, 10), a.Login, a.IP
	switch {
	case a.MCPKey != 0:
		e.ActorKind, e.ActorID = audit.ActorMCP, strconv.FormatInt(a.MCPKey, 10)
	case a.ID == 0:
		e.ActorKind, e.ActorID = audit.ActorSystem, ""
	}
	return e
}

// Errors of a write.
var (
	// ErrNotFound: the bounty does not exist (or no longer exists).
	ErrNotFound = tr.Errorf("bounty not found")
	// ErrConflict: the bounty has changed since the form was opened.
	ErrConflict = tr.Errorf("the bounty has changed since this page was opened")
	// ErrFull: the table has reached MaxNotices.
	ErrFull = tr.Errorf("the number of bounties has reached its bound")
)

// errCodeTaken is the rejection of an id already taken.
var errCodeTaken = tr.N("This id is already that of another bounty.")

// Invalid means validation rejected the bounty; nothing was written.
type Invalid struct{ Problems []Problem }

func (e *Invalid) Error() string { return e.msg().String() }

// Unwrap returns the first reason as an *i18n.Error, for i18n.Localize.
func (e *Invalid) Unwrap() error { return &i18n.Error{Msg: e.msg()} }

func (e *Invalid) msg() i18n.Msg {
	if len(e.Problems) == 0 {
		return tr.N("bounty rejected")
	}
	return e.Problems[0].Msg
}

// Store holds the bounties of the database.
type Store struct {
	db  *db.DB
	now func() time.Time
}

// NewStore returns the bounties of database d (nil: no bounty, nothing is written).
func NewStore(d *db.DB, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{db: d, now: now}
}

// Enabled reports whether a database is present.
func (s *Store) Enabled() bool { return s != nil && s.db != nil }

// stored is the JSON document of the content_json column.
type stored struct {
	EN    Text   `json:"en"`
	FR    Text   `json:"fr"`
	Links []Link `json:"links,omitempty"`
}

func (n Notice) contentJSON() (string, error) {
	b, err := json.Marshal(stored{EN: n.EN, FR: n.FR, Links: n.Links})
	return string(b), err
}

func scan(row db.Row) Notice {
	n := Notice{ID: row.Int64("id"), Code: row.String("code"), Category: row.String("category"), Order: int(row.Int64("sort_order")),
		State: row.String("state"), Priority: row.String("priority"), List: row.String("list_text"),
		CreatedAt: row.Int64("created_at"), UpdatedAt: row.Int64("updated_at"), UpdatedBy: row.Int64("updated_by")}
	var c stored
	if json.Unmarshal([]byte(row.String("content_json")), &c) == nil {
		n.EN, n.FR, n.Links = c.EN, c.FR, c.Links
	}
	return n
}

// list returns the bounties, in page order.
func list(ctx context.Context, d db.Database) ([]Notice, error) {
	res, err := d.Exec(ctx, "SELECT id, code, category, sort_order, state, priority, content_json, list_text, created_at, updated_at, updated_by"+
		" FROM web_bounties ORDER BY sort_order, id;")
	if err != nil {
		return nil, err
	}
	out := make([]Notice, 0, res.Len())
	for _, row := range res.Rows() {
		out = append(out, scan(row))
	}
	sort.SliceStable(out, func(i, j int) bool { return Less(out[i], out[j]) })
	return out, nil
}

func get(ctx context.Context, d db.Database, id int64) (Notice, bool, error) {
	res, err := d.Exec(ctx, "SELECT id, code, category, sort_order, state, priority, content_json, list_text, created_at, updated_at, updated_by"+
		" FROM web_bounties WHERE id = $1;", id)
	if err != nil || res.Empty() {
		return Notice{}, false, err
	}
	return scan(res.Front()), true, nil
}

// List returns the bounties, in page order (category, rank).
func (s *Store) List(ctx context.Context) ([]Notice, error) {
	if !s.Enabled() {
		return nil, nil
	}
	return list(ctx, s.db)
}

// Get returns a bounty by its row id.
func (s *Store) Get(ctx context.Context, id int64) (Notice, bool, error) {
	if !s.Enabled() {
		return Notice{}, false, nil
	}
	return get(ctx, s.db, id)
}

// snapshot returns a bounty as the log keeps it. The full list is not there: its number of
// lines and its hash are enough to tell whether it changed.
func snapshot(n Notice) map[string]any {
	m := map[string]any{"code": n.Code, "category": n.Category, "state": n.State, "priority": n.Priority, "position": n.Order,
		"en": n.EN, "fr": n.FR, "links": n.Links, "list_lines": n.ListLines()}
	if n.List != "" {
		sum := sha256.Sum256([]byte(n.List))
		m["list_digest"] = hex.EncodeToString(sum[:8])
	}
	return m
}

func codeTaken(ctx context.Context, d db.Database, code string, except int64) (bool, error) {
	res, err := d.Exec(ctx, "SELECT id FROM web_bounties WHERE code = $1;", code)
	if err != nil || res.Empty() {
		return false, err
	}
	return res.Front().Int64("id") != except, nil
}

func insert(ctx context.Context, d db.Database, n Notice, at, by int64) (int64, error) {
	content, err := n.contentJSON()
	if err != nil {
		return 0, err
	}
	res, err := d.Exec(ctx, "INSERT INTO web_bounties(code, category, sort_order, state, priority, content_json, list_text, created_at, updated_at, updated_by)"+
		" VALUES($1, $2, $3, $4, $5, $6, $7, $8, $8, $9);", n.Code, n.Category, n.Order, n.State, n.Priority, content, n.List, at, by)
	if err != nil {
		return 0, err
	}
	return res.InsertID(), nil
}

func update(ctx context.Context, d db.Database, n Notice, at, by int64) error {
	content, err := n.contentJSON()
	if err != nil {
		return err
	}
	_, err = d.Exec(ctx, "UPDATE web_bounties SET code = $1, category = $2, state = $3, priority = $4, content_json = $5, list_text = $6,"+
		" updated_at = $7, updated_by = $8 WHERE id = $9;", n.Code, n.Category, n.State, n.Priority, content, n.List, at, by, n.ID)
	return err
}

// Create writes a new bounty, at the end of the list; returns its row id. *Invalid: validation
// rejected it.
func (s *Store) Create(ctx context.Context, actor Actor, n Notice) (int64, error) {
	n.Normalize()
	if problems := n.Check(); len(problems) > 0 {
		return 0, &Invalid{problems}
	}
	var id int64
	err := db.RunInTx(ctx, s.db, func(tx *db.Tx) error {
		if taken, err := codeTaken(ctx, tx, n.Code, 0); err != nil {
			return err
		} else if taken {
			return &Invalid{[]Problem{{"code", errCodeTaken}}}
		}
		res, err := tx.Exec(ctx, "SELECT COUNT(*) AS n, COALESCE(MAX(sort_order), 0) AS max_order FROM web_bounties;")
		if err != nil {
			return err
		}
		if res.Front().Int64("n") >= MaxNotices {
			return ErrFull
		}
		n.Order = int(res.Front().Int64("max_order")) + 1
		if id, err = insert(ctx, tx, n, s.now().Unix(), actor.ID); err != nil {
			return err
		}
		_, err = audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "bounties.create", TargetKind: "bounty", TargetID: n.Code,
			Summary: i18n.Encode(tr.M("bounty %s created (%s)", n.Code, StateLabel(n.State))), After: snapshot(n)}))
		return err
	})
	return id, err
}

// Update rewrites a bounty. version is its updated_at when the form was opened (0: no check):
// if it has changed in the meantime, ErrConflict and nothing is written.
func (s *Store) Update(ctx context.Context, actor Actor, n Notice, version int64) error {
	n.Normalize()
	if problems := n.Check(); len(problems) > 0 {
		return &Invalid{problems}
	}
	return db.RunInTx(ctx, s.db, func(tx *db.Tx) error {
		before, ok, err := get(ctx, tx, n.ID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if version != 0 && before.UpdatedAt != version {
			return ErrConflict
		}
		if taken, err := codeTaken(ctx, tx, n.Code, n.ID); err != nil {
			return err
		} else if taken {
			return &Invalid{[]Problem{{"code", errCodeTaken}}}
		}
		n.Order = before.Order
		if err := update(ctx, tx, n, nextVersion(before, s.now()), actor.ID); err != nil {
			return err
		}
		summary := tr.M("bounty %s edited", n.Code)
		if before.Code != n.Code {
			summary = tr.M("bounty %s edited, renamed %s", before.Code, n.Code)
		}
		_, err = audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "bounties.update", TargetKind: "bounty", TargetID: n.Code,
			Summary: i18n.Encode(summary), Before: snapshot(before), After: snapshot(n)}))
		return err
	})
}

// nextVersion returns the modification date of a write of before, which also serves as the
// form's version: always greater than the previous one, even within the same second, so that a
// second write prepared on the old version is a conflict (batch 128, review 5-13).
func nextVersion(before Notice, now time.Time) int64 {
	return max(now.Unix(), before.UpdatedAt+1)
}

// SetState changes the state of a bounty; false: it already had this state, nothing is written.
func (s *Store) SetState(ctx context.Context, actor Actor, id int64, state string) (bool, error) {
	if !validState(state) {
		return false, &Invalid{[]Problem{{"state", errUnknownState}}}
	}
	changed := false
	err := db.RunInTx(ctx, s.db, func(tx *db.Tx) error {
		before, ok, err := get(ctx, tx, id)
		if err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if before.State == state {
			return nil
		}
		if _, err := tx.Exec(ctx, "UPDATE web_bounties SET state = $1, updated_at = $2, updated_by = $3 WHERE id = $4;",
			state, nextVersion(before, s.now()), actor.ID, id); err != nil {
			return err
		}
		changed = true
		_, err = audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "bounties.state", TargetKind: "bounty", TargetID: before.Code,
			Summary: i18n.Encode(tr.M("bounty %s: %s → %s", before.Code, StateLabel(before.State), StateLabel(state))),
			Before:  map[string]any{"state": before.State}, After: map[string]any{"state": state}}))
		return err
	})
	return changed, err
}

// renumber writes the rank of each bounty of notices (in the wanted order) that does not
// already have its own: 1, 2, 3…
func renumber(ctx context.Context, d db.Database, notices []Notice) error {
	for i, n := range notices {
		if n.Order == i+1 {
			continue
		}
		if _, err := d.Exec(ctx, "UPDATE web_bounties SET sort_order = $1 WHERE id = $2;", i+1, n.ID); err != nil {
			return err
		}
	}
	return nil
}

// Move moves a bounty up (up) or down one rank within its category; false: it is already at
// the end, nothing is written.
func (s *Store) Move(ctx context.Context, actor Actor, id int64, up bool) (bool, error) {
	moved := false
	err := db.RunInTx(ctx, s.db, func(tx *db.Tx) error {
		all, err := list(ctx, tx)
		if err != nil {
			return err
		}
		i := -1
		for k := range all {
			if all[k].ID == id {
				i = k
			}
		}
		if i < 0 {
			return ErrNotFound
		}
		j := i + 1
		if up {
			j = i - 1
		}
		if j < 0 || j >= len(all) || all[j].Category != all[i].Category {
			return nil
		}
		code := all[i].Code
		all[i], all[j] = all[j], all[i]
		if err := renumber(ctx, tx, all); err != nil {
			return err
		}
		moved = true
		summary := tr.M("bounty %s moved down one rank (%d → %d)", code, i+1, j+1)
		if up {
			summary = tr.M("bounty %s moved up one rank (%d → %d)", code, i+1, j+1)
		}
		_, err = audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "bounties.order", TargetKind: "bounty", TargetID: code,
			Summary: i18n.Encode(summary),
			Before:  map[string]any{"position": i + 1}, After: map[string]any{"position": j + 1}}))
		return err
	})
	return moved, err
}

// Delete deletes a bounty; the log keeps its texts.
func (s *Store) Delete(ctx context.Context, actor Actor, id int64) (Notice, error) {
	var before Notice
	err := db.RunInTx(ctx, s.db, func(tx *db.Tx) error {
		var ok bool
		var err error
		if before, ok, err = get(ctx, tx, id); err != nil {
			return err
		}
		if !ok {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, "DELETE FROM web_bounties WHERE id = $1;", id); err != nil {
			return err
		}
		_, err = audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "bounties.delete", TargetKind: "bounty", TargetID: before.Code,
			Summary: i18n.Encode(tr.M("bounty %s deleted", before.Code)), Before: snapshot(before)}))
		return err
	})
	return before, err
}
