package gme

import (
	"archive/zip"
	"bytes"
	"crypto/aes"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache/cachetest"
)

// Batch 130: no skill that the server can put on a player's unit shows as a raw key in
// the client.
//
// The client looks up the name of an extra skill under the key
// MST_EXTRAPASSIVESKILL_<id>_NAME of its dictionaries (sgtext); without it, it shows the name
// from the row of its F_EXTRA_PASSIVE_SKILL_MST table (TextManager::getMstText). For the test
// rows 1 to 18, that name is the key itself: Marksman Lario, reward of the Level Up Campaign
// at level 5, showed MST_EXTRAPASSIVESKILL_2_NAME on the fusion screen (intended deviation
// E40).
//
// The test collects, in the server's tables, every skill a unit can carry or receive: the
// own skill of the units the client knows, those of the Elgifs (KElgifDropSkills,
// achievements, Merit shop, Frontier Gate, Bazaar), and checks that the client names them.
// It also reads the unit rewards that are not an Elgif: they must carry no skill. On the
// game data (data/), otherwise skipped.
func TestUnitSkillNamesShownByClient(t *testing.T) {
	root := cachetest.Root()
	assets := filepath.Join(root, "data/game/assets")
	if _, err := os.Stat(filepath.Join(assets, "content/sgtext")); err != nil {
		t.Skip("game data missing: " + err.Error())
	}
	useOracle(t)

	dict := skillTextsDictionaries(t, filepath.Join(assets, "content/sgtext"))
	versions := skillTextsVersions(t, filepath.Join(root, "data/game/mst-json/version_info_mst.json"))
	names := map[int32]string{}
	for _, r := range skillTextsClientTable(t, assets, versions, "F_EXTRA_PASSIVE_SKILL_MST", "kP4pTJ7n", "PDGK5sk3") {
		if id, err := strconv.Atoi(r["cP83zNsv"]); err == nil {
			if _, dup := names[int32(id)]; !dup {
				names[int32(id)] = r["0nxpBDz2"]
			}
		}
	}
	clientUnits := map[int32]bool{}
	for _, r := range skillTextsClientTable(t, assets, versions, "F_UNIT_MST", "2r9cNSdt", "7nL1WTUb") {
		if id, err := strconv.Atoi(r["pn16CNah"]); err == nil {
			clientUnits[int32(id)] = true
		}
	}

	// shown: the text the client shows for the skill name, and whether it is readable.
	rawKey := regexp.MustCompile(`^[A-Z0-9_]+$`)
	shown := func(id int32) (string, bool) {
		if en, ok := dict["MST_EXTRAPASSIVESKILL_"+itoa(id)+"_NAME"]; ok && strings.TrimSpace(en) != "" {
			return en, true
		}
		name, ok := names[id]
		if !ok {
			return "(no row in the client table)", false
		}
		return name, strings.TrimSpace(name) != "" && !rawKey.MatchString(name)
	}

	sources := map[int32][]string{}
	add := func(id int32, from string) {
		if id > 0 {
			sources[id] = append(sources[id], from)
		}
	}
	for _, s := range KElgifDropSkills {
		add(s, "KElgifDropSkills")
	}
	elgif := itoa(KElgifUnitID)
	var unitRewards, misread int
	for _, a := range theCache().AchievementSubjectMst() {
		add(AchievementRewardSkill(a.RewardInfo), "achievement "+itoa(int32(a.ID)))
		if f := strings.Split(a.RewardInfo, ":"); len(f) >= 3 && f[0] == "6" && f[1] != elgif {
			unitRewards++
			if ExtraSkillFromParam(a.RewardInfo) > 0 {
				misread++ // the last field the C++ read names a row of ExtraPassiveSkillMst
			}
			if s := AchievementRewardSkill(a.RewardInfo); s != 0 {
				t.Errorf("achievement %d: unit %s receives skill %d (%q)", a.ID, f[1], s, a.RewardInfo)
			}
		}
	}
	for _, a := range theCache().AchievementTradeMst() {
		// parseReward: the sixth field; only the Elgif keeps it (AddUserUnit).
		if f := strings.Split(a.RewardInfo, ":"); len(f) >= 6 && f[0] == "6" && f[1] == elgif {
			if s, err := strconv.Atoi(f[5]); err == nil {
				add(int32(s), "boutique Merit "+itoa(int32(a.ID)))
			}
		}
	}
	for _, r := range theCache().FrontierGateRewardMst() {
		if r.PresentType != 6 {
			continue
		}
		s := ElgifRewardSkill(r.TargetID, r.TargetParam)
		if r.TargetID != elgif {
			unitRewards++
			if ExtraSkillFromParam(r.TargetParam) > 0 {
				misread++
			}
			if s != 0 {
				t.Errorf("Frontier Gate: unit %s receives skill %d (%q)", r.TargetID, s, r.TargetParam)
			}
		}
		add(s, "Frontier Gate "+r.TargetID+" "+r.TargetParam)
	}
	for _, s := range skillTextsBazaarSkills(t, filepath.Join(root, "data/sources/bf-private-server-data/archive/event_exchange.json")) {
		add(s, "Bazar (extra_skill)")
	}
	// The own skill of a unit a player can have: known to the client and in the unit
	// archive (the server does not give a unit without a record). The unfinished units of
	// the dump (10696, 30646, 60656, 60806: name and skill as raw keys) are not included.
	for _, u := range theCache().UnitMst() {
		if _, archived := FromArchivedUnit(uint32(u.ID), 1); archived && clientUnits[int32(u.ID)] {
			add(int32(u.ExtraPassiveSkillID), "unit's own skill "+itoa(int32(u.ID)))
		}
	}

	ids := make([]int32, 0, len(sources))
	for id := range sources {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if text, ok := shown(id); !ok {
			from := sources[id]
			if len(from) > 3 {
				from = append(from[:3:3], "…")
			}
			t.Errorf("skill %d: the client shows %q; named by %s", id, text, strings.Join(from, ", "))
		}
	}
	t.Logf("%d reachable skills, all named; %d unit rewards outside Elgif, of which %d the C++ server read as a skill",
		len(ids), unitRewards, misread)
	if misread == 0 {
		t.Error("no unit reward misread by the C++ server: the data changed, the test no longer proves E40")
	}
}

// skillTextsDictionaries returns key -> English (first value), for the 103 dictionaries
// of the dump (a one-entry CSV zip in Base64, "KEY^English^…" per line).
func skillTextsDictionaries(t *testing.T, dir string) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "sgtext_*.zip"))
	if err != nil || len(files) == 0 {
		t.Fatalf("dictionaries: %v (%d)", err, len(files))
	}
	out := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
		if err != nil || len(zr.File) != 1 {
			t.Fatalf("%s: zip with one entry expected (%v)", f, err)
		}
		rc, err := zr.File[0].Open()
		if err != nil {
			t.Fatal(err)
		}
		packed, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		plain, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "").Replace(string(packed)))
		if err != nil {
			t.Fatalf("%s: Base64: %v", f, err)
		}
		for _, line := range strings.Split(string(plain), "\n") {
			key, rest, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "^")
			if !ok {
				continue
			}
			en, _, _ := strings.Cut(rest, "^")
			out[key] = en
		}
	}
	return out
}

// skillTextsVersions reads version_info_mst.json: table -> (version, number of parts).
func skillTextsVersions(t *testing.T, path string) map[string][2]int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Skip("version_info_mst.json missing: " + err.Error())
	}
	var doc map[string][]map[string]string
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string][2]int{}
	for _, rows := range doc {
		for _, r := range rows {
			v, err1 := strconv.Atoi(r["d2RFtP8T"])
			n, err2 := strconv.Atoi(r["H6k1LIxC"])
			if err1 == nil && err2 == nil {
				out[r["moWQ30GH"]] = [2]int{v, n}
			}
		}
	}
	return out
}

// skillTextsClientTable returns the rows of a client table (the dump: Ver<N>_<key>[_i].dat,
// AES-128-ECB in Base64, 8-character key padded with zeros).
func skillTextsClientTable(t *testing.T, assets string, versions map[string][2]int, id, fileKey, key string) []map[string]string {
	t.Helper()
	vc, ok := versions[id]
	if !ok {
		t.Fatalf("version_info_mst.json does not name %s", id)
	}
	var out []map[string]string
	for i := 1; i <= vc[1]; i++ {
		name := "Ver" + strconv.Itoa(vc[0]) + "_" + fileKey
		if vc[1] != 1 {
			name += "_" + strconv.Itoa(i)
		}
		blob, err := os.ReadFile(filepath.Join(assets, "mst", name+".dat"))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(blob)))
		if err != nil || len(raw)%aes.BlockSize != 0 {
			t.Fatalf("%s: AES Base64 expected (%v)", name, err)
		}
		k := make([]byte, aes.BlockSize)
		copy(k, key)
		block, _ := aes.NewCipher(k)
		for j := 0; j < len(raw); j += aes.BlockSize {
			block.Decrypt(raw[j:j+aes.BlockSize], raw[j:j+aes.BlockSize])
		}
		pad := int(raw[len(raw)-1])
		var rows []map[string]string
		if pad < 1 || pad > aes.BlockSize || json.Unmarshal(raw[:len(raw)-pad], &rows) != nil {
			t.Fatalf("%s: decryption", name)
		}
		out = append(out, rows...)
	}
	return out
}

// skillTextsBazaarSkills returns the "extra_skill" skills of the Bazaar offers in the archive.
func skillTextsBazaarSkills(t *testing.T, path string) []int32 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc any
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var out []int32
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if f, ok := c.(float64); ok && k == "extra_skill" && f > 0 {
					out = append(out, int32(f))
				}
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(doc)
	return out
}
