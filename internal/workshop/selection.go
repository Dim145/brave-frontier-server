package workshop

// Publishing some of the pending contents (docs/web/workshop.md § "Publishing part of the
// drafts"): one draft that is not ready must not hold back those that are. What the chosen
// contents name and that nobody has published yet goes with them.

import (
	"context"
	"slices"
	"strings"

	"bfserver/internal/overlay"
)

// PlanOf returns the preview of the publication of the contents ids; nil: all the pending ones,
// like Plan. Contents that are not pending are left out.
func (s *Service) PlanOf(ctx context.Context, ids []int64) (*Plan, error) {
	if !s.Enabled() {
		return nil, overlay.ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.plan(ctx, ids)
}

// PublishOf publishes the contents ids, exactly as PlanOf showed them (key); nil: all of them,
// like Publish.
func (s *Service) PublishOf(ctx context.Context, actor Actor, ids []int64, key string) (*Publication, error) {
	if !s.Enabled() {
		return nil, overlay.ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.publish(ctx, actor, ids, key)
}

// chosen returns the pending contents of a publication: ids and, step by step, what they name
// and that is still to publish. ids nil: every pending content.
func (s *Service) chosen(env *Env, drafts []*Draft, ids []int64) map[int64]bool {
	out := map[int64]bool{}
	var queue []*Draft
	take := func(d *Draft) {
		if d.Pending() && !out[d.ID] {
			out[d.ID] = true
			queue = append(queue, d)
		}
	}
	for _, d := range drafts {
		if ids == nil || slices.Contains(ids, d.ID) {
			take(d)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		k, ok := s.Kind(cur.Kind)
		if !ok {
			continue
		}
		if rq, ok := k.(Requirer); ok {
			for _, ref := range rq.Requires(env, cur.Form) {
				for _, o := range drafts {
					if o.Kind == ref.Kind && o.Ident == ref.Ident {
						take(o)
					}
				}
			}
		}
		for _, ref := range namedBy(k, cur.Form) {
			for _, o := range drafts {
				if o.Kind == ref.Kind && o.Ident == ref.Ident && !o.IsPublished() {
					take(o)
				}
			}
		}
	}
	return out
}

// pickKinds are the workshop kinds behind the id pickers.
var pickKinds = map[string]string{"units": unitKindID, "items": "item", "tokens": "token", "tickets": "ticket", "zones": zoneKindID,
	"dungeons": dungeonKindID, "missions": missionKindID, "raid_quests": raidQuestKindID, "raid_bosses": bossRaidKindID, "raid_maps": raidMapKindID}

// namedBy returns the contents that form f names, whether they are of the workshop or not (its
// own id and its template left out).
func namedBy(k Kind, f Form) []Ref {
	info := k.Info()
	var out []Ref
	for _, fd := range info.Fields {
		v := f.Get(fd.Name)
		if v == "" || fd.Name == "template" || fd.Name == info.ModelField {
			continue
		}
		if fd.Type == FieldPick {
			pick, _, _ := strings.Cut(fd.Pick, ":")
			if kind := pickKinds[pick]; kind != "" {
				out = append(out, Ref{kind, v})
			}
			continue
		}
		switch {
		case info.ID == unitKindID && strings.HasSuffix(fd.Name, "_materials"):
			mats, _ := parseMaterials(v)
			for _, m := range mats {
				kind := unitKindID
				if m.kind == "2" {
					kind = "item"
				}
				out = append(out, Ref{kind, m.id})
			}
		case info.ID == missionKindID && fd.Name == "prerequisite":
			for id := range strings.SplitSeq(v, ",") {
				out = append(out, Ref{missionKindID, strings.TrimSpace(id)})
			}
		}
	}
	return out
}

// GoesWith returns the other drafts that a publication of d takes with it: those it names and
// that nobody has published yet. drafts: all of them.
func (s *Service) GoesWith(ctx context.Context, d *Draft, drafts []*Draft) []*Draft {
	if !s.Enabled() {
		return nil
	}
	with := s.chosen(s.env(ctx), drafts, []int64{d.ID})
	var out []*Draft
	for _, o := range drafts {
		if with[o.ID] && o.ID != d.ID {
			out = append(out, o)
		}
	}
	return out
}
