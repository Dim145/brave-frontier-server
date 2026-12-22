package workshop

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// clientTables are the unit tables of the game's client: the server's file, its wrapper, the
// client's id, the name of its file and its key (internal/forge/client_units.go).
var clientTables = [][5]string{
	{"unit_mst.json", "2r9cNSdt", "F_UNIT_MST", "2r9cNSdt", "7nL1WTUb"},
	{"unit_cgs_mst.json", "07bx6EXN", "F_UNIT_CGS_MST", "6rjmY7tV", "Y7ezNyn2"},
	{"skill_mst.json", "8aiBoHg5", "F_SKILL_MST", "wkCyV73D", "JA03wvHG"},
	{"skill_level_mst.json", "3ktU0D2e", "F_SKILL_LEVEL_MST", "zLIvD5o2", "rF97pVdT"},
	{"leader_skill_mst.json", "2bGtP7vV", "F_LEADER_SKILL_MST", "4dE8UKcw", "HGYZ1Ag5"},
	{"extra_passive_skill_mst.json", "z5U7utsm", "F_EXTRA_PASSIVE_SKILL_MST", "kP4pTJ7n", "PDGK5sk3"},
	{"fe_skill_mst.json", "2h9r3yEY", "F_FE_SKILL_MST", "2h9r3yEY", "w3Z9EeUR"},
	{"unit_fe_skill_mst.json", "kXes8fSi", "F_UNIT_FE_SKILL_MST", "8gu2U4Mh", "dc0jxn8u"},
	{"unit_fe_category_mst.json", "kvSPgNAk", "F_UNIT_FE_CATEGORY_MST", "nd18wpsy", "XZvyRf62"},
	{"unit_comment_mst.json", "gkVH5p8r", "F_UNIT_COMMENT_MST", "2npmC9Nw", "Apc5eIw6"},
	{"unit_evo_mst.json", "yY3Mvp51", "F_UNIT_EVO_MST", "Ef6oG0mz", "R9IryC5v"},
}

// withClientUnits completes withUnitTables with what the publication of a unit reads: the unit
// tables the client ships (the server's rows of the fixture, encrypted), their versions and the
// server's unit archive.
func withClientUnits(t *testing.T, e *env) {
	t.Helper()
	withUnitTables(t, e)
	dir := filepath.Dir(e.root)
	// The server refuses an empty table: a row of another unit in each.
	for file, rows := range map[string]string{
		"extra_passive_skill_mst.json": `{"z5U7utsm":[{"cP83zNsv":"5","0nxpBDz2":"Extra"}]}`,
		"fe_skill_mst.json":            `{"2h9r3yEY":[{"ri6D9yBi":"500","yRlCNyvk":"SP","G5wFDad6":"10"}]}`,
		"unit_fe_skill_mst.json":       `{"kXes8fSi":[{"pn16CNah":"10017","VgU78CYj":"1","ri6D9yBi":"500","FHThxDv4":""}]}`,
		"unit_fe_category_mst.json":    `{"kvSPgNAk":[{"pn16CNah":"10017","VgU78CYj":"1","XLSB42ED":"Attack"}]}`,
	} {
		writeFile(t, filepath.Join(dir, "mst", file), []byte(rows))
	}
	var versions []map[string]string
	for i, tb := range clientTables {
		b, err := os.ReadFile(filepath.Join(dir, "mst", tb[0]))
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string][]json.RawMessage
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		version := strconv.Itoa(1000 + i)
		writeFile(t, filepath.Join(dir, "game", "mst", "Ver"+version+"_"+tb[3]+".dat"), forge.EncodeClientPart(doc[tb[1]], tb[4]))
		versions = append(versions, map[string]string{"moWQ30GH": tb[2], "e3QNsuZ8": "", "d2RFtP8T": version, "H6k1LIxC": "1",
			"5kbnkTp0": strconv.Itoa(len(doc[tb[1]]))})
	}
	b, _ := json.Marshal(map[string]any{"w": versions})
	writeFile(t, filepath.Join(dir, "mst", "version_info_mst.json"), b)
	writeFile(t, filepath.Join(dir, "archive", "unit.json"), []byte(`[{"id":10011,"name":"Vargas","rarity":2,"element":1,"bb_id":"10011","sbb_id":"",
		"effect_frame":"20:121:1","damage_frame":"26:50:2:2","drop_check_count":1,"move_speed":3,"attack_move_type":1,"back_move_type":1,
		"after_image":1,"skill_move_type":1,"cursor_disp_pos":"0,0","stats":[{"hp":1030,"atk":500,"def":410,"rec":320}]}]`))
	before := forge.ClientAssetRoots()
	forge.SetClientAssetRoots([]string{filepath.Join(dir, "game")})
	overlay.ResetClientUnitsMemoForTest()
	t.Cleanup(func() { forge.SetClientAssetRoots(before); overlay.ResetClientUnitsMemoForTest() })
}

// TestUnitPublication publishes a unit from its last step to the receipt: the client tables it
// changes are written, then the receipt leads to the exact gate, player, gift and announcement;
// the duplicate of the unit is a new draft with its files, under its own id.
func TestUnitPublication(t *testing.T) {
	e := newEnv(t)
	withClientUnits(t, e)
	b := e.owner()
	b.get("/workshop/unit/new?model=10011")
	r := b.post("/workshop/unit/new?model=10011", "/workshop/unit/new", url.Values{"model": {"10011"}, "name": {"Sennie"}, "copy_template": {"1"}})
	if r.code != http.StatusSeeOther {
		t.Fatalf("creation: %d\n%s", r.code, r.body)
	}
	check := b.get("/workshop/1/step/check")
	checkPage(t, "check", check, "As the game shows it", `name="plan"`)
	plan := planRe.FindStringSubmatch(check.body)
	if plan == nil {
		t.Fatalf("no plan to publish:\n%s", check.body)
	}
	form := pageForm(check.body)
	form.Set("plan", plan[1])
	form.Set("contents", "1")
	form.Set("confirm", "1")
	r = b.post("/workshop/1/step/check", "/workshop/publish", form)
	if r.code != http.StatusSeeOther || !strings.HasPrefix(r.loc, "/workshop/published/") {
		t.Fatalf("publication: %d %s\n%s", r.code, r.loc, r.body)
	}
	receipt := b.get(r.loc)
	checkPage(t, "receipt", receipt, "Sennie", `href="/workshop/1/next/gate"`, `href="/workshop/1/next/player"`, "/gifts/new?id=", "kind=unit", "/news/announce?title=Sennie")
	raw, err := os.ReadFile(filepath.Join(e.root, "server", "client_units_workshop.json"))
	if err != nil || !bytes.Contains(raw, []byte("Sennie")) {
		t.Fatalf("client_units_workshop.json: %v %s", err, raw)
	}

	// The gate and the player are chosen here; without the game's catalog, the page says so.
	checkPage(t, "gate", b.get("/workshop/1/next/gate"), "The gates are not known", `href="/operations"`)
	checkPage(t, "player", b.get("/workshop/1/next/player"), "Who receives it?", `name="q"`)
	checkPage(t, "no player", b.get("/workshop/1/next/player?q=nobody"), "No player matches")
	for _, p := range []string{"/workshop/9/next/gate", "/workshop/9/next/player"} {
		if r = b.get(p); r.code != http.StatusNotFound {
			t.Errorf("%s: %d", p, r.code)
		}
	}

	r = b.post("/workshop?tab=published", "/workshop/1/duplicate", url.Values{})
	if r.code != http.StatusSeeOther || r.loc != "/workshop/2/step/identity?done=duplicated" {
		t.Fatalf("duplicate: %d %s\n%s", r.code, r.loc, r.body)
	}
	checkPage(t, "copy", b.get(r.loc), "Sennie (copy)", "Here is the copy, as a draft")
	checkPage(t, "copy ready", b.get("/workshop/2/step/check"), `name="plan"`)
	v := e.viewer()
	if r = v.post("/workshop", "/workshop/1/duplicate", url.Values{}); r.code != http.StatusForbidden {
		t.Errorf("a reader duplicates: %d", r.code)
	}
	if strings.Contains(v.get("/workshop?tab=published").body, "/duplicate") {
		t.Error("a reader sees the button")
	}
}
