// Package backup is the server side of the off-machine backups (docs/web/backups.md): the
// settings the web admin writes, the requests it inserts, the history of the runs and the
// heartbeat of the bfbackup agent, read for the admin pages and the metrics.
//
// The work itself (pg_dump, restic) is done by the bfbackup agent, a separate container. The
// server and the agent talk only through four tables of the game database (migration
// 12122026_Backups): backup_settings (one row, id 1), backup_requests, backup_runs and
// backup_agent (one row, id 1). The agent reads and writes them with plain SQL; this package
// never runs a backup.
//
// Secrets (dest_secret, repo_password) are write-only for the admin: Settings.Redacted drops
// them before anything is shown, and the audit records only that they changed.
package backup

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/i18n"
)

// Destination kinds (backup_settings.dest_kind); "" is "not configured".
const (
	DestS3    = "s3"
	DestREST  = "rest"
	DestLocal = "local"
)

// DestKinds lists the destination kinds, in the order of the form.
var DestKinds = []string{DestS3, DestREST, DestLocal}

// Kinds of request and of run.
const (
	KindBackup      = "backup"
	KindRestoreTest = "restore_test"
	KindRepoCheck   = "repo_check"
)

// Kinds lists the kinds of request and of run.
var Kinds = []string{KindBackup, KindRestoreTest, KindRepoCheck}

// Statuses of a run, and causes.
const (
	StatusRunning = "running"
	StatusOK      = "ok"
	StatusError   = "error"

	CauseSchedule = "schedule"
	CauseManual   = "manual"
)

// Bucket lookups of an S3 destination.
var BucketLookups = []string{"auto", "path", "dns"}

// Intervals are the allowed times between two scheduled backups, in seconds.
var Intervals = []int64{3600, 10800, 21600, 43200, 86400}

// Day is a day in seconds; MaxRestoreDays bounds the time between two restore tests.
const (
	Day            = 86400
	MaxRestoreDays = 30
)

// passwordBytes is the randomness of a generated repository password (base64url without
// padding: 32 characters).
const passwordBytes = 24

// Length bounds of the text fields.
const (
	minRepoPassword = 16
	maxRepoPassword = 256
	maxSecret       = 1024
	maxUser         = 256
	maxURL          = 2048
	maxPath         = 512
)

// Settings is the row of backup_settings.
type Settings struct {
	Enabled          bool
	DestKind         string
	DestURL          string
	DestBucket       string
	DestPath         string
	DestRegion       string
	DestBucketLookup string
	DestUser         string
	DestSecret       string // secret: never shown
	RepoPassword     string // secret: shown once, on the recovery sheet
	ItemDatabase     bool
	ItemOverlay      bool
	ItemFiles        bool
	IntervalS        int64
	KeepLast         int64
	KeepDaily        int64
	KeepWeekly       int64
	KeepMonthly      int64
	RestoreIntervalS int64
	CheckPercent     int64
	Revision         int64
	UpdatedAt        int64
	UpdatedBy        int64
	// HasDestSecret and HasRepoPassword tell whether the secrets are set, also once Redacted.
	HasDestSecret   bool
	HasRepoPassword bool
}

// Defaults returns the settings of a fresh database (the defaults of the migration).
func Defaults() Settings {
	return Settings{DestRegion: "us-east-1", DestBucketLookup: "auto", ItemDatabase: true, ItemOverlay: true,
		IntervalS: 21600, KeepLast: 8, KeepDaily: 14, KeepWeekly: 8, KeepMonthly: 12, RestoreIntervalS: 7 * Day,
		CheckPercent: 5}
}

// Configured reports whether a destination is chosen.
func (s Settings) Configured() bool { return s.DestKind != "" }

// Redacted returns the settings without their secrets (HasDestSecret and HasRepoPassword
// keep whether they are set).
func (s Settings) Redacted() Settings {
	s.HasDestSecret, s.HasRepoPassword = s.DestSecret != "", s.RepoPassword != ""
	s.DestSecret, s.RepoPassword = "", ""
	return s
}

// Items returns the names of the selected items, in order (database, overlay, files).
func (s Settings) Items() []string {
	var out []string
	if s.ItemDatabase {
		out = append(out, "database")
	}
	if s.ItemOverlay {
		out = append(out, "overlay")
	}
	if s.ItemFiles {
		out = append(out, "files")
	}
	return out
}

// Repository returns the restic repository of the destination ("s3:https://host/bucket/path",
// "rest:https://host/path", "/backup/path"), without credentials; "" when not configured. A
// local destination is a sub-folder of the agent's /backup mount.
func (s Settings) Repository() string {
	switch s.DestKind {
	case DestS3:
		r := "s3:" + strings.TrimSuffix(s.DestURL, "/") + "/" + s.DestBucket
		if s.DestPath != "" {
			r += "/" + s.DestPath
		}
		return r
	case DestREST:
		return "rest:" + s.DestURL
	case DestLocal:
		return "/backup/" + s.DestPath
	}
	return ""
}

// destination returns the fields that name the repository (a change shows the recovery sheet).
func (s Settings) destination() [4]string {
	return [4]string{s.DestKind, s.DestURL, s.DestBucket, s.DestPath}
}

// ErrConflict: the settings were saved by someone else meanwhile.
var ErrConflict = errors.New("backup: settings changed meanwhile")

// FieldError is a rejected field of the settings. Field is the column name; Msg the reason.
type FieldError struct {
	Field string
	Msg   i18n.Msg
}

// ValidationError holds the rejected fields of a save, in the order of the form.
type ValidationError struct {
	Fields []FieldError
}

func (e *ValidationError) Error() string {
	parts := make([]string, len(e.Fields))
	for i, f := range e.Fields {
		parts[i] = f.Field + ": " + f.Msg.String()
	}
	return "backup: settings rejected: " + strings.Join(parts, "; ")
}

// Unwrap returns the first message as an *i18n.Error (i18n.Localize).
func (e *ValidationError) Unwrap() error {
	if len(e.Fields) == 0 {
		return nil
	}
	return &i18n.Error{Msg: e.Fields[0].Msg}
}

// Field returns the message of a field (zero: none).
func (e *ValidationError) Field(name string) i18n.Msg {
	for _, f := range e.Fields {
		if f.Field == name {
			return f.Msg
		}
	}
	return i18n.Msg{}
}

// Update is what the settings form sends. The secrets are write-only: an empty value keeps
// the stored one.
type Update struct {
	Enabled          bool
	DestKind         string
	DestURL          string
	DestBucket       string
	DestPath         string
	DestRegion       string
	DestBucketLookup string
	DestUser         string
	// DestSecret is a new secret key (s3) or password (rest); "" keeps the stored one, unless
	// ClearDestSecret, or the destination kind changes (a secret belongs to its destination).
	DestSecret      string
	ClearDestSecret bool
	// RepoPassword is the password of an existing repository; "" keeps the stored one. Without
	// a stored one, the server generates it as soon as a destination is chosen.
	// NewRepoPassword drops the stored one: a new one is generated (for a new, empty repository).
	RepoPassword     string
	NewRepoPassword  bool
	ItemDatabase     bool
	ItemOverlay      bool
	ItemFiles        bool
	IntervalS        int64
	KeepLast         int64
	KeepDaily        int64
	KeepWeekly       int64
	KeepMonthly      int64
	RestoreIntervalS int64
	CheckPercent     int64
}

// UpdateFrom returns the update that keeps the settings as they are.
func UpdateFrom(s Settings) Update {
	return Update{Enabled: s.Enabled, DestKind: s.DestKind, DestURL: s.DestURL, DestBucket: s.DestBucket,
		DestPath: s.DestPath, DestRegion: s.DestRegion, DestBucketLookup: s.DestBucketLookup, DestUser: s.DestUser,
		ItemDatabase: s.ItemDatabase, ItemOverlay: s.ItemOverlay, ItemFiles: s.ItemFiles, IntervalS: s.IntervalS,
		KeepLast: s.KeepLast, KeepDaily: s.KeepDaily, KeepWeekly: s.KeepWeekly, KeepMonthly: s.KeepMonthly,
		RestoreIntervalS: s.RestoreIntervalS, CheckPercent: s.CheckPercent}
}

// SaveResult tells what a save changed.
type SaveResult struct {
	Before, After Settings
	// Changed lists the columns whose value changed, in the order of the table (secrets
	// included, by name only).
	Changed []string
	// PasswordGenerated: the server generated a new repository password; PasswordChanged: the
	// repository password changed (generated or typed).
	PasswordGenerated bool
	PasswordChanged   bool
	// DestinationChanged: the kind, URL, bucket or path changed (another repository).
	DestinationChanged bool
}

// RecoverySheet reports whether the save must show the recovery sheet: a destination is set,
// and the repository password or the destination changed.
func (r SaveResult) RecoverySheet() bool {
	return r.After.Configured() && (r.PasswordChanged || r.DestinationChanged)
}

// Secrets are the secret columns: never shown, audited by name only.
var Secrets = []string{"dest_secret", "repo_password"}

// Request is a row of backup_requests.
type Request struct {
	ID          int64
	Kind        string
	RequestedAt int64
	RequestedBy int64
	TakenAt     int64
	RunID       int64
}

// ErrPending: a request of the same kind is already waiting for the agent.
var ErrPending = errors.New("backup: a request of this kind is already pending")

// ErrDisabled: backups are disabled (a backup or a restore test is refused).
var ErrDisabled = errors.New("backup: backups are disabled")

// ErrNotConfigured: no destination is chosen (a destination check is refused).
var ErrNotConfigured = errors.New("backup: no destination")

// ErrUnknownKind: not a request kind.
var ErrUnknownKind = errors.New("backup: unknown request kind")

// Run is a row of backup_runs.
type Run struct {
	ID         int64
	Kind       string
	Cause      string
	StartedAt  int64
	FinishedAt int64
	Status     string
	Summary    string
	Details    string // JSON written by the agent (ParseDetails)
	Error      string
}

// Seconds returns the duration of a finished run; 0 while running.
func (r Run) Seconds() int64 {
	if r.FinishedAt == 0 || r.FinishedAt < r.StartedAt {
		return 0
	}
	return r.FinishedAt - r.StartedAt
}

// Parsed returns the details of the run (Valid false: none, or not JSON).
func (r Run) Parsed() Details { return ParseDetails(r.Details) }

// Agent is the row of backup_agent; Seen is false when the agent never wrote it.
type Agent struct {
	Seen             bool
	LastSeen         int64
	Version          string
	Tools            string
	Sources          string
	SettingsRevision int64
	RepoStatus       string
	RepoError        string
	RepoCheckedAt    int64
}

// Store reads and writes the backup tables of a database.
type Store struct {
	db  *db.DB
	now func() time.Time
}

// NewStore returns the store of d; now nil: time.Now.
func NewStore(d *db.DB, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{db: d, now: now}
}

// DB returns the database of the store.
func (s *Store) DB() *db.DB { return s.db }

// Now returns the time of the store.
func (s *Store) Now() time.Time { return s.now() }

const settingsColumns = "enabled, dest_kind, dest_url, dest_bucket, dest_path, dest_region, dest_bucket_lookup, " +
	"dest_user, dest_secret, repo_password, item_database, item_overlay, item_files, interval_s, keep_last, " +
	"keep_daily, keep_weekly, keep_monthly, restore_interval_s, check_percent, revision, updated_at, updated_by"

// Settings returns the settings (the defaults if the row is missing).
func (s *Store) Settings(ctx context.Context) (Settings, error) {
	res, err := s.db.Exec(ctx, "SELECT "+settingsColumns+" FROM backup_settings WHERE id = 1;")
	if err != nil {
		return Settings{}, err
	}
	if res.Empty() {
		return Defaults(), nil
	}
	r := res.At(0)
	out := Settings{Enabled: r.Int64("enabled") != 0, DestKind: r.String("dest_kind"), DestURL: r.String("dest_url"),
		DestBucket: r.String("dest_bucket"), DestPath: r.String("dest_path"), DestRegion: r.String("dest_region"),
		DestBucketLookup: r.String("dest_bucket_lookup"), DestUser: r.String("dest_user"),
		DestSecret: r.String("dest_secret"), RepoPassword: r.String("repo_password"),
		ItemDatabase: r.Int64("item_database") != 0, ItemOverlay: r.Int64("item_overlay") != 0,
		ItemFiles: r.Int64("item_files") != 0, IntervalS: r.Int64("interval_s"), KeepLast: r.Int64("keep_last"),
		KeepDaily: r.Int64("keep_daily"), KeepWeekly: r.Int64("keep_weekly"), KeepMonthly: r.Int64("keep_monthly"),
		RestoreIntervalS: r.Int64("restore_interval_s"), CheckPercent: r.Int64("check_percent"),
		Revision: r.Int64("revision"), UpdatedAt: r.Int64("updated_at"), UpdatedBy: r.Int64("updated_by")}
	out.HasDestSecret, out.HasRepoPassword = out.DestSecret != "", out.RepoPassword != ""
	return out, nil
}

// GeneratePassword returns a new repository password: 24 random bytes, base64url without
// padding.
func GeneratePassword() (string, error) {
	b := make([]byte, passwordBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Save validates and writes the settings, in the name of the admin account actor. It returns a
// *ValidationError for rejected fields, ErrConflict if the settings changed since they were
// read (expected: the revision the form was built from; negative: no check).
func (s *Store) Save(ctx context.Context, actor, expected int64, in Update) (SaveResult, error) {
	if _, err := s.db.Exec(ctx, "INSERT INTO backup_settings(id) VALUES (1) ON CONFLICT(id) DO NOTHING;"); err != nil {
		return SaveResult{}, err
	}
	cur, err := s.Settings(ctx)
	if err != nil {
		return SaveResult{}, err
	}
	if expected >= 0 && expected != cur.Revision {
		return SaveResult{}, ErrConflict
	}
	next, generated, verr := merge(cur, in)
	if verr != nil {
		return SaveResult{}, verr
	}
	if generated {
		if next.RepoPassword, err = GeneratePassword(); err != nil {
			return SaveResult{}, err
		}
	}
	now := s.now().Unix()
	next.Revision, next.UpdatedAt, next.UpdatedBy = cur.Revision+1, now, actor
	next.HasDestSecret, next.HasRepoPassword = next.DestSecret != "", next.RepoPassword != ""
	res, err := s.db.Exec(ctx, "UPDATE backup_settings SET enabled = $1, dest_kind = $2, dest_url = $3, dest_bucket = $4,"+
		" dest_path = $5, dest_region = $6, dest_bucket_lookup = $7, dest_user = $8, dest_secret = $9,"+
		" repo_password = $10, item_database = $11, item_overlay = $12, item_files = $13, interval_s = $14,"+
		" keep_last = $15, keep_daily = $16, keep_weekly = $17, keep_monthly = $18, restore_interval_s = $19,"+
		" check_percent = $20, revision = $21, updated_at = $22, updated_by = $23 WHERE id = 1 AND revision = $24;",
		b2i(next.Enabled), next.DestKind, next.DestURL, next.DestBucket, next.DestPath, next.DestRegion,
		next.DestBucketLookup, next.DestUser, next.DestSecret, next.RepoPassword, b2i(next.ItemDatabase),
		b2i(next.ItemOverlay), b2i(next.ItemFiles), next.IntervalS, next.KeepLast, next.KeepDaily, next.KeepWeekly,
		next.KeepMonthly, next.RestoreIntervalS, next.CheckPercent, next.Revision, next.UpdatedAt, next.UpdatedBy,
		cur.Revision)
	if err != nil {
		return SaveResult{}, err
	}
	if res.AffectedRows() == 0 {
		return SaveResult{}, ErrConflict
	}
	out := SaveResult{Before: cur, After: next, Changed: changed(cur, next), PasswordGenerated: generated,
		PasswordChanged: cur.RepoPassword != next.RepoPassword, DestinationChanged: cur.destination() != next.destination()}
	return out, nil
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

// changed lists the columns whose value differs, in the order of the table.
func changed(a, b Settings) []string {
	var out []string
	add := func(name string, diff bool) {
		if diff {
			out = append(out, name)
		}
	}
	add("enabled", a.Enabled != b.Enabled)
	add("dest_kind", a.DestKind != b.DestKind)
	add("dest_url", a.DestURL != b.DestURL)
	add("dest_bucket", a.DestBucket != b.DestBucket)
	add("dest_path", a.DestPath != b.DestPath)
	add("dest_region", a.DestRegion != b.DestRegion)
	add("dest_bucket_lookup", a.DestBucketLookup != b.DestBucketLookup)
	add("dest_user", a.DestUser != b.DestUser)
	add("dest_secret", a.DestSecret != b.DestSecret)
	add("repo_password", a.RepoPassword != b.RepoPassword)
	add("item_database", a.ItemDatabase != b.ItemDatabase)
	add("item_overlay", a.ItemOverlay != b.ItemOverlay)
	add("item_files", a.ItemFiles != b.ItemFiles)
	add("interval_s", a.IntervalS != b.IntervalS)
	add("keep_last", a.KeepLast != b.KeepLast)
	add("keep_daily", a.KeepDaily != b.KeepDaily)
	add("keep_weekly", a.KeepWeekly != b.KeepWeekly)
	add("keep_monthly", a.KeepMonthly != b.KeepMonthly)
	add("restore_interval_s", a.RestoreIntervalS != b.RestoreIntervalS)
	add("check_percent", a.CheckPercent != b.CheckPercent)
	return out
}

// Value returns the value of a non-secret column, for the audit ("" for a secret or an
// unknown column).
func (s Settings) Value(column string) any {
	switch column {
	case "enabled":
		return s.Enabled
	case "dest_kind":
		return s.DestKind
	case "dest_url":
		return s.DestURL
	case "dest_bucket":
		return s.DestBucket
	case "dest_path":
		return s.DestPath
	case "dest_region":
		return s.DestRegion
	case "dest_bucket_lookup":
		return s.DestBucketLookup
	case "dest_user":
		return s.DestUser
	case "item_database":
		return s.ItemDatabase
	case "item_overlay":
		return s.ItemOverlay
	case "item_files":
		return s.ItemFiles
	case "interval_s":
		return s.IntervalS
	case "keep_last":
		return s.KeepLast
	case "keep_daily":
		return s.KeepDaily
	case "keep_weekly":
		return s.KeepWeekly
	case "keep_monthly":
		return s.KeepMonthly
	case "restore_interval_s":
		return s.RestoreIntervalS
	case "check_percent":
		return s.CheckPercent
	}
	return ""
}

var (
	bucketRe  = regexp.MustCompile(`^[a-z0-9.-]{3,63}$`)
	regionRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	segmentRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// merge applies an update to the current settings and validates the result. generated: a
// repository password must be generated (none stored, none typed, a destination chosen).
func merge(cur Settings, in Update) (Settings, bool, *ValidationError) {
	var errs []FieldError
	fail := func(field string, m i18n.Msg) { errs = append(errs, FieldError{field, m}) }
	next := cur
	next.Enabled = in.Enabled
	next.DestKind = strings.TrimSpace(in.DestKind)
	next.DestURL = strings.TrimSpace(in.DestURL)
	next.DestBucket = strings.TrimSpace(in.DestBucket)
	next.DestPath = strings.Trim(strings.TrimSpace(in.DestPath), "/")
	next.DestRegion = strings.TrimSpace(in.DestRegion)
	next.DestBucketLookup = strings.TrimSpace(in.DestBucketLookup)
	next.DestUser = strings.TrimSpace(in.DestUser)
	next.ItemDatabase, next.ItemOverlay, next.ItemFiles = in.ItemDatabase, in.ItemOverlay, in.ItemFiles
	next.IntervalS, next.KeepLast, next.KeepDaily = in.IntervalS, in.KeepLast, in.KeepDaily
	next.KeepWeekly, next.KeepMonthly = in.KeepWeekly, in.KeepMonthly
	next.RestoreIntervalS, next.CheckPercent = in.RestoreIntervalS, in.CheckPercent

	if next.DestKind != "" && !slices.Contains(DestKinds, next.DestKind) {
		fail("dest_kind", tr.N("Unknown destination."))
		next.DestKind = cur.DestKind
	}
	// The fields of another kind are emptied: the agent reads only those of its kind.
	switch next.DestKind {
	case DestS3:
		next.DestURL = strings.TrimSuffix(next.DestURL, "/")
		if next.DestRegion == "" {
			next.DestRegion = "us-east-1"
		}
		if next.DestBucketLookup == "" {
			next.DestBucketLookup = "auto"
		}
	case DestREST:
		next.DestBucket, next.DestPath = "", ""
	case DestLocal:
		next.DestURL, next.DestBucket, next.DestUser = "", "", ""
	default:
		next.DestURL, next.DestBucket, next.DestPath, next.DestUser = "", "", "", ""
	}
	if next.DestRegion == "" {
		next.DestRegion = cur.DestRegion
	}
	if next.DestBucketLookup == "" {
		next.DestBucketLookup = cur.DestBucketLookup
	}

	// The secret of the destination: kept, replaced, removed; dropped with a change of kind.
	switch {
	case in.DestSecret != "":
		if msg, ok := checkToken(in.DestSecret, 1, maxSecret); !ok {
			fail("dest_secret", msg)
		} else {
			next.DestSecret = in.DestSecret
		}
	case in.ClearDestSecret, next.DestKind != cur.DestKind, next.DestKind == DestLocal, next.DestKind == "":
		next.DestSecret = ""
	}
	// The repository password: typed (an existing repository), kept, or generated.
	generated := false
	if in.NewRepoPassword {
		next.RepoPassword = ""
	}
	if in.RepoPassword != "" {
		if msg, ok := checkToken(in.RepoPassword, minRepoPassword, maxRepoPassword); !ok {
			fail("repo_password", msg)
		} else {
			next.RepoPassword = in.RepoPassword
		}
	}
	if next.DestKind != "" && next.RepoPassword == "" {
		generated = true
	}

	// The fields of the destination.
	switch next.DestKind {
	case DestS3:
		if next.DestURL != "" {
			if msg, ok := checkURL(next.DestURL, false); !ok {
				fail("dest_url", msg)
			}
		}
		if next.DestBucket != "" && !bucketRe.MatchString(next.DestBucket) {
			fail("dest_bucket", tr.N("3 to 63 characters: lower-case letters, digits, dots and hyphens."))
		}
		if next.DestPath != "" {
			if msg, ok := checkPath(next.DestPath); !ok {
				fail("dest_path", msg)
			}
		}
		if !regionRe.MatchString(next.DestRegion) {
			fail("dest_region", tr.N("Letters, digits, hyphens and underscores (64 at most)."))
		}
		if !slices.Contains(BucketLookups, next.DestBucketLookup) {
			fail("dest_bucket_lookup", tr.N("auto, path or dns."))
		}
	case DestREST:
		if next.DestURL != "" {
			if msg, ok := checkURL(next.DestURL, true); !ok {
				fail("dest_url", msg)
			}
		}
	case DestLocal:
		if next.DestPath != "" {
			if msg, ok := checkPath(next.DestPath); !ok {
				fail("dest_path", msg)
			}
		}
	}
	if next.DestUser != "" {
		if msg, ok := checkToken(next.DestUser, 1, maxUser); !ok {
			fail("dest_user", msg)
		}
	}

	// Enabled: a complete destination and at least one item.
	if next.Enabled {
		required := tr.N("Required to enable backups with this destination.")
		switch next.DestKind {
		case "":
			fail("dest_kind", tr.N("Choose a destination to enable backups."))
		case DestS3:
			if next.DestURL == "" {
				fail("dest_url", required)
			}
			if next.DestBucket == "" {
				fail("dest_bucket", required)
			}
			if next.DestUser == "" {
				fail("dest_user", required)
			}
			if next.DestSecret == "" && !hasField(errs, "dest_secret") {
				fail("dest_secret", required)
			}
		case DestREST:
			if next.DestURL == "" {
				fail("dest_url", required)
			}
		case DestLocal:
			if next.DestPath == "" {
				fail("dest_path", required)
			}
		}
		if !next.ItemDatabase && !next.ItemOverlay && !next.ItemFiles {
			fail("items", tr.N("Choose at least one item to back up."))
		}
	}

	// The schedule and the retention.
	if !slices.Contains(Intervals, next.IntervalS) {
		fail("interval_s", tr.N("Choose one of the offered intervals."))
	}
	bound := func(field string, v, lo, hi int64) {
		if v < lo || v > hi {
			fail(field, tr.M("Between %d and %d.", lo, hi))
		}
	}
	// keep_last 0: no retention, the agent never deletes snapshots (an append-only destination);
	// the other keep_* are then ignored.
	bound("keep_last", next.KeepLast, 0, 100)
	bound("keep_daily", next.KeepDaily, 0, 365)
	bound("keep_weekly", next.KeepWeekly, 0, 520)
	bound("keep_monthly", next.KeepMonthly, 0, 240)
	if next.RestoreIntervalS%Day != 0 || next.RestoreIntervalS < Day || next.RestoreIntervalS > MaxRestoreDays*Day {
		fail("restore_interval_s", tr.M("Every 1 to %d days.", MaxRestoreDays))
	}
	bound("check_percent", next.CheckPercent, 0, 100)

	if len(errs) > 0 {
		return Settings{}, false, &ValidationError{Fields: errs}
	}
	return next, generated, nil
}

func hasField(errs []FieldError, field string) bool {
	for _, e := range errs {
		if e.Field == field {
			return true
		}
	}
	return false
}

// checkToken checks a user name, a secret or a password: printable ASCII, no space.
func checkToken(v string, lo, hi int) (i18n.Msg, bool) {
	if len(v) < lo || len(v) > hi {
		return tr.M("%d to %d characters.", lo, hi), false
	}
	for i := 0; i < len(v); i++ {
		if v[i] <= ' ' || v[i] > '~' {
			return tr.N("Printable ASCII characters only, without spaces."), false
		}
	}
	return i18n.Msg{}, true
}

// printable reports whether v is printable ASCII (spaces allowed).
func printable(v string) bool {
	for i := 0; i < len(v); i++ {
		if v[i] < ' ' || v[i] > '~' {
			return false
		}
	}
	return true
}

// checkURL checks an endpoint: http or https, a host, no credentials, query or fragment; an S3
// endpoint has no path (withPath false).
func checkURL(v string, withPath bool) (i18n.Msg, bool) {
	if len(v) > maxURL || !printable(v) || strings.ContainsAny(v, " \\") {
		return tr.N("Printable ASCII characters only, without spaces."), false
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" || u.Opaque != "" {
		return tr.N("An address that starts with https:// (or http://) and names a host."), false
	}
	if u.User != nil {
		return tr.N("No user name or password in the address: use the fields below."), false
	}
	if u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || strings.Contains(v, "#") {
		return tr.N("No query (?) or fragment (#) in the address."), false
	}
	if !withPath && u.Path != "" && u.Path != "/" {
		return tr.N("The S3 endpoint is a host only: put the folder in \"Path\"."), false
	}
	return i18n.Msg{}, true
}

// checkPath checks a relative path: folders of letters, digits, dots, hyphens and underscores
// separated by "/", none of them "." or "..".
func checkPath(v string) (i18n.Msg, bool) {
	bad := tr.N("Folders of letters, digits, dots, hyphens and underscores separated by \"/\", without \"..\".")
	if len(v) > maxPath {
		return bad, false
	}
	for _, seg := range strings.Split(v, "/") {
		if seg == "" || seg == "." || seg == ".." || !segmentRe.MatchString(seg) {
			return bad, false
		}
	}
	return i18n.Msg{}, true
}

// Enqueue inserts a request of the admin account actor. ErrUnknownKind, ErrDisabled (a backup
// or a restore test while backups are disabled), ErrNotConfigured (no destination), ErrPending
// (a request of the same kind is waiting).
func (s *Store) Enqueue(ctx context.Context, kind string, actor int64) (Request, error) {
	if !slices.Contains(Kinds, kind) {
		return Request{}, ErrUnknownKind
	}
	st, err := s.Settings(ctx)
	if err != nil {
		return Request{}, err
	}
	if !st.Configured() {
		return Request{}, ErrNotConfigured
	}
	if kind != KindRepoCheck && !st.Enabled {
		return Request{}, ErrDisabled
	}
	now := s.now().Unix()
	res, err := s.db.Exec(ctx, "INSERT INTO backup_requests (kind, requested_at, requested_by, taken_at, run_id)"+
		" SELECT $1, $2, $3, 0, 0 WHERE NOT EXISTS (SELECT 1 FROM backup_requests WHERE kind = $4 AND taken_at = 0);",
		kind, now, actor, kind)
	if err != nil {
		return Request{}, err
	}
	if res.AffectedRows() == 0 {
		return Request{}, ErrPending
	}
	return Request{ID: res.InsertID(), Kind: kind, RequestedAt: now, RequestedBy: actor}, nil
}

// Pending returns the requests the agent has not taken yet, oldest first.
func (s *Store) Pending(ctx context.Context) ([]Request, error) {
	res, err := s.db.Exec(ctx, "SELECT id, kind, requested_at, requested_by, taken_at, run_id FROM backup_requests"+
		" WHERE taken_at = 0 ORDER BY id;")
	if err != nil {
		return nil, err
	}
	out := make([]Request, 0, res.Len())
	for _, r := range res.Rows() {
		out = append(out, Request{ID: r.Int64("id"), Kind: r.String("kind"), RequestedAt: r.Int64("requested_at"),
			RequestedBy: r.Int64("requested_by"), TakenAt: r.Int64("taken_at"), RunID: r.Int64("run_id")})
	}
	return out, nil
}

const runColumns = "id, kind, cause, started_at, finished_at, status, summary, details, error"

func readRuns(res db.Result) []Run {
	out := make([]Run, 0, res.Len())
	for _, r := range res.Rows() {
		out = append(out, Run{ID: r.Int64("id"), Kind: r.String("kind"), Cause: r.String("cause"),
			StartedAt: r.Int64("started_at"), FinishedAt: r.Int64("finished_at"), Status: r.String("status"),
			Summary: r.String("summary"), Details: r.String("details"), Error: r.String("error")})
	}
	return out
}

// Runs returns a page of the history, newest first (limit rows from offset), and the number of
// runs.
func (s *Store) Runs(ctx context.Context, limit, offset int) ([]Run, int64, error) {
	if limit <= 0 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	n, err := s.db.Exec(ctx, "SELECT COUNT(*) AS n FROM backup_runs;")
	if err != nil {
		return nil, 0, err
	}
	res, err := s.db.Exec(ctx, "SELECT "+runColumns+" FROM backup_runs ORDER BY id DESC LIMIT $1 OFFSET $2;",
		int64(limit), int64(offset))
	if err != nil {
		return nil, 0, err
	}
	return readRuns(res), n.At(0).Int64("n"), nil
}

// LastRun returns the latest finished run of a kind with a status (by finish time); false:
// none.
func (s *Store) LastRun(ctx context.Context, kind, status string) (Run, bool, error) {
	res, err := s.db.Exec(ctx, "SELECT "+runColumns+" FROM backup_runs WHERE kind = $1 AND status = $2"+
		" ORDER BY finished_at DESC, id DESC LIMIT 1;", kind, status)
	if err != nil {
		return Run{}, false, err
	}
	runs := readRuns(res)
	if len(runs) == 0 {
		return Run{}, false, nil
	}
	return runs[0], true, nil
}

// Agent returns the heartbeat row of the agent (Seen false: none).
func (s *Store) Agent(ctx context.Context) (Agent, error) {
	res, err := s.db.Exec(ctx, "SELECT last_seen, version, tools, sources, settings_revision, repo_status, repo_error,"+
		" repo_checked_at FROM backup_agent WHERE id = 1;")
	if err != nil {
		return Agent{}, err
	}
	if res.Empty() {
		return Agent{}, nil
	}
	r := res.At(0)
	return Agent{Seen: true, LastSeen: r.Int64("last_seen"), Version: r.String("version"), Tools: r.String("tools"),
		Sources: r.String("sources"), SettingsRevision: r.Int64("settings_revision"), RepoStatus: r.String("repo_status"),
		RepoError: r.String("repo_error"), RepoCheckedAt: r.Int64("repo_checked_at")}, nil
}
