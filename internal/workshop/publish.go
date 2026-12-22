package workshop

// Dry-run validation and publication (batch AT2). The overlay changes are computed from the
// contents:
//
//   - server tables (server/mst/<table>.json): merge by key of the rows of the contents
//     published by this publication (the rest of the file, and the rows already published, are
//     kept as they are written);
//   - server/client_units_workshop.json (extension X17) and server/client_places.json (extension
//     X20, batches AT6 and AT4b: dungeons, missions, recipes): regenerated entirely from all the
//     workshop contents, published and pending; absent if none feeds them.
//
// Publishing is all or nothing, in this order: full validation (overlay.Service.Validate),
// presence of each required file, writing of the published files (only once each), writing of
// the overlay (overlay.Service.Write), drafts marked published, publication recorded and audit
// workshop.publish. A failure reverts what has been written.

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/push"
	"bfserver/internal/storage"
)

// States of a required file.
const (
	FileToWrite   = "to-write"  // uploaded, to be written at publication
	FilePublished = "published" // already published by the workshop, identical
	FileInGame    = "game"      // a game file at this path: nothing to write
	FileMissing   = "missing"   // required, neither uploaded, nor published, nor in the game
	FileConflict  = "conflict"  // the path is taken (game file, published with other bytes)
	FileOptional  = "absent"    // optional, absent
)

// SlotState is a file required by a content, and its status.
type SlotState struct {
	Slot    Slot
	File    *File
	State   string
	Problem i18n.Msg
	// ModelW, ModelH are the dimensions of the template file (0: none); DimsDiffer: those of the
	// uploaded file differ from them.
	ModelW, ModelH int
	DimsDiffer     bool
	// Warn: Problem is a warning, which does not block (batch UN3: a sprite sheet with a side
	// larger than SafeSheetSide).
	Warn bool
}

// Ready reports whether the file does not block the publication.
func (s SlotState) Ready() bool { return s.State != FileMissing && s.State != FileConflict }

// StateLabel returns the name of the state, shown in the admin.
func (s SlotState) StateLabel() i18n.Msg {
	switch s.State {
	case FileToWrite:
		return tr.N("pending")
	case FilePublished:
		return tr.N("published")
	case FileInGame:
		return tr.N("game file")
	case FileMissing:
		return tr.N("missing")
	case FileConflict:
		return tr.N("path taken")
	}
	return tr.N("optional, absent")
}

// Judgment is the dry-run validation of a content.
type Judgment struct {
	Errors []FieldError
	Report *overlay.Report
	Files  []SlotState
	// Problems lists what prevents the publication.
	Problems []i18n.Msg
	// FileProblems lists those of them that come from the files together (FilesChecker: the
	// sprite sheet, the frame layout and the animations of a unit; batch UN1, the files step).
	FileProblems []i18n.Msg
	Status       string // VerdictReady, VerdictIncomplete, VerdictRefused
	// Text is the verdict, kept with the draft (Draft.VerdictText, encoded).
	Text i18n.Msg
}

// slotStates returns the state of each file required by d.
func (s *Service) slotStates(env *Env, k Kind, d *Draft, f Form) ([]SlotState, error) {
	var out []SlotState
	for _, sl := range k.Slots(env, f) {
		st := SlotState{Slot: sl}
		if sl.Model != "" && (sl.Type == SlotPNG || sl.Type == SlotJPG) {
			st.ModelW, st.ModelH, _ = env.ImageSize(sl.Model)
		}
		rel, ok := cleanRel(sl.Path)
		if !ok {
			st.State, st.Problem = FileConflict, tr.M("invalid target path: %s", sl.Path)
			out = append(out, st)
			continue
		}
		if file, ok := d.File(sl.Name); ok {
			st.File = &file
			if st.ModelW > 0 && file.Width > 0 && (file.Width != st.ModelW || file.Height != st.ModelH) {
				st.DimsDiffer = true
			}
			why, err := s.pathProblem(rel, file.SHA)
			if err != nil {
				return nil, err
			}
			_, published, err := s.published(rel)
			if err != nil {
				return nil, err
			}
			switch {
			case !why.IsZero():
				st.State, st.Problem = FileConflict, why
			case published:
				st.State = FilePublished
			default:
				if _, err := storage.Stat(s.storedUpload(file.SHA)); err != nil {
					st.State, st.Problem = FileMissing, tr.M("the uploaded file has disappeared from the upload area (%s…): upload it again", file.SHA[:12])
				} else {
					st.State = FileToWrite
				}
			}
			// Batch UN3: an image larger than its safe side (the sprite sheet of a unit),
			// reported without blocking.
			if _, warn := sideProblem(sl, file.Width, file.Height); !warn.IsZero() && st.Problem.IsZero() {
				st.Problem, st.Warn = warn, true
			}
			out = append(out, st)
			continue
		}
		_, published, err := s.published(rel)
		if err != nil {
			return nil, err
		}
		switch {
		case published:
			st.State = FilePublished
		case s.gameFile(rel):
			st.State = FileInGame
		case sl.Required && sl.Generated: // batch UN2
			st.State, st.Problem = FileMissing, tr.M("%s: taken from the whole artwork, which is still missing (or send your own)", sl.Label)
		case sl.Required:
			st.State, st.Problem = FileMissing, tr.M("%s: to upload or to copy (without it, the phone would keep the placeholder image forever)", sl.Label)
		default:
			st.State = FileOptional
		}
		out = append(out, st)
	}
	return out, nil
}

// contribute returns the contributions of the contents to the overlay. pending: the contents
// published by this publication (their current form); the other published contents count for
// the files that the workshop regenerates entirely (their published form).
func (s *Service) contribute(env *Env, drafts []*Draft, pending map[int64]bool) (*Build, error) {
	out := newBuild()
	for _, d := range drafts {
		k, ok := s.Kind(d.Kind)
		if !ok {
			continue
		}
		f := d.Published
		if pending[d.ID] {
			f = d.Form
		}
		if f == nil {
			continue
		}
		b := newBuild()
		if err := k.Contribute(env, f, b); err != nil {
			return nil, tr.Errorf("%s %s: %v", k.Info().Label, d.Ident, err)
		}
		if pending[d.ID] {
			for _, t := range b.tables() {
				part := b.mst[t]
				for _, row := range part.rows {
					if part.cols != nil {
						out.UpsertRowCols(t, part.cols, row) // batch AT8b: key over several columns
						continue
					}
					out.UpsertRow(t, part.key, row)
				}
				for _, id := range part.remove {
					out.RemoveRow(t, part.key, id)
				}
			}
			for _, t := range b.listTables() {
				lp := b.lists[t]
				for _, e := range lp.entries {
					out.ListEntry(t, lp.key, lp.col, e.value, e.at)
				}
			}
		}
		if pending[d.ID] {
			// Batch AT7b: the fight of a mission and the days of a dungeon, like its rows: only
			// for the contents that the publication publishes.
			for id, content := range b.fights {
				out.MissionFight(id, content)
			}
			for id, e := range b.vortex {
				out.VortexDays(id, e.days, e.always)
			}
		}
		out.places.dungeons = append(out.places.dungeons, b.places.dungeons...)
		out.places.missions = append(out.places.missions, b.places.missions...)
		out.places.recipes = append(out.places.recipes, b.places.recipes...)
		out.places.recipeOwned = append(out.places.recipeOwned, b.places.recipeOwned...)
		// Batch AT8b: the raids published to the client (X21) and the entries of raids.json (X8),
		// like the places: from all published contents (the workshop regenerates what it owns).
		out.raids.quests = append(out.raids.quests, b.raids.quests...)
		out.raids.bosses = append(out.raids.bosses, b.raids.bosses...)
		out.raids.maps = append(out.raids.maps, b.raids.maps...)
		for id, doc := range b.origin.quests {
			out.RaidQuest(doc, b.origin.placed[id])
		}
		for id, parts := range b.origin.bosses {
			var drops *overlay.RaidsDropsDoc
			if d, ok := b.origin.drops[id]; ok {
				drops = &d
			}
			out.RaidBoss(id, parts, drops)
		}
		u := b.units
		out.units.units = append(out.units.units, u.units...)
		out.units.items = append(out.units.items, u.items...)
		out.units.archive = append(out.units.archive, u.archive...)
		for t, rows := range u.rows {
			out.units.rows[t] = append(out.units.rows[t], rows...)
		}
	}
	return out, nil
}

// changes returns the overlay changes that publish the contents pending.
func (s *Service) changes(env *Env, drafts []*Draft, pending map[int64]bool) ([]overlay.Change, error) {
	out, _, err := s.changesKept(env, drafts, pending)
	return out, err
}

// changesKept returns changes, and the places that server/client_places.json carries without
// any workshop content providing them (a file imported by hand, batch AT7b): kept as they are.
func (s *Service) changesKept(env *Env, drafts []*Draft, pending map[int64]bool) ([]overlay.Change, *KeptPlaces, error) {
	b, err := s.contribute(env, drafts, pending)
	if err != nil {
		return nil, nil, err
	}
	out, err := s.mstChanges(env, b)
	if err != nil {
		return nil, nil, err
	}
	// Batch AT7b: the fights of the missions and the Vortex days of the dungeons.
	fights, err := s.fightChanges(b)
	if err != nil {
		return nil, nil, err
	}
	out = append(out, fights...)
	if ch, err := s.vortexChange(b); err != nil {
		return nil, nil, err
	} else if ch != nil {
		out = append(out, *ch)
	}
	// The files the workshop owns: regenerated entirely (X17, then X20).
	ov := s.cfg.Overlay
	units, err := b.clientUnitsFile()
	if err != nil {
		return nil, nil, err
	}
	if ch, err := ownedChange(ov, overlay.PathClientUnitsWorkshop, units); err != nil {
		return nil, nil, err
	} else if ch != nil {
		out = append(out, *ch)
	}
	cur, present, err := ov.ReadFile(overlay.PathClientPlaces)
	if err != nil {
		return nil, nil, err
	}
	places, kept, err := b.clientPlacesFile(cur, present)
	if err != nil {
		return nil, nil, err
	}
	if ch, err := ownedChange(ov, overlay.PathClientPlaces, places); err != nil {
		return nil, nil, err
	} else if ch != nil {
		out = append(out, *ch)
	}
	// Batch AT8b: server/client_raids.json (X21), with the ids kept from outside like X20, then
	// the entries of server/raids.json (X8) for the workshop's quests and bosses.
	if cur, present, err = ov.ReadFile(overlay.PathClientRaids); err != nil {
		return nil, nil, err
	}
	raids, err := b.clientRaidsFile(cur, present, kept)
	if err != nil {
		return nil, nil, err
	}
	if ch, err := ownedChange(ov, overlay.PathClientRaids, raids); err != nil {
		return nil, nil, err
	} else if ch != nil {
		out = append(out, *ch)
	}
	if ch, err := s.raidsChange(b); err != nil {
		return nil, nil, err
	} else if ch != nil {
		out = append(out, *ch)
	}
	return out, kept, nil
}

// raidsChange returns server/raids.json (X8) with the entries of the workshop's quests and bosses
// (batch AT8b); the other entries (those of the game, of the import, of the AT8a forms) stay as
// they are. The workshop owns the entry of each of its quests (its route groups) and the loot of
// each of its bosses; a workshop boss is described (figures of its parts) in the entry of the
// first of its quests that places it (the reader rejects a boss described twice).
// nil if it does not change.
func (s *Service) raidsChange(b *Build) (*overlay.Change, error) {
	o := b.origin
	if len(o.quests) == 0 && len(o.drops) == 0 {
		return nil, nil
	}
	ov := s.cfg.Overlay
	cur, present, err := ov.ReadFile(overlay.PathRaids)
	if err != nil {
		return nil, err
	}
	f, err := ov.Raids()
	if err != nil {
		return nil, tr.Errorf("%s cannot be read: fix it first (Challenges › Raids: content, or Overlay): %v", overlay.PathRaids, err)
	}
	quests := slices.Sorted(maps.Keys(o.quests))
	owner := map[int32]int32{}
	for _, q := range quests {
		for _, boss := range o.placed[q] {
			if _, numbers := o.bosses[boss]; numbers {
				if _, taken := owner[boss]; !taken {
					owner[boss] = q
				}
			}
		}
	}
	for _, q := range quests {
		doc := o.quests[q]
		doc.Bosses = nil
		for _, boss := range o.placed[q] {
			if owner[boss] == q && doc.Boss(boss) == nil {
				doc.Bosses = append(doc.Bosses, overlay.RaidsBossDoc{BossID: boss, Parts: o.bosses[boss]})
			}
		}
		if err := f.SetQuest(doc); err != nil {
			return nil, err
		}
	}
	for _, boss := range slices.Sorted(maps.Keys(o.drops)) {
		if err := f.SetDrops(o.drops[boss]); err != nil {
			return nil, err
		}
	}
	base := ""
	if present {
		base = overlay.SHA(cur)
	}
	ch, err := ov.RaidsChange(f, base)
	if err != nil {
		return nil, err
	}
	if (!present && ch.Delete) || (present && !ch.Delete && bytes.Equal(ch.Content, cur)) {
		return nil, nil
	}
	return &ch, nil
}

// ownedChange returns the change of a file that the workshop regenerates entirely (content nil:
// it leaves the overlay); nil if it does not change.
func ownedChange(ov *overlay.Service, path string, content []byte) (*overlay.Change, error) {
	cur, present, err := ov.ReadFile(path)
	if err != nil {
		return nil, err
	}
	base := ""
	if present {
		base = overlay.SHA(cur)
	}
	switch {
	case content == nil && present:
		return &overlay.Change{Path: path, Delete: true, BaseSHA: base}, nil
	case content != nil && !(present && bytes.Equal(content, cur)):
		return &overlay.Change{Path: path, Content: content, BaseSHA: base}, nil
	}
	return nil, nil
}

// mstChanges returns the server tables (merge by key) and the row lists.
func (s *Service) mstChanges(env *Env, b *Build) ([]overlay.Change, error) {
	ov := s.cfg.Overlay
	var out []overlay.Change
	for _, table := range b.tables() {
		part := b.mst[table]
		// Only the rows that the override adds are removed (never a game row); a key
		// absent from the file changes nothing there.
		var remove []string
		if len(part.remove) > 0 {
			t, err := env.Table(table, part.key)
			if err != nil {
				if len(part.rows) == 0 {
					continue // nothing to remove from a table that the server would not read either
				}
				return nil, err
			}
			for _, k := range part.remove {
				if t.Overlay[k] && !t.Base[k] {
					remove = append(remove, k)
				}
			}
		}
		if len(part.rows) == 0 && len(remove) == 0 {
			continue
		}
		ch, err := s.mstChange(table, func(base string) (overlay.Change, error) {
			if part.cols != nil {
				// Batch AT8b: the points of a map, the parts of a boss (multi-column key).
				return ov.KeyedChangeCols(table, part.cols, overlay.MstEdit{Upsert: part.rows, Remove: remove}, base)
			}
			return ov.KeyedChange(table, part.key, overlay.MstEdit{Upsert: part.rows, Remove: remove}, base)
		})
		if err != nil {
			return nil, err
		}
		if ch != nil {
			out = append(out, *ch)
		}
	}
	for _, table := range b.listTables() {
		ch, err := s.listChange(env, table, b.lists[table])
		if err != nil {
			return nil, err
		}
		if ch != nil {
			out = append(out, *ch)
		}
	}
	return out, nil
}

// fightChanges returns the fights of the published missions (server/missions/<id>.json, batch
// AT7b); a fight identical to the file is not rewritten.
func (s *Service) fightChanges(b *Build) ([]overlay.Change, error) {
	ids := slices.Collect(maps.Keys(b.fights))
	slices.SortFunc(ids, byNumericID)
	var out []overlay.Change
	for _, id := range ids {
		n, err := strconv.ParseUint(id, 10, 32)
		if err != nil {
			return nil, tr.Errorf("battle of mission %q: invalid id", id)
		}
		ch, err := ownedChange(s.cfg.Overlay, overlay.MissionPath(uint32(n)), b.fights[id])
		if err != nil {
			return nil, err
		}
		if ch != nil {
			out = append(out, *ch)
		}
	}
	return out, nil
}

// vortexChange returns server/vortex.json (extension X6) with the days of the published dungeons
// (batch AT7b); the other entries stay. nil if it does not change.
func (s *Service) vortexChange(b *Build) (*overlay.Change, error) {
	if len(b.vortex) == 0 {
		return nil, nil
	}
	ov := s.cfg.Overlay
	cur, present, err := ov.ReadFile(overlay.PathVortex)
	if err != nil {
		return nil, err
	}
	f := &overlay.VortexFile{Format: 1}
	base := ""
	if present {
		base = overlay.SHA(cur)
		if f, err = overlay.ParseVortexFile(cur); err != nil {
			return nil, tr.Errorf("%s cannot be read: fix it first (Vortex page or Overlay): %v", overlay.PathVortex, err)
		}
		if f.Format == 0 {
			f.Format = 1
		}
	}
	ids := slices.Collect(maps.Keys(b.vortex))
	slices.SortFunc(ids, byNumericID)
	for _, id := range ids {
		n, err := strconv.ParseInt(id, 10, 32)
		if err != nil {
			return nil, tr.Errorf("days of dungeon %q: invalid id", id)
		}
		e := b.vortex[id]
		switch {
		case len(e.days) > 0:
			f.SetDays(int32(n), e.days)
		case e.always:
			f.SetAlways(int32(n))
		default:
			f.Clear(int32(n))
		}
	}
	ch, err := ov.VortexChange(f, base)
	if err != nil {
		return nil, err
	}
	if (!present && ch.Delete) || (present && !ch.Delete && bytes.Equal(ch.Content, cur)) {
		return nil, nil
	}
	return &ch, nil
}

// byNumericID orders ids written in decimal (the shortest first, then the text order).
func byNumericID(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b)) }

// mstChange returns the change of server/mst/<table> that build prepares on the hash of the
// current file; nil if it changes nothing.
func (s *Service) mstChange(table string, build func(base string) (overlay.Change, error)) (*overlay.Change, error) {
	cur, present, err := s.cfg.Overlay.ReadFile("server/mst/" + table)
	if err != nil {
		return nil, err
	}
	base := ""
	if present {
		base = overlay.SHA(cur)
	}
	ch, err := build(base)
	if err != nil {
		return nil, err
	}
	if (!present && ch.Delete) || (present && !ch.Delete && bytes.Equal(ch.Content, cur)) {
		return nil, nil
	}
	return &ch, nil
}

// listChange returns the change of server/mst/<table> that places the values of lp in the lists
// of column lp.col (batch AT4b: the id of an item's recipe in the release_receipe list of the
// building level that unlocks it). The table is read as the next startup will read it; each
// value leaves the list of the rows that are not its own and enters (at the end) the one of its
// row; the other values stay, in their order. Only the rows whose list changes are written
// (merge by key over several columns).
func (s *Service) listChange(env *Env, table string, lp *listPart) (*overlay.Change, error) {
	t, err := env.TableCols(table, lp.key)
	if err != nil {
		if !slices.ContainsFunc(lp.entries, func(e listEntry) bool { return e.at != nil }) {
			return nil, nil // only values to remove, from an unreadable table: nothing to do
		}
		return nil, err
	}
	claims := map[string]string{} // value -> key of its row ("": none)
	for _, e := range lp.entries {
		claims[e.value] = strings.Join(e.at, overlay.KeySep)
	}
	found := map[string]bool{}
	var rows []overlay.Row
	for _, r := range t.Rows {
		k := t.KeyOf(r)
		list := splitList(r.Text(lp.col))
		next := make([]string, 0, len(list)+1)
		have := map[string]bool{}
		for _, v := range list {
			if at, claimed := claims[v]; claimed && at != k {
				continue
			}
			next = append(next, v)
			have[v] = true
		}
		for _, e := range lp.entries {
			if claims[e.value] == k && e.at != nil {
				found[k] = true
				if !have[e.value] {
					next = append(next, e.value)
					have[e.value] = true
				}
			}
		}
		if slices.Equal(next, list) {
			continue
		}
		row := r.Clone()
		if err := row.Set(lp.col, strings.Join(next, ",")); err != nil {
			return nil, err
		}
		rows = append(rows, row)
	}
	for _, e := range lp.entries {
		if e.at != nil && !found[strings.Join(e.at, overlay.KeySep)] {
			return nil, tr.Errorf("%s has no row %s = %s", table, strings.Join(lp.key, " + "), strings.Join(e.at, " + "))
		}
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return s.mstChange(table, func(base string) (overlay.Change, error) {
		return s.cfg.Overlay.KeyedChangeCols(table, lp.key, overlay.MstEdit{Upsert: rows}, base)
	})
}

// splitList returns the values of a list written "a,b,c" ("": none).
func splitList(text string) []string {
	if text == "" {
		return []string{}
	}
	return strings.Split(text, ",")
}

// reportProblems returns what the overlay preview rejects.
func reportProblems(rep *overlay.Report) []i18n.Msg {
	if rep == nil {
		return nil
	}
	var out []i18n.Msg
	for _, f := range rep.Files {
		switch {
		case f.Conflict:
			out = append(out, tr.M("%s changed during the computation: start again", f.Spec.Path))
		case f.Blocking:
			why := f.After.Error
			if why == "" {
				why = f.After.BootError
			}
			out = append(out, tr.M("%s would be rejected: %s", f.Spec.Path, why))
		}
	}
	return out
}

// Judge returns the dry-run validation of content d (as if only it were published).
func (s *Service) Judge(ctx context.Context, d *Draft) (*Judgment, error) {
	k, ok := s.Kind(d.Kind)
	if !ok {
		return nil, tr.Errorf("unknown kind: %s", d.Kind)
	}
	if !s.Enabled() {
		return nil, overlay.ErrDisabled
	}
	env := s.env(ctx)
	drafts, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	j := &Judgment{Errors: s.checkForm(env, k, d.Form, d, drafts)}
	for _, e := range j.Errors {
		j.Problems = append(j.Problems, e.Msg)
	}
	if len(j.Errors) == 0 {
		// d as it is in the database, or proposed (JudgeForm); the others: as they are
		// published.
		found := false
		for i, o := range drafts {
			if o.ID == d.ID {
				drafts[i], found = d, true
			}
		}
		if !found {
			drafts = append(drafts, d)
		}
		changes, err := s.changes(env, drafts, s.withRequired(env, drafts, d))
		if err != nil {
			j.Problems = append(j.Problems, errMsg(err))
		} else if len(changes) > 0 {
			if j.Report, err = s.cfg.Overlay.Validate(ctx, changes); err != nil {
				return nil, err
			}
			j.Problems = append(j.Problems, reportProblems(j.Report)...)
		}
	}
	if j.Files, err = s.slotStates(env, k, d, d.Form); err != nil {
		return nil, err
	}
	// Batch AT5: the files together (the sprite sheet, the frame layout and the animations of a
	// unit).
	if len(j.Errors) == 0 {
		j.FileProblems = s.filesProblems(env, k, d)
		j.Problems = append(j.Problems, j.FileProblems...)
	}
	missing := 0
	for _, f := range j.Files {
		switch f.State {
		case FileConflict:
			j.Problems = append(j.Problems, f.Problem)
		case FileMissing:
			missing++
		}
	}
	switch {
	case len(j.Problems) > 0:
		j.Status, j.Text = VerdictRefused, joinMsgs(j.Problems)
	case missing > 0:
		var names []i18n.Msg
		for _, f := range j.Files {
			if f.State == FileMissing {
				names = append(names, f.Slot.Label)
			}
		}
		j.Status, j.Text = VerdictIncomplete, tr.M("file(s) to provide: %s", listMsgs(names))
	default:
		j.Status, j.Text = VerdictReady, tr.N("ready to publish")
		if !d.Pending() {
			j.Text = tr.N("published, nothing pending")
		} else if warned := warnedSlots(j.Files); len(warned) > 0 {
			j.Text = tr.M("ready to publish, with a warning: %s", listMsgs(warned)) // batch UN3
		}
	}
	return j, nil
}

// warnedSlots returns the files that carry a warning (SlotState.Warn).
func warnedSlots(files []SlotState) []i18n.Msg {
	var out []i18n.Msg
	for _, f := range files {
		if f.Warn {
			out = append(out, f.Slot.Label)
		}
	}
	return out
}

// withRequired returns content d and the workshop contents it requires (Requirer: the area of a
// dungeon, the dungeon of a mission, batch AT7b), step by step, if they are awaiting
// publication: the dry-run validation publishes them with it, as "Publish" will.
func (s *Service) withRequired(env *Env, drafts []*Draft, d *Draft) map[int64]bool {
	pending := map[int64]bool{d.ID: true}
	queue := []*Draft{d}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		k, ok := s.Kind(cur.Kind)
		if !ok {
			continue
		}
		rq, ok := k.(Requirer)
		if !ok {
			continue
		}
		for _, ref := range rq.Requires(env, cur.Form) {
			for _, o := range drafts {
				if o.Kind == ref.Kind && o.Ident == ref.Ident && !pending[o.ID] && o.Pending() {
					pending[o.ID] = true
					queue = append(queue, o)
				}
			}
		}
	}
	return pending
}

// JudgeForm returns the dry-run validation of form in, without saving anything (MCP server,
// batch AT4b): that of content id modified (its files kept), or of a new content of kind kind
// (id 0: no file yet, the validation names the missing ones).
func (s *Service) JudgeForm(ctx context.Context, id int64, kind string, in Form) (*Judgment, error) {
	d := &Draft{ID: -1, Kind: kind}
	if id != 0 {
		cur, err := s.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		d = cur
	}
	k, ok := s.Kind(d.Kind)
	if !ok {
		return nil, ErrNotFound
	}
	prev := d.Form
	if id == 0 {
		prev = nil
	}
	d.Form = normalize(k, in)
	if fp, ok := k.(FormPreparer); ok {
		fp.PrepareForm(s.env(ctx), d.Form, prev)
	}
	d.Ident = d.Form.Get("id")
	return s.Judge(ctx, d)
}

// ---- publication ----

// PlanFile is a file of the publication.
type PlanFile struct {
	Draft *Draft
	SlotState
}

// TableDownload is a client table whose version changes, and what each player will download
// again.
type TableDownload struct {
	ID             string
	Before, After  int32
	Bytes          int64
	RowsAdded      int
	NewlyPublished bool
	// Place: a place table (extension X20: F_DUNGEON_MST, F_MISSION_MST, F_LAND_MST), heavy,
	// which each phone keeps for each version; not F_RECIPE_MST (X20, batch AT4b), which is
	// light.
	Place bool
	// Raid: a raid table (extension X21, batch AT8b: F_RAID_*), which each phone keeps for each
	// version.
	Raid bool
	// Reverted: the table is no longer published (lots AA4 and AA5: the last row of a workshop
	// file withdrawn, an alternate artwork deleted): the version goes from Before (the published
	// one) back to After (the client's own). A phone keeps every version it has had (proof of
	// 2026-11-21), so one that had the game's table downloads nothing (seen on the emulator,
	// 2026-12-19); Bytes is for a phone that never had it.
	Reverted bool
}

// Plan is the preview of a publication.
type Plan struct {
	Contents []*Draft
	Files    []PlanFile
	Changes  []overlay.Change
	Report   *overlay.Report
	Tables   []TableDownload
	Problems []i18n.Msg
	// Kept: the places that server/client_places.json carries without a workshop content providing
	// them (a file imported by hand), kept as they are (batch AT7b); nil: none.
	Kept *KeptPlaces
	// Players: what the publication does to the players (lots AA4 and AA5: an alternate artwork
	// deleted, taken from its holders), applied in its transaction.
	Players []PlayerNote
	// Key: the hash of the plan (contents, revisions, files, changes): the publication rejects
	// a plan that has changed since its preview.
	Key string
}

// Blocked reports whether the publication would be rejected.
func (p *Plan) Blocked() bool { return len(p.Problems) > 0 }

// PlayerNote is a change of the players that a publication makes (PlayerChange), with what it
// reaches when previewed.
type PlayerNote struct {
	Draft  *Draft
	Label  i18n.Msg // the content ("Unit 910011")
	Change PlayerChange
	// Holders: the players who hold the artwork; Buyers, Points: those who bought it through its
	// offer, and the Merit points the refund gives back (before the 999,999 cap; 0 without one).
	Holders, Buyers int
	Points          int64
}

// Text returns what the note does, in a sentence.
func (n PlayerNote) Text() i18n.Msg {
	what := tr.M("%s: its alternate artwork is deleted: %d player(s) lose it", n.Label, n.Holders)
	switch {
	case n.Change.Refund && n.Buyers > 0:
		what = tr.M("%s; %d buyer(s) get back %d Merit point(s) in all", what, n.Buyers, n.Points)
	case n.Change.Refund:
		what = tr.M("%s; no purchase to refund", what)
	default:
		what = tr.M("%s; no refund", what)
	}
	if g := n.Change.giftLabel(); !g.IsZero() {
		what = tr.M("%s; each holder receives a gift: %s ×%d", what, g, n.Change.GiftCount)
	}
	return tr.M("%s.", what)
}

// playerNotes returns the player changes of the contents of the plan.
func (s *Service) playerNotes(ctx context.Context, env *Env, contents []*Draft) ([]PlayerNote, error) {
	var out []PlayerNote
	for _, d := range contents {
		k, ok := s.Kind(d.Kind)
		if !ok || d.Published == nil {
			continue
		}
		pk, ok := k.(PlayerChanger)
		if !ok {
			continue
		}
		pc := pk.PlayerChange(env, d.Form, d.Published)
		if pc == nil {
			continue
		}
		holders, bought, err := gme.AltArtHolders(ctx, s.cfg.DB, pc.Unit, pc.Offer)
		if err != nil {
			return nil, err
		}
		n := PlayerNote{Draft: d, Label: tr.M("%s %s", k.Info().Label, d.Ident), Change: *pc, Holders: len(holders), Buyers: len(bought)}
		for _, c := range bought {
			if pc.Refund {
				n.Points += c * pc.Price
			}
		}
		out = append(out, n)
	}
	return out, nil
}

// TablesBytes returns what each player will download again in total (order of magnitude).
func (p *Plan) TablesBytes() int64 {
	var n int64
	for _, t := range p.Tables {
		n += t.Bytes
	}
	return n
}

// PlacesWarning returns the preview's warning when the publication changes F_DUNGEON_MST or
// F_MISSION_MST (batch AT6); "" otherwise. The proof on the emulator (2026-11-21): each version
// of these tables, about 4 MB, is downloaded and kept by each phone, without ever being
// deleted.
func (p *Plan) PlacesWarning() i18n.Msg {
	var n int64
	places := false
	for _, t := range p.Tables {
		if t.Place {
			places = true
			n += t.Bytes
		}
	}
	if !places {
		return i18n.Msg{}
	}
	return tr.M("This publication changes the dungeon or mission tables of the client: about %s MB that each phone downloads and keeps, without ever deleting the previous versions. Publish the dungeons and the missions in batches, rarely.",
		megabytes(n))
}

// RaidsWarning returns the preview's warning when the publication changes client raid tables
// (batch AT8b); "" otherwise. The proof on the emulator (2026-11-22): each version is downloaded
// and kept by each phone (about 0.9 MB per publication of quests).
func (p *Plan) RaidsWarning() i18n.Msg {
	var n int64
	raids := false
	for _, t := range p.Tables {
		if t.Raid {
			raids = true
			n += t.Bytes
		}
	}
	if !raids {
		return i18n.Msg{}
	}
	return tr.M("This publication changes the raid tables of the client: about %s MB that each phone downloads and keeps, without ever deleting the previous versions. Publish the quests, the bosses and the raid maps in batches, rarely.",
		megabytes(n))
}

// megabytes returns n bytes in megabytes with one decimal, the decimal separator of the
// reader's language ("1.2", "1,2").
func megabytes(n int64) i18n.Msg {
	whole, frac, _ := strings.Cut(strconv.FormatFloat(float64(n)/1e6, 'f', 1, 64), ".")
	return tr.M("%s.%s##decimal", whole, frac)
}

// ToWrite returns the files that the publication will write.
func (p *Plan) ToWrite() []PlanFile {
	var out []PlanFile
	for _, f := range p.Files {
		if f.State == FileToWrite {
			out = append(out, f)
		}
	}
	return out
}

// Plan returns what "Publish" would do now.
func (s *Service) Plan(ctx context.Context) (*Plan, error) {
	if !s.Enabled() {
		return nil, overlay.ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.plan(ctx, nil)
}

// plan previews the publication of the contents ids and of what they need (chosen); nil: all.
func (s *Service) plan(ctx context.Context, ids []int64) (*Plan, error) {
	env := s.env(ctx)
	drafts, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	p := &Plan{}
	pending := map[int64]bool{}
	chosen := s.chosen(env, drafts, ids)
	h := sha256.New()
	writes := map[string]string{} // target path -> hash of the file to write
	for _, d := range drafts {
		if !chosen[d.ID] {
			continue
		}
		k, ok := s.Kind(d.Kind)
		if !ok {
			p.Problems = append(p.Problems, tr.M("unknown kind: %s", d.Kind))
			continue
		}
		pending[d.ID] = true
		p.Contents = append(p.Contents, d)
		fmt.Fprintf(h, "d%d:%d:%s\n", d.ID, d.Revision, d.Form.encode())
		label := tr.M("%s %s", k.Info().Label, d.Ident)
		for _, e := range s.checkForm(env, k, d.Form, d, drafts) {
			p.Problems = append(p.Problems, tr.M("%s: %s", label, e.Msg))
		}
		states, err := s.slotStates(env, k, d, d.Form)
		if err != nil {
			return nil, err
		}
		for _, why := range s.filesProblems(env, k, d) {
			p.Problems = append(p.Problems, tr.M("%s: %s", label, why))
		}
		for _, st := range states {
			p.Files = append(p.Files, PlanFile{Draft: d, SlotState: st})
			if !st.Ready() {
				p.Problems = append(p.Problems, tr.M("%s: %s", label, st.Problem))
			}
			if st.State == FileToWrite {
				if sha, dup := writes[st.Slot.Path]; dup && sha != st.File.SHA {
					p.Problems = append(p.Problems, tr.M("%s: content/%s also receives another file from another content: give it another name", label, st.Slot.Path))
				}
				writes[st.Slot.Path] = st.File.SHA
			}
			if st.File != nil {
				fmt.Fprintf(h, "f%d:%s:%s:%s\n", d.ID, st.Slot.Name, st.Slot.Path, st.File.SHA)
			}
		}
	}
	if len(p.Contents) == 0 {
		p.Key = hex.EncodeToString(h.Sum(nil))
		return p, nil
	}
	if p.Changes, p.Kept, err = s.changesKept(env, drafts, pending); err != nil {
		p.Problems = append(p.Problems, errMsg(err))
	}
	if p.Players, err = s.playerNotes(ctx, env, p.Contents); err != nil {
		return nil, err
	}
	for _, n := range p.Players {
		fmt.Fprintf(h, "p%d:%d:%t:%s:%d\n", n.Change.Unit, n.Change.Offer, n.Change.Refund, n.Change.GiftType, n.Change.GiftCount)
	}
	for _, c := range p.Changes {
		fmt.Fprintf(h, "c%s:%v:%s:%s\n", c.Path, c.Delete, c.BaseSHA, overlay.SHA(c.Content))
	}
	if len(p.Changes) > 0 {
		if p.Report, err = s.cfg.Overlay.Validate(ctx, slices.Clone(p.Changes)); err != nil {
			return nil, err
		}
		p.Problems = append(p.Problems, reportProblems(p.Report)...)
		p.Tables = s.tableDownloads(p.Changes)
	}
	p.Key = hex.EncodeToString(h.Sum(nil))
	return p, nil
}

// tableDownloads returns the client tables whose version changes if
// server/client_units_workshop.json changes (extension X17) or if server/client_places.json
// changes (extension X20), and their weight.
func (s *Service) tableDownloads(changes []overlay.Change) []TableDownload {
	out := s.unitTableDownloads(changes)
	for _, c := range changes {
		switch c.Path {
		case overlay.PathClientPlaces, "server/mst/dungeon_mst.json", "server/mst/mission_mst.json", "server/mst/area_mst.json",
			"server/mst/recipe_mst.json":
		default:
			continue
		}
		// The published rows are those of the server tables: a row changed in dungeon_mst,
		// mission_mst or recipe_mst also changes the version (even without touching the
		// file).
		before, after, afterErr := s.cfg.Overlay.ClientPlacesTables(changes)
		if afterErr != "" {
			return out // the overlay report says so
		}
		for _, d := range downloads(before, after, true) {
			// F_RECIPE_MST (batch AT4b, about 0.2 MB) does not trigger the places warning.
			d.Place = d.ID != "F_RECIPE_MST"
			out = append(out, d)
		}
		break
	}
	// Batch AT8b: the raid tables of server/client_raids.json (X21), whose rows come from the
	// server's raid tables.
	for _, c := range changes {
		if c.Path != overlay.PathClientRaids && !strings.HasPrefix(c.Path, "server/mst/raid_") {
			continue
		}
		before, after, afterErr := s.cfg.Overlay.ClientRaidsTables(changes)
		if afterErr != "" {
			return out
		}
		for _, d := range downloads(before, after, false) {
			d.Raid = true
			out = append(out, d)
		}
		break
	}
	return out
}

// downloads returns the tables of after whose version is not that of before, then those of before
// that after no longer publishes (back to the client's own table).
func downloads(before, after []forge.ClientTableInfo, place bool) []TableDownload {
	old := map[string]forge.ClientTableInfo{}
	for _, t := range before {
		old[t.ID] = t
	}
	kept := map[string]bool{}
	var out []TableDownload
	for _, t := range after {
		kept[t.ID] = true
		o, had := old[t.ID]
		if had && o.Version == t.Version {
			continue
		}
		d := TableDownload{ID: t.ID, Before: t.Base, After: t.Version, Bytes: forge.ClientTableBytes(t), RowsAdded: t.Added,
			NewlyPublished: !had, Place: place}
		if had {
			d.Before = o.Version
		}
		out = append(out, d)
	}
	for _, t := range before {
		if !kept[t.ID] && t.Version != t.Base {
			// For a phone that never had the game's table: about the size of the published one.
			out = append(out, TableDownload{ID: t.ID, Before: t.Version, After: t.Base, Bytes: forge.ClientTableBytes(t),
				Place: place, Reverted: true})
		}
	}
	return out
}

// unitTableDownloads returns the tables of X9 and X17.
func (s *Service) unitTableDownloads(changes []overlay.Change) []TableDownload {
	var next *overlay.Change
	for i := range changes {
		if changes[i].Path == overlay.PathClientUnitsWorkshop {
			next = &changes[i]
		}
	}
	if next == nil {
		return nil
	}
	// The two verdicts come from the memory of the overlay's dry-run verdict, which has just
	// validated these two states in the preview (batch AT4b: they were validated again here).
	ov := s.cfg.Overlay
	main, hasMain, _ := ov.ReadFile(overlay.PathClientUnits)
	cur, hasCur, _ := ov.ReadFile(overlay.PathClientUnitsWorkshop)
	before := ov.ClientUnitsVerdict(main, hasMain, cur, hasCur)
	// Neither file after the change (the workshop file deleted, lots AA4 and AA5): no table
	// published any more, the client's own come back.
	var after forge.ClientUnitsVerdict
	if hasMain || !next.Delete {
		if after = ov.ClientUnitsVerdict(main, hasMain, next.Content, !next.Delete); after.Error != "" {
			return nil // the overlay report says so
		}
	}
	var old []forge.ClientTableInfo
	if before.Error == "" {
		old = before.Tables
	}
	return downloads(old, after.Tables, false)
}

// PlanChangedError reports that the plan has changed since its preview (a draft, a file, the
// overlay): nothing is published; the preview is redone.
type PlanChangedError struct{ Plan *Plan }

func (e *PlanChangedError) Error() string { return e.Unwrap().Error() }

// Unwrap returns the message, for the reader's language (i18n.Localize).
func (e *PlanChangedError) Unwrap() error {
	return tr.Errorf("what goes out has changed since the preview: read the new preview again before publishing")
}

// RefusedError reports that the publication is rejected (the plan says why).
type RefusedError struct{ Plan *Plan }

func (e *RefusedError) Error() string { return e.Unwrap().Error() }

// Unwrap returns the message, for the reader's language (i18n.Localize).
func (e *RefusedError) Unwrap() error {
	return tr.Errorf("publication rejected: %s", joinMsgs(e.Plan.Problems))
}

// ErrNothing reports that nothing is awaiting publication.
var ErrNothing = tr.Errorf("no content is awaiting publication")

// Publication is a completed publication.
type Publication struct {
	ID         int64
	CreatedAt  int64
	ActorID    int64
	ActorLogin string
	// Summary: stored with i18n.Encode (rows written before the English admin: plain French);
	// shown with i18n.Decode.
	Summary  string
	Contents []PubContent
	Files    []PubFile
	Versions []PubVersion
}

// PubContent, PubFile, PubVersion are what a publication keeps.
type PubContent struct {
	Kind     string `json:"kind"`
	Ident    string `json:"id"`
	Draft    int64  `json:"draft"`
	Revision int64  `json:"revision"`
	Name     string `json:"name"`
}

type PubFile struct {
	Path    string `json:"path"`
	SHA     string `json:"sha256"`
	Size    int64  `json:"size"`
	Written bool   `json:"written"`
}

type PubVersion struct {
	Path    string `json:"file"`
	SHA     string `json:"sha256"`
	Version int64  `json:"version"`
}

// Publish publishes everything that is waiting, if the plan is still the one of the preview (key).
func (s *Service) Publish(ctx context.Context, actor Actor, key string) (*Publication, error) {
	if !s.Enabled() {
		return nil, overlay.ErrDisabled
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.publish(ctx, actor, nil, key)
}

func (s *Service) publish(ctx context.Context, actor Actor, ids []int64, key string) (*Publication, error) {
	p, err := s.plan(ctx, ids)
	if err != nil {
		return nil, err
	}
	if len(p.Contents) == 0 {
		return nil, ErrNothing
	}
	if p.Key != key {
		return nil, &PlanChangedError{Plan: p}
	}
	if p.Blocked() {
		_, _ = audit.Write(ctx, s.cfg.DB, entry(actor, audit.Entry{Action: "workshop.publish", TargetKind: "workshop",
			Result: audit.ResultRefused, Summary: i18n.Encode(tr.N("publication rejected")), Error: storedText(joinMsgs(p.Problems), 1000)}))
		return nil, &RefusedError{Plan: p}
	}

	// 1. The files, once each; a failure removes those already written.
	var written []string
	undoFiles := func() {
		for _, rel := range written {
			if err := storage.Remove(s.publishedPath(rel)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				s.log.Error("atelier: published file not removed after a failure", "file", rel, "error", err)
			}
		}
	}
	var pubFiles []PubFile
	for _, f := range p.Files {
		if f.File == nil {
			continue
		}
		rel, _ := cleanRel(f.Slot.Path)
		pf := PubFile{Path: "content/" + rel, SHA: f.File.SHA, Size: f.File.Size}
		if f.State == FileToWrite {
			data, err := storage.ReadFile(s.storedUpload(f.File.SHA))
			if err == nil && shaHex(data) != f.File.SHA {
				err = tr.Errorf("the uploaded file no longer has its digest")
			}
			if err == nil {
				err = storage.WriteFileAtomic(s.publishedPath(rel), data, 0o644)
			}
			if err != nil {
				undoFiles()
				return nil, tr.Errorf("writing content/%s: %v", rel, err)
			}
			written = append(written, rel)
			pf.Written = true
		}
		pubFiles = append(pubFiles, pf)
	}

	// 2. The overlay (versions and audit of each file); what it had before is kept to restore
	// it if the recording fails.
	type previous struct {
		data    []byte
		present bool
	}
	before := map[string]previous{}
	for _, c := range p.Changes {
		b, present, err := s.cfg.Overlay.ReadFile(c.Path)
		if err != nil {
			undoFiles()
			return nil, err
		}
		before[c.Path] = previous{b, present}
	}
	summary := i18n.Encode(tr.M("workshop: publication of %d content(s)", len(p.Contents)))
	var results []overlay.WriteResult
	if len(p.Changes) > 0 {
		if results, _, err = s.cfg.Overlay.Write(ctx, actor, overlay.OriginWorkshop, summary, slices.Clone(p.Changes)); err != nil {
			undoFiles()
			return nil, err
		}
	}
	undoOverlay := func() {
		var back []overlay.Change
		for _, r := range results {
			prev := before[r.Path]
			if prev.present {
				back = append(back, overlay.Change{Path: r.Path, Content: prev.data, AnyBase: true})
			} else {
				back = append(back, overlay.Change{Path: r.Path, Delete: true, AnyBase: true})
			}
		}
		if len(back) == 0 {
			return
		}
		if _, _, err := s.cfg.Overlay.Write(ctx, actor, overlay.OriginRollback, i18n.Encode(tr.N("workshop: publication cancelled")), back); err != nil {
			s.log.Error("atelier: overlay not restored after a failure", "error", err)
		}
	}

	// 3. Drafts published, publication recorded, audit: one transaction.
	pub := &Publication{CreatedAt: s.now().Unix(), ActorID: actor.ID, ActorLogin: actor.Login, Summary: summary, Files: pubFiles}
	for _, d := range p.Contents {
		pub.Contents = append(pub.Contents, PubContent{Kind: d.Kind, Ident: d.Ident, Draft: d.ID, Revision: d.Revision, Name: d.Name()})
	}
	for _, r := range results {
		pub.Versions = append(pub.Versions, PubVersion{Path: r.Path, SHA: r.SHA, Version: r.Version})
	}
	contents, _ := json.Marshal(pub.Contents)
	files, _ := json.Marshal(pub.Files)
	versions, _ := json.Marshal(pub.Versions)
	if pub.Files == nil {
		files = []byte("[]")
	}
	if pub.Versions == nil {
		versions = []byte("[]")
	}
	var gifted []string
	err = db.RunInTx(ctx, s.cfg.DB, func(tx *db.Tx) error {
		gifted = nil
		res, err := tx.Exec(ctx, "INSERT INTO admin_workshop_publications(created_at, actor_id, actor_login, summary, contents, files, versions)"+
			" VALUES($1, $2, $3, $4, $5, $6, $7);", pub.CreatedAt, pub.ActorID, pub.ActorLogin, pub.Summary, string(contents),
			string(files), string(versions))
		if err != nil {
			return err
		}
		pub.ID = res.InsertID()
		for _, d := range p.Contents {
			res, err := tx.Exec(ctx, "UPDATE admin_workshop_drafts SET published_form = $1, published_at = $2, publication_id = $3,"+
				" verdict = $4, verdict_text = $5 WHERE id = $6 AND revision = $7;", d.Form.encode(), pub.CreatedAt, pub.ID,
				VerdictReady, i18n.Encode(tr.N("published, nothing pending")), d.ID, d.Revision)
			if err != nil {
				return err
			}
			if res.AffectedRows() != 1 {
				return &ConflictError{Revision: d.Revision}
			}
			if _, err := tx.Exec(ctx, "UPDATE admin_workshop_files SET published_at = $1 WHERE draft_id = $2 AND published_at = 0;",
				pub.CreatedAt, d.ID); err != nil {
				return err
			}
		}
		after := map[string]any{"contents": pub.Contents, "files": pub.Files, "versions": pub.Versions}
		// Lots AA4 and AA5: the alternate artworks deleted, taken from their holders.
		var players []map[string]any
		for _, n := range p.Players {
			pc := n.Change
			w := gme.AltArtWithdrawal{Unit: pc.Unit, Offer: pc.Offer, Price: pc.Price, Refund: pc.Refund, GiftType: pc.giftCode(),
				GiftCount: int32(pc.GiftCount), GiftText: "Compensation: the alternate artwork of " + n.Draft.Name() + " is withdrawn"}
			done, err := gme.WithdrawAltArt(ctx, tx, w)
			if err != nil {
				return tr.Errorf("deleting the alternate artwork of unit %d: %v", pc.Unit, err)
			}
			gifted = append(gifted, done.Gifted...)
			players = append(players, map[string]any{"unit": pc.Unit, "offer": pc.Offer, "holders": done.Holders, "units_reset": done.Units,
				"refunded": done.Refunded, "points": done.Points, "gift": pc.GiftType, "gift_count": pc.GiftCount, "gifted": len(done.Gifted)})
		}
		if players != nil {
			after["players"] = players
		}
		_, err = audit.Write(ctx, tx, entry(actor, audit.Entry{Action: "workshop.publish", TargetKind: "workshop",
			TargetID: strconv.FormatInt(pub.ID, 10), Summary: summary, After: after}))
		return err
	})
	if err != nil {
		undoOverlay()
		undoFiles()
		return nil, tr.Errorf("recording the publication: %v", err)
	}
	s.log.Info("atelier: publication", "publication", pub.ID, "contents", len(pub.Contents), "files written", len(written),
		"overlay files", len(results), "account", actor.Login)
	for _, n := range p.Players {
		s.log.Info("atelier: alternate artwork deleted", "unit", n.Change.Unit, "holders", n.Holders, "refund", n.Change.Refund, "gift", n.Change.GiftType)
	}
	// Go extension (push notifications, BF_PUSH): a holder who receives a gift is notified, after
	// the commit, like a gift from the admin.
	for _, id := range gifted {
		push.NotifyGift(id, "Compensation for a withdrawn alternate artwork")
	}
	return pub, nil
}

// Publications returns the latest publications (the most recent first).
func (s *Service) Publications(ctx context.Context, limit int) (out []Publication, err error) {
	res, err := s.cfg.DB.Exec(ctx, "SELECT id, created_at, actor_id, actor_login, summary, contents, files, versions"+
		" FROM admin_workshop_publications ORDER BY id DESC LIMIT $1;", limit)
	if err != nil {
		return nil, err
	}
	defer db.Recover(&err)
	for _, r := range res.Rows() {
		p := Publication{ID: r.Int64("id"), CreatedAt: r.Int64("created_at"), ActorID: r.Int64("actor_id"),
			ActorLogin: r.String("actor_login"), Summary: r.String("summary")}
		_ = json.Unmarshal([]byte(r.String("contents")), &p.Contents)
		_ = json.Unmarshal([]byte(r.String("files")), &p.Files)
		_ = json.Unmarshal([]byte(r.String("versions")), &p.Versions)
		out = append(out, p)
	}
	return out, nil
}

// Counts returns the number of contents per state, all kinds (dashboard, list).
func Counts(drafts []*Draft) map[string]int {
	out := map[string]int{}
	for _, d := range drafts {
		out[d.State()]++
	}
	return out
}
