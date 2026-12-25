package overlay

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
	"bfserver/internal/forge"
	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/shop"
)

// ctUnzipText returns the text of a dictionary (zip of one entry, Base64).
func ctUnzipText(t *testing.T, b []byte) (entry, text string) {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil || len(zr.File) != 1 {
		t.Fatalf("zip: %v", err)
	}
	rc, err := zr.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(rc)
	rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := base64.StdEncoding.DecodeString(strings.NewReplacer("\n", "", "\r", "").Replace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return zr.File[0].Name, string(plain)
}

// heapCost runs fn and returns what it adds to the heap: kept once collected, at its peak
// (sampled every 5 ms, garbage not yet collected included), and allocated in all.
func heapCost(fn func()) (kept, peak, total int64) {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.GC() // what a sync.Pool holds goes at the second
	runtime.ReadMemStats(&before)
	stop, done := make(chan struct{}), make(chan uint64)
	go func() {
		var top uint64
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			top = max(top, m.HeapAlloc)
			select {
			case <-stop:
				done <- top
				return
			case <-tick.C:
			}
		}
	}()
	fn()
	close(stop)
	top := <-done
	runtime.GC()
	runtime.GC()
	runtime.ReadMemStats(&after)
	return int64(after.HeapAlloc) - int64(before.HeapAlloc), int64(top) - int64(before.HeapAlloc),
		int64(after.TotalAlloc - before.TotalAlloc)
}

// bootClientTexts runs a real startup on the oracle's data with these overlay files.
func bootClientTexts(t *testing.T, overlay map[string]string) (*Service, forge.ClientTextsStatus) {
	t.Helper()
	dir, f := oracleLayout(t, overlay)
	forge.ResetClientUnitsForTest()
	forge.ResetClientTextsForTest()
	forge.SetClientAssetRoots([]string{filepath.Join(dir, "game_content")})
	forge.SetClientLanguages([]string{"es", "pt", "th", "id", "vi", "fr"})
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.FinishMstLoads()
		forge.ResetClientUnitsForTest()
		forge.ResetClientTextsForTest()
		forge.SetClientAssetRoots(nil)
		forge.SetClientLanguages(nil)
	})
	c := cache.New()
	if err := c.Setup(f.Server(), cache.Options{BaseDir: dir, Log: quiet, Forge: forge.CacheHooks(),
		Now: func() time.Time { return cachetest.OracleBoot }}); err != nil {
		t.Fatal(err)
	}
	forge.FinishMstLoads()
	// The forge::loadClientTextsAtBoot step of cmd/bfserver: mst_root as the table loading
	// gave it.
	if got, want := forge.ClientMstRoot(), filepath.Join(dir, "mst"); got != want {
		t.Fatalf("recorded mst_root: %q, want %q", got, want)
	}
	forge.LoadClientTextsAtBoot(forge.ClientMstRoot())
	return New(Config{Root: filepath.Join(dir, "balance"), MstRoot: filepath.Join(dir, "mst"),
		ArchiveRoot: filepath.Join(dir, "archive"), DB: testDB(t), Log: quiet}), forge.GetClientTextsStatus()
}

// TestClientTextsLikeBoot (extension X13) runs a real startup on the oracle's data, without
// a file (nothing moves), then with a small fabricated file (three real keys of sgtext_en,
// test texts), then with the batch of 2026-11-13 if it is there; the dry-run verdict agrees
// with the startup. Skips without the data (data/, outside git).
func TestClientTextsLikeBoot(t *testing.T) {
	root := cachetest.Root()
	dump, err := os.ReadFile(filepath.Join(root, "data/game/assets/content/sgtext/sgtext_en_338.zip"))
	if err != nil {
		t.Skip(err)
	}
	// Three keys of sgtext_en with six values, whose English is made of letters only.
	_, en := ctUnzipText(t, dump)
	plain := regexp.MustCompile(`^[A-Za-z ]{3,30}$`)
	var keys []string
	for _, line := range strings.Split(en, "\n") {
		f := strings.Split(strings.TrimSuffix(line, "\r"), "^")
		if len(f) == 7 && plain.MatchString(f[1]) && len(keys) < 3 {
			keys = append(keys, f[0])
		}
	}
	if len(keys) != 3 {
		t.Fatalf("test keys: %q", keys)
	}
	texts := map[string]string{keys[0]: "Test X13 one", keys[1]: "Test X13 two", keys[2]: "Test X13 three"}
	small, _ := json.Marshal(map[string]any{"format": 1, "language": "fr", "texts": map[string]any{"sgtext_en": texts}})

	boot := bootClientTexts

	// Without a file: nothing.
	s, st := boot(t, map[string]string{"server/rules.json": `{"format": 1}`})
	if st.Present || forge.ClientTextsServed("fr") || forge.ClientTextsDictionaries() != nil {
		t.Fatalf("without a file: %+v", st)
	}
	if _, ok := forge.ClientTextsTable(); ok {
		t.Fatal("without a file: F_RESOURCE_MST announced")
	}
	if got := s.VerdictNow(PathClientTexts); got.Status != VerdictAbsent {
		t.Fatalf("without a file: verdict %+v", got)
	}

	// With the small file: the 103 dictionaries published with seven values.
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	s, st = boot(t, map[string]string{PathClientTexts: string(small)})
	runtime.GC()
	runtime.ReadMemStats(&after)
	t.Logf("build at startup: %d ms, heap kept after GC: %+d MiB", st.BuildMs,
		(int64(after.HeapAlloc)-int64(before.HeapAlloc))>>20)
	if !st.Applied || st.Error != "" || st.Texts != 3 || st.Touched != 1 || st.Published != 103 || st.Lines < 3 ||
		st.Resource.ID != "F_RESOURCE_MST" || st.Resource.Base != 3275 || st.Resource.FileCount != 2 || st.Resource.RecordNum != 49342 ||
		st.Resource.Version == 3275 || !forge.ClientTextsServed("fr") {
		t.Fatalf("with the file: %+v", st)
	}
	t.Logf("F_RESOURCE_MST v%d (%d rows, %d dictionaries renamed)", st.Resource.Version, st.Resource.RecordNum, st.Resource.Replaced)
	// Each published dictionary: the six-value lines of the dump are the same, plus a seventh
	// (the test text for the three keys, the English elsewhere); no line with "^" has fewer
	// than seven values.
	sgtext := filepath.Join(root, "data/game/assets/content/sgtext")
	dicts := forge.ClientTextsDictionaries()
	if len(dicts) != 103 {
		t.Fatalf("%d dictionaries published", len(dicts))
	}
	lines6, placed, repeated, repeatedOther := 0, 0, 0, 0
	for base, file := range dicts {
		old, err := os.ReadFile(filepath.Join(sgtext, base))
		if err != nil {
			t.Fatal(err)
		}
		pub, ok := forge.ClientTextsZip("/content/sgtext/" + file)
		if !ok {
			t.Fatalf("%s: not served", file)
		}
		_, oldText := ctUnzipText(t, old)
		entry, newText := ctUnzipText(t, pub)
		if entry != strings.TrimSuffix(file, ".zip")+".csv" {
			t.Fatalf("%s: entry %q", file, entry)
		}
		oldLines, newLines := strings.Split(oldText, "\n"), strings.Split(newText, "\n")
		if len(oldLines) != len(newLines) {
			t.Fatalf("%s: %d lines, %d in the dump", file, len(newLines), len(oldLines))
		}
		// Keys repeated in a dictionary (the text of a file goes on each line of its key; its
		// templates are validated against the English of the first).
		firstEn := map[string]string{}
		for _, ol := range oldLines {
			f := strings.Split(strings.TrimSuffix(ol, "\r"), "^")
			if len(f) < 2 {
				continue
			}
			if en, seen := firstEn[f[0]]; seen {
				repeated++
				if en != f[1] {
					repeatedOther++
				}
				continue
			}
			firstEn[f[0]] = f[1]
		}
		for k, ol := range oldLines {
			nl := newLines[k]
			if !strings.Contains(ol, "^") {
				if nl != ol {
					t.Fatalf("%s, line %d without \"^\" changed", file, k)
				}
				continue
			}
			if strings.Count(nl, "^") < 7 {
				t.Fatalf("%s, line %d: %d separators", file, k, strings.Count(nl, "^"))
			}
			cr := strings.HasSuffix(ol, "\r")
			o := strings.TrimSuffix(ol, "\r")
			f := strings.Split(o, "^")
			if len(f) != 7 {
				continue
			}
			lines6++
			want := f[1]
			if fr, ok := texts[f[0]]; ok && strings.HasPrefix(base, "sgtext_en_") {
				want = fr
				placed++
			}
			if cr {
				want += "\r"
			}
			if nl != o+"^"+want {
				t.Fatalf("%s, line %d: %q\n dump: %q", file, k, nl, ol)
			}
		}
	}
	if placed < 3 {
		t.Fatalf("test texts placed: %d", placed)
	}
	t.Logf("%d six-value lines checked in the 103 dictionaries; %d lines repeat a key, %d of them with another English",
		lines6, repeated, repeatedOther)
	if got := s.VerdictNow(PathClientTexts); got.Status != VerdictOK || !strings.Contains(inEN(got.Summary), "103 dictionaries published") ||
		!strings.Contains(inEN(got.Summary), "v"+strconv.Itoa(int(st.Resource.Version))) {
		t.Fatalf("verdict: %+v", got)
	}

	// The batches of 2026-11-13 (batch B2 of the multilingual work, then its "b" review) and the
	// one of 2026-11-14 ("b" plus the translation of the menus and of the interface, batch 102), if
	// they are there.
	// Batch 104 ("langue-fr-2026-11-14b"): plus the help, the three added energy keys and the
	// server's texts.
	// Batch 112 ("langue-fr-2026-11-14c"): "b" plus the name and text of the locked Colosseum
	// window (intended deviation E28), served by UserInfo's padlocks in the player's language.
	// Batch 116 ("langue-fr-2026-11-14d"): "c" plus the texts of the shop's gifts ("Shop: {x}",
	// "Shop refund: {x}"), the offer's title kept as is.
	// Batch 130 ("langue-fr-2026-11-16"): "d" plus 92 added keys, the names and descriptions of
	// the extra skills of units published by X9 that the client showed as a raw key.
	server14b, server14c := -1, -1
	for _, name := range []string{"langue-fr-2026-11-13", "langue-fr-2026-11-13b", "langue-fr-2026-11-14", "langue-fr-2026-11-14b",
		"langue-fr-2026-11-14c", "langue-fr-2026-11-14d", "langue-fr-2026-11-16"} {
		batch, err := os.ReadFile(cachetest.Layer(name + "/client_texts.json"))
		if err != nil {
			t.Logf("real batch %s missing: %v", name, err)
			continue
		}
		s, st = boot(t, map[string]string{PathClientTexts: string(batch)})
		if !st.Applied || st.Published != 103 {
			t.Fatalf("real batch %s: %+v", name, st)
		}
		t.Logf("real batch %s: %d texts in %d dictionaries, %d rows, F_RESOURCE_MST v%d, %d ms", name, st.Texts, st.Touched,
			st.Lines, st.Resource.Version, st.BuildMs)
		if got := s.VerdictNow(PathClientTexts); got.Status != VerdictOK {
			t.Fatalf("real batch %s: verdict %+v", name, got)
		}
		if name == "langue-fr-2026-11-14c" {
			// The padlocks (2375D38i) as UserInfo builds them, for a request in French
			// (Accept-Language), then in English (original client, bfdiff): the code's text.
			if server14b >= 0 && st.Server != server14b+2 {
				t.Errorf("real batch %s: %d server texts, %d expected (14b plus two)", name, st.Server, server14b+2)
			}
			localized := func(lang string) packets.FeatureGatingInfo {
				ctx := handlers.WithRequestLanguage(context.Background(), lang)
				gates := gmeboot.FeatureGates(func(s string) string { return handlers.LocalizedText(ctx, s) })
				if len(gates) != 2 || gates[1].FeatureID != gmeboot.ColosseumFeatureID || gates[1].ReqID != 0 || gates[1].LockedText == nil {
					t.Fatalf("real batch %s, %s: locks %+v", name, lang, gates)
				}
				return gates[1]
			}
			fr := localized("fr-FR")
			if fr.FeatureName != "Colisée" ||
				*fr.LockedText != "Atteignez le rang <param=rankreq> dans l'Arène pour débloquer le <param=featurename>." {
				t.Errorf("real batch %s: Colosseum in French %q, %q", name, fr.FeatureName, *fr.LockedText)
			}
			en := localized("en")
			if en.FeatureName != gmeboot.ColosseumName || *en.LockedText != gmeboot.ColosseumLockedText {
				t.Errorf("real batch %s: Colosseum in English %q, %q", name, en.FeatureName, *en.LockedText)
			}
			t.Logf("Colosseum: %q / %q", fr.FeatureName, *fr.LockedText)
			server14c = st.Server
		}
		if name == "langue-fr-2026-11-14d" {
			if server14c >= 0 && st.Server != server14c+2 {
				t.Errorf("real batch %s: %d server texts, %d expected (14c plus two)", name, st.Server, server14c+2)
			}
			// The gift text as the shop writes it (title in the player's language), then as
			// PresentList shows it: in French, "Boutique :" and the title as is; in English
			// (original client), the written text.
			offer := &shop.Offer{OfferInput: shop.OfferInput{TitleEN: "Starter pack", TitleFR: "Pack de départ"}}
			fr := handlers.WithRequestLanguage(context.Background(), "fr-FR")
			for gift, want := range map[string]string{
				shop.GiftText(offer, "fr"):   "Boutique : Pack de départ",
				shop.RefundText(offer, "fr"): "Remboursement de la boutique : Pack de départ",
				shop.GiftText(offer, "en"):   "Boutique : Starter pack",
			} {
				if got := handlers.LocalizedText(fr, gift); got != want {
					t.Errorf("real batch %s: gift %q -> %q, want %q", name, gift, got, want)
				}
			}
			en := handlers.WithRequestLanguage(context.Background(), "en")
			if got := handlers.LocalizedText(en, shop.GiftText(offer, "en")); got != "Shop: Starter pack" {
				t.Errorf("real batch %s: gift in English %q", name, got)
			}
		}
		if name == "langue-fr-2026-11-16" {
			// The added keys are published with the English in all seven values (game content: no
			// French), and the client finds them in place of its table's raw key.
			line := ""
			for base, published := range forge.ClientTextsDictionaries() {
				if !strings.HasPrefix(base, "sgtext_extraPassiveSkill_Name_") {
					continue
				}
				zipped, ok := forge.ClientTextsZip("/content/sgtext/" + published)
				if !ok {
					t.Fatalf("real batch %s: %s not served", name, published)
				}
				_, text := ctUnzipText(t, zipped)
				for _, l := range strings.Split(text, "\n") {
					if strings.HasPrefix(l, "MST_EXTRAPASSIVESKILL_710247_NAME^") {
						line = strings.TrimSuffix(l, "\r")
					}
				}
			}
			if want := "MST_EXTRAPASSIVESKILL_710247_NAME" + strings.Repeat("^Secret Identity", 7); line != want {
				t.Errorf("real batch %s: published line %q, want %q", name, line, want)
			}
			if st.Added != 95 || st.Server != server14c+2 {
				t.Fatalf("real batch %s: %d keys added (95 expected), %d server texts: %+v", name, st.Added, st.Server, st)
			}
			t.Logf("real batch %s: %d keys added, %d server texts", name, st.Added, st.Server)
			continue
		}
		if name == "langue-fr-2026-11-14b" || name == "langue-fr-2026-11-14c" || name == "langue-fr-2026-11-14d" {
			t.Logf("real batch %s: %d keys added, %d server texts", name, st.Added, st.Server)
			if name == "langue-fr-2026-11-14b" {
				server14b = st.Server
			}
			if st.Added != 3 || st.Server < 200 {
				t.Fatalf("real batch %s: %+v", name, st)
			}
			for en, want := range map[string]string{
				"Energy is already full.": "Énergie déjà pleine.",
				"Insufficient Gems.":      "Gemmes insuffisantes.",
			} {
				if got, ok := forge.ClientTextForEnglish("fr", en); !ok || got != want {
					t.Errorf("real batch %s: added key %q -> %q %v", name, en, got, ok)
				}
			}
			for _, en := range []string{"Login Bonus Day 4", "You have no Raid Orbs left.", "Quest Explorer",
				`Unable to handle request: "x", Error: "Invalid claim"`} {
				got, ok := forge.ServerTextFor("fr", en)
				if !ok || got == "" || got == en {
					t.Errorf("real batch %s: server text %q -> %q %v", name, en, got, ok)
				}
				t.Logf("server %q: %q", en, got)
			}
			if got := forge.ClientTextsFor("fr")["MST_HELP_SUBTOPIC_100_1_DESCRIPTION"]; got == "" ||
				strings.HasPrefix(got, "On the Manage Units screen") {
				t.Errorf("real batch %s: help page %q", name, got)
			}
		}
		if name != "langue-fr-2026-11-13b" {
			continue
		}
		// Batch B4: by key (public site) and by exact English (raid room rejections, for which
		// the client has the official text).
		if got := forge.ClientTextsFor("fr")["MST_UNIT_50757_NAME"]; got == "" || got == "Glorious Hero Krantz" {
			t.Errorf("real batch %s: name of 50757 %q", name, got)
		}
		for _, en := range []string{"You cannot join this Quest.", "Changes can only be made by the Room Master.",
			"You cannot join that Room's current Quest.", "Kick function unavailable."} {
			got, ok := forge.ClientTextForEnglish("fr", en)
			if !ok || got == "" || got == en {
				t.Errorf("real batch %s: refusal %q -> %q %v", name, en, got, ok)
			}
			t.Logf("refusal %q: %q", en, got)
		}
	}

	// A new batch named by BF_CLIENT_TEXTS_BATCH (one file per dictionary: TestClientTextsFilesLikeBoot; here its client_texts.json, absolute or from the root
	// of the repository), checked before it is imported (scripts/content_fr.py build):
	//   BF_GO_COPY=1 GO_DOCKER_ARGS="-e BF_CLIENT_TEXTS_BATCH=data/game/layers/<batch>/client_texts.json" \
	//       scripts/go.sh test ./internal/overlay -run TestClientTextsLikeBoot -v
	if p := os.Getenv("BF_CLIENT_TEXTS_BATCH"); strings.HasSuffix(p, ".json") {
		if !filepath.IsAbs(p) {
			p = filepath.Join(root, p)
		}
		batch, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		s, st = boot(t, map[string]string{PathClientTexts: string(batch)})
		if !st.Applied || st.Error != "" || st.Published != 103 {
			t.Fatalf("batch %s: %+v", p, st)
		}
		if got := s.VerdictNow(PathClientTexts); got.Status != VerdictOK {
			t.Fatalf("batch %s: verdict %+v", p, got)
		}
		// The admin takes it too: imported (indented), judged the same, kept in the history.
		imp, err := s.ParseImport(batch, "")
		if err != nil || len(imp.Files) != 1 || imp.Files[0].Path != PathClientTexts || !storable(PathClientTexts, imp.Files[0].Content) {
			t.Fatalf("batch %s: import: %v", p, err)
		}
		src := forge.ClientTextsSource{MstRoot: forge.ClientMstRoot(), AssetRoots: forge.ClientAssetRoots(),
			BalanceRoot: forge.BalanceRoot(), Languages: forge.ClientLanguages()}
		if v := forge.ValidateClientTexts(imp.Files[0].Content, src); v.Error != "" {
			t.Fatalf("batch %s: import: %s", p, v.Error)
		}
		t.Logf("batch %s: %d bytes once imported", p, len(imp.Files[0].Content))
		// The cost of the file alone: the same startup step again, from a heap without it.
		forge.ResetClientTextsForTest()
		kept, peak, total := heapCost(func() { forge.LoadClientTextsAtBoot(forge.ClientMstRoot()) })
		t.Logf("batch %s: heap kept after GC %+d MiB, peak %+d MiB, %d MiB allocated in all, built in %d ms", p, kept>>20, peak>>20,
			total>>20, forge.GetClientTextsStatus().BuildMs)
		_, peak, total = heapCost(func() { forge.ValidateClientTexts(batch, src) })
		t.Logf("batch %s: dry run: peak %+d MiB, %d MiB allocated in all", p, peak>>20, total>>20)
		t.Logf("batch %s: %d texts in %d dictionaries, %d keys added, %d English replaced, %d server texts, "+
			"F_RESOURCE_MST v%d, %d ms", p, st.Texts, st.Touched, st.Added, st.English, st.Server, st.Resource.Version, st.BuildMs)
	}
}

// TestClientTextsRegistry (extension X13) checks the registry kind and the recognition of
// the file at import.
func TestClientTextsRegistry(t *testing.T) {
	spec, ok := Lookup(PathClientTexts)
	if !ok || spec.Kind.ID != KindClientTexts || spec.Kind.Apply != ApplyBoot || !spec.Writable || spec.Domain != DomainBalance {
		t.Fatalf("registry: %+v", spec)
	}
	found := false
	for _, p := range FixedPaths() {
		found = found || p == PathClientTexts
	}
	if !found || KindByID(KindClientTexts).ID != KindClientTexts {
		t.Fatal("server/client_texts.json missing from the fixed paths or the kinds")
	}
	for _, c := range []struct {
		v    map[string]any
		ours bool
	}{
		{map[string]any{"format": 1.0, "language": "fr", "texts": map[string]any{}}, true},
		{map[string]any{"format": 1.0, "language": "fr", "texts": map[string]any{"sgtext_en": map[string]any{"BACK": "x"}}}, true},
		{map[string]any{"format": 1.0, "language": "fr", "texts": map[string]any{}, "units": []any{}}, false},
		// Batch 104: the optional "added" and "server" sections.
		{map[string]any{"format": 1.0, "language": "fr", "texts": map[string]any{}, "added": map[string]any{}}, true},
		{map[string]any{"format": 1.0, "language": "fr", "texts": map[string]any{}, "added": map[string]any{},
			"server": map[string]any{}}, true},
		{map[string]any{"format": 1.0, "language": "fr", "texts": map[string]any{}, "server": map[string]any{},
			"units": []any{}}, false},
		// 2026-12-06: the optional "english" section.
		{map[string]any{"format": 1.0, "language": "fr", "texts": map[string]any{}, "english": map[string]any{}}, true},
		{map[string]any{"format": 1.0, "language": "fr", "texts": map[string]any{}, "added": map[string]any{},
			"english": map[string]any{}, "server": map[string]any{}}, true},
		{map[string]any{"format": 1.0, "language": "fr", "texts": map[string]any{}, "english": map[string]any{},
			"units": []any{}}, false},
		{map[string]any{"format": 1.0, "texts": map[string]any{}}, false},
	} {
		if p, ok := deducePath(c.v); (ok && p == PathClientTexts) != c.ours {
			t.Errorf("deducePath(%v) = %q, %v", c.v, p, ok)
		}
	}
}

// TestClientTextsImportSize (extension X13, 2026-12-24): server/client_texts.json is imported and
// kept in the history up to 32 MiB; the other files, and the rest of an envelope, up to 16.
func TestClientTextsImportSize(t *testing.T) {
	f := newFixture(t, nil)
	pad := strings.Repeat(" ", MaxImport)
	texts := `{"format": 1, "language": "fr", "texts": {}` + pad + `}`
	envelope := func(files string) string {
		return `{"format": "bf-web-export", "version": 1, "domain": "all", "files": {` + files + `}, "records": {}}`
	}
	for _, c := range []struct {
		name, data, path, want string
	}{
		{"texts, path deduced", texts, "", ""},
		{"texts, path given", texts, PathClientTexts, ""},
		{"texts in an envelope", envelope(`"server/client_texts.json": ` + texts), "", ""},
		{"another file", `{"fusion_sp_chance_pct": 30` + pad + `}`, "", "16 MiB at most"},
		{"the texts at another path", texts, "server/tuning.json", "16 MiB at most"},
		{"an envelope heavy without the texts", envelope(`"server/client_texts.json": {}, "server/tuning.json": {` + pad + `}`), "",
			"without server/client_texts.json; 16 MiB at most"},
		{"texts over 32 MiB", texts + pad, "", "32 MiB at most"},
	} {
		_, err := f.s.ParseImport([]byte(c.data), c.path)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	big := []byte(texts)
	if !storable(PathClientTexts, big) || storable("server/tuning.json", big) || storable(PathClientTexts, []byte(texts+pad)) {
		t.Error("history: 32 MiB for server/client_texts.json, 16 for the others expected")
	}
}
