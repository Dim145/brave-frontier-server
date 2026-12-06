package overlay

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"bfserver/internal/archive"
	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/summon"
	"bfserver/internal/util"
)

// The obtention batches (data/game/couches/obtention-2026-11-13, scripts/obtain.py; under
// data/game/layers/obtain-… with English names since 2026-12-06, see cachetest.Layer): the
// "Rare Summon: New Heroes" gate and the EU offers of the permanent Bazaar, on the batch of
// units in service (unites-2026-11-13c). No new code: files the overlay can already
// override (gacha_mst, gacha_category_mst, gacha.json, event_exchange.json).
const obtainGate = 30000

// obtainBatch is an obtention batch, the units batch it is built on, the expected size of
// its pool and the number of its Bazaar offers; mustHave: the units the gate must pull.
type obtainBatch struct {
	dir, units   string
	pool, offers int
	mustHave     []uint32 // units that must be in the pool
}

var obtainBatches = []obtainBatch{
	{"data/game/couches/obtention-2026-11-13", "data/game/couches/unites-2026-11-13c/lot-3-unites.json", 170, 95, nil},
}

// obtainFiles returns the overlay files the two batches carry, and the manifest.
func obtainFiles(t *testing.T, l obtainBatch) (map[string]string, obtainManifest) {
	t.Helper()
	obtainDir := layerPath(l.dir)
	files := map[string]string{}
	units, err := os.ReadFile(layerPath(l.units))
	if err != nil {
		t.Skip(err)
	}
	files["server/client_units.json"] = string(units)
	// scripts/obtain.py names its batches batch-1-gate.json and batch-2-bazaar.json since 2026-12-06.
	for _, names := range [][2]string{{"batch-1-gate.json", "lot-1-portail.json"}, {"batch-2-bazaar.json", "lot-2-bazar.json"}} {
		b, err := os.ReadFile(filepath.Join(obtainDir, names[0]))
		if err != nil {
			b, err = os.ReadFile(filepath.Join(obtainDir, names[1]))
		}
		if err != nil {
			t.Skip(err)
		}
		var env Envelope
		if err := json.Unmarshal(b, &env); err != nil {
			t.Fatalf("%s: %v", names[0], err)
		}
		for p, raw := range env.Files {
			files[p] = string(raw)
		}
	}
	var m obtainManifest
	b, err := os.ReadFile(filepath.Join(obtainDir, "MANIFEST.json"))
	if err != nil {
		b, err = os.ReadFile(filepath.Join(obtainDir, "MANIFESTE.json"))
	}
	if err != nil {
		t.Skip(err)
	}
	if err := json.Unmarshal(englishManifestKeys(t, b), &m); err != nil {
		t.Fatal(err)
	}
	return files, m
}

type obtainManifest struct {
	Gate struct {
		Grid map[string]float64 `json:"grid"`
		Pool []struct {
			ID     uint32 `json:"id"`
			Rarity int32  `json:"rarity"`
		} `json:"pool"`
	} `json:"gate"`
	Bazaar struct {
		Offers []struct {
			ID     string `json:"id"`
			Target int32  `json:"target_id"`
			Price  int32  `json:"price"`
		} `json:"offers"`
	} `json:"bazaar"`
}

// oldManifestKeys: the French keys of the manifest of scripts/obtain.py before 2026-12-06.
var oldManifestKeys = map[string]string{"portail": "gate", "grille": "grid", "bassin": "pool", "rarete": "rarity",
	"bazar": "bazaar", "offres": "offers"}

// englishManifestKeys rewrites the French keys of an old manifest under their English names.
func englishManifestKeys(t *testing.T, b []byte) []byte {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			out := make(map[string]any, len(x))
			for k, e := range x {
				if n, ok := oldManifestKeys[k]; ok {
					k = n
				}
				out[k] = walk(e)
			}
			return out
		case []any:
			for i := range x {
				x[i] = walk(x[i])
			}
		}
		return v
	}
	out, err := json.Marshal(walk(v))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// bootObtain runs a real startup on the oracle's data and this overlay, in the order of
// cmd/bfserver (tables, published units, archives, rotation, events).
func bootObtain(t *testing.T, overlay map[string]string) {
	t.Helper()
	dir, f := oracleLayout(t, overlay)
	prev := cache.Instance()
	forge.ResetClientUnitsForTest()
	forge.SetClientAssetRoots([]string{filepath.Join(dir, "game_content")})
	forge.SetClientArchiveRoot(filepath.Join(dir, "archive"))
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		forge.SetClientAssetRoots(nil)
		archive.UnitArchiverInstance().Setup(f.Server(), archive.Options{BaseDir: dir, Log: quiet})
		summon.LoadSummonRotation(filepath.Join(dir, "archive"))
		cache.SetInstance(prev)
	})
	bootOracle(t, dir, f)
	bootEvents(t, filepath.Join(dir, "archive"))
}

// TestObtainBatchesLikeBoot checks that without the batches, nothing changes (no gate 30000,
// no tile 30, no offer 8-6-…); with them, the gate is on the rail at 5 gems, its pool is
// the manifest's and names only units given by the archive, the pull (fixed randomness)
// follows the rarity grid without leaving the pool, ten pulls cost 50 gems, and the EU
// offers sell at the permanent Bazaar (token taken, unit received, limit held).
func TestObtainBatchesLikeBoot(t *testing.T) {
	for _, l := range obtainBatches {
		t.Run(filepath.Base(l.dir), func(t *testing.T) { obtainBatchLikeBoot(t, l) })
	}
}

func obtainBatchLikeBoot(t *testing.T, l obtainBatch) {
	files, m := obtainFiles(t, l)

	t.Run("without the batches", func(t *testing.T) {
		bootObtain(t, map[string]string{"server/client_units.json": files["server/client_units.json"]})
		if _, ok := archive.GachaArchiverInstance().Lookup(obtainGate); ok {
			t.Fatal("gate 30000 present without its batch")
		}
		if summon.IsOnSummonRail(obtainGate, false) {
			t.Fatal("gate 30000 on the rail without its batch")
		}
		for _, o := range events.EventExchangeCatalog() {
			if o.TokenID == 8 && o.RewardType == 6 && o.TargetID >= 700000 && o.TargetID < 800000 {
				t.Fatalf("EU offer without the batch: %+v", o)
			}
		}
	})

	t.Run("with the batches", func(t *testing.T) {
		bootObtain(t, files)
		for _, p := range []string{PathGachaMst, PathGachaCategory, PathGacha, PathEventExchange} {
			spec, _ := Lookup(p)
			if spec.Kind.ID == KindMst {
				if st, ok := forge.GetMstStatus(spec.Table); !ok || !st.Applied {
					t.Errorf("%s: %+v", p, st)
				}
			} else if st, ok := forge.GetArchiveStatus(spec.Archive); !ok || !st.Applied || len(st.Rejected) > 0 {
				t.Errorf("%s: %+v", p, st)
			}
		}
		rec, ok := archive.GachaArchiverInstance().Lookup(obtainGate)
		if !ok {
			t.Fatal("gate 30000 missing")
		}
		var info = archive.GachaArchiverInstance().PopulateAllPackets()
		gems := -1
		for _, g := range info {
			if uint32(int32(g.ID)) == obtainGate {
				gems = int(uint32(g.Gems))
			}
		}
		if gems != 5 {
			t.Fatalf("price: %d gems", gems)
		}
		if !summon.IsOnSummonRail(obtainGate, false) {
			t.Fatal("gate 30000 off the rail")
		}
		// At most ten pulls per request (FeatureCheck multisummon, default 1), at the price of
		// one pull each: the computation of GachaAction.
		if !cache.Instance().Feature().MultiSummon || summon.KMaxSummonsPerRequest != 10 {
			t.Fatal("multi-summon disabled")
		}
		if cost := int64(uint32(gems)) * int64(summon.KMaxSummonsPerRequest); cost != 50 {
			t.Fatalf("ten pulls: %d gems", cost)
		}

		// The pool: the manifest's, each unit giveable.
		rarity := map[uint32]int32{}
		for _, u := range m.Gate.Pool {
			rarity[u.ID] = u.Rarity
		}
		if len(rec.Pool) != len(m.Gate.Pool) || len(rec.Pool) != l.pool {
			t.Fatalf("pool: %d units, manifest %d", len(rec.Pool), len(m.Gate.Pool))
		}
		for _, u := range l.mustHave {
			if _, ok := rarity[u]; !ok {
				t.Fatalf("unit %d missing from the pool", u)
			}
		}
		for _, p := range rec.Pool {
			if _, ok := rarity[uint32(p.UnitID)]; !ok {
				t.Fatalf("unit %d not in the manifest", p.UnitID)
			}
			if _, ok := archive.UnitArchiverInstance().Lookup(uint32(p.UnitID)); !ok {
				t.Fatalf("unit %d missing from the archive", p.UnitID)
			}
			if _, ok := gme.FromArchivedUnit(uint32(p.UnitID), 1); !ok {
				t.Fatalf("unit %d: FromArchivedUnit refuses", p.UnitID)
			}
		}

		// The pull, fixed randomness: 20,000 pulls in packs of ten, shares by rarity within
		// 0.8 point of the grid, no unit outside the pool.
		util.SeedRandomEngine(94, 2026, 1113)
		counts := map[int32]int{}
		drawn := map[uint32]int{}
		const n = 20000
		for i := 0; i < n/10; i++ {
			got := archive.GachaArchiverInstance().SummonFrom(&rec, 10)
			if len(got) != 10 {
				t.Fatalf("%d units for ten pulls", len(got))
			}
			for _, u := range got {
				r, ok := rarity[u]
				if !ok {
					t.Fatalf("unit %d not in the pool", u)
				}
				counts[r]++
				drawn[u]++
			}
		}
		// The gate pulls each of the wanted units (mustHave).
		for _, u := range l.mustHave {
			if drawn[u] == 0 {
				t.Errorf("unit %d never pulled in %d pulls", u, n)
			}
		}
		for k, want := range m.Gate.Grid {
			r, _ := strconv.Atoi(k)
			got := 100 * float64(counts[int32(r)]) / n
			if math.Abs(got-want) > 0.8 {
				t.Errorf("rarity %d: %.2f %%, table %.1f %%", r, got, want)
			}
		}

		// The permanent Bazaar: the batch's offers, then a purchase.
		byID := map[string]events.ExchangeOffer{}
		for _, o := range events.EventExchangeCatalog() {
			byID[o.ID] = o
		}
		if len(m.Bazaar.Offers) != l.offers {
			t.Fatalf("%d offers in the manifest", len(m.Bazaar.Offers))
		}
		for _, want := range m.Bazaar.Offers {
			o, ok := byID[want.ID]
			if !ok || o.TokenID != 8 || o.Price != want.Price || o.Limit != 1 || o.TargetID != want.Target || events.IsRotatingToken(o.TokenID) {
				t.Fatalf("offer %s: %+v", want.ID, o)
			}
		}
		offer := byID[m.Bazaar.Offers[0].ID]
		d := testDB(t)
		ctx := context.Background()
		for _, q := range []string{"INSERT INTO gumi_live_users (id) VALUES ('g-u94');",
			"INSERT INTO user_info (id, gumi_user_id, device_id, username, level) VALUES ('u94', 'g-u94', '', 'u94', 100);",
			"INSERT INTO user_event_tokens (user_id, token_id, count) VALUES ('u94', '8', 10000);"} {
			if _, err := d.Exec(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		id := gme.UserIdentity{GumiUserID: "g-u94", UserID: "u94"}
		buy := func() string {
			var why string
			if err := db.RunInTx(ctx, d, func(tx *db.Tx) error {
				var granted gme.GrantedRewards
				var err error
				why, err = events.PurchaseExchange(ctx, tx, id, offer, 1, false, &granted)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return why
		}
		if why := buy(); why != "" {
			t.Fatalf("purchase refused: %s", why)
		}
		if why := buy(); why == "" {
			t.Fatal("limit 1 exceeded")
		}
		rows, err := d.Exec(ctx, "SELECT count FROM user_event_tokens WHERE user_id = 'u94' AND token_id = '8';")
		if err != nil || rows.Empty() || rows.At(0).Int32("count") != 10000-offer.Price {
			t.Fatalf("tokens after purchase: %v", err)
		}
		rows, err = d.Exec(ctx, "SELECT count(*) AS n FROM user_units WHERE user_id = 'u94' AND unit_id = $1;", offer.TargetID)
		if err != nil || rows.Empty() || rows.At(0).Int32("n") != 1 {
			t.Fatalf("unit %d not received: %v", offer.TargetID, err)
		}
	})
}
