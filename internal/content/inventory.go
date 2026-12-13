package content

// The record of the missing files kept in the database (Go extension X24,
// docs/intended-deviations.md): table content_misses, one row per path requested and not found.
// The request path only updates memory (Store.miss); SetInventory starts the writer, which sends
// what accumulated every kInventoryFlush, in one transaction. CheckFound marks the paths the
// server serves again (after a Reindex), and RepairsDue / RepairsAnnounced give them to the
// repair rows of F_RELOAD_FILE_MST (internal/themes, extension X25).

import (
	"context"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/storage"
)

const (
	// kInventoryFlush: delay between two writes of the record.
	kInventoryFlush = 30 * time.Second
	// kMaxMissRows: the table keeps at most this many paths; a new path beyond it is not
	// recorded (an existing one still counts).
	kMaxMissRows = 20_000
	// PlaceholderMaxAge is the cache lifetime of a replacement image (Cache-Control max-age, in
	// seconds): a proxy may serve it that long after the file is back, so a repair row waits
	// that long after the file was found.
	PlaceholderMaxAge = 300
)

// missDelta is what memory counted for a path since the last write.
type missDelta struct {
	first, last int64 // Unix seconds
	n           int64
}

// MissRecord is a row of the record.
type MissRecord struct {
	Path      string
	FirstSeen time.Time
	LastSeen  time.Time
	Requests  int64
	// Found is when the server served the file again (zero: still missing).
	Found time.Time
	// Announced is the F_RELOAD_FILE_MST row that told the phones to delete their copy (0: none).
	Announced int64
}

// Missing reports whether the file is still missing.
func (r MissRecord) Missing() bool { return r.Found.IsZero() }

// Placeholder reports whether the server answered this path with a replacement image (.png,
// .jpg): the only kind a phone keeps.
func Placeholder(rel string) bool {
	switch strings.ToLower(path.Ext(rel)) {
	case ".png", ".jpg", ".jpeg":
		return true
	}
	return false
}

// SetInventory keeps the record in d (nil: memory only, as before X24): it loads the paths
// still missing into memory, then writes what accumulates every 30 s until ctx is cancelled.
// Call it once, before serving; call FlushMisses once more before closing d.
func (s *Store) SetInventory(ctx context.Context, d db.Database) error {
	if d == nil {
		return nil
	}
	res, err := d.Exec(ctx, "SELECT path, requests FROM content_misses WHERE found_at = 0 ORDER BY path;")
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.inv = d
	s.deltas = map[string]*missDelta{}
	for _, row := range res.Rows() {
		if len(s.misses) >= kMaxMisses {
			break
		}
		p := row.String("path")
		if _, ok := s.misses[p]; !ok {
			s.misses[p] = int(row.Int64("requests"))
		}
	}
	s.mu.Unlock()
	go func() {
		t := time.NewTicker(kInventoryFlush)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := s.FlushMisses(ctx); err != nil && ctx.Err() == nil {
					s.log.Warn("missing-files record: write failed, retrying later", "error", err)
				}
			}
		}
	}()
	return nil
}

// noteMiss counts a request for the next write (lock held).
func (s *Store) noteMissLocked(rel string, now int64) {
	if s.inv == nil {
		return
	}
	d := s.deltas[rel]
	if d == nil {
		d = &missDelta{first: now}
		s.deltas[rel] = d
	}
	d.last = now
	d.n++
}

// FlushMisses writes the requests counted since the last write. A path the server had found
// again and that is requested missing afterwards is missing again (its announcement is
// forgotten: if it comes back, a new row will announce it). On failure, the counts go back to
// memory for the next write.
func (s *Store) FlushMisses(ctx context.Context) error {
	s.mu.Lock()
	d, pending := s.inv, s.deltas
	if d == nil || len(pending) == 0 {
		s.mu.Unlock()
		return nil
	}
	s.deltas = map[string]*missDelta{}
	s.mu.Unlock()

	paths := make([]string, 0, len(pending))
	for p := range pending {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	err := db.RunInTx(ctx, d, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, "SELECT COUNT(*) AS n FROM content_misses;")
		if err != nil {
			return err
		}
		rows := res.Front().Int64("n")
		for _, p := range paths {
			m := pending[p]
			up, err := tx.Exec(ctx, "UPDATE content_misses SET last_seen = $1, requests = requests + $2,"+
				" announced_id = CASE WHEN found_at > 0 AND found_at <= $1 THEN 0 ELSE announced_id END,"+
				" found_at = CASE WHEN found_at > 0 AND found_at <= $1 THEN 0 ELSE found_at END"+
				" WHERE path = $3;", m.last, m.n, p)
			if err != nil {
				return err
			}
			if up.AffectedRows() > 0 || rows >= kMaxMissRows {
				continue
			}
			if _, err := tx.Exec(ctx, "INSERT INTO content_misses(path, first_seen, last_seen, requests) VALUES($1, $2, $3, $4);",
				p, m.first, m.last, m.n); err != nil {
				return err
			}
			rows++
		}
		return nil
	})
	if err != nil {
		s.mu.Lock()
		for p, m := range pending {
			if cur := s.deltas[p]; cur != nil {
				cur.first, cur.n = min(cur.first, m.first), cur.n+m.n
				cur.last = max(cur.last, m.last)
			} else {
				s.deltas[p] = m
			}
		}
		s.mu.Unlock()
	}
	return err
}

// Resolves reports whether the server serves a game file for this requested path ("/content/…",
// "/mst/…", cleaned): the exact path in a root, or under /content its name in the index. The
// theme files (X19) and the replacement images do not count.
func (s *Store) Resolves(rel string) bool {
	rel = path.Clean("/" + strings.TrimLeft(rel, "/"))
	if strings.Contains(rel, "..") {
		return false
	}
	for _, root := range s.roots {
		if st, err := storage.Stat(filepath.Join(root, filepath.FromSlash(rel))); err == nil && st.Mode().IsRegular() {
			return true
		}
	}
	if strings.HasPrefix(rel, "/content/") {
		_, ok := s.idx.Load().byName[strings.ToLower(path.Base(rel))]
		return ok
	}
	return false
}

// CheckFound looks at each path still missing in the record (and in memory): one the server
// serves now gets its date of return, and leaves the memory (Misses, public site). Returns them,
// sorted. Without a record, only the memory is looked at.
func (s *Store) CheckFound(ctx context.Context, now time.Time) ([]string, error) {
	if err := s.FlushMisses(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	d := s.inv
	candidates := map[string]bool{}
	for p := range s.misses {
		candidates[p] = true
	}
	s.mu.Unlock()
	if d != nil {
		res, err := d.Exec(ctx, "SELECT path FROM content_misses WHERE found_at = 0;")
		if err != nil {
			return nil, err
		}
		for _, row := range res.Rows() {
			candidates[row.String("path")] = true
		}
	}
	var found []string
	for p := range candidates {
		if s.Resolves(p) {
			found = append(found, p)
		}
	}
	sort.Strings(found)
	if len(found) == 0 {
		return nil, nil
	}
	if d != nil {
		err := db.RunInTx(ctx, d, func(tx *db.Tx) error {
			for _, p := range found {
				if _, err := tx.Exec(ctx, "UPDATE content_misses SET found_at = $1, announced_id = 0 WHERE path = $2 AND found_at = 0;",
					now.Unix(), p); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	for _, p := range found {
		delete(s.misses, p)
	}
	s.mu.Unlock()
	s.log.Info("missing files found again", "files", len(found))
	return found, nil
}

// Record returns the rows of the record, those still missing first, then by path (the pending
// counts written first). nil, false: no record (memory only).
func (s *Store) Record(ctx context.Context) ([]MissRecord, bool, error) {
	s.mu.Lock()
	d := s.inv
	s.mu.Unlock()
	if d == nil {
		return nil, false, nil
	}
	if err := s.FlushMisses(ctx); err != nil {
		return nil, true, err
	}
	res, err := d.Exec(ctx, "SELECT path, first_seen, last_seen, requests, found_at, announced_id FROM content_misses"+
		" ORDER BY found_at, path;")
	if err != nil {
		return nil, true, err
	}
	out := make([]MissRecord, 0, res.Len())
	for _, row := range res.Rows() {
		r := MissRecord{Path: row.String("path"), FirstSeen: time.Unix(row.Int64("first_seen"), 0),
			LastSeen: time.Unix(row.Int64("last_seen"), 0), Requests: row.Int64("requests"), Announced: row.Int64("announced_id")}
		if f := row.Int64("found_at"); f > 0 {
			r.Found = time.Unix(f, 0)
		}
		out = append(out, r)
	}
	return out, true, nil
}

// RepairsDue returns the replacement images found again at least PlaceholderMaxAge before now
// and not announced yet: the paths a repair row of F_RELOAD_FILE_MST must name (extension X25).
// Implements themes.RepairSource.
func (s *Store) RepairsDue(ctx context.Context, tx db.Database, now time.Time) ([]string, error) {
	res, err := tx.Exec(ctx, "SELECT path FROM content_misses WHERE found_at > 0 AND found_at <= $1 AND announced_id = 0 ORDER BY path;",
		now.Unix()-PlaceholderMaxAge)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, row := range res.Rows() {
		if p := row.String("path"); Placeholder(p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// RepairsAnnounced records that row id of F_RELOAD_FILE_MST names these paths, in the caller's
// transaction. Implements themes.RepairSource.
func (s *Store) RepairsAnnounced(ctx context.Context, tx db.Database, paths []string, id int64) error {
	for _, p := range paths {
		if _, err := tx.Exec(ctx, "UPDATE content_misses SET announced_id = $1 WHERE path = $2;", id, p); err != nil {
			return err
		}
	}
	return nil
}
