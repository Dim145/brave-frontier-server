package overlayui

// The versions in words: who changed what and why, the difference as fields and values, and what
// going back to a version does (docs/web/overlay.md § "A version in words").

import (
	"context"
	"strconv"

	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// what says what a version did, its author first.
func what(v overlay.Version) i18n.Msg {
	if v.Origin == overlay.OriginExternal || v.By == "" {
		if v.Deleted() {
			return tr.N("Deleted outside the admin")
		}
		return tr.N("Changed outside the admin")
	}
	switch {
	case v.Origin == overlay.OriginRollback:
		return tr.M("%s went back to an earlier version", v.By)
	case v.Deleted():
		return tr.M("%s deleted it", v.By)
	case v.Origin == overlay.OriginImport:
		return tr.M("%s imported it", v.By)
	case v.Origin == overlay.OriginWorkshop:
		return tr.M("%s published it from the workshop", v.By)
	case v.Origin == overlay.OriginSchedule:
		return tr.M("A change scheduled by %s was written", v.By)
	}
	return tr.M("%s changed it", v.By)
}

// rows describes versions; sha: the fingerprint of the current file, "" to mark none.
func (m *module) rows(ctx context.Context, c *webadmin.Ctx, list []overlay.Version, sha string) ([]versionRow, error) {
	why, err := m.s.Reasons(ctx, list)
	if err != nil {
		return nil, err
	}
	var out []versionRow
	marked := sha == ""
	for _, v := range list {
		r := versionRow{Version: v, URL: "/overlay/versions/" + strconv.FormatInt(v.ID, 10), What: what(v)}
		if w := why[v.ID]; w != "" {
			r.Why = c.Text(v.ReasonOr(w))
		}
		if spec, ok := overlay.Lookup(v.Path); ok {
			r.Label = spec.Label
		}
		if !marked && v.SHA == sha { // the latest one with this content
			r.Current, marked = true, true
		}
		out = append(out, r)
	}
	return out, nil
}

// compare returns the difference between two contents of a file, with the names of the catalog.
func (m *module) compare(c *webadmin.Ctx, spec overlay.Spec, old []byte, oldPresent bool, nw []byte, newPresent bool) changesView {
	ch := overlay.Readable(spec, old, oldPresent, nw, newPresent)
	m.cfg.Diag.NameRecords(spec, &ch)
	return changesOf(c, ch, false)
}

// describe fills the parts of a version's page that say what it did and what going back does.
func (m *module) describe(ctx context.Context, c *webadmin.Ctx, v *versionView) error {
	list, err := m.s.Versions(ctx, v.V.Path, 0)
	if err != nil {
		return err
	}
	rows, err := m.rows(ctx, c, []overlay.Version{*v.V}, "")
	if err != nil {
		return err
	}
	v.Row = rows[0]
	for i, x := range list {
		if x.ID != v.V.ID || i+1 >= len(list) {
			continue
		}
		before, err := m.s.Version(ctx, list[i+1].ID)
		if err != nil {
			return err
		}
		if before != nil && (before.Kept || before.Deleted()) && (v.V.Kept || v.V.Deleted()) {
			d := m.compare(c, v.Current.Spec, before.Content, !before.Deleted(), v.V.Content, !v.V.Deleted())
			v.Did = &d
		}
	}
	if v.V.Kept || v.V.Deleted() {
		data, present, err := m.readCurrent(v.V.Path)
		if err != nil {
			return err
		}
		v.Back = m.compare(c, v.Current.Spec, data, present, v.V.Content, !v.V.Deleted())
	}
	e, err := diag.EffectOf(v.V.Path)
	if err != nil {
		return err
	}
	v.Effect = notch(e.Effect)
	return nil
}

// notch is the key of an effect on the scale of the pages (c-effect); "" for a file the server
// never reads, or whose effect is not known.
func notch(e diag.Effect) string {
	switch e {
	case diag.EffectNow:
		return web.EffectNow
	case diag.EffectLogin:
		return web.EffectLogin
	case diag.EffectLaunch:
		return web.EffectLaunch
	case diag.EffectRestart:
		return web.EffectRestart
	}
	return ""
}
