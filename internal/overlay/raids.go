package overlay

// server/raids.json as seen by the admin (extension X8: docs/intended-deviations.md,
// docs/web/challenges.md): the original raids, quests (trash enemies, boss parts) and boss
// loot. The server reads the file at startup (forge.LoadRaidsAtBoot); the dry-run verdict is
// that of its reader (forge.ValidateRaids), on item_mst and the archives (AI, units) IN
// SERVICE: an AI the file names must therefore have been taken by a startup before the file
// is accepted. The quests, their placements, the bosses and their parts are those of the
// NEXT startup when the proposed state carries one of their overrides (batch AT8b,
// extension X21): a new quest and its entry are published at once.

import (
	"bfserver/internal/cache"
	"bfserver/internal/forge"
	gmeraid "bfserver/internal/gme/raid"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// PathRaids: the file of the original raids; KindRaids: its kind.
const (
	PathRaids = "server/raids.json"
	KindRaids = "raids"
)

// raidsSource returns what the raids.json reader consults in the state e. Without a cache in
// service (tests), only the shape of the file is validated. Batch AT8b: when the state
// carries an override of the quests, placements, bosses or their parts, these tables are
// those of the next startup (proposedRaidTables); otherwise those in service, as before.
func (e *env) raidsSource() forge.RaidsSource {
	if raidsSourceForTest == nil && cache.Instance() != nil {
		if t, ok := e.proposedRaidTables(); ok {
			return gmeraid.OriginSourceWith(t)
		}
	}
	return raidsSourceInService()
}

// raidsSourceInService returns the tables in service (the verdict before batch AT8b).
func raidsSourceInService() forge.RaidsSource {
	if raidsSourceForTest != nil {
		return raidsSourceForTest()
	}
	if cache.Instance() == nil {
		return forge.RaidsSource{}
	}
	return gmeraid.OriginSource()
}

// raidOriginTables lists the overrides the raids.json validation reads in the proposed state.
var raidOriginTables = []string{"raid_mission_mst.json", "raid_mission_boss_mst.json", "raid_boss_mst.json", "raid_boss_parts_mst.json"}

// proposedRaidTables returns the raidOriginTables tables of the next startup (the image and
// the override of state e); false when the state carries none. A table without override
// stays the one in service (nil).
func (e *env) proposedRaidTables() (gmeraid.ProposedRaidTables, bool) {
	type result struct {
		t  gmeraid.ProposedRaidTables
		ok bool
	}
	r := memo(e, "raidTables", func() result {
		var r result
		var ok [4]bool
		r.t.Missions, ok[0] = proposedRows[packets.RaidMissionMst](e, raidOriginTables[0])
		r.t.Placements, ok[1] = proposedRows[packets.RaidMissionBossMst](e, raidOriginTables[1])
		r.t.Bosses, ok[2] = proposedRows[packets.RaidBossMst](e, raidOriginTables[2])
		r.t.Parts, ok[3] = proposedRows[packets.RaidBossPartsMst](e, raidOriginTables[3])
		r.ok = ok[0] || ok[1] || ok[2] || ok[3]
		return r
	})
	return r.t, r.ok
}

// proposedRows returns the table of the next startup, the image merged with the override of
// state e if it is taken (otherwise the image, like the cache); nil, false without override
// in the state (or an unreadable image).
func proposedRows[T any, P util.PacketPtr[T]](e *env, table string) ([]T, bool) {
	over := e.readOpt("server/mst/" + table)
	if over == nil {
		return nil, false
	}
	base, err := e.s.mstBase(table)
	if err != nil {
		return nil, false
	}
	t := mstTables[table]
	text := base
	if st, merged := forge.ValidateMstOverlay(table, base, nil, over, t.decode); st.Applied {
		text = []byte(merged)
	}
	rows, err := util.DecodeJSONWrapped[T, P](text, t.Wrapper)
	if err != nil {
		return nil, false
	}
	return rows, true
}

// raidsVerdict returns the startup's verdict on these bytes, in the state e.
func (e *env) raidsVerdict(data []byte) Verdict { return raidsVerdictWith(data, e.raidsSource()) }

// raidsVerdict returns the verdict on these bytes against the tables in service.
func raidsVerdict(data []byte) Verdict { return raidsVerdictWith(data, raidsSourceInService()) }

func raidsVerdictWith(data []byte, src forge.RaidsSource) Verdict {
	p := forge.ValidateRaids(data, src)
	if p.Raids == nil {
		return refused(p.Error)
	}
	groups := 0
	for _, g := range p.Raids.Routes {
		groups += len(g)
	}
	nq := len(p.Raids.Quests)
	return accepted(tr.M("%s (%s, %d bosses with the capture's figures), drops of %d bosses",
		pluralMsg(nq, tr.M("%d raid quest", nq), tr.M("%d raid quests", nq)),
		pluralMsg(groups, tr.M("%d route group", groups), tr.M("%d route groups", groups)),
		len(p.Raids.Bosses), len(p.Raids.Drops)))
}
