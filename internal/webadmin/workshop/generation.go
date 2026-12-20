package workshop

// The links of a draft to the AI image generation (batches IG3 and IG6, docs/web/imagegen.md §
// "From a workshop draft"): "Generate with AI" next to the slots a generated image may fill (a
// unit's artwork, its alternate artwork when it is on, a game unit's alternate artwork), for an
// account with the workshop.generate right, and "AI generations for this draft (N)" in the
// files. Nothing without the Generation hook (BF_IMAGEGEN off).

import (
	"net/http"

	"bfserver/internal/adminauth"
	"bfserver/internal/webadmin"
	core "bfserver/internal/workshop"
)

// genView is the AI image generation of a draft.
type genView struct {
	// Jobs: the jobs bound to the draft; JobsURL: their list.
	Jobs    int
	JobsURL string
	// Slots: slot name -> the generation form for it (the slots not frozen, when the account
	// may generate).
	Slots map[string]string
}

// genOf returns the AI generation of draft d (nil: off, disabled workshop, or no slot it can
// fill).
func (m *module) genOf(r *http.Request, c *webadmin.Ctx, d *core.Draft, enabled bool) *genView {
	if m.cfg.Generation == nil || !enabled || d == nil {
		return nil
	}
	g, err := m.svc().GenerationDraft(r.Context(), d.ID)
	if err != nil || len(g.Targets) == 0 {
		return nil
	}
	v := &genView{JobsURL: m.cfg.Generation.JobsURL(d.ID), Slots: map[string]string{}}
	v.Jobs, _ = m.cfg.Generation.DraftJobs(r.Context(), d.ID)
	if c.Account.Can(adminauth.PermWorkshopGenerate) {
		for _, t := range g.Targets {
			if !t.Frozen {
				v.Slots[t.Slot.Name] = m.cfg.Generation.GenerateURL(d.ID, t.Slot.Path)
			}
		}
	}
	return v
}
