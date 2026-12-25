package overlay

// The overlay write (plan § 4.0.2, "Write"): all or nothing, one write at a time, with
// optimistic concurrency (each change carries the hash of the file it was prepared on), after
// the dry-run validation of the complete proposed state. Each file is written by
// storage.WriteFileAtomic (disk: temporary file, fsync, rename; S3: synchronous PutObject), in
// dependency order; one version and one audit row per file, in a single transaction. A failure
// restores the files already written.

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/storage"
)

// Actor is the account that writes (audit, versions).
type Actor struct {
	ID    int64 // the admin account (for an MCP key: its creator, recorded in the versions)
	Login string
	IP    string
	// MCPKey is the key of the acting MCP server (batch 131), 0: the account itself; the log
	// then names the actor "mcp", with this key as id and Login as name ("mcp:<name>").
	MCPKey int64
}

func (a Actor) entry(e audit.Entry) audit.Entry {
	e.ActorKind = audit.ActorAdmin
	e.ActorID = strconv.FormatInt(a.ID, 10)
	if a.MCPKey != 0 {
		e.ActorKind, e.ActorID = audit.ActorMCP, strconv.FormatInt(a.MCPKey, 10)
	}
	e.ActorName = a.Login
	e.IP = a.IP
	return e
}

// AuditEntry returns e on behalf of the actor (account, or MCP key), for audited writes
// outside this package (page texts…).
func (a Actor) AuditEntry(e audit.Entry) audit.Entry { return a.entry(e) }

// ConflictError: a file has changed since the change was prepared. Its text is in the
// reader's language through i18n.Localize.
type ConflictError struct{ Paths []string }

func (e *ConflictError) Error() string { return e.msg().String() }

// Unwrap returns the text as an *i18n.Error, for i18n.Localize.
func (e *ConflictError) Unwrap() error { return &i18n.Error{Msg: e.msg()} }

func (e *ConflictError) msg() i18n.Msg {
	return tr.M("conflict: %s has changed since the form was opened", strings.Join(e.Paths, ", "))
}

// RefusedError: the dry-run validation rejects the change. Its text is in the reader's
// language through i18n.Localize.
type RefusedError struct{ Report *Report }

func (e *RefusedError) Error() string { return e.msg().String() }

// Unwrap returns the text as an *i18n.Error, for i18n.Localize.
func (e *RefusedError) Unwrap() error { return &i18n.Error{Msg: e.msg()} }

func (e *RefusedError) msg() i18n.Msg {
	var why i18n.Msg
	for _, f := range e.Report.Files {
		if f.Blocking {
			msg := f.After.Error
			if msg == "" {
				msg = f.After.BootError
			}
			item := tr.M("%s: %s", f.Spec.Path, msg)
			if why.IsZero() {
				why = item
			} else {
				why = tr.M("%s; %s", why, item)
			}
		}
	}
	return tr.M("rejected by the validation: %s", why)
}

// WriteResult is one written file.
type WriteResult struct {
	Path    string
	SHA     string // "": deleted
	Version int64
	Apply   Apply
	Verdict Verdict
}

// writeRank returns the write order (dependencies first: tables, record archives, whole
// files, then the hot-reloaded files).
func writeRank(spec Spec) int {
	switch spec.Kind.ID {
	case KindMst, KindUnitMst:
		return 0
	case KindRecords:
		return 1
	case KindWhole:
		return 2
	}
	return 3
}

// Write applies the changes, all or nothing. origin: OriginAdmin, OriginImport or
// OriginRollback; summary: the audit summary. Returns the validation report (also in case
// of rejection or conflict, in the error).
func (s *Service) Write(ctx context.Context, actor Actor, origin, summary string, changes []Change) ([]WriteResult, *Report, error) {
	if !s.Enabled() {
		return nil, nil, ErrDisabled
	}
	if len(changes) == 0 {
		return nil, nil, tr.Errorf("no change")
	}
	s.write.Lock()
	defer s.write.Unlock()
	// The List cache (listcache.go) is cleared after each write, even a failed one.
	defer s.list.reset()

	rep, err := s.validate(ctx, changes)
	if err != nil {
		return nil, nil, err
	}
	if rep.Conflict {
		var paths []string
		for _, f := range rep.Files {
			if f.Conflict {
				paths = append(paths, f.Spec.Path)
			}
		}
		return nil, rep, &ConflictError{Paths: paths}
	}
	if rep.Blocked {
		s.auditRefusal(ctx, actor, origin, rep)
		return nil, rep, &RefusedError{Report: rep}
	}
	todo := rep.Changed()
	if len(todo) == 0 {
		return nil, rep, nil
	}
	slices.SortStableFunc(todo, func(a, b FileReport) int { return writeRank(a.Spec) - writeRank(b.Spec) })
	content := map[string]Change{}
	for _, c := range changes {
		content[c.Path] = c
	}

	// A file modified outside the admin: its current content becomes an "external"
	// version before being replaced.
	if err := s.recordExternal(ctx, todo); err != nil {
		return nil, rep, err
	}

	// The files, in order; a failure restores those already written.
	type previous struct {
		path    string
		data    []byte
		present bool
	}
	var done []previous
	restore := func() {
		for i := len(done) - 1; i >= 0; i-- {
			p := done[i]
			var err error
			if p.present {
				err = storage.WriteFileAtomic(s.abs(p.path), p.data, 0o644)
			} else {
				err = s.removeFile(p.path)
			}
			if err != nil {
				s.log.Error("overlay: file not restored after a failure", "file", p.path, "error", err)
			}
		}
	}
	for _, f := range todo {
		c := content[f.Spec.Path]
		old, present, err := s.readFile(f.Spec.Path)
		if err != nil {
			restore()
			return nil, rep, err
		}
		if c.Delete {
			err = s.removeFile(f.Spec.Path)
		} else {
			err = storage.WriteFileAtomic(s.abs(f.Spec.Path), c.Content, 0o644)
		}
		if err != nil {
			restore()
			return nil, rep, fmt.Errorf("writing %s: %w", f.Spec.Path, err)
		}
		done = append(done, previous{f.Spec.Path, old, present})
	}

	// Versions and audit, together.
	now := s.now().Unix()
	var results []WriteResult
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		results = results[:0]
		for _, f := range todo {
			c := content[f.Spec.Path]
			action := "overlay.write"
			switch {
			case origin == OriginImport:
				action = "overlay.import"
			case origin == OriginRollback:
				action = "overlay.rollback"
			case c.Delete:
				action = "overlay.delete"
			}
			after := map[string]any{"sha256": f.NewSHA, "size": len(c.Content), "application": f.Spec.Kind.Apply.Label().String(),
				"verdict": f.After.Status}
			if c.Delete {
				after = map[string]any{"deleted": true}
			}
			auditID, err := audit.Write(ctx, tx, actor.entry(audit.Entry{Action: action, TargetKind: "file",
				TargetID: f.Spec.Path, Summary: summary, Before: map[string]any{"sha256": f.OldSHA}, After: after}))
			if err != nil {
				return err
			}
			id, err := insertVersion(ctx, tx, f.Spec.Path, c.Content, c.Delete, origin, auditID, actor.ID, now)
			if err != nil {
				return err
			}
			results = append(results, WriteResult{Path: f.Spec.Path, SHA: f.NewSHA, Version: id,
				Apply: f.Spec.Kind.Apply, Verdict: f.After})
		}
		return nil
	})
	if err != nil {
		restore()
		return nil, rep, fmt.Errorf("versions and audit: %w", err)
	}
	for _, r := range results {
		s.log.Info("overlay: file written", "file", r.Path, "sha256", r.SHA, "version", r.Version,
			"application", r.Apply.Label().String(), "account", actor.Login)
	}
	return results, rep, nil
}

// RemoveUnreadable deletes file p that the overlay does not read (permissions removed,
// empty directory in its place…). Write cannot help: it reads the current content, to keep
// a version of it and be able to restore it. Here no version of the content is possible:
// the deletion has its version ("deleted") and its audit row, which keeps the read error.
// A file that can be read is rejected: it is deleted through Write.
func (s *Service) RemoveUnreadable(ctx context.Context, actor Actor, summary, p string) error {
	if !s.Enabled() {
		return ErrDisabled
	}
	clean, err := CleanPath(p)
	if err != nil {
		return pathError(p)
	}
	if spec, _ := Lookup(clean); !spec.Writable {
		return pathError(p)
	}
	s.write.Lock()
	defer s.write.Unlock()
	defer s.list.reset()
	_, _, readErr := s.readFile(clean)
	if readErr == nil {
		return tr.Errorf("the file can be read: it is deleted by an overlay write")
	}
	if err := s.removeFile(clean); err != nil {
		return fmt.Errorf("deleting %s: %w", clean, err)
	}
	now := s.now().Unix()
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		auditID, err := audit.Write(ctx, tx, actor.entry(audit.Entry{Action: "overlay.delete", TargetKind: "file",
			TargetID: clean, Summary: summary, Before: map[string]any{"unreadable": readErr.Error()}, After: map[string]any{"deleted": true}}))
		if err != nil {
			return err
		}
		_, err = insertVersion(ctx, tx, clean, nil, true, OriginAdmin, auditID, actor.ID, now)
		return err
	})
	if err != nil {
		return fmt.Errorf("versions and audit: %w", err)
	}
	s.log.Info("overlay: unreadable file deleted", "file", clean, "account", actor.Login)
	return nil
}

// recordExternal: the files to write whose current content is not the latest admin
// version (modified by hand, by a tool) receive an "external" version of that content.
func (s *Service) recordExternal(ctx context.Context, todo []FileReport) error {
	now := s.now().Unix()
	return db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		for _, f := range todo {
			last, err := latestVersion(ctx, tx, f.Spec.Path)
			if err != nil {
				return err
			}
			if (last == nil && f.OldSHA == "") || (last != nil && last.SHA == f.OldSHA) {
				continue
			}
			data, present, err := s.readFile(f.Spec.Path)
			if err != nil {
				return err
			}
			if _, err := insertVersion(ctx, tx, f.Spec.Path, data, !present, OriginExternal, 0, 0, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// RecordExternal: the current content of files modified (or deleted) outside the admin
// since its latest version becomes an "external" version: the history of a file also keeps
// what a tool or a hand put in it. Called when the overlay is viewed; returns the paths
// recorded.
func (s *Service) RecordExternal(ctx context.Context) ([]string, error) {
	if !s.Enabled() {
		return nil, nil
	}
	s.write.Lock()
	defer s.write.Unlock()
	paths, err := s.files()
	if err != nil {
		return nil, err
	}
	latest, err := s.LatestVersions(ctx)
	if err != nil {
		return nil, err
	}
	var todo []FileReport
	check := func(p string) {
		spec, _ := Lookup(p)
		if spec.Kind.ID == KindManifest {
			return
		}
		data, present, err := s.readFile(p)
		if err != nil {
			return
		}
		cur := ""
		if present {
			cur = sha(data)
		}
		last, ok := latest[p]
		if (!ok && !present) || (ok && last.SHA == cur) {
			return
		}
		todo = append(todo, FileReport{Spec: spec, OldSHA: cur})
	}
	seen := map[string]bool{}
	for _, p := range paths {
		seen[p] = true
		check(p)
	}
	for p := range latest {
		if !seen[p] {
			check(p) // deleted outside the admin
		}
	}
	if len(todo) == 0 {
		return nil, nil
	}
	if err := s.recordExternal(ctx, todo); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(todo))
	for _, f := range todo {
		out = append(out, f.Spec.Path)
		s.log.Info("overlay: file changed outside the admin, version kept", "file", f.Spec.Path,
			"sha256", f.OldSHA)
	}
	return out, nil
}

// auditRefusal records in the log a change rejected by the validation.
func (s *Service) auditRefusal(ctx context.Context, actor Actor, origin string, rep *Report) {
	for _, f := range rep.Files {
		if !f.Blocking {
			continue
		}
		why := f.After.Error
		if why == "" {
			why = f.After.BootError
		}
		_, _ = audit.Write(ctx, s.cfg.DB, actor.entry(audit.Entry{Action: "overlay.reject", TargetKind: "file",
			TargetID: f.Spec.Path, Result: audit.ResultRefused, Summary: i18n.Encode(tr.M("write rejected (%s)", origin)), Error: why}))
	}
}

// Rollback goes back to version id (content, or deletion), with optimistic concurrency
// on baseSHA (the hash of the file when the preview was shown).
func (s *Service) Rollback(ctx context.Context, actor Actor, id int64, baseSHA string) ([]WriteResult, *Report, error) {
	v, err := s.Version(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if v == nil {
		return nil, nil, tr.Errorf("unknown version")
	}
	c, err := v.Change(baseSHA)
	if err != nil {
		return nil, nil, err
	}
	return s.Write(ctx, actor, OriginRollback, i18n.Encode(tr.M("rollback to version %d (%s)", v.ID, v.Path)), []Change{c})
}

// Change returns the change that restores this version (error if its content is not kept).
func (v *Version) Change(baseSHA string) (Change, error) {
	if v.Deleted() {
		return Change{Path: v.Path, Delete: true, BaseSHA: baseSHA}, nil
	}
	if !v.Kept {
		return Change{}, tr.Errorf("the content of this version is not kept (more than %d MiB, or not UTF-8)", MaxFileSize(v.Path)>>20)
	}
	return Change{Path: v.Path, Content: v.Content, BaseSHA: baseSHA}, nil
}
