package workshop

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/handlers"
	handmission "bfserver/internal/gme/handlers/mission"
	"bfserver/internal/gme/mission"
	"bfserver/internal/overlay"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
)

// TestDungeonKeyLikeBoot checks, on the oracle data, a workshop area and its only dungeon, with a
// key (Metal Key template, uploaded icon, two tiers: 1 key for 970000, 3 keys for 970000 and
// 970001), and its two missions, created as on the pages, validated as ready, published in one go
// (dungeon_key_mst.json, no vortex.json). Then a real startup: key 9000 in the cache, as the emulator
// proof showed it to the client (state 1, 1800 s, last field of the tiers empty); the dungeon out
// of the permanent permits, its missions held by the key, the tile kept; the icon served. A player
// with 4 keys: PermitPlace emits the closed dungeon, without missions; DungeonKeyUse of one key
// opens tier 1 (970000 only, 1800 s); 3 remain. Skips without the data.
func TestDungeonKeyLikeBoot(t *testing.T) {
	o := newOracleWorkshop(t, nil)
	prev := cache.Instance()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		cache.SetInstance(prev)
		gmeboot.SetDirs("", "")
	})
	forge.SetClientArchiveRoot(filepath.Join(o.dir, "archive"))
	gme.SetLogger(quiet)
	handlers.SetLogger(quiet)
	bootPlaces(t, o)
	s := o.s

	// The area (only dungeon: the key one) and the dungeon, its banner and its key icon uploaded.
	zf, err := s.NewForm(ctx, "zone", "100001")
	if err != nil {
		t.Fatal(err)
	}
	zf["name"], zf["order"], zf["parent"] = "Atelier Key Zone", "50000", ""
	zone, err := s.CreateWithFiles(ctx, o.actor, "zone", zf, map[string][]byte{"plate": pngOf(t, 640, 224, 81)})
	if err != nil {
		t.Fatal(err)
	}
	df, err := s.NewFormWith(ctx, "dungeon", "100660", Form{"zone": "197000"})
	if err != nil {
		t.Fatal(err)
	}
	df["name"], df["description"], df["days"] = "Atelier Key Dungeon", "A dungeon opened by a key.", ""
	df["key_template"], df["key_name"] = "1", "Atelier Key"
	df["key_tiers"] = "1:Atelier Parade:970000 / 3:Super Atelier Parade:970000,970001"
	icon := pngOf(t, 102, 102, 82)
	dun, err := s.CreateWithFiles(ctx, o.actor, "dungeon", df, map[string][]byte{"banner": pngOf(t, 640, 224, 83), "key_icon": icon})
	if err != nil {
		t.Fatal(err)
	}
	if dun.Form.Get("key_icon_small") != "metal_king_key_s.png" || dun.Form.Get("key_closed") != "sp_quest_banner_guerrilla_seal.png" {
		t.Fatalf("Metal Key fields: %v", dun.Form)
	}
	for i, model := range []string{"100660", "100661"} {
		mf, err := s.NewFormWith(ctx, "mission", model, Form{"dungeon": "970000"})
		if err != nil {
			t.Fatal(err)
		}
		mf["name"], mf["prerequisite"] = "Atelier Key Lv. "+string(rune('1'+i)), "0"
		if _, err := s.Create(ctx, o.actor, "mission", mf); err != nil {
			t.Fatal(err)
		}
	}
	all, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range all {
		j, err := s.Judge(ctx, d)
		if err != nil || j.Status != VerdictReady {
			t.Fatalf("%s %s: %+v %v", d.Kind, d.Ident, j, err)
		}
	}
	plan, err := s.Plan(ctx)
	if err != nil || plan.Blocked() {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	var paths []string
	for _, c := range plan.Changes {
		paths = append(paths, c.Path)
	}
	if !slices.Contains(paths, "server/mst/dungeon_key_mst.json") || slices.Contains(paths, overlay.PathVortex) {
		t.Fatalf("changes: %v", paths)
	}
	if _, err := s.Publish(ctx, o.actor, plan.Key); err != nil {
		t.Fatal(err)
	}

	// The startup.
	c := bootPlaces(t, o)
	keyIdx := slices.IndexFunc(c.DungeonKeyMst(), func(k packets.DungeonKeyMst) bool { return int32(k.ID) == 9000 })
	if keyIdx < 0 {
		t.Fatal("key 9000 is not in the cache")
	}
	k := c.DungeonKeyMst()[keyIdx]
	if k.Name != "Atelier Key" || int32(k.DungeonID) != 970000 || int32(k.State) != 1 || int32(k.LimitSec) != 1800 ||
		int32(k.PossessionLimit) != 50 || int32(k.DistributeFlag) != 1 || len(k.DistributeDays) != 7 || k.DistributeCount == nil ||
		int32(*k.DistributeCount) != 3 || int32(k.Unk2) != 8 ||
		k.UsagePattern != "1:1:Atelier Parade:970000:/3:1:Super Atelier Parade:970000,970001:" ||
		k.ThumbnailImg != dun.Form.Get("key_icon")+",metal_king_key_s.png" || k.OpenImg != "sp_quest_banner_guerrilla.png" ||
		k.CloseImg != "sp_quest_banner_guerrilla_seal.png" {
		t.Fatalf("cache key: %+v", k)
	}
	vp := c.VortexPermits()
	if vp.Dungeons.Contains(970000) || !vp.KeyGatedMissions.Contains(970000) || !vp.KeyGatedMissions.Contains(970001) ||
		vp.Missions.Contains(970000) || c.VortexHiddenAreas().Contains(197000) || !vp.Areas.Contains(197000) {
		t.Fatal("permit of the key dungeon: it should be held by its key, its tile kept")
	}
	if _, err := os.Stat(filepath.Join(ContentRoot(o.balance), "content", "dungeon_key", dun.Form.Get("key_icon"))); err != nil {
		t.Fatalf("published icon: %v", err)
	}

	// The game: a player with 4 keys.
	gd, err := db.Open(filepath.Join(t.TempDir(), "jeu.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gd.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	c.FillMigrationEnv(env)
	if err := gd.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	prevH, prevG := handlers.TheDb(), gme.TheDb()
	handlers.SetDb(gd)
	gme.SetDb(gd)
	t.Cleanup(func() { handlers.SetDb(prevH); gme.SetDb(prevG) })
	exec := func(sql string, args ...any) db.Result {
		t.Helper()
		res, err := gd.Exec(ctx, sql, args...)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return res
	}
	exec("INSERT INTO gumi_live_users (id, token_hash) VALUES ('g-k1', $1);", account.Sha256Hex("tok-k1"))
	exec("INSERT INTO user_info (id, gumi_user_id, device_id, username, level, tutorial_end_flag, karma, gems) VALUES ('k1', 'g-k1', '', 'x', 100, 1, 0, 0);")
	exec("INSERT INTO user_dungeon_keys (user_id, dungeon_key_id, possession, last_receipt_day, active_type) VALUES ('k1', 9000, 4, 0, 0);")
	who := gme.UserIdentity{GumiUserID: "g-k1", UserID: "k1"}
	permit, err := mission.BuildPermitPlace(ctx, gd, who)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(permit, `{"MHx05sXt":"970000","C1vG0iKh":"1"}`) || strings.Contains(permit, `"j28VNcUW":"970000"`) {
		t.Fatalf("PermitPlace, closed: want the dungeon without countdown or mission")
	}
	body := `{"IKqx1Cn9":[{"h7eY3sAK":"k1","iN7buP2h":"g-k1","iN7buP1i":"tok-k1"}],"xki65BPq":[{"phe9Ta54":"1","16KMNJLb":"9000"}]}`
	var res handlers.HandleResult
	if err := handlers.Catch(func() error {
		var err error
		res, err = handmission.DungeonKeyUse(ctx, handlers.NewSession("test"), body)
		return err
	}); err != nil || res.IsError() {
		t.Fatalf("DungeonKeyUse: %+v %v", res, err)
	}
	out := res.SuccessJSON
	if !strings.Contains(out, `"j28VNcUW":"970000"`) || strings.Contains(out, `"j28VNcUW":"970001"`) ||
		!strings.Contains(out, `"MHx05sXt":"970000","C1vG0iKh":"1","qY49LBjw":"1800"`) {
		t.Fatalf("DungeonKeyUse, tier 1: %s", out)
	}
	if n := exec("SELECT possession FROM user_dungeon_keys WHERE user_id = 'k1' AND dungeon_key_id = 9000;").At(0).Int64("possession"); n != 3 {
		t.Fatalf("keys left: %d", n)
	}
	_ = zone
}
