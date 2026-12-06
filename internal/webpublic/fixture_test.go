package webpublic

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
	"bfserver/internal/web"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// wednesday is Wednesday 2026-11-11, 11:11 UTC, in the game week of Monday the 9th.
var wednesday = time.Date(2026, 11, 11, 11, 11, 0, 0, time.UTC)

// fixture is a site on a small hand-written data set.
type fixture struct {
	t        *testing.T
	site     *Site
	now      time.Time
	stored   []StoredText
	posts    []Post
	rules    []forge.ScheduleRule
	closed   map[int32]bool // missions that a window closes (where to get it)
	status   int            // status reads (database)
	texts    int            // text reads (database)
	finds    int            // lookups of an image file (under findMu: Find runs in parallel)
	findMu   sync.Mutex
	textsErr error
	dir      string
}

func strp(s string) *string { return &s }

// fixtureSources: six gates (featured, rotation, rail, honor, ticket, empty), seven named
// units, two events.
func (f *fixture) sources() catalog.Sources {
	week := gme.GameWeekAt(wednesday.Unix())
	return catalog.Sources{
		Now: func() time.Time { return wednesday },
		Units: []packets.UnitMst{
			{ID: 10017, UnitName: "Vargas", Rarity: 5, Element: 1, Cost: 12, MaxLv: 80, MaxHp: 4000, MaxAtk: 1500, MaxDef: 1200, MaxRec: 1000},
			{ID: 860217, UnitName: "Vargas, Fire God", Rarity: 7, Element: 1, Cost: 30, MaxLv: 120, MaxHp: 7000, MaxAtk: 2600, MaxDef: 2100, MaxRec: 1900},
			{ID: 20017, UnitName: "Selena <b>", Rarity: 5, Element: 2, MaxHp: 3800, MaxAtk: 1400, MaxDef: 1300, MaxRec: 1500},
			{ID: 30017, UnitName: "Lance", Rarity: 3, Element: 3, Cost: 4, MaxHp: 2500, MaxAtk: 900, MaxDef: 9999, MaxRec: 700},
			{ID: 40017, UnitName: "Eze", Rarity: 8, Element: 4, Cost: 45, MaxHp: 7600, MaxAtk: 3000, MaxDef: 2300, MaxRec: 2100},
			{ID: 50605, UnitName: "Lucius", Rarity: 6, Element: 5, MaxHp: 6000, MaxAtk: 2000, MaxDef: 2000, MaxRec: 2000},
			{ID: 60017, UnitName: "Magress", Rarity: 4, Element: 6, MaxHp: 3000, MaxAtk: 1000, MaxDef: 1500, MaxRec: 600},
			{ID: 77, UnitName: ""},
			{ID: 70017, UnitName: "MST_UNIT_70017_NAME", Rarity: 2, Element: 1}, // translation key left as is
		},
		Areas: []packets.AreaMst{{AreaID: 100, Name: "Mistral", LandID: 1}},
		Dungeons: []packets.DungeonMst{{DungeonID: 1000, Name: "Adventurer's Prairie", AreaID: 100, LandID: 1},
			{DungeonID: 9000, Name: "Metal Parade", LandID: 99}, {DungeonID: 9001, Name: "Temple", LandID: 99}, {DungeonID: 9002, Name: "Jewel Parade", LandID: 99}},
		Missions: []packets.MissionMst{{ID: 1001, NameKey: "Leaving Home", EnergyUse: 3, LandID: 1, AreaID: 100, DungeonID: 1000},
			{ID: 9100, NameKey: "Metal Slimes", EnergyUse: 10, LandID: 99, DungeonID: 9000}},
		Gates: []catalog.GateSource{
			{Info: packets.GachaInfoMst{ID: 16920, Name: "Uprising Summon", Gems: 5,
				CaptionMsg: "[<color=1:2:3>Uprising</color>]<br>Rates up for <b>heroes</b>!<br>7★ Vargas<br>Until {featured_until}"},
				Record: packets.GachaRecord{ID: 16920, Banner: strp("banner_16920.png"), Pool: []packets.GachaPull{
					{UnitID: 860217, Weight: 1, Name: "Vargas, Fire God"}, {UnitID: 10017, Weight: 3, Name: "Vargas"},
					{UnitID: 99999, Weight: 4, Name: "Mystery"}}}},
			{Info: packets.GachaInfoMst{ID: 11300, Name: "VA4 Thunder"},
				Record: packets.GachaRecord{ID: 11300, Pool: []packets.GachaPull{{UnitID: 40017, Weight: 1, Name: "Eze"}}}},
			{Info: packets.GachaInfoMst{ID: 2000, Name: "Rare Summon", Gems: 5},
				Record: packets.GachaRecord{ID: 2000, Pool: []packets.GachaPull{{UnitID: 30017, Weight: 3, Name: "Lance"},
					{UnitID: 20017, Weight: 1, Name: "Selena <b>"}, {UnitID: 60017, Weight: 4, Name: "MST_UNIT_60017_NAME"}}}},
			{Info: packets.GachaInfoMst{ID: 1000, Name: "Honor Summon", FriendPoints: 200},
				Record: packets.GachaRecord{ID: 1000, Pool: []packets.GachaPull{{UnitID: 30017, Weight: 1, Name: "Lance"}}}},
			{Info: packets.GachaInfoMst{ID: 3000, Name: "Ticket Gate"},
				Record: packets.GachaRecord{ID: 3000, Pool: []packets.GachaPull{{UnitID: 50605, Weight: 1, Name: "Lucius"}}}},
			{Info: packets.GachaInfoMst{ID: 4000, Name: "Empty Gate"}, Record: packets.GachaRecord{ID: 4000}},
		},
		Tiles: []packets.GachaCategory{{ID: 1, DispOrder: 1, GachaIDList: "2000,1000,4000"}},
		Rotation: summon.RotationConfig{FirstWeek: "2026-10-26", GraceSeconds: 900,
			Pool: []summon.RotationEntry{{Gate: 16920}, {Gate: 11300}}},
		Events: events.EventRotationConfig{FirstWeek: "2026-10-26", GraceSeconds: 900, Events: []events.RotationEvent{
			{Name: "Gods", Token: 48, Payouts: []events.EventPayout{{Mission: 1001, Amount: 10, Mode: "each"}}, Offers: 2},
			{Name: "Summer", Token: 50},
		}},
		Tokens: []packets.EventTokenInfo{{TokenID: 48, Name: "God Token"}, {TokenID: 50, Name: "Sun Coin"}},
		Live: catalog.Live{
			FeaturedGates: func(w int64) []uint32 {
				if (w-week)%2 == 0 {
					return []uint32{16920}
				}
				return []uint32{11300}
			},
			FeaturedEvent: func(w int64) (int, bool) { return int(((w-week)%2 + 2) % 2), true },
			VortexDay: func(day int) []int32 {
				switch day {
				case 2: // Wednesday
					return []int32{9000}
				case 5:
					return []int32{9002}
				}
				return nil
			},
			VortexAlways: func() []int32 { return []int32{9001} },
			SelectorPool: func(int64) []int32 { return []int32{50605} },
			Schedules:    func() []forge.ScheduleRule { return f.rules },
		},
	}
}

func unitTables() catalog.UnitTables {
	return catalog.UnitTables{
		Units: []packets.UnitMst{
			{ID: 10017, LeaderSkillID: 100, SkillID: 200},
			{ID: 860217, LeaderSkillID: 101, SkillID: 201, ExtraSkillID: 202, UltimateSkillID: 203, ExtraPassiveSkillID: 300},
		},
		Skills: []packets.SkillMst{{ID: 200, SkillName: "Flare Ride", Description: "5 combo Fire attack"},
			{ID: 201, SkillName: "Ragna Break", Description: "15 combo<br>Fire attack"}, {ID: 202, SkillName: "Helios Vanguard", Description: "20 combo"},
			{ID: 203, SkillName: "Ardent Flare Ride", Description: "26 combo"}},
		Leaders:  []packets.LeaderSkillMst{{LeaderSkillID: 100, Name: "Fire Spirit's Power", Description: "25% boost"}, {LeaderSkillID: 101, Name: "Eidolon", Description: "50% boost"}},
		Extras:   []packets.ExtraPassiveSkillMst{{ID: 300, SkillName: "Heartfelt Flame", Description: "MST_EXTRAPASSIVESKILL_300_DESCRIPTION"}},
		Evos:     []packets.UnitEvoMst{{UnitID: 10017, EvoUnitID: 860217}},
		Comments: []packets.UnitCommentMst{{UnitID: 860217, Description: "A swordsman of <Agni>."}},
		Offers: []events.ExchangeOffer{
			{ID: "48-6-10017", TokenID: 48, Name: "Vargas", Price: 2000, Limit: 1, RewardType: 6, TargetID: 10017, Quantity: 1},
			{ID: "48-4-20000", TokenID: 48, Name: "Cure", Price: 25, Limit: 5, RewardType: 4, TargetID: 20000, Quantity: 1},
			{ID: "50-6-50605", TokenID: 50, Name: "Lucius", Price: 1500, Limit: 2, RewardType: 6, TargetID: 50605, Quantity: 1},
		},
	}
}

// obtainTables returns where to get units, outside gates and Bazaar. Magress is captured in
// the Vortex (on Wednesday) and on the map, Vargas on the map; Lucius is the first-clear
// reward of "Leaving Home"; Lance comes from the login campaign and from a Brave Points tier.
func (f *fixture) obtainTables() catalog.ObtainTables {
	return catalog.ObtainTables{
		Captures: func() func(int32) []catalog.Capture {
			return func(mission int32) []catalog.Capture {
				switch mission {
				case 1001:
					return []catalog.Capture{{Unit: 60017, Percent: 40}, {Unit: 10017, Percent: 15}}
				case 9100:
					return []catalog.Capture{{Unit: 60017, Percent: 80}}
				}
				return nil
			}
		},
		Rewards: func() []catalog.UnitReward {
			return []catalog.UnitReward{
				{Kind: catalog.RewardFirstClear, Unit: 50605, Count: 1, Mission: 1001},
				{Kind: catalog.RewardLogin, Unit: 30017, Count: 2, Day: 4},
				{Kind: catalog.RewardPoints, Unit: 30017, Count: 1, Cost: 650, Milestone: true, Title: "Lance"},
				{Kind: catalog.RewardPoints, Unit: 30017, Count: 3, Cost: 1200, Title: "Lance"},
			}
		},
		Closed: func(int64) func(int32) bool { return func(mission int32) bool { return f.closed[mission] } },
		Live: catalog.MissionLive{
			Archived: func(int32) bool { return true },
			Vortex: func() catalog.VortexSources {
				var src catalog.VortexSources
				src.Day[2], src.Day[5], src.Always = []int32{9000}, []int32{9002}, []int32{9001}
				return src
			},
		},
	}
}

// dailyTables returns four described tasks; Wednesday offers Quest Explorer, Vortex Venturer
// and Power Up, the other days Arena Victory and Power Up.
func dailyTables() catalog.DailyTables {
	today := gme.GameDayAt(wednesday.Unix())
	return catalog.DailyTables{
		Rows: []packets.DailyTaskMst{
			{Key: "AV", Title: "Arena Victory", Desc: "Achieve 3 Victories in The Arena ", TaskCount: 3, TaskBravePts: 20},
			{Key: "QE", Title: "Quest Explorer", Desc: "Complete 3 Missions ", TaskCount: 3, TaskBravePts: 20},
			{Key: "VV", Title: "Vortex Venturer", Desc: "Complete 1 Mission within the Vortex ", TaskCount: 1, TaskBravePts: 25},
			{Key: "PU", Title: "Power <Up>", Desc: "Fuse 5 units", TaskCount: 5, TaskBravePts: 1500},
		},
		Bonus: 10,
		DayAt: gme.GameDayAt,
		Rotation: func(day int64) []string {
			if day == today {
				return []string{"QE", "VV", "PU"}
			}
			return []string{"AV", "PU"}
		},
	}
}

// defaultTexts holds the default texts of batch W9, scaled down.
var defaultTexts = map[string]map[string][2]string{
	"site.name":         {"en": {"", "Brave Frontier private server"}, "fr": {"", "Serveur privé Brave Frontier"}},
	"site.tagline":      {"en": {"", "A fan server for the Global client."}, "fr": {"", "Un serveur de fans pour le client Global."}},
	"site.discord_url":  {"en": {"", ""}, "fr": {"", ""}},
	"site.source_url":   {"en": {"", ""}, "fr": {"", ""}},
	"site.indexing":     {"en": {"", "false"}, "fr": {"", "false"}},
	"home.hero":         {"en": {"Welcome back, Summoner", "The towers of Grand Gaia are **open** again."}, "fr": {"Bon retour, invocateur", "Les tours de Grand Gaia sont de nouveau **ouvertes**."}},
	"home.howto":        {"en": {"How to play", "1. Install the patched client: the [install guide](/p/guide) has the steps.\n2. Start the game.\n3. Create an account."}, "fr": {"Comment jouer", "1. Installez le client modifié : le [guide d'installation](/p/guide) donne les étapes.\n2. Lancez le jeu.\n3. Créez un compte."}},
	"page.guide":        {"en": {"Install guide", "1. Get the patched app.\n2. Install it."}, "fr": {"Guide d'installation", "1. Récupérez l'application modifiée.\n2. Installez-la."}},
	"page.transfer":     {"en": {"Account transfer", "Choose a username and a password in **Menu › Account**."}, "fr": {"Transfert de compte", "Choisissez un pseudo et un mot de passe."}},
	"page.terms":        {"en": {"Terms of use", "- Play fair."}, "fr": {"Conditions d'utilisation", "- Jouez loyalement."}},
	"page.credits":      {"en": {"Credits", "Brave Frontier © gumi Inc."}, "fr": {"Crédits", "Brave Frontier © gumi Inc."}},
	"page.contact":      {"en": {"Contact", "Reach the team."}, "fr": {"Contact", "Écrivez à l'équipe."}},
	"footer.disclaimer": {"en": {"", "Unofficial fan server, not affiliated with gumi or Alim."}, "fr": {"", "Serveur de fans non officiel, sans lien avec gumi ni Alim."}},
}

func defaultText(key, lang string) (string, string, bool) {
	d, ok := defaultTexts[key]
	if !ok {
		return "", "", false
	}
	v, ok := d[lang]
	if !ok {
		v = d["en"]
	}
	return v[0], v[1], true
}

// pngHeader returns the header of a w × h pixel PNG (enough to read its dimensions).
func pngHeader(w, h uint32) []byte {
	b := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13, 'I', 'H', 'D', 'R')
	b = binary.BigEndian.AppendUint32(b, w)
	b = binary.BigEndian.AppendUint32(b, h)
	return append(b, 8, 6, 0, 0, 0)
}

// Find is web.ArtFinder on the test directory.
func (f *fixture) Find(rel string) (string, bool) {
	f.findMu.Lock()
	f.finds++
	f.findMu.Unlock()
	p := filepath.Join(f.dir, "content", filepath.FromSlash(rel))
	if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
		return p, true
	}
	return "", false
}

func (f *fixture) image(rel string, data []byte) {
	f.t.Helper()
	p := filepath.Join(f.dir, "content", filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// newFixture returns the site, with its default language; edit adjusts the configuration.
func newFixture(t *testing.T, lang string, edit func(*Config)) *fixture {
	t.Helper()
	f := &fixture{t: t, now: wednesday, dir: t.TempDir(), closed: map[int32]bool{}}
	f.posts = []Post{
		{ID: 7, Title: "Maintenance <b>", Start: wednesday.Add(-48 * time.Hour).Unix(), Body: "<p>The server stops for <strong>30 minutes</strong> &amp; restarts.</p>"},
		{ID: 3, Title: "Weekly rotation", Start: wednesday.Add(-240 * time.Hour).Unix(), Body: "<p>Featured gates change every Monday.</p>"},
	}
	for _, id := range []string{"10017", "860217", "30017"} {
		f.image("unit/img/unit_ills_thum_"+id+".png", pngHeader(102, 102))
	}
	f.image("unit/img/unit_ills_full_860217.png", pngHeader(640, 480))
	eng, err := web.New(web.Options{Log: quiet, Version: "abc1234"})
	if err != nil {
		t.Fatal(err)
	}
	snap := catalog.Build(f.sources())
	catalog.SetUnitTables(unitTables)
	catalog.SetDailyTables(dailyTables)
	catalog.SetObtainTables(f.obtainTables)
	t.Cleanup(func() { catalog.SetUnitTables(nil); catalog.SetDailyTables(nil); catalog.SetObtainTables(nil) })
	cfg := Config{Engine: eng, Lang: lang, Log: quiet, Now: func() time.Time { return f.now },
		Status: func(context.Context) Status {
			f.status++
			return Status{Players: 1234, Sessions: 7, StartedAt: f.now.Unix() - 3600, NextDaily: f.now.Unix() + 600, NextWeekly: f.now.Unix() + 86400, Active24h: 283}
		},
		News: func(time.Time) []Post { return f.posts },
		Texts: func(context.Context) ([]StoredText, error) {
			f.texts++
			return f.stored, f.textsErr
		},
		DefaultText: defaultText,
		Catalog:     func() *catalog.Snapshot { return snap },
		Images:      f,
	}
	if edit != nil {
		edit(&cfg)
	}
	if f.site, err = New(cfg); err != nil {
		t.Fatal(err)
	}
	return f
}

// request: a GET request from a different address on each call of get (rate limiting by
// address has its own test).
func (f *fixture) do(method, target string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.RemoteAddr = "198.51.100.4:5555"
	for k, v := range header {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	if !f.site.Match(r.URL.Path) {
		f.t.Fatalf("%s is not part of the site", r.URL.Path)
	}
	f.site.ServeWeb(w, r, r.URL.Path)
	return w
}

// get returns the page, outside rate limiting (the bucket is refilled before each request).
func (f *fixture) get(target string) *httptest.ResponseRecorder {
	f.site.pages = newLimiter(10, 30)
	return f.do(http.MethodGet, target, nil)
}

// body returns the body of a page served with the expected status.
func (f *fixture) body(target string, status int) string {
	f.t.Helper()
	w := f.get(target)
	if w.Code != status {
		f.t.Fatalf("%s: %d, want %d\n%s", target, w.Code, status, w.Body.String())
	}
	return w.Body.String()
}

// wants checks that each text is in the page.
func wants(t *testing.T, what, body string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if !strings.Contains(body, s) {
			t.Errorf("%s without %q", what, s)
		}
	}
}

// refuses checks that none of these texts is in the page.
func refuses(t *testing.T, what, body string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(body, s) {
			t.Errorf("%s with %q", what, s)
		}
	}
}
