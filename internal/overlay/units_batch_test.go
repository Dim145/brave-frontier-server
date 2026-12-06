package overlay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
)

// TestUnitsBatchLikeBoot (extension X10) runs a real startup on the oracle data, without a file
// (the image archive, nothing moves) then with the units batch of the layers: its units are
// published to the client, its records are added to the units archive and can be given, the
// pools that the game composes on its own (All) do not move, and the dry-run verdict agrees
// with the startup. Skipped without the data or without the batch (data/, outside git).
//
// The batch of 2026-11-13 (without texts or evolutions in rows) and the one replacing it
// (unites-2026-11-13b: the same, plus these rows): with either one, the server publishes the
// texts of each unit (F_UNIT_COMMENT_MST, without which fusion crashes the client) and the 127
// evolutions the client can follow; 34 are left out.
//
// The batch unites-2026-11-13c (the same, plus 28 Omni, 23 units the client already knows, the
// extra skill of 750257 and the English texts): 148 evolutions published, 13 left out; the unit
// row of 750257 fixed on the server and client sides, its skill published; the texts of the
// skills the client already has, replaced in its table.
func TestUnitsBatchLikeBoot(t *testing.T) {
	for _, c := range []struct {
		path              string
		evoAdded, evoLeft int
	}{
		{"data/game/couches/unites-2026-11-13/lot-2-unites.json", 127, 34},
		{"data/game/couches/unites-2026-11-13b/lot-2b-unites.json", 127, 34},
		{"data/game/couches/unites-2026-11-13c/lot-3-unites.json", 148, 13},
	} {
		t.Run(filepath.Base(c.path), func(t *testing.T) { unitsBatchLikeBoot(t, c.path, c.evoAdded, c.evoLeft, nil) })
	}
}

// publishedRow returns the row of a table published to the client, searched in all its parts.
func publishedRow(t *testing.T, tb forge.ClientTableInfo, aesKey, col, id string) map[string]string {
	t.Helper()
	for i := int32(1); i <= tb.FileCount; i++ {
		data, file, ok := forge.ClientUnitPart(tb.PartName(i))
		if !ok {
			t.Fatalf("%s: part %d missing", tb.ID, i)
		}
		if file != "" {
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			data = b
		}
		rows, err := forge.DecodeClientPart(data, aesKey)
		if err != nil {
			t.Fatalf("%s: part %d: %v", tb.ID, i, err)
		}
		for _, raw := range rows {
			var r map[string]string
			if json.Unmarshal(raw, &r) == nil && r[col] == id {
				return r
			}
		}
	}
	return nil
}

// layerPath resolves a path of the tables of these tests: one under data/game/couches/ (a layer of the
// data scripts, under its name before 2026-12-06) through cachetest.Layer, which prefers the layer under its
// new name in data/game/layers/; any other one under the repository root.
func layerPath(p string) string {
	if rel, ok := strings.CutPrefix(p, "data/game/couches/"); ok {
		return cachetest.Layer(rel)
	}
	return filepath.Join(cachetest.Root(), p)
}

func unitsBatchLikeBoot(t *testing.T, path string, evoAdded, evoLeft int, extra func(*testing.T, unitsBatchBoot)) {
	batch, err := os.ReadFile(layerPath(path))
	if err != nil {
		t.Skip(err)
	}
	var doc struct {
		Units   []string `json:"units"`
		Archive []struct {
			ID uint32 `json:"id"`
		} `json:"archive"`
		Items []string `json:"items"` // items published to the client (2026-11-14)
	}
	if err := json.Unmarshal(batch, &doc); err != nil || len(doc.Archive) == 0 {
		t.Fatalf("unreadable batch: %v", err)
	}
	var srv *cache.ServerCache
	boot := func(t *testing.T, overlay map[string]string) (*archive.UnitArchiver, *Service) {
		dir, f := oracleLayout(t, overlay)
		forge.ResetClientUnitsForTest()
		forge.SetClientAssetRoots([]string{filepath.Join(dir, "game_content")})
		forge.SetClientArchiveRoot(filepath.Join(dir, "archive"))
		t.Cleanup(func() {
			forge.SetBalanceRoot("")
			forge.FinishMstLoads()
			forge.ResetClientUnitsForTest()
			forge.SetClientAssetRoots(nil)
			// The archiver is a singleton: it restarts from the image for the following tests.
			archive.UnitArchiverInstance().Setup(f.Server(), archive.Options{BaseDir: dir, Log: quiet})
		})
		c := cache.New()
		srv = c
		if err := c.Setup(f.Server(), cache.Options{BaseDir: dir, Log: quiet, Forge: forge.CacheHooks(),
			Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
			t.Fatal(err)
		}
		forge.FinishMstLoads()
		a := archive.UnitArchiverInstance()
		a.Setup(f.Server(), archive.Options{BaseDir: dir, Forge: forge.ArchiveHooks(), Log: quiet})
		a.ApplyBalanceStats(c.BalanceTunedUnits())
		return a, New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"),
			ArchiveRoot: filepath.Join(dir, "archive"), DB: testDB(t), Log: quiet})
	}
	// A record of a published unit (batch 13c also has units the client already knows).
	first := doc.Archive[0].ID
	for _, r := range doc.Archive {
		if slices.Contains(doc.Units, strconv.FormatUint(uint64(r.ID), 10)) {
			first = r.ID
			break
		}
	}

	// Without a file: the image archive.
	a, _ := boot(t, map[string]string{"server/rules.json": `{"format": 1}`})
	if len(a.All()) != 2260 || a.AddedCount() != 0 || a.Contains(first) || !forge.ClientLacksUnit(first) {
		t.Fatalf("without a file: %d units, %d added, %d givable: %v", len(a.All()), a.AddedCount(), first, a.Contains(first))
	}

	// With the batch.
	a, s := boot(t, map[string]string{PathClientUnits: string(batch)})
	st := forge.GetClientUnitsStatus()
	if !st.Applied || st.Error != "" || len(st.Units) != len(doc.Units) || st.Archive != len(doc.Archive) {
		t.Fatalf("with the batch: applied %v, %q, %d unit(s), %d record(s)", st.Applied, st.Error, len(st.Units), st.Archive)
	}
	if a.AddedCount() != len(doc.Archive) || len(a.All()) != 2260 || len(a.Givable()) != 2260+len(doc.Archive) {
		t.Fatalf("archive: %d added, All %d, Givable %d", a.AddedCount(), len(a.All()), len(a.Givable()))
	}
	for _, r := range doc.Archive {
		unit, ok := archive.FromArchivedUnit(r.ID, 1)
		if !ok || uint32(unit.UnitID) != r.ID || unit.BaseHp == 0 || unit.UnitLvl != 1 {
			t.Fatalf("unit %d: cannot be given (%v, %+v)", r.ID, ok, unit)
		}
		// Fix E24: givable, hence known to the client.
		if forge.ClientLacksUnit(r.ID) {
			t.Fatalf("unit %d: givable, but the client does not know it", r.ID)
		}
	}
	// What the client downloads: the parts of the published tables.
	parts, size := 0, int64(0)
	for _, tb := range st.Tables {
		for i := int32(1); i <= tb.FileCount; i++ {
			data, file, ok := forge.ClientUnitPart(tb.PartName(i))
			if !ok {
				t.Fatalf("%s: part %d missing", tb.ID, i)
			}
			parts++
			if file != "" {
				info, err := os.Stat(file)
				if err != nil {
					t.Fatal(err)
				}
				size += info.Size()
			} else {
				size += int64(len(data))
			}
		}
		t.Logf("%s: version %d, %d part(s), %d more row(s)", tb.ID, tb.Version, tb.FileCount, tb.Added)
	}
	t.Logf("the client downloads %d part(s), %d bytes, for %d published unit(s) and %d record(s)", parts, size, len(st.Units), st.Archive)

	// The texts of each unit, and the evolutions the client can follow (710015 -> 710016).
	added := map[string]forge.ClientTableInfo{}
	for _, tb := range st.Tables {
		added[tb.ID] = tb
	}
	evoOK := added["F_UNIT_EVO_MST"].Added == evoAdded && st.EvoLeft == evoLeft
	if evoAdded < 0 {
		// The 161 evolutions of batch 5, published or left out: an item material in items is
		// known to the client, its evolutions go from left out to published.
		evoOK = added["F_UNIT_EVO_MST"].Added+st.EvoLeft == 161 && st.EvoLeft <= 11
	}
	if added["F_UNIT_COMMENT_MST"].Added != len(doc.Units) || !evoOK {
		t.Fatalf("texts and evolutions: %+v, %+v, %d left", added["F_UNIT_COMMENT_MST"], added["F_UNIT_EVO_MST"], st.EvoLeft)
	}
	t.Logf("evolutions: %d published, %d left", added["F_UNIT_EVO_MST"].Added, st.EvoLeft)
	evo := added["F_UNIT_EVO_MST"]
	data, _, ok := forge.ClientUnitPart(evo.PartName(evo.FileCount))
	rows, err := forge.DecodeClientPart(data, "R9IryC5v")
	found := false
	for _, raw := range rows {
		var r map[string]string
		if json.Unmarshal(raw, &r) == nil && r["pn16CNah"] == "710015" && r["74VFwuTd"] == "710016" {
			found = true
		}
	}
	if !ok || err != nil || !found {
		t.Fatalf("evolution 710015 -> 710016 is not in the table published to the client (%v, %v)", ok, err)
	}

	b := unitsBatchBoot{path: path, st: st, added: added, srv: srv, evoRows: rows, items: doc.Items}
	if strings.Contains(path, "13c") {
		extraSkill750257(t, b)
	}
	if extra != nil {
		extra(t, b) // the checks specific to a batch
	}

	// The dry-run verdict agrees with the startup.
	got := s.VerdictNow(PathClientUnits)
	if got.Status != VerdictOK || !strings.Contains(inEN(got.Summary), "records added to the unit archive") {
		t.Fatalf("dry-run verdict: %+v", got)
	}
	// Items published to the client (2026-11-14): counted when the batch has some, never
	// otherwise.
	items := strconv.Itoa(len(doc.Items)) + " items published to the client"
	if len(doc.Items) == 1 {
		items = "1 item published to the client"
	}
	if (len(doc.Items) > 0) != strings.Contains(inEN(got.Summary), items) || (len(doc.Items) == 0 && (strings.Contains(inEN(got.Summary), "item published to the client") || strings.Contains(inEN(got.Summary), "items published to the client"))) {
		t.Fatalf("dry-run verdict, items: %+v", got)
	}
}

// unitsBatchBoot is what unitsBatchLikeBoot sees after the startup with a batch, for the checks
// specific to that batch: the publication state, the tables published to the client, the
// server cache, the rows of the last part of the published evolutions, the batch items.
type unitsBatchBoot struct {
	path    string
	st      forge.ClientUnitsStatus
	added   map[string]forge.ClientTableInfo
	srv     *cache.ServerCache
	evoRows []json.RawMessage
	items   []string
}

// extraSkill750257 checks the extra skill of 750257 (batch unites-2026-11-13c and its
// successors).
func extraSkill750257(t *testing.T, b unitsBatchBoot) {
	t.Helper()
	// The extra skill of 750257: its unit row fixed, on the server side as on the client
	// side, and the skill published.
	if r := publishedRow(t, b.added["F_UNIT_MST"], "7nL1WTUb", "pn16CNah", "750257"); r == nil || r["cP83zNsv"] != "750257" {
		t.Fatalf("750257: published unit row %v", r)
	}
	if r := publishedRow(t, b.added["F_EXTRA_PASSIVE_SKILL_MST"], "PDGK5sk3", "cP83zNsv", "750257"); r == nil || r["0nxpBDz2"] != "Summoning Memories" {
		t.Fatalf("750257: published extra skill %v", r)
	}
	found := false
	for _, u := range b.srv.UnitMst() {
		if u.ID == 750257 {
			found = u.ExtraPassiveSkillID == 750257
		}
	}
	if !found {
		t.Fatal("750257: server's unit_mst without its extra skill")
	}
	// The texts of a row the client already has: replaced in its table.
	ls := b.added["F_LEADER_SKILL_MST"]
	if r := publishedRow(t, ls, "HGYZ1Ag5", "oS3kTZ2W", "1711"); ls.Replaced == 0 || r == nil || r["dJPf9a5v"] != "Blazing Ballista" {
		t.Fatalf("11126: published leader skill %v (%+v)", r, ls)
	}
	t.Logf("texts replaced: %d skill(s), %d leader, %d extra",
		b.added["F_SKILL_MST"].Replaced, ls.Replaced, b.added["F_EXTRA_PASSIVE_SKILL_MST"].Replaced)
}
