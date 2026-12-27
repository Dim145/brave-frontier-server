package overlay

// Dry-run validation on the complete proposed state: the modified files, the other files of
// the overlay as they are, and the image data. Each file is validated by the validator of its
// loader (same verdict as the loader, backed by tests).
//
// The dependencies between files read at startup are computed on the proposed state, as the
// next startup would see them: gacha.json against gacha_mst and gacha_effect_mst;
// summon_rotation.json against gacha.json and gacha_category_mst; event_rotation.json and
// event_exchange.json together. The other references (units, items, missions, tokens…) are
// those in service: a hot-reloaded file is validated against them, as by the server.

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/forge"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/summon"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// Change is a proposed file.
type Change struct {
	Path string
	// Content is the proposed content; Delete deletes the file.
	Content []byte
	Delete  bool
	// BaseSHA is the hash of the file the change was prepared on ("": absent); a file that
	// has changed since is a conflict. AnyBase: do not check.
	BaseSHA string
	AnyBase bool
}

// env is the proposed state of the overlay.
type env struct {
	s       *Service
	changes map[string]Change
	reads   map[string]fileRead
	memo    map[string]any

	// shared holds the reads shared by the envs of one List computation (listcache.go);
	// sharedReads counts the files read there. nil: each env reads for itself.
	shared      map[string]fileRead
	sharedReads *int64
	// sharedMemo holds the verdicts drawn from several files, shared by the same envs.
	sharedMemo map[string]any
	// all: the verdict read the overlay outside read (client_units.json, client_texts.json):
	// it depends on all its files. until: when non-zero, it comes from a 30 s memory that
	// could date from another state (listcache.go).
	all   bool
	until time.Time
}

// boundedBy brings until back to t if it is later (or zero).
func (e *env) boundedBy(t time.Time) {
	if e.until.IsZero() || t.Before(e.until) {
		e.until = t
	}
}

type fileRead struct {
	data    []byte
	present bool
	err     error
}

func (s *Service) newEnv(changes []Change) *env {
	e := &env{s: s, changes: map[string]Change{}, reads: map[string]fileRead{}, memo: map[string]any{}}
	for _, c := range changes {
		e.changes[c.Path] = c
	}
	return e
}

// read returns the content of p in the proposed state.
func (e *env) read(p string) ([]byte, bool, error) {
	if c, ok := e.changes[p]; ok {
		if c.Delete {
			return nil, false, nil
		}
		return c.Content, true, nil
	}
	if r, ok := e.reads[p]; ok {
		return r.data, r.present, r.err
	}
	if r, ok := e.shared[p]; ok {
		e.reads[p] = r
		return r.data, r.present, r.err
	}
	b, present, err := e.s.readFile(p)
	e.reads[p] = fileRead{b, present, err}
	if e.shared != nil {
		e.shared[p] = e.reads[p]
		if present && e.sharedReads != nil {
			*e.sharedReads++
		}
	}
	return b, present, err
}

// readOpt returns the content of p, nil if it is absent or unreadable.
func (e *env) readOpt(p string) []byte {
	b, present, err := e.read(p)
	if err != nil || !present {
		return nil
	}
	return b
}

func memo[T any](e *env, key string, f func() T) T {
	if v, ok := e.memo[key]; ok {
		return v.(T)
	}
	v := f()
	e.memo[key] = v
	return v
}

// verdict is what the server would do with p in the proposed state.
func (e *env) verdict(spec Spec) Verdict {
	data, present, err := e.read(spec.Path)
	if err != nil {
		return refused("The file could not be read: " + err.Error())
	}
	if !present {
		return Verdict{Status: VerdictAbsent}
	}
	if spec.Unread != "" {
		return Verdict{Status: VerdictUnread, Error: upperFirst(spec.Unread) + "; nothing was applied."}
	}
	switch spec.Kind.ID {
	case KindRules:
		p := forge.ValidateRules(data)
		if p.Snapshot == nil {
			return refused(p.Error)
		}
		var rej []Rejection
		for _, r := range p.RuleErrors {
			rej = append(rej, Rejection{ID: r.Rule, Reason: r.Message})
		}
		ns, nu, nw := len(p.Snapshot.Squads), len(p.Snapshot.Unlocks), len(p.Snapshot.Schedules)
		return withRejected(list(pluralMsg(ns, tr.M("%d squad rule", ns), tr.M("%d squad rules", ns)),
			pluralMsg(nu, tr.M("%d unlock", nu), tr.M("%d unlocks", nu)),
			pluralMsg(nw, tr.M("%d window", nw), tr.M("%d windows", nw))), rej)
	case KindTuning:
		if _, why := forge.ValidateTuning(data); why != "" {
			return refused(why)
		}
		return accepted(tr.N("settings taken"))
	case KindCapture:
		c, why := forge.ValidateCapture(data)
		if why != "" {
			return refused(why)
		}
		n := 0
		for _, m := range c.Missions {
			n += len(m)
		}
		nu := len(c.Units)
		return accepted(list(pluralMsg(nu, tr.M("%d unit rule", nu), tr.M("%d unit rules", nu)),
			pluralMsg(n, tr.M("%d mission rule", n), tr.M("%d mission rules", n))))
	case KindStarter:
		p := forge.ValidateStarter(data, nil, nil)
		if p.Pack == nil {
			return refused(p.Error)
		}
		ni, nu := len(p.Pack.Items), len(p.Pack.Units)
		return accepted(tr.M("%d gems, %d zel, %d karma, %s, %s", p.Pack.Gems, p.Pack.Zel, p.Pack.Karma,
			pluralMsg(ni, tr.M("%d item row", ni), tr.M("%d item rows", ni)),
			pluralMsg(nu, tr.M("%d unit", nu), tr.M("%d units", nu))))
	case KindUnitMst:
		return e.unitMstVerdict(data)
	case KindMst:
		return e.mstVerdict(spec.Table, data)
	case KindRecords:
		return e.recordsVerdict(spec, data)
	case KindWhole:
		return e.wholeVerdict(spec, data)
	case KindMission:
		// Batch AT6: against the mission_mst of the next startup when the proposed state
		// carries server/mst/mission_mst.json (client_places.go).
		return e.missionVerdict(spec, data)
	case KindNews:
		v := gmeboot.ValidateNewsPosts(data)
		if v.Error != "" {
			return refused(v.Error)
		}
		var rej []Rejection
		for _, id := range v.Skipped {
			rej = append(rej, Rejection{ID: strconv.Itoa(int(id)), Reason: "needs an id > 0, a title and valid times"})
		}
		return withRejected(pluralMsg(v.Kept, tr.M("%d post kept", v.Kept), tr.M("%d posts kept", v.Kept)), rej)
	case KindManifest:
		return accepted(tr.N("client table (not checked here)"))
	case KindVortex:
		return e.vortexVerdict(data)
	case KindHunterEvent:
		return e.hunterEventVerdict(data)
	case KindArenaBots:
		return arenaBotsVerdict(data)
	case KindComebackGift:
		return comebackVerdict(data)
	case KindRaids:
		// Batch AT8b: on the raid tables of the next startup when the state carries an
		// override of them.
		return e.raidsVerdict(data)
	case KindClientUnits, KindClientUnitsWorkshop:
		return e.clientUnitsVerdict(spec.Path, data)
	case KindClientTexts, KindClientTextsDict:
		return e.clientTextsVerdict(spec.Path)
	case KindClientScripts:
		return e.clientScriptsVerdict(spec.Path)
	case KindClientPlaces:
		return e.clientPlacesVerdict(data)
	case KindClientRaids:
		return e.clientRaidsVerdict(data)
	case KindGuildRaid:
		return e.guildRaidVerdict(data)
	}
	return Verdict{Status: VerdictUnread}
}

func upperFirst(s string) string {
	if s == "" {
		return s
	}
	return string(bytes.ToUpper([]byte(s[:1]))) + s[1:]
}

// unitMstVerdict covers server/unit_mst.json (cache.loadUnits): if unreadable, it is
// ignored; a row whose id is not in unit_mst is skipped.
func (e *env) unitMstVerdict(data []byte) Verdict {
	rows, err := util.DecodeJSONWrapped[packets.UnitMst](data, mstTables["unit_mst.json"].Wrapper)
	if err != nil {
		return refused("balance: unit override file could not be read, continuing without it: " +
			forge.PlainReadError(err, data))
	}
	known := map[int32]bool{}
	if c := cache.Instance(); c != nil {
		for _, u := range c.UnitMst() {
			known[int32(u.ID)] = true
		}
	}
	var rej []Rejection
	replaced := 0
	for _, u := range rows {
		if !known[int32(u.ID)] {
			rej = append(rej, Rejection{ID: strconv.Itoa(int(u.ID)), Reason: "is not in the unit table; override ignored"})
			continue
		}
		replaced++
	}
	return withRejected(pluralMsg(replaced, tr.M("%d row replaced", replaced), tr.M("%d rows replaced", replaced)), rej)
}

// mstVerdict covers server/mst/<table> (MergedMstText and the typed read of the cache).
func (e *env) mstVerdict(table string, data []byte) Verdict {
	t := mstTables[table]
	base, baseErr := e.s.mstBase(table)
	st, merged := forge.ValidateMstOverlay(table, base, baseErr, data, t.decode)
	if !st.Applied {
		return refused(st.Error)
	}
	switch st.Mode {
	case "groups":
		return accepted(tr.M("%d group(s) replaced, %d added, %d deleted",
			st.GroupsReplaced, st.GroupsAdded, st.GroupsDeleted))
	case "object":
		n := int(st.RowsReplaced)
		return accepted(pluralMsg(n, tr.M("%d key replaced", n), tr.M("%d keys replaced", n)))
	}
	sum := tr.M("%d row(s) replaced, %d added, %d deleted", st.RowsReplaced, st.RowsAdded, st.RowsDeleted)
	if table == forge.ClientTradesTable {
		if note := e.clientTradesNote(merged); !note.IsZero() {
			sum = tr.M("%s; %s", sum, note)
		}
	}
	return accepted(sum)
}

// clientTradesNote (extension X37) says what startup will publish to the client's Merit
// Shop from the merged table: the offers whose id its table lacks, or why nothing will be.
func (e *env) clientTradesNote(merged string) i18n.Msg {
	v := forge.ValidateClientTrades([]byte(merged), e.s.cfg.MstRoot, forge.ClientAssetRoots(), e.s.cfg.Root)
	switch {
	case v.Error != "":
		return tr.M("the client's Merit Shop will not be published: %s The offers its table lacks stay hidden from it.", v.Error)
	case len(v.Offers) > 0:
		return tr.M("%d offer(s) unknown to the client published to its Merit Shop at startup (%s, %d more row(s))",
			len(v.Offers), v.Table.ID, v.Table.Added)
	}
	return i18n.Msg{}
}

func archiveRejections(st archive.ArchiveStatus) []Rejection {
	var rej []Rejection
	for _, r := range st.Rejected {
		rej = append(rej, Rejection{ID: r.ID, Reason: r.Reason})
	}
	return rej
}

// recordsVerdict covers gacha.json, ai.json, event_exchange.json (MergeRecords).
func (e *env) recordsVerdict(spec Spec, data []byte) Verdict {
	rf, why := forge.ParseRecordsOverlay(spec.Archive, data, spec.AllowDelete)
	if why != "" {
		return refused(why)
	}
	hooks := forge.ArchiveHooks()
	switch spec.Archive {
	case "gacha.json":
		base, err := e.s.gachaBase()
		if err != nil {
			return refused("The game's own gacha.json could not be read: " + err.Error())
		}
		gates, effects := e.gachaRefs()
		_, st := archive.ValidateGachaRecords(hooks, rf, base, &gates, &effects)
		return withRejected(recordsSummary(st.RecordsReplaced, st.RecordsAdded, st.RecordsDeleted), archiveRejections(st))
	case "ai.json":
		base, err := e.s.aiBase()
		if err != nil {
			return refused("The game's own ai.json could not be read: " + err.Error())
		}
		_, st := archive.ValidateAiRecords(hooks, rf, base)
		return withRejected(recordsSummary(st.RecordsReplaced, st.RecordsAdded, st.RecordsDeleted), archiveRejections(st))
	case "event_exchange.json":
		return e.eventVerdict(false)
	}
	return Verdict{Status: VerdictUnread}
}

// wholeVerdict covers summon_rotation.json, event_rotation.json, login_campaign.json,
// boss_drops.json (whole file, ReadFileOverlay then the loader).
func (e *env) wholeVerdict(spec Spec, data []byte) Verdict {
	if _, why := forge.ParseFileOverlay(data); why != "" {
		return refused(why)
	}
	why := ""
	switch spec.Archive {
	case "summon_rotation.json":
		why = summon.ValidateRotationOverlay(data, e.rotationLookups())
	case "event_rotation.json":
		return e.eventVerdict(true)
	case "login_campaign.json":
		why = events.ValidateLoginCampaignOverlay(data)
	case "boss_drops.json":
		why = archive.ValidateBossDropsOverlay(forge.ArchiveHooks(), data)
	}
	if why != "" {
		return refused(why)
	}
	return accepted(tr.N("the whole file replaces the image's"))
}

// eventVerdict covers the event rotation or the Bazaar, validated together.
func (e *env) eventVerdict(rotation bool) Verdict {
	v := memo(e, "events", func() events.EventVerdict {
		return events.ValidateEventFiles(events.EventFiles{ArchiveDir: e.s.cfg.ArchiveRoot,
			Rotation: e.readOpt("server/archive/event_rotation.json"),
			Exchange: e.readOpt("server/archive/event_exchange.json")})
	})
	st := v.Exchange
	if rotation {
		st = v.Rotation
	}
	var out Verdict
	switch {
	case !st.Applied:
		out = refused(st.Error)
	case rotation:
		out = accepted(tr.N("the whole file replaces the image's"))
	default:
		var rej []Rejection
		for _, r := range st.Rejected {
			rej = append(rej, Rejection{ID: r.ID, Reason: r.Reason})
		}
		out = withRejected(recordsSummary(int(st.RecordsReplaced), int(st.RecordsAdded), int(st.RecordsDeleted)), rej)
	}
	out.BootError = v.BootError
	return out
}

// mergedRows returns the rows of a table at the next startup (the image merged with the
// override of the proposed state if it is taken), or false if the image cannot be read.
func mergedRows[T any, P util.PacketPtr[T]](e *env, table string) ([]T, bool) {
	t := mstTables[table]
	base, err := e.s.mstBase(table)
	if err != nil {
		return nil, false
	}
	text := base
	if overlay := e.readOpt("server/mst/" + table); overlay != nil {
		if st, merged := forge.ValidateMstOverlay(table, base, nil, overlay, t.decode); st.Applied {
			text = []byte(merged)
		}
	}
	rows, err := util.DecodeJSONWrapped[T, P](text, t.Wrapper)
	return rows, err == nil
}

// gachaRefs returns the gates of gacha_mst and the rarities of gacha_effect_mst at the next
// startup (those in service if the image cannot be read).
func (e *env) gachaRefs() (gates, effects util.SortedSet[int32]) {
	type refs struct{ gates, effects util.SortedSet[int32] }
	r := memo(e, "gachaRefs", func() refs {
		gachas, ok1 := mergedRows[packets.GachaMst](e, "gacha_mst.json")
		fx, ok2 := mergedRows[packets.GachaEffectMst](e, "gacha_effect_mst.json")
		if c := cache.Instance(); (!ok1 || !ok2) && c != nil {
			if !ok1 {
				gachas = c.InitializeResp().Gachas
			}
			if !ok2 {
				fx = c.InitializeResp().GachaEffects
			}
		}
		g, f := archive.GachaRefs(gachas, fx)
		return refs{g, f}
	})
	return r.gates, r.effects
}

// gachaArchive returns the gates archived at the next startup (gacha.json of the image,
// merged with the override of the proposed state).
func (e *env) gachaArchive() map[uint32]bool {
	return memo(e, "gachaArchive", func() map[uint32]bool {
		out := map[uint32]bool{}
		base, err := e.s.gachaBase()
		if err != nil {
			for _, id := range archive.GachaArchiverInstance().IDs() {
				out[id] = true
			}
			return out
		}
		records := base
		if overlay := e.readOpt("server/archive/gacha.json"); overlay != nil {
			if rf, why := forge.ParseRecordsOverlay("gacha.json", overlay, false); why == "" {
				gates, effects := e.gachaRefs()
				records, _ = archive.ValidateGachaRecords(forge.ArchiveHooks(), rf, base, &gates, &effects)
			}
		}
		for _, r := range records {
			out[uint32(r.ID)] = true
		}
		return out
	})
}

// staticTiles returns the tiles of the static rail (gacha_category_mst) at the next startup.
func (e *env) staticTiles() []int32 {
	return memo(e, "staticTiles", func() []int32 {
		cats, ok := mergedRows[packets.GachaCategory](e, "gacha_category_mst.json")
		if !ok {
			if c := cache.Instance(); c != nil {
				cats = c.GachaListRsp().GachaCategories
			}
		}
		out := make([]int32, 0, len(cats))
		for _, c := range cats {
			out = append(out, int32(c.ID))
		}
		return out
	})
}

func (e *env) rotationLookups() summon.RotationLookups {
	return summon.RotationLookups{
		GachaKnown:  func(gate uint32) bool { return e.gachaArchive()[gate] },
		StaticTiles: e.staticTiles,
	}
}

// dependents returns the files whose verdict depends on p (in addition to p).
func dependents(p string) []string {
	switch p {
	case "server/mst/gacha_mst.json", "server/mst/gacha_effect_mst.json":
		return []string{"server/archive/gacha.json", "server/archive/summon_rotation.json"}
	case "server/archive/gacha.json", "server/mst/gacha_category_mst.json":
		return []string{"server/archive/summon_rotation.json"}
	case "server/archive/event_rotation.json":
		return []string{"server/archive/event_exchange.json"}
	case "server/archive/event_exchange.json":
		return []string{"server/archive/event_rotation.json"}
	case PathClientUnits:
		// Extension X17: the two files are validated as one.
		return []string{PathClientUnitsWorkshop}
	case PathClientUnitsWorkshop:
		return []string{PathClientUnits}
	case "server/mst/challenge_mst.json", "server/mst/chlng_mission_mst.json":
		// The event that frontier_hunter.json names must stay in the table, with its quests,
		// and its quests among the missions of its dungeon.
		return []string{PathHunterEvent}
	case PathMissionMst:
		// And (extension X20) the missions that client_places.json publishes to the client.
		return []string{PathHunterEvent, PathClientPlaces}
	case "server/mst/dungeon_mst.json", "server/mst/area_mst.json":
		// The dungeons that client_places.json publishes, and their areas (extension X20);
		// the days of the Vortex dungeons they add (X6, batch AT7b).
		return []string{PathClientPlaces, PathVortex}
	case "server/mst/recipe_mst.json":
		// The recipes that client_places.json publishes (extension X20, batch AT4b).
		return []string{PathClientPlaces}
	case "server/mst/raid_mission_mst.json", "server/mst/raid_mission_boss_mst.json", "server/mst/raid_boss_mst.json",
		"server/mst/raid_boss_parts_mst.json":
		// The quests and bosses that raids.json describes (X8, validated on the proposed state)
		// and that client_raids.json publishes (extension X21, batch AT8b).
		return []string{PathRaids, PathClientRaids}
	case "server/mst/raid_map_mst.json", "server/mst/raid_point_mst.json", "server/mst/raid_boss_route_mst.json",
		"server/mst/raid_mission_clear_cnd_mst.json", "server/mst/raid_mission_point_mst.json", "server/mst/raid_user_route_mst.json":
		return []string{PathClientRaids}
	}
	if IsClientTextsDict(p) {
		// The single file says which of its dictionaries have their own, and the totals count both.
		return []string{PathClientTexts}
	}
	return nil
}

// FileReport is one file of a change preview.
type FileReport struct {
	Spec Spec
	// Changed: in the proposed changes; Delete: deleted; NoChange: content identical to
	// the current one (nothing will be written).
	Changed  bool
	Delete   bool
	NoChange bool
	// OldSHA, NewSHA are the hashes before and after ("": absent).
	OldSHA, NewSHA string
	// Before, After are the verdicts on the current state and on the proposed state.
	Before, After Verdict
	Diff          Diff
	// Effects are the visible effects (rotation weeks that change…).
	Effects []i18n.Msg
	// Blocking: this file prevents the write (rejected, or made rejected by the change).
	Blocking bool
	// Conflict: the file has changed since the preparation (BaseSHA).
	Conflict bool
}

// Report is the preview of an overlay change.
type Report struct {
	Files []FileReport
	// Blocked: a file blocks the write; Conflict: a file has changed since.
	Blocked  bool
	Conflict bool
	// Token: the dry run kept to be scheduled (extension X31, schedule.go); "": it cannot be.
	Token string `json:"-"`
}

// Changed returns the files that will be written (neither identical nor only dependents).
func (r *Report) Changed() []FileReport {
	var out []FileReport
	for _, f := range r.Files {
		if f.Changed && !f.NoChange {
			out = append(out, f)
		}
	}
	return out
}

// Hot reports whether every file the change writes is reloaded live (ApplyHot): the server
// then takes it without a restart, and the preview says so.
func (r *Report) Hot() bool {
	changed := r.Changed()
	for _, f := range changed {
		if f.Spec.Kind.Apply != ApplyHot {
			return false
		}
	}
	return len(changed) > 0
}

// ErrDisabled: the overlay is disabled (BF_BALANCE_ROOT empty).
var ErrDisabled = localized(tr.N("the overlay is disabled (BF_BALANCE_ROOT empty)"))

// Validate returns the preview of the changes: verdict before and after of each touched
// file and of those depending on it, differences, effects, conflicts. A change that can be
// written is also kept two hours as a dry run, for the page that schedules it (Report.Token,
// extension X31, schedule.go).
func (s *Service) Validate(ctx context.Context, changes []Change) (*Report, error) {
	rep, err := s.validate(ctx, changes)
	if err == nil {
		rep.Token = s.rememberDraft(changes, rep)
	}
	return rep, err
}

// validate is Validate without keeping the dry run (Write, Schedule).
func (s *Service) validate(ctx context.Context, changes []Change) (*Report, error) {
	if !s.Enabled() {
		return nil, ErrDisabled
	}
	for i, c := range changes {
		p, err := CleanPath(c.Path)
		if err != nil {
			return nil, pathError(c.Path)
		}
		changes[i].Path = p
	}
	cur := s.newEnv(nil)
	next := s.newEnv(changes)
	var order []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			order = append(order, p)
		}
	}
	for _, c := range changes {
		add(c.Path)
	}
	for _, c := range changes {
		for _, d := range dependents(c.Path) {
			add(d)
		}
		if c.Path == PathMissionMst {
			// Batch AT6: each hand-made battle is validated against the mission_mst of the next
			// startup (client_places.go, missionVerdict).
			paths, err := s.files()
			if err != nil {
				return nil, err
			}
			for _, p := range paths {
				if strings.HasPrefix(p, "server/missions/") {
					add(p)
				}
			}
		}
	}
	rep := &Report{}
	for _, p := range order {
		spec, _ := Lookup(p)
		c, changed := next.changes[p]
		old, oldPresent, err := cur.read(p)
		if err != nil {
			return nil, err
		}
		nw, newPresent, _ := next.read(p)
		if !changed && !oldPresent {
			continue // a missing dependent: nothing to say
		}
		fr := FileReport{Spec: spec, Changed: changed, Delete: changed && c.Delete}
		if oldPresent {
			fr.OldSHA = sha(old)
		}
		if newPresent {
			fr.NewSHA = sha(nw)
		}
		fr.NoChange = changed && oldPresent == newPresent && bytes.Equal(old, nw)
		if changed && !c.AnyBase && c.BaseSHA != fr.OldSHA {
			fr.Conflict = true
			rep.Conflict = true
		}
		fr.Before = cur.verdict(spec)
		fr.After = next.verdict(spec)
		if changed {
			fr.Diff = DiffFiles(spec, old, oldPresent, nw, newPresent)
			fr.Effects = s.effects(spec, cur, next)
		}
		// Blocking: a written file that would be rejected (a deletion never is), or another
		// file that would become rejected, or a startup that would fail.
		switch {
		case changed && !fr.Delete && !fr.NoChange && fr.After.Refused():
			fr.Blocking = true
		case changed && spec.Unread != "" && !fr.Delete:
			fr.Blocking = true
		case !changed && fr.After.Refused() && !fr.Before.Refused():
			fr.Blocking = true
		case fr.After.BootError != "" && fr.Before.BootError == "":
			fr.Blocking = true
		}
		if changed && spec.Kind.ID == KindManifest {
			// The client tables published: never by the admin (batch W15).
			fr.Blocking = true
			fr.After = refused("the administration does not write published client tables (" + p + ")")
		}
		if changed && !fr.Delete && !spec.Writable && spec.Kind.ID != KindManifest {
			fr.Blocking = true
			if fr.After.Error == "" {
				fr.After = refused("the administration does not write " + p)
			}
		}
		if fr.Delete && (IsWorkshopPath(p) || strings.HasPrefix(p, "themes/")) {
			// The files of the workshop and of the themes (published files, uploads) belong
			// to their module: the game serves them, and the version would not keep them.
			fr.Blocking = true
			fr.After = refused("the overlay does not delete the files of the workshop or of the themes (" + p + ")")
		}
		rep.Blocked = rep.Blocked || fr.Blocking
		rep.Files = append(rep.Files, fr)
	}
	return rep, ctx.Err()
}

// VerdictNow returns the verdict of file p as it is (current state of the overlay).
func (s *Service) VerdictNow(p string) Verdict {
	spec, _ := Lookup(p)
	return s.newEnv(nil).verdict(spec)
}
