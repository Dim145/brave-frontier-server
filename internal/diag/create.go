package diag

// The content workshop (docs/web/workshop.md): what a draft still lacks before it can be
// published, point by point, what goes with it, and where a new unit's figures stand among the
// units of the game. The verdict is the workshop's own dry run (workshop.Service.Judge); this
// only sorts it into questions.

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/workshop"
)

// States of a content (component c-state of the admin).
const (
	ContentDraft     = "draft"     // not published yet, or changed since
	ContentFix       = "fix"       // the publication would be rejected
	ContentScheduled = "scheduled" // published, in the game after the next restart
	ContentLive      = "live"
)

// ContentPoint is a point of the checklist of a content. Details are the refusals behind it, for
// a page to translate; Text says them in English.
type ContentPoint struct {
	Check
	Details []i18n.Msg `json:"-"`
}

// ContentCheck is the checklist of a workshop content before its publication.
type ContentCheck struct {
	ID     int64          `json:"id"` // of the draft
	Kind   string         `json:"kind"`
	Ident  string         `json:"game_id"` // the id it has, or will have, in the game
	Name   string         `json:"name"`
	State  string         `json:"state"`
	Checks []ContentPoint `json:"checks"`
	Passed int            `json:"passed"`
	Total  int            `json:"total"`
	// Summary is "4 of 6"; Ready: it can be published now.
	Summary string `json:"summary"`
	Ready   bool   `json:"ready"`
	// Changed: it is in the game, and the draft has changes the players do not see.
	Changed bool `json:"changed,omitempty"`
	// With are the other drafts that go with it, because it names them.
	With []Ref `json:"goes_with,omitempty"`
	// Notes do not stop the publication: what players would not see, or miss.
	Notes []Finding `json:"notes,omitempty"`
	// Owners is the number of players who hold it; nil: the server cannot tell.
	Owners *int64 `json:"owners,omitempty"`
	// Gates are the summon gates that list a unit.
	Gates []Ref `json:"gates,omitempty"`
}

// Missing returns the points that have not passed.
func (c ContentCheck) Missing() []ContentPoint {
	return slices.DeleteFunc(slices.Clone(c.Checks), func(p ContentPoint) bool { return p.State == CheckOK })
}

// workshop returns the workshop, nil when it is absent or disabled.
func (s *Service) workshop() *workshop.Service {
	if s.cfg.Workshop == nil {
		return nil
	}
	if w := s.cfg.Workshop(); w.Enabled() {
		return w
	}
	return nil
}

// ContentCheckByID returns the checklist of draft id; ErrNotFound: there is none.
func (s *Service) ContentCheckByID(ctx context.Context, id int64) (*ContentCheck, error) {
	w := s.workshop()
	if w == nil {
		return nil, ErrNotFound
	}
	drafts, err := w.List(ctx)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(drafts, func(d *workshop.Draft) bool { return d.ID == id })
	if at < 0 {
		return nil, ErrNotFound
	}
	j, err := w.Judge(ctx, drafts[at])
	if err != nil {
		return nil, err
	}
	c := s.ContentCheck(ctx, drafts[at], j, drafts)
	return &c, nil
}

// ContentChecks returns the checklist of every draft that is not ready or not live, the last
// changed first. The dry runs are kept as long as no draft and no overlay file changes,
// contentKept at most: running them takes seconds and loads the unit tables of the client for
// minutes (forge.cuMemo), which the home of the workshop cannot pay on every display.
func (s *Service) ContentChecks(ctx context.Context) ([]ContentCheck, error) {
	w := s.workshop()
	if w == nil {
		return []ContentCheck{}, nil
	}
	drafts, err := w.List(ctx)
	if err != nil {
		return nil, err
	}
	var stamp strings.Builder
	var pending []*workshop.Draft
	for _, d := range drafts {
		stamp.WriteString(itoa(d.ID) + ":" + itoa(d.Revision) + ":" + itoa(d.PublicationID))
		for _, f := range d.Files {
			stamp.WriteString("," + f.SHA)
		}
		stamp.WriteString("\n")
		if d.Pending() {
			pending = append(pending, d)
		}
	}
	// The overlay as it is written: a dry run reads the tables as the next startup will.
	if key, err := w.OverlayStamp(); err == nil {
		stamp.WriteString("overlay:" + key)
	} else {
		stamp.WriteString("overlay?" + itoa(time.Now().UnixNano())) // unknown: nothing kept
	}
	s.contentMu.Lock()
	defer s.contentMu.Unlock()
	if s.contentKey == stamp.String() && time.Since(s.contentAt) < contentKept {
		return slices.Clone(s.contents), nil
	}
	slices.SortStableFunc(pending, func(a, b *workshop.Draft) int { return cmp.Compare(b.UpdatedAt, a.UpdatedAt) })
	out := []ContentCheck{}
	for _, d := range pending {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		j, err := w.Judge(ctx, d)
		if err != nil {
			return nil, err
		}
		out = append(out, s.ContentCheck(ctx, d, j, drafts))
	}
	s.contentKey, s.contentAt, s.contents = stamp.String(), time.Now(), out
	return slices.Clone(out), nil
}

// contentKept: the longest a dry run is kept. Only what the stamps do not see can make it
// wrong meanwhile: the image under the overlay, which does not move in service.
const contentKept = 30 * time.Minute

// ContentCheck sorts the dry run j of draft d into a checklist; drafts: all of them.
func (s *Service) ContentCheck(ctx context.Context, d *workshop.Draft, j *workshop.Judgment, drafts []*workshop.Draft) ContentCheck {
	out := ContentCheck{ID: d.ID, Kind: d.Kind, Ident: d.Ident, Name: d.Name(), Ready: j.Status == workshop.VerdictReady,
		Changed: d.IsPublished() && d.Pending(), State: s.contentState(d, j.Status)}
	w := s.workshop()
	var kind workshop.Kind
	if w != nil {
		kind, _ = w.Kind(d.Kind)
	}
	refs := map[string]bool{}
	judged := false // its problems of "files together" are about places, not pictures
	if kind != nil {
		_, judged = kind.(workshop.JudgeChecker)
		for _, f := range kind.Info().Fields {
			if f.Type == workshop.FieldPick || strings.HasSuffix(f.Name, "_materials") || f.Name == "prerequisite" {
				refs[f.Name] = true
			}
		}
	}
	add := func(code, state, text string, f Facts, details []i18n.Msg) {
		if len(details) > 0 {
			said := make([]string, len(details))
			for i, m := range details {
				said[i] = m.String()
			}
			text += ": " + strings.Join(said, " ")
			f.Count = int64(len(details))
		}
		out.Checks = append(out.Checks, ContentPoint{Check{Code: code, State: state, Text: text, Facts: f}, details})
	}
	point := func(code, ok, failed string, details []i18n.Msg) {
		if len(details) > 0 {
			add(code, CheckFailed, failed, Facts{}, details)
			return
		}
		add(code, CheckOK, ok, Facts{}, nil)
	}

	var fields, ident, named []i18n.Msg
	for _, e := range j.Errors {
		switch {
		case e.Field == "id":
			ident = append(ident, e.Msg)
		case refs[e.Field]:
			named = append(named, e.Msg)
		default:
			fields = append(fields, e.Msg)
		}
	}
	missing, conflicts, total, ready := 0, 0, 0, 0
	var absent []i18n.Msg
	var together []i18n.Msg
	other, large := 0, 0
	for _, f := range j.Files {
		if f.State == workshop.FileConflict {
			conflicts++
			together = append(together, f.Problem)
		}
		if f.State == workshop.FileMissing && f.Slot.Generated && f.File == nil {
			missing++
			continue // drawn from the artwork: nothing to provide
		}
		if f.State == workshop.FileOptional {
			continue
		}
		total++
		if f.State == workshop.FileMissing {
			missing++
			absent = append(absent, f.Slot.Label)
		} else {
			ready++
		}
		if f.DimsDiffer {
			other++
		}
		if f.Warn {
			large++
		}
	}
	// Judge lists the refusals of the form, those of the server, those of the files together,
	// then the taken paths: what remains in the middle is the server's.
	var refused []i18n.Msg
	if from, to := len(j.Errors), len(j.Problems)-len(j.FileProblems)-conflicts; from < to {
		refused = j.Problems[from:to]
	}
	if judged {
		named = append(named, j.FileProblems...)
	} else {
		together = append(slices.Clone(j.FileProblems), together...)
	}

	point("content.fields", "Every field is filled in and accepted.", "Fields to correct", fields)
	point("content.id", "The number "+d.Ident+" is free.", "The number "+d.Ident+" cannot be used", ident)
	point("content.references", "Everything it names exists.", "It names something that does not exist, or does not fit", named)
	if len(j.Files) > 0 {
		f := Facts{Count: int64(ready), Total: int64(total)}
		if missing > 0 {
			names := make([]string, len(absent))
			for i, m := range absent {
				names[i] = m.String()
			}
			f.Reason = "missing"
			out.Checks = append(out.Checks, ContentPoint{Check{Code: "content.pictures", State: CheckFailed, Facts: f,
				Text: "Files present: " + itoa(int64(ready)) + " of " + itoa(int64(total)) + ". Missing: " + strings.Join(names, ", ") + "."}, absent})
		} else {
			add("content.pictures", CheckOK, "Every file is there ("+itoa(int64(total))+").", f, nil)
		}
		switch {
		case len(together) > 0:
			add("content.picture_fit", CheckFailed, "The files do not go together", Facts{}, together)
		case missing > 0 || len(j.Errors) > 0:
			add("content.picture_fit", CheckUnknown, "The files are compared once they are all there and the fields are right.", Facts{}, nil)
		case large > 0:
			add("content.picture_fit", CheckOK, "The files go together; "+count(int64(large), "file")+" may be too large for some phones.", Facts{Reason: "large", Count: int64(large)}, nil)
		case other > 0:
			add("content.picture_fit", CheckOK, "The files go together; "+count(int64(other), "file")+" without the size of the model's.", Facts{Reason: "other_size", Count: int64(other)}, nil)
		default:
			add("content.picture_fit", CheckOK, "The files go together and have the right size.", Facts{}, nil)
		}
	}
	if w != nil {
		if fight := w.MissionFightSummary(ctx, d); fight != nil {
			if !fight.Problem.IsZero() {
				add("content.battle", CheckFailed, "No battle", Facts{}, []i18n.Msg{fight.Problem})
			} else {
				add("content.battle", CheckOK, "Its battle has "+count(int64(fight.Waves), "wave")+" and "+itoa(int64(fight.Enemies))+" enemies in all.",
					Facts{Count: int64(fight.Waves), Total: int64(fight.Enemies)}, nil)
			}
		}
	}
	switch {
	case len(refused) > 0:
		add("content.accepted", CheckFailed, "The server would refuse it at startup", Facts{}, refused)
	case len(j.Errors) > 0:
		add("content.accepted", CheckUnknown, "The trial startup runs once the fields are right.", Facts{}, nil)
	default:
		add("content.accepted", CheckOK, "The server would start with it: tried without writing anything.", Facts{}, nil)
	}
	for _, p := range out.Checks {
		if p.State == CheckOK {
			out.Passed++
		}
	}
	out.Total = len(out.Checks)
	out.Summary = strconv.Itoa(out.Passed) + " of " + strconv.Itoa(out.Total)

	if w != nil && d.Pending() {
		for _, o := range w.GoesWith(ctx, d, drafts) {
			out.With = append(out.With, Ref{itoa(o.ID), o.Name()})
		}
	}
	s.contentPlace(&out, d, drafts)
	return out
}

func (s *Service) contentState(d *workshop.Draft, verdict string) string {
	switch {
	case !d.Pending():
		if s.cfg.Started > 0 && d.PublishedAt > s.cfg.Started {
			return ContentScheduled
		}
		return ContentLive
	case verdict == workshop.VerdictRefused:
		return ContentFix
	}
	return ContentDraft
}

// DraftState returns the state of a draft from its last dry run, without a new one.
func (s *Service) DraftState(d *workshop.Draft) string { return s.contentState(d, d.Verdict) }

// contentPlace says where a content shows in the game: an area without dungeon and a dungeon
// without mission are not drawn; a unit is found in gates.
func (s *Service) contentPlace(c *ContentCheck, d *workshop.Draft, drafts []*workshop.Draft) {
	holds := func(kind, field string) bool {
		return slices.ContainsFunc(drafts, func(o *workshop.Draft) bool { return o.Kind == kind && o.Form.Get(field) == d.Ident })
	}
	n, _ := strconv.ParseInt(d.Ident, 10, 32)
	cat := s.cfg.Catalog()
	switch d.Kind {
	case "zone":
		if !holds("dungeon", "zone") && (cat == nil || len(cat.DungeonsOf(int32(n))) == 0) {
			c.Notes = append(c.Notes, Finding{Code: "content.area_empty", Severity: Soon, Module: "workshop", Facts: Facts{ID: d.Ident, Name: d.Name()},
				Text:   "The area holds no dungeon: the game does not show it.",
				Action: &Action{"create_dungeon", "Create a dungeon in it", "/workshop/new?kind=dungeon&zone=" + d.Ident}})
		}
	case "dungeon":
		inGame := false
		if cat != nil {
			inGame = slices.ContainsFunc(cat.Missions(), func(m catalog.Mission) bool { return int64(m.Dungeon) == n })
		}
		if !holds("mission", "dungeon") && !inGame {
			c.Notes = append(c.Notes, Finding{Code: "content.dungeon_empty", Severity: Soon, Module: "workshop", Facts: Facts{ID: d.Ident, Name: d.Name()},
				Text:   "The dungeon holds no mission: the game does not show it.",
				Action: &Action{"create_mission", "Create a mission in it", "/workshop/new?kind=mission&dungeon=" + d.Ident}})
		}
	case "unit":
		if cat != nil {
			for _, g := range cat.Gates() {
				if slices.ContainsFunc(g.Pool, func(u catalog.PoolUnit) bool { return int64(u.UnitID) == n }) {
					c.Gates = append(c.Gates, Ref{itoa(g.ID), g.Title})
				}
			}
		}
	}
}

// ContentOwners returns the number of players who hold a unit or an item; false: the server
// cannot tell for this kind.
func (s *Service) ContentOwners(ctx context.Context, kind, ident string) (int64, bool) {
	sql := map[string]string{"unit": "SELECT COUNT(DISTINCT user_id) AS n FROM user_units WHERE unit_id = $1;",
		"item": "SELECT COUNT(DISTINCT user_id) AS n FROM user_items WHERE item_id = $1 AND item_num > 0;"}[kind]
	id, err := strconv.ParseInt(ident, 10, 64)
	if sql == "" || err != nil || s.cfg.DB == nil {
		return 0, false
	}
	rows, err := s.cfg.DB.Exec(ctx, sql, id)
	if err != nil || rows.Empty() {
		s.cfg.Log.Warn("diagnostics: owners not counted", "kind", kind, "id", ident, "error", err)
		return 0, false
	}
	return rows.At(0).Int64("n"), true
}

// todoWorkshop reads the verdicts kept with the drafts, no new dry run.
func (s *Service) todoWorkshop(ctx context.Context, _ int64) ([]Finding, error) {
	w := s.workshop()
	if w == nil {
		return nil, errOff
	}
	drafts, err := w.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	ready := int64(0)
	for _, d := range drafts {
		if !d.Pending() {
			continue
		}
		switch d.Verdict {
		case workshop.VerdictReady:
			ready++
		case workshop.VerdictRefused:
			why := i18n.Decode(i18n.Source, d.VerdictText)
			out = append(out, Finding{Code: "workshop.draft_problem", Severity: Soon, Module: "workshop",
				Facts:  Facts{ID: itoa(d.ID), Name: d.Name(), Reason: d.Kind, Since: Time(d.UpdatedAt), Message: why},
				Text:   "The draft " + quoted(d.Name(), d.Ident) + " cannot be published: " + why,
				Action: &Action{"fix_draft", "Fix the draft", "/workshop/" + itoa(d.ID)}})
		}
	}
	if ready > 0 {
		out = append(out, Finding{Code: "workshop.ready", Severity: Info, Module: "workshop", Facts: Facts{Count: ready},
			Text: count(ready, "draft") + " ready to publish.", Action: &Action{"publish_drafts", "Read and publish", "/workshop/publish"}})
	}
	return out, nil
}

// ---- A unit's figures ---------------------------------------------------------------------

// StatRange is where the units of a rarity stand for a figure at the maximum level: one in ten
// is under Low, half are under Middle, one in ten is above High.
type StatRange struct {
	Low    int32 `json:"low"`
	Middle int32 `json:"middle"`
	High   int32 `json:"high"`
}

// UnitStats are the ranges of the battle units of a rarity.
type UnitStats struct {
	Rarity int32     `json:"rarity"`
	Units  int       `json:"units"` // how many were read; 0: no range
	HP     StatRange `json:"hp"`
	ATK    StatRange `json:"atk"`
	DEF    StatRange `json:"def"`
	REC    StatRange `json:"rec"`
}

// UnitStatsReference returns the ranges of a rarity (1 to 8).
func (s *Service) UnitStatsReference(rarity int32) (UnitStats, error) {
	out := UnitStats{Rarity: rarity}
	if rarity < 1 || rarity > 8 {
		return out, ErrInput
	}
	cat := s.cfg.Catalog()
	if cat == nil {
		return out, nil
	}
	var hp, atk, def, rec []int32
	for _, u := range cat.Units() {
		if u.Rarity != rarity || u.Kind != 0 || u.HP <= 0 || u.MaxLevel <= 1 {
			continue
		}
		hp, atk, def, rec = append(hp, u.HP), append(atk, u.ATK), append(def, u.DEF), append(rec, u.REC)
	}
	out.Units, out.HP, out.ATK, out.DEF, out.REC = len(hp), rangeOf(hp), rangeOf(atk), rangeOf(def), rangeOf(rec)
	return out, nil
}

func rangeOf(v []int32) StatRange {
	if len(v) == 0 {
		return StatRange{}
	}
	slices.Sort(v)
	at := func(q float64) int32 { return v[int(math.Round(q*float64(len(v)-1)))] }
	return StatRange{at(0.1), at(0.5), at(0.9)}
}
