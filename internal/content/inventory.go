package content

// The record of the missing files kept in the database (Go extension X24,
// docs/intended-deviations.md): table content_misses, one row per path requested and not found.
// The request path only updates memory (Store.miss); SetInventory starts the writer, which sends
// what accumulated every kInventoryFlush, in one transaction. CheckRecord marks the paths the
// server serves again (after a Reindex), and RepairsDue / RepairsAnnounced give them to the
// repair rows of F_RELOAD_FILE_MST (internal/themes, extension X25).
//
// Extension X42 (standin.go): a path the server serves with a stand-in keeps its row, with the
// date the stand-in came (found_at) and its kind (stand_in): the game is served, the original
// is still wanted. A stand-in nobody asked for gets a row too (0 request). The day the original
// takes the place of the stand-in, the row is found again, at that date, and keeps the kind of
// the stand-in it replaced (replaced_stand_in): the phones may hold that stand-in, whatever its
// type, so a repair row names the file. The same when another stand-in takes its place (the
// record knows it by stand_in_sum, the SHA-256 of the stand-in served), and when the stand-in
// left first and the path was missing for a while: the row remembers it until a file is served.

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
	// Found is when the server served the file again (zero: still missing); for a stand-in,
	// when the stand-in came.
	Found time.Time
	// Announced is the F_RELOAD_FILE_MST row that told the phones to delete their copy (0: none).
	Announced int64
	// StandIn is the kind of the stand-in the server serves at this path (extension X42; "":
	// none); Declared and Note come from its declaration, when the index still holds it.
	StandIn  string
	Declared bool
	Note     string
	// Replaced is the kind of the stand-in the file served (the original found again, or
	// another stand-in) took the place of, at once or after the path was missing for a while
	// ("": none): the phones that hold that stand-in are told to delete it, whatever the type
	// of the file.
	Replaced string
}

// Missing reports whether the server serves nothing at this path.
func (r MissRecord) Missing() bool { return r.Found.IsZero() }

// Wanted reports whether the game file is still wanted: missing, or served by a stand-in.
func (r MissRecord) Wanted() bool { return r.Found.IsZero() || r.StandIn != "" }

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
				" stand_in = CASE WHEN found_at > 0 AND found_at <= $1 THEN '' ELSE stand_in END,"+
				" stand_in_sum = CASE WHEN found_at > 0 AND found_at <= $1 THEN '' ELSE stand_in_sum END,"+
				// The phones may still hold the stand-in that was served, or the one whose
				// replacement they were not told of yet.
				" replaced_stand_in = CASE WHEN found_at > 0 AND found_at <= $1 THEN"+
				" (CASE WHEN stand_in <> '' THEN stand_in WHEN announced_id = 0 THEN replaced_stand_in ELSE '' END)"+
				" ELSE replaced_stand_in END,"+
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

// RecordCheck is what a check of the record changed.
type RecordCheck struct {
	// Found: the paths the server serves again with a game file, sorted.
	Found []string
	// StandIns: the paths newly known as served by a stand-in, sorted: a missing path a
	// stand-in now answers, a path found again that a stand-in answers, a stand-in nobody had
	// asked for, a stand-in that took the place of another one.
	StandIns []string
	// Gone: the paths a stand-in served and that nothing serves any more, sorted.
	Gone []string
}

// recordWrite is a change of a row of the record: the row of path gets found, standIn (with
// sum, the SHA-256 of that stand-in) and replaced (the kind of the stand-in its file took the
// place of), and its announcement is forgotten when reannounce is set. insert: the row is
// created when missing.
type recordWrite struct {
	path       string
	found      int64
	standIn    string
	sum        string
	replaced   string
	reannounce bool
	insert     bool
}

// CheckFound checks the record (CheckRecord) and returns the paths found again.
func (s *Store) CheckFound(ctx context.Context, now time.Time) ([]string, error) {
	res, err := s.CheckRecord(ctx, now)
	return res.Found, err
}

// CheckRecord compares the record (and the memory) with what the server serves now, after a
// Reindex:
//   - a missing path the server serves again gets its date of return and leaves the memory
//     (Misses, public site): found again, or, when a stand-in answers it, served by a stand-in;
//   - a path a stand-in served is found again the day a game file answers it (its announcement
//     is forgotten and the kind of the stand-in kept: the phones that hold the stand-in must be
//     told, RepairsDue), and missing again when nothing answers it (the kind is kept too, for
//     the day a file answers);
//   - a path a stand-in served and that another stand-in now serves gets the date and the kind
//     of the new one, and the phones are told the same way;
//   - a path found again that a stand-in answers is marked so (a record older than X42);
//   - a stand-in no row speaks for gets one, with no request.
//
// Without a record, only the memory is looked at: a missing path the server serves again leaves it.
func (s *Store) CheckRecord(ctx context.Context, now time.Time) (RecordCheck, error) {
	var res RecordCheck
	if err := s.FlushMisses(ctx); err != nil {
		return res, err
	}
	type row struct {
		found    int64
		standIn  string
		sum      string // of the stand-in; "" in a row older than the column
		replaced string
		requests int64
	}
	s.mu.Lock()
	d := s.inv
	rows := map[string]row{}
	for p, n := range s.misses {
		rows[p] = row{requests: int64(n)}
	}
	s.mu.Unlock()
	if d != nil {
		q, err := d.Exec(ctx, "SELECT path, found_at, stand_in, stand_in_sum, replaced_stand_in, requests FROM content_misses;")
		if err != nil {
			return res, err
		}
		for _, r := range q.Rows() {
			rows[r.String("path")] = row{found: r.Int64("found_at"), standIn: r.String("stand_in"), sum: r.String("stand_in_sum"),
				replaced: r.String("replaced_stand_in"), requests: r.Int64("requests")}
		}
	}
	var writes []recordWrite
	served := map[string]bool{}   // paths that leave the memory
	missing := map[string]int64{} // paths that come back into it, with their requests
	spoken := map[string]bool{}   // stand-ins (by their own path) a row speaks for
	for p, r := range rows {
		si, standIn := s.StandInFor(p)
		if standIn {
			spoken[si.Path] = true
		}
		switch {
		case r.found == 0 && standIn:
			writes = append(writes, recordWrite{path: p, found: now.Unix(), standIn: si.Kind, sum: si.Sum, replaced: r.replaced, reannounce: true})
			res.StandIns = append(res.StandIns, p)
			served[p] = true
		case r.found == 0:
			if s.Resolves(p) {
				writes = append(writes, recordWrite{path: p, found: now.Unix(), replaced: r.replaced, reannounce: true})
				res.Found = append(res.Found, p)
				served[p] = true
			}
		case r.standIn != "" && standIn:
			switch {
			case r.sum != "" && r.sum != si.Sum:
				// Another stand-in took its place: the phones may hold the first one.
				writes = append(writes, recordWrite{path: p, found: now.Unix(), standIn: si.Kind, sum: si.Sum,
					replaced: r.standIn, reannounce: true})
				res.StandIns = append(res.StandIns, p)
			case si.Kind != r.standIn || r.sum == "":
				writes = append(writes, recordWrite{path: p, found: r.found, standIn: si.Kind, sum: si.Sum, replaced: r.replaced})
			}
		case r.standIn != "":
			if s.Resolves(p) {
				writes = append(writes, recordWrite{path: p, found: now.Unix(), replaced: r.standIn, reannounce: true})
				res.Found = append(res.Found, p)
			} else {
				writes = append(writes, recordWrite{path: p, replaced: r.standIn, reannounce: true})
				res.Gone = append(res.Gone, p)
				missing[p] = r.requests
			}
		case standIn:
			writes = append(writes, recordWrite{path: p, found: r.found, standIn: si.Kind, sum: si.Sum, replaced: r.replaced})
			res.StandIns = append(res.StandIns, p)
		}
	}
	if d != nil {
		for _, si := range s.StandIns() {
			if !spoken[si.Path] {
				writes = append(writes, recordWrite{path: si.Path, found: now.Unix(), standIn: si.Kind, sum: si.Sum, insert: true})
				res.StandIns = append(res.StandIns, si.Path)
			}
		}
	}
	sort.Strings(res.Found)
	sort.Strings(res.StandIns)
	sort.Strings(res.Gone)
	if d != nil && len(writes) > 0 {
		sort.Slice(writes, func(i, j int) bool { return writes[i].path < writes[j].path })
		err := db.RunInTx(ctx, d, func(tx *db.Tx) error {
			for _, w := range writes {
				up, err := tx.Exec(ctx, "UPDATE content_misses SET found_at = $1, stand_in = $2, stand_in_sum = $3,"+
					" replaced_stand_in = $4, announced_id = CASE WHEN $5 = 1 THEN 0 ELSE announced_id END WHERE path = $6;",
					w.found, w.standIn, w.sum, w.replaced, boolInt(w.reannounce), w.path)
				if err != nil {
					return err
				}
				if !w.insert || up.AffectedRows() > 0 {
					continue
				}
				if _, err := tx.Exec(ctx, "INSERT INTO content_misses(path, first_seen, last_seen, requests, found_at, stand_in, stand_in_sum)"+
					" VALUES($1, $2, $2, 0, $2, $3, $4);", w.path, w.found, w.standIn, w.sum); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return RecordCheck{}, err
		}
	}
	s.mu.Lock()
	for p := range served {
		delete(s.misses, p)
	}
	for p, n := range missing {
		if _, known := s.misses[p]; !known && len(s.misses) < kMaxMisses {
			s.misses[p] = int(n)
		}
	}
	s.mu.Unlock()
	if len(res.Found)+len(res.StandIns)+len(res.Gone) > 0 {
		s.log.Info("missing files checked", "found_again", len(res.Found), "stand_ins", len(res.StandIns), "stand_ins_gone", len(res.Gone))
	}
	return res, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// Record returns the rows of the record, those still missing first, then by path (the pending
// counts written first); a path served by a stand-in has its kind (as the last CheckRecord saw
// it). nil, false: no record (memory only).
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
	res, err := d.Exec(ctx, "SELECT path, first_seen, last_seen, requests, found_at, announced_id, stand_in, replaced_stand_in"+
		" FROM content_misses ORDER BY found_at, path;")
	if err != nil {
		return nil, true, err
	}
	out := make([]MissRecord, 0, res.Len())
	for _, row := range res.Rows() {
		r := MissRecord{Path: row.String("path"), FirstSeen: time.Unix(row.Int64("first_seen"), 0),
			LastSeen: time.Unix(row.Int64("last_seen"), 0), Requests: row.Int64("requests"), Announced: row.Int64("announced_id")}
		if f := row.Int64("found_at"); f > 0 {
			r.Found = time.Unix(f, 0)
			r.StandIn, r.Replaced = row.String("stand_in"), row.String("replaced_stand_in")
		}
		if r.StandIn != "" {
			if si, ok := s.StandInFor(r.Path); ok {
				r.Declared, r.Note = si.Declared, si.Note
			}
		}
		out = append(out, r)
	}
	return out, true, nil
}

// RepairsDue returns the paths a repair row of F_RELOAD_FILE_MST must name (extension X25): the
// files served again at least PlaceholderMaxAge before now, not announced yet, of which a phone
// may hold another content:
//   - a replacement image: every .png or .jpg found again. One a stand-in serves counts when a
//     phone asked for it while it was missing (it kept the replacement); one nobody asked for
//     waits for its original (extension X42);
//   - a stand-in: every file, whatever its type, that took the place of a stand-in, the
//     original or another stand-in (extension X42). A script missing then found again is not
//     named: the phones got a 404 and hold nothing.
//
// Implements themes.RepairSource.
func (s *Store) RepairsDue(ctx context.Context, tx db.Database, now time.Time) ([]string, error) {
	res, err := tx.Exec(ctx, "SELECT path, replaced_stand_in FROM content_misses WHERE found_at > 0 AND found_at <= $1"+
		" AND announced_id = 0 AND (stand_in = '' OR requests > 0 OR replaced_stand_in <> '') ORDER BY path;",
		now.Unix()-PlaceholderMaxAge)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, row := range res.Rows() {
		if p := row.String("path"); Placeholder(p) || row.String("replaced_stand_in") != "" {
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
