package themes

// Repair rows of F_RELOAD_FILE_MST (Go extension X25, docs/intended-deviations.md): when the
// server answered a missing .png or .jpg with its replacement image, the phone keeps that image
// for good. Once the file is back (content.Store.CheckFound), a row of the table names it, and
// the phone deletes its copy at its next login, then downloads the real file at the launch after.
// The same row names a file whose original took the place of a stand-in (extension X42), script
// or image: the phone may hold the stand-in.
// The rows share the ids of the switches (one growing sequence, table admin_reload_repairs) and
// are published with them: dump rows, the last switch's row, every repair row.

import (
	"context"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
)

// kRepairNamesPerRow: names in one repair row at most; the largest row of the dump names 926.
const kRepairNamesPerRow = 900

// RepairSource gives the files to repair (content.Store): replacement images found again, and
// originals that took the place of a stand-in.
type RepairSource interface {
	// RepairsDue returns, read in tx, the paths ("/content/…") a new repair row must name.
	RepairsDue(ctx context.Context, tx db.Database, now time.Time) ([]string, error)
	// RepairsAnnounced records, in tx, that row id names these paths.
	RepairsAnnounced(ctx context.Context, tx db.Database, paths []string, id int64) error
}

// reloadRow is a row the server adds to the game's table: a switch, or a repair.
type reloadRow struct {
	id    int64
	names []string
	at    int64 // repair rows: Unix seconds of the announcement
}

// Repairs sums up the repair rows published (State, admin).
type Repairs struct {
	Rows   int
	Names  int
	LastID int64 // 0: none
	LastAt time.Time
}

// maxReloadID returns the largest id served, switch or repair row.
func maxReloadID(ctx context.Context, tx db.Database) (int64, error) {
	var top int64
	for _, q := range []string{"SELECT MAX(reload_id) AS m FROM admin_theme_switches;",
		"SELECT MAX(reload_id) AS m FROM admin_reload_repairs;"} {
		res, err := tx.Exec(ctx, q)
		if err != nil {
			return 0, err
		}
		if res.Len() > 0 {
			top = max(top, res.Front().Int64("m"))
		}
	}
	return top, nil
}

// announceRepairs writes, in one transaction, the repair rows of the images the source says are
// due, and marks them announced (s.mu held). Returns the number of names announced.
func (s *Service) announceRepairs(ctx context.Context, now time.Time) (int, error) {
	if s.cfg.Repairs == nil || s.dump == nil {
		return 0, nil
	}
	// A read first: the transaction only when a row is due.
	if due, err := s.cfg.Repairs.RepairsDue(ctx, s.cfg.DB, now); err != nil || len(due) == 0 {
		return 0, err
	}
	var rows []reloadRow
	err := db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		rows = nil
		due, err := s.cfg.Repairs.RepairsDue(ctx, tx, now)
		if err != nil || len(due) == 0 {
			return err
		}
		// The client reduces each name to the file name (CommonUtils::getFileName): one name
		// per file, its paths repaired by the same row.
		byName := map[string][]string{}
		for _, p := range due {
			n := path.Base(p)
			byName[n] = append(byName[n], p)
		}
		names := make([]string, 0, len(byName))
		for n := range byName {
			names = append(names, n)
		}
		sort.Strings(names)
		top, err := maxReloadID(ctx, tx)
		if err != nil {
			return err
		}
		id := nextReloadID(top, now)
		for start := 0; start < len(names); start += kRepairNamesPerRow {
			chunk := names[start:min(start+kRepairNamesPerRow, len(names))]
			var paths []string
			for _, n := range chunk {
				if _, err := tx.Exec(ctx, "INSERT INTO admin_reload_repairs(reload_id, name, created_at) VALUES($1, $2, $3);",
					id, n, now.Unix()); err != nil {
					return err
				}
				paths = append(paths, byName[n]...)
			}
			if err := s.cfg.Repairs.RepairsAnnounced(ctx, tx, paths, id); err != nil {
				return err
			}
			rows = append(rows, reloadRow{id: id, names: chunk, at: now.Unix()})
			id++
		}
		ids := make([]string, 0, len(rows))
		for _, r := range rows {
			ids = append(ids, strconv.FormatInt(r.id, 10))
		}
		summary := tr.M("Repair row %d: the phones delete %d replacement image(s) at their next login", rows[0].id, len(names))
		if slices.ContainsFunc(names, func(n string) bool { return !imageName(n) }) {
			summary = tr.M("Repair row %d: the phones delete their copy of %d file(s) at their next login", rows[0].id, len(names))
		}
		_, err = audit.Write(ctx, tx, audit.Entry{ActorKind: audit.ActorSystem, ActorName: "themes", Action: "files.repair",
			TargetKind: "reload", TargetID: ids[0], Summary: i18n.Encode(summary),
			After: map[string]any{"rows": ids, "names": names}})
		return err
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		n += len(r.names)
		s.cfg.Log.Info("themes: repair row", "reload_id", r.id, "names", len(r.names))
	}
	return n, nil
}

// imageName reports whether a file name is one of an image the server answers with its
// replacement image when it is missing.
func imageName(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg":
		return true
	}
	return false
}

// loadRepairs returns the repair rows, by id.
func (s *Service) loadRepairs(ctx context.Context) ([]reloadRow, error) {
	res, err := s.cfg.DB.Exec(ctx, "SELECT reload_id, name, created_at FROM admin_reload_repairs ORDER BY reload_id, name;")
	if err != nil {
		return nil, err
	}
	var out []reloadRow
	for _, row := range res.Rows() {
		id := row.Int64("reload_id")
		if len(out) == 0 || out[len(out)-1].id != id {
			out = append(out, reloadRow{id: id, at: row.Int64("created_at")})
		}
		last := &out[len(out)-1]
		last.names = append(last.names, row.String("name"))
	}
	return out, nil
}

// summarize returns the summary of the repair rows.
func summarize(rows []reloadRow) Repairs {
	var r Repairs
	for _, row := range rows {
		r.Rows++
		r.Names += len(row.names)
		if row.id > r.LastID {
			r.LastID, r.LastAt = row.id, time.Unix(row.at, 0)
		}
	}
	return r
}
