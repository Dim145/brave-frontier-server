package webpublic

import (
	"html/template"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/packets"
)

// worstSources returns the most unfavourable data the list and the comparison can receive
// (batch 132, "break-ui" pass): long names, unbreakable names, one-letter names, non-Latin
// names, outsized stats, three-character tiers, ratings 0 and 100. They come in through the
// same boundary as the test bench data: the catalog sources and the rating file.
func worstSources() catalog.Sources {
	src := catalog.Sources{Now: func() time.Time { return wednesday }}
	names := []string{
		"Vargas, Halcyon Flame Sovereign of the Eternal Crimson Dawn and Keeper of the Seven Gates",
		"Ω",
		"Supercalifragilisticexpialidociousultramegadeathbringer",
		"紅蓮の剣聖ヴァルガス・ハルシオン",
		"Lùcius Nguyễn Thị Ánh Tuyết",
		"Ẕ̷̢̛a̸l̵g̷o̸",
		"Selena <b>&amp;</b> \"Ice\"",
		"X",
	}
	for i, n := range names {
		id := packets.I32Str(990001 + i)
		src.Units = append(src.Units, packets.UnitMst{ID: id, UnitName: n, Rarity: packets.I32Str(8 - i%8), Element: packets.I32Str(1 + i%6),
			Cost: packets.I32Str(999 * (i % 2)), MaxLv: 999, MaxHp: packets.I32Str(9999999 - i), MaxAtk: packets.I32Str(i * 1000000),
			MaxDef: 0, MaxRec: packets.I32Str(1 + i), Kind: packets.I32Str(i % 3), Sex: packets.I32Str(i % 3)})
	}
	// Batch 132b: enough to fill a second page (the recalled selection), and a gate with an
	// outsized title whose pool has these units.
	for i := 0; i < 60; i++ {
		src.Units = append(src.Units, packets.UnitMst{ID: packets.I32Str(991000 + i), UnitName: "Filler " + strconv.Itoa(i), Rarity: 1, Element: 1})
	}
	var pool []packets.GachaPull
	for i := range names {
		pool = append(pool, packets.GachaPull{UnitID: packets.U32Int(990001 + i), Weight: 1, Name: names[i]})
	}
	src.Gates = append(src.Gates, catalog.GateSource{Info: packets.GachaInfoMst{ID: 2000,
		Name: "Rare Summon: Halcyon Flame Sovereigns of the Eternal Crimson Dawn and Keepers of the Seven Gates", Gems: 5},
		Record: packets.GachaRecord{ID: 2000, Pool: pool}})
	src.Tiles = append(src.Tiles, packets.GachaCategory{ID: 3, DispOrder: 3, GachaIDList: "2000"})
	return src
}

// worstPower: three-character tiers, ratings 0 and 100.
const worstPower = `{"schema":1,"tiers":[["S++"],["A+"],["B-"],["Z"]],
"units":{"990001":[100,"S++"],"990002":[0,"Z"],"990003":[100,"A+"],"990004":[37,"B-"],"990005":[0,"S++"]}}`

// TestWorstCaseRender renders the list and the comparison with these data (no panic, escaped
// texts, formatted numbers) and, if BF_WORST_OUT is set, writes each page, style sheet
// included, to look at it in a browser.
func TestWorstCaseRender(t *testing.T) {
	snap := catalog.Build(worstSources())
	path := writePower(t, worstPower)
	f := newFixture(t, "en", func(c *Config) {
		c.Catalog = func() *catalog.Snapshot { return snap }
		c.PowerFile = path
	})
	// Thirteen months of announcements with long or unbreakable titles (batch 132b).
	f.posts = nil
	for i := 0; i < 14; i++ {
		title := "Maintenance, rotation and a very long announcement title that keeps going on " + strconv.Itoa(i)
		if i%3 == 1 {
			title = "Post" + strings.Repeat("X", 60)
		}
		f.posts = append(f.posts, Post{ID: int32(100 - i), Title: title, Start: time.Date(2026, time.Month(11-i), 3, 8, 0, 0, 0, time.UTC).Unix(),
			Body: template.HTML("<p>Body " + strconv.Itoa(i) + "</p>")})
	}
	long := strings.Repeat("Vargas Halcyon ", 5)[:64]
	pages := map[string]string{
		"pire-liste":           "/units?sort=power",
		"pire-tableau":         "/units?view=table&sort=atk",
		"pire-comparaison":     "/units/compare?id=990001&id=990003&id=990004&id=990007",
		"pire-filtres":         "/units?q=" + strings.ReplaceAll(long, " ", "+") + "&tier=S%2B%2B&tier=A%2B&tier=B-&tier=Z&pmin=0&pmax=99&type=battle&type=fusion&gender=female&kit=sbb&final=1&where=now&element=fire&element=water&element=earth&rarity=8&rarity=7&rarity=1",
		"pire-vide":            "/units?element=dark&rarity=8&tier=Z",
		"pire-une":             "/units?q=Ω",
		"pire-comparaison-une": "/units/compare?id=990002",
		"pire-liste-fr":        "/units?lang=fr&sort=hp",
		"pire-selection":       "/units?sort=power&page=2&pick=990001&pick=990003&pick=990004&pick=990007",
		"pire-portails":        "/gates?q=halcyon&price=gems",
		"pire-annonces":        "/news",
		"pire-accueil":         "/",
	}
	cssRe := regexp.MustCompile(`<link rel="stylesheet" href="([^"]+)">`)
	out := os.Getenv("BF_WORST_OUT")
	for name, target := range pages {
		body := f.body(target, 200)
		refuses(t, name, body, "<b>&amp;</b>", "NaN", "%!") // escaped, no broken number or format
		if strings.Contains(target, "sort=hp") {
			wants(t, name, body, "9 999 999") // French separators (narrow no-break space)
		}
		if out == "" {
			continue
		}
		if m := cssRe.FindStringSubmatch(body); m != nil {
			css := f.body(m[1], 200)
			body = strings.Replace(body, m[0], "<style>"+css+"</style>", 1)
		}
		if err := os.WriteFile(filepath.Join(out, name+".html"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	wants(t, "comparison", f.body(pages["pire-comparaison"], 200), "compare-4", "9,999,999", "S&#43;&#43;", "A&#43;")
	wants(t, "tiers", f.body("/units", 200), `name="tier" value="S&#43;&#43;"`, `value="A&#43;"`)
	if got := strconv.Itoa(len(snap.Units())); got != "68" {
		t.Fatalf("%s units", got)
	}
}
