package overlay

// The versions of overlay files (table admin_overlay_versions, migration
// 09112026_AdminWeb): every admin write, every import, every rollback to a version, and every
// content found modified outside the admin ("external" version). 50 versions per path, 16 MiB
// per version at most (32 for server/client_texts.json: MaxFileSize); beyond that, the hash and
// size are kept without the content.

import (
	"bytes"
	"context"
	"unicode/utf8"

	"bfserver/internal/db"
	"bfserver/internal/i18n"
)

// Origins of a version.
const (
	OriginAdmin    = "admin"
	OriginImport   = "import"
	OriginRollback = "rollback"
	OriginExternal = "external"
	// OriginWorkshop is a publication from the creation workshop (batches AT1 and AT2,
	// docs/web/workshop.md); "atelier" before 06122026_StoredValuesEnglish.
	OriginWorkshop = "workshop"
	// OriginSchedule is a change written at its date by the scheduler (extension X31).
	OriginSchedule = "schedule"
)

// Retention.
const KeepVersions = 50

// Version is one version of a file.
type Version struct {
	ID        int64
	Path      string
	SHA       string // "": file deleted
	Size      int64
	Origin    string
	AuditID   int64
	CreatedAt int64
	CreatedBy int64
	// By is the account id (empty for an external version).
	By string
	// Kept, Content: filled by Service.Version only (lists do not read the contents);
	// Kept: the content is kept (false for a deletion, or beyond MaxFileSize).
	Kept    bool
	Content []byte
}

// Deleted reports whether the version is a deletion.
func (v Version) Deleted() bool { return v.SHA == "" }

// OriginLabel returns the origin.
func (v Version) OriginLabel() i18n.Msg {
	switch v.Origin {
	case OriginAdmin:
		return tr.N("admin")
	case OriginImport:
		return tr.N("import")
	case OriginRollback:
		return tr.N("rollback")
	case OriginExternal:
		return tr.N("outside the admin")
	case OriginWorkshop:
		return tr.N("creation workshop")
	case OriginSchedule:
		return tr.N("scheduled change")
	}
	return Raw(v.Origin)
}

// storable reports whether the content of path can be kept as is in the database (UTF-8
// without NUL, MaxFileSize).
func storable(path string, b []byte) bool {
	return len(b) <= MaxFileSize(path) && utf8.Valid(b) && bytes.IndexByte(b, 0) < 0
}

// insertVersion inserts a version of path (content nil: deletion), then the retention.
func insertVersion(ctx context.Context, q db.Database, path string, content []byte, deleted bool,
	origin string, auditID, by, now int64) (int64, error) {
	shaText, text := "", ""
	size := int64(len(content))
	if !deleted {
		shaText = sha(content)
		if storable(path, content) {
			text = string(content)
		}
	}
	res, err := q.Exec(ctx,
		"INSERT INTO admin_overlay_versions(path, sha256, size, content, origin, audit_id, created_at, created_by)"+
			" VALUES($1,$2,$3,$4,$5,$6,$7,$8);",
		path, shaText, size, text, origin, auditID, now, by)
	if err != nil {
		return 0, err
	}
	id := res.InsertID()
	if _, err := q.Exec(ctx,
		"DELETE FROM admin_overlay_versions WHERE path = $1 AND id NOT IN"+
			" (SELECT id FROM admin_overlay_versions WHERE path = $2 ORDER BY id DESC LIMIT 50);",
		path, path); err != nil {
		return 0, err
	}
	return id, nil
}

func readVersions(res db.Result) []Version {
	out := make([]Version, 0, res.Len())
	for _, r := range res.Rows() {
		// A version recorded under the old name of a file (legacyPaths) is a version of its
		// new name: it restores to the new name. The rows are not rewritten.
		out = append(out, Version{ID: r.Int64("id"), Path: canonicalPath(r.String("path")), SHA: r.String("sha256"),
			Size: r.Int64("size"), Origin: r.String("origin"), AuditID: r.Int64("audit_id"),
			CreatedAt: r.Int64("created_at"), CreatedBy: r.Int64("created_by"), By: r.String("login")})
	}
	return out
}

// pathNames returns the names a version of path may be recorded under: path, and its old
// name if it changed (legacyPaths); path twice otherwise. For "path = $1 OR path = $2".
func pathNames(path string) (string, string) {
	if old, ok := legacyPath(path); ok {
		return path, old
	}
	return path, path
}

// Versions returns the versions of path, most recent first (at most limit).
func (s *Service) Versions(ctx context.Context, path string, limit int) ([]Version, error) {
	if limit <= 0 || limit > KeepVersions {
		limit = KeepVersions
	}
	p1, p2 := pathNames(path)
	res, err := s.cfg.DB.Exec(ctx,
		"SELECT v.id, v.path, v.sha256, v.size, v.origin, v.audit_id, v.created_at, v.created_by,"+
			" COALESCE(a.login, '') AS login FROM admin_overlay_versions v"+
			" LEFT JOIN admin_accounts a ON a.id = v.created_by WHERE (v.path = $1 OR v.path = $2) ORDER BY v.id DESC LIMIT $3;",
		p1, p2, limit)
	if err != nil {
		return nil, err
	}
	return readVersions(res), nil
}

// RecentVersions returns the latest versions, all paths together.
func (s *Service) RecentVersions(ctx context.Context, limit, offset int) ([]Version, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	res, err := s.cfg.DB.Exec(ctx,
		"SELECT v.id, v.path, v.sha256, v.size, v.origin, v.audit_id, v.created_at, v.created_by,"+
			" COALESCE(a.login, '') AS login FROM admin_overlay_versions v"+
			" LEFT JOIN admin_accounts a ON a.id = v.created_by ORDER BY v.id DESC LIMIT $1 OFFSET $2;",
		limit, offset)
	if err != nil {
		return nil, err
	}
	return readVersions(res), nil
}

// CountVersions returns the number of versions kept.
func (s *Service) CountVersions(ctx context.Context) (int64, error) {
	res, err := s.cfg.DB.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_overlay_versions;")
	if err != nil || res.Empty() {
		return 0, err
	}
	return res.At(0).Int64("n"), nil
}

// Version returns a version and its content; nil if it does not exist.
func (s *Service) Version(ctx context.Context, id int64) (*Version, error) {
	res, err := s.cfg.DB.Exec(ctx,
		"SELECT v.id, v.path, v.sha256, v.size, v.origin, v.audit_id, v.created_at, v.created_by,"+
			" v.content, COALESCE(a.login, '') AS login FROM admin_overlay_versions v"+
			" LEFT JOIN admin_accounts a ON a.id = v.created_by WHERE v.id = $1;",
		id)
	if err != nil || res.Empty() {
		return nil, err
	}
	v := readVersions(res)[0]
	v.Content = []byte(res.At(0).String("content"))
	v.Kept = len(v.Content) > 0
	return &v, nil
}

// latestVersion returns the latest version of path, nil if there is none.
func latestVersion(ctx context.Context, q db.Database, path string) (*Version, error) {
	p1, p2 := pathNames(path)
	res, err := q.Exec(ctx,
		"SELECT id, path, sha256, size, origin, audit_id, created_at, created_by,"+
			" '' AS login FROM admin_overlay_versions WHERE (path = $1 OR path = $2) ORDER BY id DESC LIMIT 1;",
		p1, p2)
	if err != nil || res.Empty() {
		return nil, err
	}
	v := readVersions(res)[0]
	return &v, nil
}

// LatestVersions returns the latest version of each path.
func (s *Service) LatestVersions(ctx context.Context) (map[string]Version, error) {
	res, err := s.cfg.DB.Exec(ctx,
		"SELECT v.id, v.path, v.sha256, v.size, v.origin, v.audit_id, v.created_at, v.created_by,"+
			" COALESCE(a.login, '') AS login FROM admin_overlay_versions v"+
			" LEFT JOIN admin_accounts a ON a.id = v.created_by"+
			" WHERE v.id IN (SELECT MAX(id) FROM admin_overlay_versions GROUP BY path);")
	if err != nil {
		return nil, err
	}
	out := map[string]Version{}
	for _, v := range readVersions(res) {
		if cur, ok := out[v.Path]; !ok || v.ID > cur.ID { // a file with versions under both names
			out[v.Path] = v
		}
	}
	return out, nil
}
