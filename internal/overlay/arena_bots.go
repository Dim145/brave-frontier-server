package overlay

// server/arena_bots.json as seen by the admin (Go extension X27: docs/intended-deviations.md,
// docs/web/challenges.md): the generated Arena bots. The server reads the file again when it
// changes (forge.GetArenaBots, looked at by each Arena search); the dry-run verdict is that of
// its reader (forge.ParseArenaBots). Without the file, the Arena keeps the two npc_mst bots.

import (
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
)

// PathArenaBots: the file of the generated Arena bots; KindArenaBots: its kind.
const (
	PathArenaBots = "server/arena_bots.json"
	KindArenaBots = "arena_bots"
)

func init() { domainEffects = append(domainEffects, arenaBotsDomainEffects) }

// arenaBotsVerdict returns the reader's verdict on these bytes.
func arenaBotsVerdict(data []byte) Verdict {
	p := forge.ParseArenaBots(data)
	if p.Bots == nil {
		return refused(p.Error)
	}
	if !p.Bots.Enabled {
		return accepted(tr.N("generated bots disabled: the npc_mst bots stay"))
	}
	return accepted(tr.N("generated bots in service"))
}

// ArenaBotsState is the file as it is written, for the form.
type ArenaBotsState struct {
	// Bots: the settings of the file (the defaults without a file or with a file that does
	// not read).
	Bots forge.ArenaBots
	// Present: the file exists; SHA: its digest; Error: why its reader rejects it ("": it
	// reads, or there is no file).
	Present bool
	SHA     string
	Error   string
}

// ArenaBots returns arena_bots.json as it is written.
func (s *Service) ArenaBots() (ArenaBotsState, error) {
	st := ArenaBotsState{Bots: forge.DefaultArenaBots()}
	data, present, err := s.readFile(PathArenaBots)
	if err != nil {
		return st, err
	}
	if !present {
		return st, nil
	}
	st.Present, st.SHA = true, sha(data)
	p := forge.ParseArenaBots(data)
	if p.Bots == nil {
		st.Error = p.Error
		return st, nil
	}
	st.Bots = *p.Bots
	return st, nil
}

// ArenaBotsChange returns the change that writes these settings; remove: the file is deleted,
// the Arena goes back to the npc_mst bots.
func (s *Service) ArenaBotsChange(bots forge.ArenaBots, remove bool, baseSHA string) Change {
	if remove {
		return Change{Path: PathArenaBots, Delete: true, BaseSHA: baseSHA}
	}
	return Change{Path: PathArenaBots, Content: bots.Marshal(), BaseSHA: baseSHA}
}

// ---- Effects in the preview -------------------------------------------------------------

func arenaBotsDomainEffects(s *Service, spec Spec, cur, next *env) []i18n.Msg {
	if spec.Path != PathArenaBots {
		return nil
	}
	label := func(e *env) (string, i18n.Msg) {
		data := e.readOpt(PathArenaBots)
		if data == nil {
			return "npc", tr.N("the two npc_mst bots")
		}
		p := forge.ParseArenaBots(data)
		switch {
		case p.Bots == nil:
			return "kept", tr.N("the settings in force (the file is rejected)")
		case !p.Bots.Enabled:
			return "npc", tr.N("the two npc_mst bots")
		}
		b := p.Bots
		return "gen", tr.M("generated squads (%d★ to %d★, level %d%%, stats %d%%, %s, %s, met in %d%% of the searches when a player fits)",
			int(b.RarityMin), int(b.RarityMax), int(b.LevelPct), int(b.StatsPct), arenaBotStyleLabel(b.Style),
			arenaBotElementsLabel(b.Elements), int(b.SharePct))
	}
	_, before := label(cur)
	kind, after := label(next)
	if before.String() == after.String() {
		return nil
	}
	out := []i18n.Msg{tr.M("Arena bots: %s → %s.", before, after)}
	if kind == "gen" {
		out = append(out, tr.N("Taken by the server at the next Arena search, without a restart. A battle already started keeps its opponent."))
	}
	return out
}

func arenaBotStyleLabel(style string) i18n.Msg {
	switch style {
	case forge.ArenaBotStyleOffensive:
		return tr.N("the strongest attackers")
	case forge.ArenaBotStyleDefensive:
		return tr.N("the sturdiest units")
	}
	return tr.N("any unit")
}

func arenaBotElementsLabel(elements string) i18n.Msg {
	switch elements {
	case forge.ArenaBotElementsMono:
		return tr.N("one element per squad")
	case forge.ArenaBotElementsCounter:
		return tr.N("the element strong against the player's leader")
	}
	return tr.N("mixed elements")
}
