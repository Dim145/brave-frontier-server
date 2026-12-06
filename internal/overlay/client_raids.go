package overlay

// server/client_raids.json as seen by the admin (extension X21: docs/intended-deviations.md,
// docs/web/workshop.md § "AT8b"): the raid quests, bosses and maps the server has and the client
// does not, published in its F_RAID_* tables. The server reads the file at startup
// (forge.LoadClientRaidsAtBoot); the dry-run verdict is that of its reader
// (forge.ValidateClientRaids), on the image's tables, the server/mst/raid_*.json overrides of the
// proposed state, and the client's tables (the content's .dat files). The creation workshop
// regenerates it at each publication.

import (
	"strings"
	"sync"
	"time"

	"bfserver/internal/forge"
)

// PathClientRaids: the file of the raids published to the client; KindClientRaids: its kind.
const (
	PathClientRaids = forge.PathClientRaids
	KindClientRaids = "client_raids"
)

// raidPublishTables lists the overrides the X21 validation reads (never raid_battle_group_mst).
var raidPublishTables = []string{"raid_map_mst.json", "raid_point_mst.json", "raid_boss_mst.json", "raid_boss_parts_mst.json",
	"raid_mission_mst.json", "raid_mission_boss_mst.json", "raid_boss_route_mst.json", "raid_mission_clear_cnd_mst.json",
	"raid_mission_point_mst.json", "raid_user_route_mst.json"}

// clientRaidsMemo holds the latest dry-run verdicts, like those of X20 (client_places.go).
var clientRaidsMemo struct {
	sync.Mutex
	entries map[string]clientRaidsMemoEntry
}

type clientRaidsMemoEntry struct {
	at time.Time
	v  forge.ClientRaidsVerdict
}

func clientRaidsMemoGet(key string) (forge.ClientRaidsVerdict, time.Time, bool) {
	clientRaidsMemo.Lock()
	defer clientRaidsMemo.Unlock()
	e, ok := clientRaidsMemo.entries[key]
	if !ok || time.Since(e.at) >= clientUnitsMemoFor {
		return forge.ClientRaidsVerdict{}, time.Time{}, false
	}
	return e.v, e.at, true
}

func clientRaidsMemoPut(key string, v forge.ClientRaidsVerdict) {
	clientRaidsMemo.Lock()
	defer clientRaidsMemo.Unlock()
	if clientRaidsMemo.entries == nil {
		clientRaidsMemo.entries = map[string]clientRaidsMemoEntry{}
	}
	now := time.Now()
	for k, e := range clientRaidsMemo.entries {
		if now.Sub(e.at) >= clientUnitsMemoFor {
			delete(clientRaidsMemo.entries, k)
		}
	}
	for len(clientRaidsMemo.entries) >= clientUnitsMemoMax {
		oldest := ""
		for k, e := range clientRaidsMemo.entries {
			if oldest == "" || e.at.Before(clientRaidsMemo.entries[oldest].at) {
				oldest = k
			}
		}
		delete(clientRaidsMemo.entries, oldest)
	}
	clientRaidsMemo.entries[key] = clientRaidsMemoEntry{at: now, v: v}
}

// ResetClientRaidsMemoForTest forgets the kept verdicts (tests).
func ResetClientRaidsMemoForTest() {
	clientRaidsMemo.Lock()
	defer clientRaidsMemo.Unlock()
	clientRaidsMemo.entries = nil
}

// clientRaidsVerdictOf returns the X21 verdict on data, with the overrides read in state e (and
// marked as read: the List cache re-validates when one of them changes), through the memo.
func (e *env) clientRaidsVerdictOf(data []byte) forge.ClientRaidsVerdict {
	src := forge.ClientRaidsSource{MstRoot: e.s.cfg.MstRoot, AssetRoots: forge.ClientAssetRoots(), BalanceRoot: e.s.cfg.Root}
	key := "X21\x00" + forge.Sha256Hex(data) + "\x00" + src.MstRoot + "\x00" + src.BalanceRoot + "\x00" + strings.Join(src.AssetRoots, "\x00")
	for _, t := range raidPublishTables {
		b, present, err := e.read("server/mst/" + t)
		switch {
		case err != nil:
			key += "\x00" + t + ":err"
		case present:
			key += "\x00" + t + ":" + forge.Sha256Hex(b)
		default:
			key += "\x00" + t + ":-"
		}
	}
	src.Overlay = func(file string) ([]byte, bool, error) {
		return e.read("server/mst/" + file)
	}
	// A table published by hand (content/<TABLE>/manifest.json) is read outside env: the verdict
	// depends on all the overlay's files (listcache.go).
	e.all = true
	if v, at, ok := clientRaidsMemoGet(key); ok {
		e.boundedBy(at.Add(clientUnitsMemoFor))
		return v
	}
	v := forge.ValidateClientRaids(data, src)
	clientRaidsMemoPut(key, v)
	return v
}

// clientRaidsVerdict returns the startup's verdict on these bytes.
func (e *env) clientRaidsVerdict(data []byte) Verdict {
	v := e.clientRaidsVerdictOf(data)
	if v.Error != "" {
		return refused(v.Error)
	}
	added := 0
	var tables []string
	for _, t := range v.Tables {
		added += t.Added
		tables = append(tables, t.ID)
	}
	nq, nb, nm := len(v.Quests), len(v.Bosses), len(v.Maps)
	text := list(pluralMsg(nq, tr.M("%d raid quest published", nq), tr.M("%d raid quests published", nq)),
		pluralMsg(nb, tr.M("%d boss published", nb), tr.M("%d bosses published", nb)),
		pluralMsg(nm, tr.M("%d map published", nm), tr.M("%d maps published", nm)))
	if v.Locks > 0 {
		text = list(text, pluralMsg(v.Locks, tr.M("%d element lock", v.Locks), tr.M("%d element locks", v.Locks)))
	}
	return accepted(tr.M("%s to the client: %s (%d more row(s))", text, strings.Join(tables, ", "), added))
}

// ClientRaidsTables (batch AT8b) returns the client tables that server/client_raids.json
// publishes in the current state (before) and in the state proposed by changes (after); the
// workshop derives the weight of its publication from them. A missing or rejected file: no table;
// afterErr: the rejection of the proposed state.
func (s *Service) ClientRaidsTables(changes []Change) (before, after []forge.ClientTableInfo, afterErr string) {
	for i, env := range []*env{s.newEnv(nil), s.newEnv(changes)} {
		data, present, err := env.read(PathClientRaids)
		if err != nil || !present {
			continue
		}
		v := env.clientRaidsVerdictOf(data)
		if i == 0 {
			if v.Error == "" {
				before = v.Tables
			}
			continue
		}
		after, afterErr = v.Tables, v.Error
	}
	return before, after, afterErr
}
