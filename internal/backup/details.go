package backup

// The details of a run: a JSON object written by the agent (docs/web/backups.md). They are
// read leniently: unknown keys are ignored, a value of the wrong type reads as zero, and text
// that is not a JSON object gives Valid false ("no details").

import (
	"encoding/json"
	"strconv"
)

// ItemDetail is an item of a backup run (database, overlay, files).
type ItemDetail struct {
	Name     string
	Snapshot string
	Bytes    int64
	Files    int64
	Tables   int64
	Users    int64
	Seconds  int64
}

// RestoredDatabase is the database part of a restore test.
type RestoredDatabase struct {
	Snapshot       string
	SnapshotTime   int64
	Tables         int64
	Users          int64
	ExpectedTables int64
	ExpectedUsers  int64
}

// OK reports whether the restored database has the expected tables and players.
func (d RestoredDatabase) OK() bool {
	return d.Tables == d.ExpectedTables && d.Users == d.ExpectedUsers
}

// RestoredOverlay is the overlay part of a restore test.
type RestoredOverlay struct {
	Snapshot      string
	Files         int64
	ExpectedFiles int64
}

// OK reports whether the restored overlay has the expected files.
func (o RestoredOverlay) OK() bool { return o.Files == o.ExpectedFiles }

// RepoCheck is the "restic check" part of a restore test.
type RepoCheck struct {
	Percent int64
	OK      bool
}

// Details are the parsed details of a run.
type Details struct {
	Valid bool
	// A backup: its items, in the order database, overlay, files (those present).
	Items []ItemDetail
	// The repository (backup and repo_check): snapshots, raw size (RepoBytes -1: not given),
	// created by this run (repo_check).
	HasRepo         bool
	RepoSnapshots   int64
	RepoBytes       int64
	RepoInitialized bool
	// A restore test.
	Database *RestoredDatabase
	Overlay  *RestoredOverlay
	Check    *RepoCheck
}

// Item returns the item of a backup by name.
func (d Details) Item(name string) (ItemDetail, bool) {
	for _, it := range d.Items {
		if it.Name == name {
			return it, true
		}
	}
	return ItemDetail{}, false
}

// ParseDetails reads the details of a run.
func ParseDetails(raw string) Details {
	var root map[string]any
	if raw == "" || json.Unmarshal([]byte(raw), &root) != nil || root == nil {
		return Details{}
	}
	d := Details{Valid: true, RepoBytes: -1}
	if items := object(root, "items"); items != nil {
		for _, name := range []string{"database", "overlay", "files"} {
			it := object(items, name)
			if it == nil {
				continue
			}
			d.Items = append(d.Items, ItemDetail{Name: name, Snapshot: text(it, "snapshot"), Bytes: number(it, "bytes"),
				Files: number(it, "files"), Tables: number(it, "tables"), Users: number(it, "users"),
				Seconds: number(it, "seconds")})
		}
	}
	if repo := object(root, "repo"); repo != nil {
		d.HasRepo, d.RepoSnapshots = true, number(repo, "snapshots")
		if _, ok := repo["bytes"]; ok {
			d.RepoBytes = number(repo, "bytes")
		}
		d.RepoInitialized, _ = repo["initialized"].(bool)
	}
	// A restore test: "database" and "overlay" at the top (a backup has them under "items").
	if db := object(root, "database"); db != nil {
		d.Database = &RestoredDatabase{Snapshot: text(db, "snapshot"), SnapshotTime: number(db, "snapshot_time"),
			Tables: number(db, "tables"), Users: number(db, "users"), ExpectedTables: number(db, "expected_tables"),
			ExpectedUsers: number(db, "expected_users")}
	}
	if ov := object(root, "overlay"); ov != nil {
		d.Overlay = &RestoredOverlay{Snapshot: text(ov, "snapshot"), Files: number(ov, "files"),
			ExpectedFiles: number(ov, "expected_files")}
	}
	if ck := object(root, "check"); ck != nil {
		ok, _ := ck["ok"].(bool)
		d.Check = &RepoCheck{Percent: number(ck, "percent"), OK: ok}
	}
	return d
}

func object(m map[string]any, key string) map[string]any {
	v, _ := m[key].(map[string]any)
	return v
}

func text(m map[string]any, key string) string {
	switch v := m[key].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// number reads an integer: a JSON number, or a string of digits; anything else is 0.
func number(m map[string]any, key string) int64 {
	switch v := m[key].(type) {
	case float64:
		if v > 9e18 || v < -9e18 {
			return 0
		}
		return int64(v)
	case string:
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return 0
		}
		return n
	}
	return 0
}
