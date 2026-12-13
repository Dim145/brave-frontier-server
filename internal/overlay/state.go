package overlay

// The state of each overlay file (plan § 4.0.2, "Observe"): present or not, its hash; applied
// (live, or at startup), waiting for the next restart, rejected; modified outside the admin
// (hash different from the last saved version).

import (
	"context"
	"slices"
	"strings"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
)

// States of a file (FileState.State).
const (
	StateApplied  = "applied"   // in force
	StatePartial  = "partial"   // in force, some elements discarded
	StatePending  = "pending"   // read at startup, changed since: at the next restart
	StateReload   = "reloading" // reloaded live, not reloaded yet (a few seconds)
	StateRefused  = "refused"   // rejected: the image (or the last good copy) is served
	StateUnread   = "unread"    // the server does not read this file
	StateAbsent   = "absent"    // no file
	StateReadOnly = "read-only" // outside the admin (published client tables)
)

// FileState is an overlay file and what the server does with it.
type FileState struct {
	Spec    Spec
	Present bool
	SHA     string
	Size    int64
	ModTime time.Time
	// State: StateApplied…; Detail: the sentence that explains it.
	State  string
	Detail i18n.Msg
	// Verdict: that of the validators on the file as it is (at the next startup for a
	// file read at startup).
	Verdict Verdict
	// BootSHA: the hash at startup (files read at startup); Pending: it differs from the
	// current one.
	BootSHA string
	Pending bool
	// External: different from the last version saved by the admin; Last: that version
	// (nil: none).
	External bool
	Last     *Version
}

// StateLabel returns the state.
func (f FileState) StateLabel() i18n.Msg {
	switch f.State {
	case StateApplied:
		return tr.N("applied")
	case StatePartial:
		return tr.N("partly applied")
	case StatePending:
		return tr.N("pending restart")
	case StateReload:
		return tr.N("reload imminent")
	case StateRefused:
		return tr.N("rejected")
	case StateUnread:
		return tr.N("not read by the server")
	case StateAbsent:
		return tr.N("absent")
	case StateReadOnly:
		return tr.N("read only")
	}
	return Raw(f.State)
}

// StatePill returns the badge of the state.
func (f FileState) StatePill() string {
	switch f.State {
	case StateApplied:
		return "ok"
	case StatePartial, StatePending, StateReload:
		return "warn"
	case StateRefused:
		return "err"
	case StateReadOnly:
		return "info"
	}
	return "off"
}

// Summary is the summary of the overlay (dashboard).
type Summary struct {
	Enabled        bool
	Files          int
	Pending        []string // files pending restart
	Refused        []string
	External       []string
	RestartEnabled bool
}

// State returns the state of the file p.
func (s *Service) State(ctx context.Context, p string) (FileState, error) {
	latest, err := s.LatestVersions(ctx)
	if err != nil {
		return FileState{}, err
	}
	return s.state(p, latest), nil
}

// List returns the state of each present file, plus the absent fixed files of the registry.
// A single walk of the overlay; the hash and verdict of a file that has not changed, and the
// files its verdict reads, come from the cache (listcache.go).
func (s *Service) List(ctx context.Context) ([]FileState, error) {
	if !s.Enabled() {
		return nil, nil
	}
	// One computation at a time: a display waiting for another benefits from the filled cache.
	s.list.compute.Lock()
	defer s.list.compute.Unlock()
	ls, err := s.scan()
	if err != nil {
		return nil, err
	}
	latest, err := s.LatestVersions(ctx)
	if err != nil {
		return nil, err
	}
	paths := s.listPaths(ls)
	// Forge: rules.json and starter.json reloaded as a game request would reload them.
	forge.Rules()
	_ = forge.GetStarterPack()
	_ = forge.GetTuning()
	_ = forge.GetCaptureRules()
	facts := s.listFacts(ls, paths)
	out := make([]FileState, 0, len(paths))
	for _, p := range paths {
		out = append(out, s.stateFrom(p, latest, facts[p]))
	}
	slices.SortFunc(out, func(a, b FileState) int { return strings.Compare(a.Spec.Path, b.Spec.Path) })
	return out, nil
}

// Summary returns the summary for the dashboard.
func (s *Service) Summary(ctx context.Context) (Summary, error) {
	sum, _, err := s.SummaryList(ctx)
	return sum, err
}

// SummaryList returns the summary, and the list it is drawn from (List), read only once: the
// dashboard shows both.
func (s *Service) SummaryList(ctx context.Context) (Summary, []FileState, error) {
	sum := Summary{Enabled: s.Enabled(), RestartEnabled: s.RestartEnabled()}
	if !s.Enabled() {
		return sum, nil, nil
	}
	list, err := s.List(ctx)
	if err != nil {
		return sum, nil, err
	}
	for _, f := range list {
		if f.Present {
			sum.Files++
		}
		if f.Pending {
			sum.Pending = append(sum.Pending, f.Spec.Path)
		}
		if f.State == StateRefused {
			sum.Refused = append(sum.Refused, f.Spec.Path)
		}
		if f.External {
			sum.External = append(sum.External, f.Spec.Path)
		}
	}
	return sum, list, nil
}

// state returns the state of p (latest: the last version of each path), p read once.
func (s *Service) state(p string, latest map[string]Version) FileState {
	return s.stateFrom(p, latest, s.factsOf(s.newEnv(nil), p, nil))
}

// stateFrom returns the state of p from what its content gives (ff: read, or from List's cache).
func (s *Service) stateFrom(p string, latest map[string]Version, ff fileFacts) FileState {
	spec, _ := Lookup(p)
	f := FileState{Spec: spec}
	if ff.readErr != nil {
		f.State, f.Detail = StateRefused, tr.M("The file cannot be read: %s", ff.readErr.Error())
		return f
	}
	present := ff.present
	if present {
		f.Present, f.SHA, f.Size, f.ModTime = true, ff.sha, ff.size, ff.modTime
	}
	if v, ok := latest[p]; ok {
		last := v
		f.Last = &last
		// Different from the last version, or last version recorded outside the admin
		// (RecordExternal): the current content is not from it.
		f.External = v.SHA != f.SHA || (v.Origin == OriginExternal && present)
	} else {
		f.External = present // never written by the admin
	}
	f.Verdict = ff.verdict

	if spec.Kind.ID == KindManifest {
		f.State, f.Detail = StateReadOnly, tr.N("Published client table (batch W15): the admin does not write it.")
		return f
	}
	// A path the registry does not describe (kind "unread"): never pending. Before, it passed for
	// a file read at startup with no recorded hash (scanBoot only records known paths): "added
	// since startup" at every restart.
	if spec.Unread != "" || spec.Kind.ID == KindUnread {
		f.State, f.Detail = StateUnread, tr.N("The server does not read this file: nothing is applied.")
		if !present {
			f.State = StateAbsent
		}
		return f
	}
	if spec.Kind.ID == KindGuildRaid {
		s.guildRaidState(&f)
		return f
	}
	if spec.Kind.Apply == ApplyBoot {
		f.BootSHA = s.bootSHA(p)
		f.Pending = f.BootSHA != f.SHA
		s.bootState(&f)
		return f
	}
	s.hotState(&f)
	return f
}

// bootState handles a file read at startup.
func (s *Service) bootState(f *FileState) {
	if f.Pending {
		f.State = StatePending
		switch {
		case !f.Present:
			f.Detail = tr.N("Deleted since startup: the image will be served at the next restart.")
		case f.Verdict.Refused():
			f.Detail = tr.N("Changed since startup, and it would be rejected at the next restart.")
		case f.BootSHA == "":
			f.Detail = tr.N("Added since startup: applied at the next restart.")
		default:
			f.Detail = tr.N("Changed since startup: applied at the next restart.")
		}
		return
	}
	if !f.Present {
		f.State, f.Detail = StateAbsent, tr.N("No override: the image is served.")
		return
	}
	// The startup verdict, as forgeStatus.php shows it.
	spec := f.Spec
	switch spec.Kind.ID {
	case KindMst:
		if st, ok := forge.GetMstStatus(spec.Table); ok {
			if st.Applied {
				f.State, f.Detail = StateApplied, tr.N("Applied at startup.")
				if spec.Table == forge.ClientTradesTable {
					f.Detail = then(f.Detail, clientTradesDetail(forge.GetClientTradesStatus()))
				}
			} else {
				f.State, f.Detail = StateRefused, tr.M("Rejected at startup: %s", st.Error)
			}
			return
		}
	case KindRecords, KindWhole:
		if st, ok := forge.GetArchiveStatus(spec.Archive); ok {
			switch {
			case !st.Applied:
				f.State, f.Detail = StateRefused, tr.M("Rejected at startup: %s", st.Error)
			case len(st.Rejected) > 0:
				f.State = StatePartial
				f.Detail = tr.M("Applied at startup; %d record(s) set aside.", len(st.Rejected))
			default:
				f.State, f.Detail = StateApplied, tr.N("Applied at startup.")
			}
			return
		}
	case KindHunterEvent:
		if st := forge.GetHunterEventStatus(); st.Present {
			if st.Applied {
				f.State, f.Detail = StateApplied, tr.M("Applied at startup: event %d is in service.", st.Event)
			} else {
				f.State, f.Detail = StateRefused, tr.M("Rejected at startup: %s The last row of challenge_mst is in service.", st.Error)
			}
			return
		}
	case KindClientUnits, KindClientUnitsWorkshop:
		if st := forge.GetClientUnitsStatus(); st.Present {
			if st.Applied {
				f.State = StateApplied
				f.Detail = tr.M("Applied at startup: %d unit(s) published to the client, %d row(s) in the server's tables, %d client table(s).",
					len(st.Units), st.Rows, len(st.Tables))
				if st.Archive > 0 {
					// Extension X10: the records that make these units giftable.
					f.Detail = then(f.Detail, tr.M("%d record(s) added to the unit archive.", st.Archive))
				}
				if len(st.Items) > 0 {
					// The items the client does not know (items, 2026-11-14).
					f.Detail = then(f.Detail, tr.M("%d item(s) published to the client.", len(st.Items)))
				}
			} else {
				f.State, f.Detail = StateRefused, tr.M("Rejected at startup: %s Nothing is published to the client.", st.Error)
			}
			return
		}
	case KindClientPlaces:
		if st := forge.GetClientPlacesStatus(); st.Present {
			if st.Applied {
				f.State = StateApplied
				f.Detail = tr.M("Applied at startup: %d dungeon(s), %d mission(s), %d land(s) and %d recipe(s) published to the client, %d client table(s).",
					len(st.Dungeons), len(st.Missions), len(st.Lands), len(st.Recipes), len(st.Tables))
			} else {
				f.State, f.Detail = StateRefused, tr.M("Rejected at startup: %s Nothing is published to the client: the dungeons, missions and recipes it does not know stay hidden from it.", st.Error)
			}
			return
		}
	case KindClientRaids:
		if st := forge.GetClientRaidsStatus(); st.Present {
			if st.Applied {
				f.State = StateApplied
				f.Detail = tr.M("Applied at startup: %d raid quest(s), %d bosses and %d raid map(s) published to the client, %d client table(s).",
					len(st.Quests), len(st.Bosses), len(st.Maps), len(st.Tables))
			} else {
				f.State, f.Detail = StateRefused, tr.M("Rejected at startup: %s Nothing is published to the client: the raid quests it does not know stay out of its lists.", st.Error)
			}
			return
		}
	case KindClientTexts:
		if st := forge.GetClientTextsStatus(); st.Present {
			if st.Applied {
				f.State = StateApplied
				f.Detail = tr.M("Applied at startup: %d \"%s\" text(s) in %d dictionary(ies); %d dictionary(ies) published with this column, %s v%d. languageCheck.php offers \"%s\".",
					st.Texts, st.Language, st.Touched, st.Published, st.Resource.ID, st.Resource.Version, st.Language)
			} else {
				f.State, f.Detail = StateRefused, tr.M("Rejected at startup: %s The client's dictionaries stay those of the game; the language is not offered.", st.Error)
			}
			return
		}
	}
	// Without a forge report (server/unit_mst.json…): the dry-run verdict.
	s.fromVerdict(f, tr.N("Applied at startup."))
}

// fromVerdict sets the state from the dry-run verdict of the file as it is.
func (s *Service) fromVerdict(f *FileState, ok i18n.Msg) {
	switch f.Verdict.Status {
	case VerdictRefused:
		f.State, f.Detail = StateRefused, tr.M("Rejected: %s", f.Verdict.Error)
	case VerdictPartial:
		n := len(f.Verdict.Rejected)
		f.State, f.Detail = StatePartial, then(ok, pluralMsg(n, tr.M("%d element set aside.", n),
			tr.M("%d elements set aside.", n)))
	case VerdictAbsent:
		f.State, f.Detail = StateAbsent, tr.N("No file.")
	default:
		f.State, f.Detail = StateApplied, ok
	}
}

// hotState handles a file reloaded live.
func (s *Service) hotState(f *FileState) {
	spec := f.Spec
	if !f.Present {
		f.State = StateAbsent
		switch spec.Kind.ID {
		case KindRules:
			f.Detail = tr.N("No rule is applied.")
		case KindStarter:
			f.Detail = tr.N("The server's starter pack is given.")
		case KindTuning, KindCapture:
			f.Detail = tr.N("The server's default settings apply.")
		case KindMission:
			f.Detail = tr.N("The archive's battle is served.")
		case KindNews:
			f.Detail = tr.N("No news.")
		case KindRaids:
			f.Detail = tr.N("The raids are those of the server's code.")
		case KindArenaBots:
			f.Detail = tr.N("The Arena keeps the two npc_mst bots.")
		case KindComebackGift:
			f.Detail = tr.N("No comeback gift.")
		case KindRecords:
			f.Detail = tr.N("The archive's records are served.")
		default:
			f.Detail = tr.N("No file.")
		}
		return
	}
	switch spec.Kind.ID {
	case KindRules:
		st := forge.RulesStatusNow()
		switch {
		case f.Verdict.Refused():
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The previous rules stay applied.", f.Verdict.Error)
		case st.Sha256 == f.SHA:
			s.fromVerdict(f, tr.N("Applied (reloaded live)."))
		default:
			f.State, f.Detail = StateReload, tr.N("Written, reloaded by the server within 2 s.")
		}
	case KindStarter:
		st := forge.StarterStatusNow()
		switch {
		case f.Verdict.Refused():
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The server's starter pack is given.", f.Verdict.Error)
		case st.Applied && st.Sha256 == f.SHA:
			f.State, f.Detail = StateApplied, tr.N("Applied (reloaded at each end of the tutorial).")
		default:
			f.State, f.Detail = StateReload, tr.N("Written, reloaded at the next end of the tutorial.")
		}
	case KindMission:
		arch := archive.MissionArchiverInstance()
		served := arch.OverlayServes(spec.Mission)
		switch {
		case f.Verdict.Refused():
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s", f.Verdict.Error)
		case served:
			f.State, f.Detail = StateApplied, tr.N("Served at MissionStart (reloaded every 2 s).")
		case !arch.MissionInService(spec.Mission):
			// Batch AT6: the mission comes from server/mst/mission_mst.json, which the loader
			// will only know at the next startup.
			f.State, f.Detail = StatePending, tr.M("Mission added by %s: served after the next restart.", PathMissionMst)
		default:
			f.State, f.Detail = StateReload, tr.N("Written, reloaded by the server within 2 s.")
		}
	case KindRaids:
		// Go extension X23: forge.CheckRaids reads the file again within 2 s.
		st := forge.GetRaidsStatus()
		switch {
		case st.Present && st.Sha256 == f.SHA && st.Applied:
			f.State = StateApplied
			f.Detail = tr.M("Applied (reloaded within 2 s): %d raid quest(s) (%d route group(s), %d bosses), drops of %d bosses.",
				st.Quests, st.RouteGroups, st.Bosses, st.DropBosses)
		case st.Present && st.Sha256 == f.SHA && st.Kept:
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The raids taken before stay in service.", st.Error)
		case st.Present && st.Sha256 == f.SHA:
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The raids are those of the server's code.", st.Error)
		case f.Verdict.Refused():
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The raids in service do not change.", f.Verdict.Error)
		default:
			f.State, f.Detail = StateReload, tr.N("Written, reloaded by the server within 2 s.")
		}
	case KindArenaBots:
		// Go extension X27: forge.GetArenaBots reads the file again at the next Arena search.
		st := forge.GetArenaBotsStatus()
		switch {
		case st.Present && st.Sha256 == f.SHA && st.Applied:
			s.fromVerdict(f, tr.N("Applied (read again when it changes)."))
		case st.Present && st.Sha256 == f.SHA && st.Kept:
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The settings taken before stay in force.", st.Error)
		case st.Present && st.Sha256 == f.SHA:
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The Arena keeps the npc_mst bots.", st.Error)
		case f.Verdict.Refused():
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The Arena bots in service do not change.", f.Verdict.Error)
		default:
			f.State, f.Detail = StateReload, tr.N("Written, taken at the next Arena search.")
		}
	case KindComebackGift:
		// Go extension X29: forge.GetComebackGift reads the file again at the next login.
		st := forge.GetComebackGiftStatus()
		switch {
		case st.Present && st.Sha256 == f.SHA && st.Applied:
			s.fromVerdict(f, tr.N("Applied (read again when it changes)."))
		case st.Present && st.Sha256 == f.SHA && st.Kept:
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The settings taken before stay in force.", st.Error)
		case st.Present && st.Sha256 == f.SHA:
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s No comeback gift.", st.Error)
		case f.Verdict.Refused():
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The comeback gift in service does not change.", f.Verdict.Error)
		default:
			f.State, f.Detail = StateReload, tr.N("Written, taken at the next login.")
		}
	case KindRecords:
		// server/archive/ai.json (Go extension X23): archive.CheckAIs merges it again within 2 s.
		st, ok := forge.GetArchiveStatus(spec.Archive)
		switch {
		case ok && st.Sha256 == f.SHA && !st.Applied:
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The AIs in service do not change.", st.Error)
		case ok && st.Sha256 == f.SHA && len(st.Rejected) > 0:
			f.State = StatePartial
			f.Detail = tr.M("Applied (reloaded within 2 s); %d record(s) set aside.", len(st.Rejected))
		case ok && st.Sha256 == f.SHA:
			f.State, f.Detail = StateApplied, tr.N("Applied (reloaded within 2 s).")
		case f.Verdict.Refused():
			f.State, f.Detail = StateRefused, tr.M("Rejected: %s The AIs in service do not change.", f.Verdict.Error)
		default:
			f.State, f.Detail = StateReload, tr.N("Written, reloaded by the server within 2 s.")
		}
	default:
		s.fromVerdict(f, tr.N("Applied (reloaded live)."))
		if f.State == StateRefused {
			f.Detail = then(f.Detail, tr.N("The last good values stay in force."))
		}
	}
}

// clientTradesDetail (extension X37) says what startup published to the client's Merit Shop
// from server/mst/achievement_trade_mst.json.
func clientTradesDetail(st forge.ClientTradesStatus) i18n.Msg {
	switch {
	case !st.Present:
		return i18n.Msg{}
	case !st.Applied:
		return tr.M("The client's Merit Shop is not published: %s The offers its table lacks stay hidden from it.", st.Error)
	case len(st.Offers) > 0:
		return tr.M("Merit Shop published to the client: %d offer(s) its table lacked (%s v%d).", len(st.Offers), st.Table.ID, st.Table.Version)
	}
	return i18n.Msg{}
}
