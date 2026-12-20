package webpublic

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// powerJSON is a power rating made up for the test, in the format parsePower reads:
// Vargas, Fire God (860217) at tier A, Vargas (10017) at tier C; Selena (20017) is not in it.
// The fields after the rating and the tier (the rating breakdown) are not read.
const powerJSON = `{"schema":1,"note":"ratings made up for the test","echelle":"0-100",
"tiers":[["S",85],["A",60],["B",40],["C",0]],
"units":{"860217":[71,"A",{"detail":"made up"}],"10017":[22,"C",3,["example"]]}}`

// powerFixture returns the site, BF_WEB_POWER_FILE set to file, BF_WEB_POWER_SOURCE to source
// and BF_WEB_POWER_SOURCE_URL to link; its log is returned.
func powerFixture(t *testing.T, file, source, link string) (*fixture, *bytes.Buffer) {
	t.Helper()
	var log bytes.Buffer
	f := newFixture(t, "en", func(c *Config) {
		c.PowerFile = file
		c.PowerSource, c.PowerSourceURL = source, link
		c.Log = slog.New(slog.NewTextHandler(&log, nil))
	})
	return f, &log
}

// writePower returns the power.json file written in a test directory.
func writePower(t *testing.T, doc string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "power.json")
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// powerWarnings counts the log warnings about the power rating.
func powerWarnings(log *bytes.Buffer) int {
	n := 0
	for _, line := range strings.Split(log.String(), "\n") {
		if strings.Contains(line, "level=WARN") && strings.Contains(line, "power rating") {
			n++
		}
	}
	return n
}

// Power rating (BF_WEB_POWER_FILE): without the variable or without the file, each page
// byte-for-byte, even with a source set; with the file, the rating and the tier on the unit
// page, in English and in French, the source cited and linked; nothing for a unit missing from
// the file; the file is read only once.
func TestPowerRating(t *testing.T) {
	const source, link = "Sample ratings", "https://ratings.example.org/units"
	pages := []string{"/units/860217", "/units/860217?lang=fr", "/units/10017", "/units/20017", "/units/20017?lang=fr", "/units", "/"}
	base := newFixture(t, "en", nil)
	before := map[string]string{}
	for _, p := range pages {
		before[p] = base.body(p, 200)
	}
	refuses(t, "unit page without rating", before["/units/860217"], "Power rating", "computed by")

	for _, file := range []string{"", filepath.Join(t.TempDir(), "absent.json")} {
		f, log := powerFixture(t, file, source, link)
		for _, p := range pages {
			if got := f.body(p, 200); got != before[p] {
				t.Errorf("BF_WEB_POWER_FILE=%q: %s changed", file, p)
			}
		}
		if powerWarnings(log) != 0 {
			t.Errorf("BF_WEB_POWER_FILE=%q: warning in the log\n%s", file, log)
		}
	}

	path := writePower(t, powerJSON)
	f, log := powerFixture(t, path, source, link)
	wants(t, "unit page with rating", f.body("/units/860217", 200),
		`<dt>Power rating</dt><dd>71<span class="unit-fact-unit">/100</span></dd>`, `<dt>Tier</dt><dd>A</dd>`,
		`<p class="hint">Power rating computed by <a href="https://ratings.example.org/units" rel="noopener noreferrer">Sample ratings</a>.</p>`)
	wants(t, "other unit", f.body("/units/10017", 200), `<dt>Power rating</dt><dd>22<span class="unit-fact-unit">/100</span></dd>`, `<dt>Tier</dt><dd>C</dd>`)
	wants(t, "log", log.String(), "units=2")
	// Read once, when the site is created: the file changed afterwards does not change a unit
	// page rendered later (the French page is not yet in the render cache).
	if err := os.WriteFile(path, []byte(strings.Replace(powerJSON, `[71,"A"`, `[12,"C"`, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	wants(t, "unit page with rating (fr)", f.body("/units/860217?lang=fr", 200),
		`<dt>Cote de puissance</dt><dd>71<span class="unit-fact-unit">/100</span></dd>`,
		`<p class="hint">Cote calculée par <a href="https://ratings.example.org/units" rel="noopener noreferrer">Sample ratings</a>.</p>`)
	// A unit missing from the file: byte-for-byte (the list gains the tier and the rating:
	// TestUnitsPower; the home page, the best-tier shortcut: TestHomeFind).
	for _, p := range []string{"/units/20017", "/units/20017?lang=fr"} {
		if got := f.body(p, 200); got != before[p] {
			t.Errorf("with the file: %s changed", p)
		}
	}
	if powerWarnings(log) != 0 {
		t.Errorf("warning in the log\n%s", log)
	}
}

// The rating source comes from the configuration: without a source, the rating alone, without
// a source line; a source without a link, as text; a source escaped like any text.
func TestPowerSource(t *testing.T) {
	path := writePower(t, powerJSON)
	rating := `<dt>Power rating</dt><dd>71<span class="unit-fact-unit">/100</span></dd>`

	f, _ := powerFixture(t, path, "", "")
	page := f.body("/units/860217", 200)
	wants(t, "without source", page, rating)
	refuses(t, "without source", page, "computed by", `<p class="hint">Power`)

	f, _ = powerFixture(t, path, "Sample ratings", "")
	page = f.body("/units/860217", 200)
	wants(t, "source without link", page, rating, `<p class="hint">Power rating computed by Sample ratings.</p>`)
	refuses(t, "source without link", page, "ratings.example.org")

	f, _ = powerFixture(t, path, "<b>Ratings</b>", "http://ratings.example.org/a?b=1&c=2")
	wants(t, "escaped source", f.body("/units/860217", 200),
		`<a href="http://ratings.example.org/a?b=1&amp;c=2" rel="noopener noreferrer">&lt;b&gt;Ratings&lt;/b&gt;</a>`)
}

// An unreadable or malformed file shows nothing, without a panic, and leaves a warning, only
// one, in the log.
func TestPowerFileMalformed(t *testing.T) {
	base := newFixture(t, "en", nil)
	before := map[string]string{}
	for _, p := range []string{"/units/860217", "/units/860217?lang=fr"} {
		before[p] = base.body(p, 200)
	}
	set := func(old, repl string) string {
		if !strings.Contains(powerJSON, old) {
			t.Fatalf("%q missing from the sample", old)
		}
		return strings.Replace(powerJSON, old, repl, 1)
	}
	for name, doc := range map[string]string{
		"empty":               "",
		"truncated":           powerJSON[:len(powerJSON)/2],
		"table":               "[1,2]",
		"without schema":      set(`"schema":1,`, ""),
		"schema 2":            set(`"schema":1`, `"schema":2`),
		"without tiers":       set(`"tiers":[["S",85],["A",60],["B",40],["C",0]],`, ""),
		"badly named tier":    set(`["S",85]`, `["<b>",85]`),
		"duplicate tier":      set(`["C",0]`, `["A",0]`),
		"without units":       set(`"units":`, `"unités":`),
		"identifier":          set(`"10017":`, `"Vargas":`),
		"short entry":         set(`[22,"C",3,["example"]]`, `[22]`),
		"object entry":        set(`[22,"C",3,["example"]]`, `{"power":22,"tier":"C"}`),
		"unknown tier":        set(`[71,"A"`, `[71,"Z"`),
		"null tier":           set(`[71,"A"`, `[71,null`),
		"decimal rating":      set(`[71,"A"`, `[71.5,"A"`),
		"rating out of scale": set(`[71,"A"`, `[101,"A"`),
		"negative rating":     set(`[71,"A"`, `[-1,"A"`),
		"null rating":         set(`[71,"A"`, `[null,"A"`),
		"rating as text":      set(`[71,"A"`, `["71","A"`),
		"too heavy":           powerJSON + strings.Repeat(" ", maxPowerFile),
		"directory":           "",
	} {
		t.Run(name, func(t *testing.T) {
			path := writePower(t, doc)
			if name == "directory" {
				path = t.TempDir()
			}
			f, log := powerFixture(t, path, "Sample ratings", "")
			for p, want := range before {
				if got := f.body(p, 200); got != want {
					t.Fatalf("%s changed", p)
				}
			}
			if n := powerWarnings(log); n != 1 {
				t.Fatalf("%d warning(s) in the log, want 1\n%s", n, log)
			}
		})
	}
	// The format, at the edges: two-character tiers, ratings 0 and 100, tier array without
	// threshold, unknown fields.
	p, err := parsePower([]byte(`{"schema":1,"other":true,"tiers":[["S+"],["D",0]],"units":{"1":[0,"D"],"2":[100,"S+",[]]}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id    int32
		score int
		tier  string
		ok    bool
	}{{1, 0, "D", true}, {2, 100, "S+", true}, {3, 0, "", false}} {
		if score, tier, ok := p.rating(c.id); score != c.score || tier != c.tier || ok != c.ok {
			t.Errorf("unit %d: %d %q %v", c.id, score, tier, ok)
		}
	}
	if _, _, ok := (*powerTable)(nil).rating(1); ok {
		t.Error("without a file: a rating")
	}
}
