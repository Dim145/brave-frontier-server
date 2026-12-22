package overlay

// The changes that wait for a restart, in words (docs/web/overlay.md § "Going live"): what the
// server read at startup against what the overlay holds now, who wrote it, when and why.

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
)

// PendingChange is a file read at startup that has changed since.
type PendingChange struct {
	State FileState
	// Writes are the versions written since startup, the latest first; By and At are those of
	// the latest ("" and 0: written outside the admin), Why its reason (i18n.Encode, "" unknown).
	Writes []Version
	By     string
	At     int64
	Why    string
	// Changes is the difference with what the server read at startup; BeforeKnown is false when
	// that content is not in the versions any more.
	Changes     Changes
	BeforeKnown bool
}

// Reasons returns the reason of each version (the summary of its audit line, i18n.Encode), by id
// of the version.
func (s *Service) Reasons(ctx context.Context, versions []Version) (map[int64]string, error) {
	out := map[int64]string{}
	var ids []string
	for _, v := range versions {
		if v.AuditID > 0 {
			ids = append(ids, strconv.FormatInt(v.AuditID, 10))
		}
	}
	if len(ids) == 0 || s.cfg.DB == nil {
		return out, nil
	}
	res, err := s.cfg.DB.Exec(ctx, "SELECT id, summary FROM admin_audit_log WHERE id IN ("+strings.Join(ids, ", ")+");")
	if err != nil {
		return nil, err
	}
	byAudit := map[int64]string{}
	for _, r := range res.Rows() {
		byAudit[r.Int64("id")] = r.String("summary")
	}
	for _, v := range versions {
		if why := byAudit[v.AuditID]; why != "" {
			out[v.ID] = why
		}
	}
	return out, nil
}

// PendingChanges returns the files that wait for a restart, the latest change first.
func (s *Service) PendingChanges(ctx context.Context) ([]PendingChange, error) {
	list, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []PendingChange
	for _, f := range list {
		if !f.Pending {
			continue
		}
		c := PendingChange{State: f}
		versions, err := s.Versions(ctx, f.Spec.Path, 0)
		if err != nil {
			return nil, err
		}
		boot := -1
		for i, v := range versions {
			if v.SHA == f.BootSHA {
				boot = i
				break
			}
		}
		// Without the startup version (the file was absent, or too many writes since): the writes
		// of the last content only.
		c.Writes = versions
		if boot >= 0 {
			c.Writes = versions[:boot]
		} else if len(versions) > 1 && f.BootSHA != "" {
			c.Writes = versions[:1]
		}
		if len(c.Writes) > 0 && !f.External {
			c.By, c.At = c.Writes[0].By, c.Writes[0].CreatedAt
			why, err := s.Reasons(ctx, c.Writes[:1])
			if err != nil {
				return nil, err
			}
			c.Why = why[c.Writes[0].ID]
		} else if !f.ModTime.IsZero() {
			c.At = f.ModTime.Unix()
		}
		var before []byte
		c.BeforeKnown = f.BootSHA == ""
		if boot >= 0 && f.BootSHA != "" {
			v, err := s.Version(ctx, versions[boot].ID)
			if err != nil {
				return nil, err
			}
			if v != nil && v.Kept {
				before, c.BeforeKnown = v.Content, true
			}
		}
		if c.BeforeKnown {
			now, present, err := s.readFile(f.Spec.Path)
			if err != nil {
				return nil, err
			}
			was := f.BootSHA != ""
			if !was && f.Spec.Kind.ID == KindWhole { // it replaces a file of the image
				if img := s.archiveBase(f.Spec.Archive); img != nil {
					before, was = img, true
				}
			}
			c.Changes = Readable(f.Spec, before, was, now, present)
		}
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b PendingChange) int { return int(b.At - a.At) })
	return out, nil
}

// Origin of a reason: the text an operator reads for a version, in words.
func (v Version) ReasonOr(why string) i18n.Msg {
	if m, ok := i18n.DecodeMsg(why); ok {
		return m
	}
	if why != "" {
		return Raw(why)
	}
	return v.OriginLabel()
}
