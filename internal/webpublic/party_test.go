package webpublic

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/packets"
)

func TestParseParty(t *testing.T) {
	for in, want := range map[string][]int32{
		"10017 20017, 30017;40017\n50017\t60017": {10017, 20017, 30017, 40017, 50017, 60017},
		"1 2 3 4 5 6 7":                          {1, 2, 3, 4, 5, 6},
		"10017 x 10017 -3 20017":                 {10017, 20017},
		"":                                       nil,
	} {
		if got := parseParty(in); !slices.Equal(got, want) {
			t.Errorf("parseParty(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestPlateName(t *testing.T) {
	for in, want := range map[string]string{
		"Vargas":                "Vargas",
		"Vargas, Fire God":      "Vargas",
		"Ignis Halcyon Vargas":  "Vargas",
		"Short Name":            "Short Name",
		"Exceptionallylongname": "Exceptionallylongname",
	} {
		if got := plateName(in); got != want {
			t.Errorf("plateName(%q) = %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]int{"15 combo Fire attack": 15, "26-hit attack": 26, "Fire attack on all foes": 0, "1500 combo": 0} {
		if got := burstHits(in); got != want {
			t.Errorf("burstHits(%q) = %d, want %d", in, got, want)
		}
	}
}

// partyFixture: Vargas, Fire God (sprite with attack, artwork), Vargas (idle only, no
// artwork) and Selena (idle only, a BB of her own) can join the party; Lance has a sprite but
// no BB; unit 77 has no name.
func partyFixture(t *testing.T, party string) *fixture {
	f := newFixture(t, "en", nil)
	catalog.SetUnitTables(func() catalog.UnitTables {
		u := unitTables()
		u.Units = append(u.Units, packets.UnitMst{ID: 20017, SkillID: 204})
		u.Skills = append(u.Skills, packets.SkillMst{ID: 204, SkillName: "Frost Gaze", Description: "12 combo Water attack"})
		return u
	})
	f.sprite("860217", map[string]string{"idle": testIdle, "atk": testAtk})
	f.sprite("10017", map[string]string{"idle": testIdle})
	f.sprite("20017", map[string]string{"idle": testIdle})
	f.sprite("30017", map[string]string{"idle": testIdle})
	f.sprite("77", map[string]string{"idle": testIdle})
	f.stored = []StoredText{{Key: keyParty, Lang: "en", Body: party}}
	f.site.Invalidate()
	return f
}

// The battle hero: the party in formation, one plate per unit, the Brave Burst of each as
// CSS layers (artwork and attack sprite loaded lazily), the caption, today's stop of the route
// with the lead's sprite.
func TestHomeParty(t *testing.T) {
	useCppZone(t)
	f := partyFixture(t, "860217 77 30017 10017 99999 20017 10017")
	body := f.body("/", 200)
	wants(t, "party", body, `<section class="battle under-header has-party"`, `<ol class="party"`,
		`src="/img/unit/860217-battle.png"`, `src="/img/unit/10017-battle.png"`, `src="/img/unit/20017-battle.png"`,
		`role="radiogroup"`, `id="bb-1"`, `id="bb-3"`, `<span class="visually-hidden">Vargas, Fire God, launch Ragna Break, </span>`, `<span class="visually-hidden">Selena &lt;b&gt;, launch Frost Gaze, </span>`,
		`<div class="burst" aria-hidden="true">`, `src="/img/unit/860217-full.png"`, `src="/img/unit/860217-battle-atk.png"`,
		"Ragna Break", "15 combo Fire attack", `href="/units/860217"`, "BB ready",
		// Today's stop carries the lead's idle sprite.
		`<li class="stop today" aria-current="date"><span class="stop-who"><picture class="px-anim">`)
	refuses(t, "party", body, `id="bb-4"`, "/img/unit/30017-battle.png", "/img/unit/77-battle.png", "99999", "10017-battle-atk.png")
	// Only the hero's party images are loaded up front; the Brave Burst layers wait.
	for _, lazy := range []string{`src="/img/unit/860217-battle-atk.png"`, `src="/img/unit/860217-full.png"`} {
		if i := strings.Index(body, lazy); i < 0 || strings.Index(body[i:], `loading="lazy"`) > 200 {
			t.Errorf("%s is not lazy", lazy)
		}
	}

	// Two usable units: no party, the hero stands alone.
	f.stored = []StoredText{{Key: keyParty, Lang: "en", Body: "860217 30017 10017"}}
	f.site.Invalidate()
	body = f.body("/", 200)
	refuses(t, "small party", body, "has-party", `class="party"`, `role="radiogroup"`, "-battle.png")
	wants(t, "small party", body, `<h1 id="hero-title"`, `<li class="stop today" aria-current="date"><span class="stop-who"><span class="stop-tag">`)

	// French: the plate's accessible name and the caption's link.
	f.stored = []StoredText{{Key: keyParty, Lang: "en", Body: "860217 10017 20017"}}
	f.site.Invalidate()
	wants(t, "party (fr)", f.body("/?lang=fr", 200), "lancer Ragna Break", "fiche de l&#39;unité")
}

// The warm-up composes each party sprite once, outside the per-address budget, skips a unit
// without animation, and stops when its context ends.
func TestPartyWarm(t *testing.T) {
	f := partyFixture(t, "860217 10017 20017")
	b := f.site.battles
	now := func() time.Time { return wednesday }
	ids := []int32{860217, 10017, 50605} // Lucius has no animation file
	// 860217: idle + attack; 10017: idle only.
	if n := b.warm(context.Background(), ids, now); n != 3 {
		t.Fatalf("warm composed %d images, want 3", n)
	}
	if n := b.warm(context.Background(), ids, now); n != 0 {
		t.Errorf("second warm composed %d images, want 0 (already kept)", n)
	}
	b.budget.mu.Lock()
	buckets := len(b.budget.buckets)
	b.budget.mu.Unlock()
	if buckets != 0 {
		t.Errorf("warm used the per-address budget (%d buckets)", buckets)
	}
	// Served from the cache: no new composition.
	_, _, before := b.stats()
	f.body("/img/unit/860217-battle.png", 200)
	if _, _, after := b.stats(); after != before {
		t.Errorf("idle composed again after the warm-up (%d → %d)", before, after)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if n := b.warm(ctx, []int32{20017}, now); n != 0 {
		t.Errorf("cancelled warm composed %d images", n)
	}

	// Start: the loop composes the party in the background and ends with its context.
	g := partyFixture(t, "860217 10017 20017")
	ctx, cancel = context.WithCancel(context.Background())
	done := g.site.Start(ctx)
	if again := g.site.Start(ctx); again != done {
		t.Error("a second Start started another warm-up")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, _, n := g.site.battles.stats(); n >= 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("Start did not compose the party")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select { // the warm-up stops before the test's files are removed
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the warm-up did not stop with its context")
	}
}

// Without any art in the inventory the home still renders its hero, route and gates; the
// stage, circle, door and gem fall back to CSS (no art-* class on the root).
func TestHomeNoArt(t *testing.T) {
	useCppZone(t)
	f := newFixture(t, "en", nil)
	body := f.body("/", 200)
	wants(t, "no art", body, `<section class="battle under-header"`, `<span class="arena-ring"></span>`, `<ol class="route`,
		`<span class="stop-door stone-door" aria-hidden="true"></span>`, `<ul class="versus n-1"`)
	refuses(t, "no art", body, "art-stage", "art-circle", "art-door", "art-gem", "/static/art/")
}
