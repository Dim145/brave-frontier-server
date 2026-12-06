package overlay

// server/client_places.json as seen by the admin (extension X20: docs/intended-deviations.md,
// docs/web/workshop.md § "AT6"): the dungeons and missions the server has and the client does
// not, published in its F_DUNGEON_MST and F_MISSION_MST tables (and the lands of F_LAND_MST),
// and the recipes, in F_RECIPE_MST (batch AT4b). The server reads the file at startup
// (forge.LoadClientPlacesAtBoot); the dry-run verdict is that of its reader
// (forge.ValidateClientPlaces), on the image's tables, the overrides server/mst/dungeon_mst.json,
// mission_mst.json, area_mst.json and recipe_mst.json of the proposed state, and the client's
// tables (the content's .dat files). The creation workshop regenerates it at each publication.
//
// Also: a mission's hand-made battle is validated against the next startup's mission_mst when
// the proposed state carries server/mst/mission_mst.json (proposedMissionEnergies): a new
// mission and its battle are published at once.

import (
	"strings"
	"sync"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/forge"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// PathClientPlaces: the file of the places published to the client; KindClientPlaces: its kind.
const (
	PathClientPlaces = forge.PathClientPlaces
	KindClientPlaces = "client_places"
)

// clientPlacesMemo holds the latest dry-run verdicts (validating decrypts F_MISSION_MST, 3.4 MB,
// and merges mission_mst, 3.3 MB): the same bytes, validated against the same roots, keep their
// verdict for thirty seconds, like those of X9 (client_units.go).
var clientPlacesMemo struct {
	sync.Mutex
	entries map[string]clientPlacesMemoEntry
}

type clientPlacesMemoEntry struct {
	at time.Time
	v  forge.ClientPlacesVerdict
}

func clientPlacesMemoGet(key string) (forge.ClientPlacesVerdict, time.Time, bool) {
	clientPlacesMemo.Lock()
	defer clientPlacesMemo.Unlock()
	e, ok := clientPlacesMemo.entries[key]
	if !ok || time.Since(e.at) >= clientUnitsMemoFor {
		return forge.ClientPlacesVerdict{}, time.Time{}, false
	}
	return e.v, e.at, true
}

func clientPlacesMemoPut(key string, v forge.ClientPlacesVerdict) {
	clientPlacesMemo.Lock()
	defer clientPlacesMemo.Unlock()
	if clientPlacesMemo.entries == nil {
		clientPlacesMemo.entries = map[string]clientPlacesMemoEntry{}
	}
	now := time.Now()
	for k, e := range clientPlacesMemo.entries {
		if now.Sub(e.at) >= clientUnitsMemoFor {
			delete(clientPlacesMemo.entries, k)
		}
	}
	for len(clientPlacesMemo.entries) >= clientUnitsMemoMax {
		oldest := ""
		for k, e := range clientPlacesMemo.entries {
			if oldest == "" || e.at.Before(clientPlacesMemo.entries[oldest].at) {
				oldest = k
			}
		}
		delete(clientPlacesMemo.entries, oldest)
	}
	clientPlacesMemo.entries[key] = clientPlacesMemoEntry{at: now, v: v}
}

// ResetClientPlacesMemoForTest forgets the kept verdicts (tests).
func ResetClientPlacesMemoForTest() {
	clientPlacesMemo.Lock()
	defer clientPlacesMemo.Unlock()
	clientPlacesMemo.entries = nil
}

// placeTables lists the overrides that the X20 validation reads.
var placeTables = []string{"dungeon_mst.json", "mission_mst.json", "area_mst.json", "recipe_mst.json"}

// clientPlacesVerdictOf returns the X20 verdict on data, with the overrides read in state e
// (and marked as read: the List cache re-validates when one of them changes), through the memo.
func (e *env) clientPlacesVerdictOf(data []byte) forge.ClientPlacesVerdict {
	src := forge.ClientPlacesSource{MstRoot: e.s.cfg.MstRoot, AssetRoots: forge.ClientAssetRoots(), BalanceRoot: e.s.cfg.Root}
	key := "X20\x00" + forge.Sha256Hex(data) + "\x00" + src.MstRoot + "\x00" + src.BalanceRoot + "\x00" + strings.Join(src.AssetRoots, "\x00")
	overlays := map[string][]byte{}
	for _, t := range placeTables {
		b, present, err := e.read("server/mst/" + t)
		switch {
		case err != nil:
			key += "\x00" + t + ":err"
		case present:
			overlays[t] = b
			key += "\x00" + t + ":" + forge.Sha256Hex(b)
		default:
			key += "\x00" + t + ":-"
		}
	}
	src.Overlay = func(file string) ([]byte, bool, error) {
		b, present, err := e.read("server/mst/" + file)
		return b, present, err
	}
	// A table published by hand (content/<TABLE>/manifest.json) is read outside env: the
	// verdict depends on all the overlay's files; the memo's verdict is only valid until its
	// end (listcache.go).
	e.all = true
	if v, at, ok := clientPlacesMemoGet(key); ok {
		e.boundedBy(at.Add(clientUnitsMemoFor))
		return v
	}
	v := forge.ValidateClientPlaces(data, src)
	clientPlacesMemoPut(key, v)
	return v
}

// clientPlacesVerdict returns the startup's verdict on these bytes.
func (e *env) clientPlacesVerdict(data []byte) Verdict {
	v := e.clientPlacesVerdictOf(data)
	if v.Error != "" {
		return refused(v.Error)
	}
	added := 0
	var tables []string
	for _, t := range v.Tables {
		added += t.Added
		tables = append(tables, t.ID)
	}
	nd, nm, nl, nr := len(v.Dungeons), len(v.Missions), len(v.Lands), len(v.Recipes)
	text := list(pluralMsg(nd, tr.M("%d dungeon published", nd), tr.M("%d dungeons published", nd)),
		pluralMsg(nm, tr.M("%d mission published", nm), tr.M("%d missions published", nm)))
	if nl > 0 {
		text = list(text, pluralMsg(nl, tr.M("%d land published", nl), tr.M("%d lands published", nl)))
	}
	if nr > 0 {
		text = list(text, pluralMsg(nr, tr.M("%d recipe published", nr), tr.M("%d recipes published", nr)))
	}
	return accepted(tr.M("%s to the client: %s (%d more row(s))", text, strings.Join(tables, ", "), added))
}

// ClientPlacesTables (batch AT6) returns the client tables that server/client_places.json
// publishes in the current state (before) and in the state proposed by changes (after); the
// workshop derives the weight of its publication from them. A missing or rejected file: no
// table; afterErr: the rejection of the proposed state.
func (s *Service) ClientPlacesTables(changes []Change) (before, after []forge.ClientTableInfo, afterErr string) {
	for i, env := range []*env{s.newEnv(nil), s.newEnv(changes)} {
		data, present, err := env.read(PathClientPlaces)
		if err != nil || !present {
			continue
		}
		v := env.clientPlacesVerdictOf(data)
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

// ---- hand-made battles against the next startup's mission_mst ----

// missionEnergies returns energy_use of each mission of mission_mst at the next startup, the
// override over merged into the image if it is taken (otherwise the image, like the cache);
// kept for the last override seen. nil: the image cannot be read.
var missionEnergiesMemo struct {
	sync.Mutex
	key string
	m   map[uint32]int32
}

func (s *Service) missionEnergies(over []byte) map[uint32]int32 {
	key := s.cfg.MstRoot + "\x00" + forge.Sha256Hex(over)
	missionEnergiesMemo.Lock()
	if missionEnergiesMemo.key == key {
		m := missionEnergiesMemo.m
		missionEnergiesMemo.Unlock()
		return m
	}
	missionEnergiesMemo.Unlock()
	base, err := s.mstBase(missionMstTable)
	if err != nil {
		return nil
	}
	text := base
	t := mstTables[missionMstTable]
	if st, merged := forge.ValidateMstOverlay(missionMstTable, base, nil, over, t.decode); st.Applied {
		text = []byte(merged)
	}
	rows, err := util.DecodeJSONWrapped[packets.MissionMst](text, t.Wrapper)
	if err != nil {
		return nil
	}
	m := make(map[uint32]int32, len(rows))
	for _, r := range rows {
		// The first row wins, like the loader's references (buildRefs).
		if _, dup := m[uint32(int32(r.ID))]; !dup {
			m[uint32(int32(r.ID))] = int32(r.EnergyUse)
		}
	}
	missionEnergiesMemo.Lock()
	missionEnergiesMemo.key, missionEnergiesMemo.m = key, m
	missionEnergiesMemo.Unlock()
	return m
}

// proposedMissionEnergies returns the next startup's mission_mst, when state e carries
// server/mst/mission_mst.json; nil without an override (the battle is then validated against
// the cache in service, as before batch AT6).
func (e *env) proposedMissionEnergies() map[uint32]int32 {
	return memo(e, "missionEnergies", func() map[uint32]int32 {
		over := e.readOpt(PathMissionMst)
		if over == nil {
			return nil
		}
		return e.s.missionEnergies(over)
	})
}

// missionVerdict validates server/missions/<id>.json (the hand-made battles loader), against
// the next startup's mission_mst.
func (e *env) missionVerdict(spec Spec, data []byte) Verdict {
	name := spec.Path[strings.LastIndexByte(spec.Path, '/')+1:]
	arch := archive.MissionArchiverInstance()
	if why := arch.ValidateMissionOverlayWith(name, data, e.proposedMissionEnergies()); why != "" {
		return refused(why)
	}
	if spec.Mission != 0 && !arch.MissionInService(spec.Mission) && e.proposedMissionEnergies() != nil {
		// The mission comes from server/mst/mission_mst.json: the loader only knows it at the
		// next startup.
		return accepted(tr.M("battle served after the restart (the mission is added by %s)", PathMissionMst))
	}
	return accepted(tr.N("battle served"))
}
