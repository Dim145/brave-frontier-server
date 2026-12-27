package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/forge"
)

// Extension X41: an event script asked for in a language. Without "lang", for a script or a
// language without texts, the answer is the one of before, byte for byte and header for header.
func TestClientScriptInALanguage(t *testing.T) {
	const script = "\xef\xbb\xbf*,type=PARAM,id=39,param=Soldier,#\r\n" +
		"*,type=MSGDRAW,msg=<wait=40>Yes.,#*,type=MSGWAIT,#\r\n" +
		"*,type=MSGDRAW,msg=Stay here.,#*,type=MSGWAIT,#\r\n"
	s, _ := testServer(t, map[string]string{
		"content/event/map1-dungeon1.txt": script,
		"content/event/map1-dungeon2.txt": script,
		"content/tuto/tuto5.txt":          script,
	})
	balance := t.TempDir()
	prevRoot, prevLangs := forge.BalanceRoot(), forge.ClientLanguages()
	forge.SetLogger(quiet)
	forge.SetBalanceRoot(balance)
	forge.SetClientLanguages([]string{"fr"})
	forge.ResetClientScriptsForTest()
	t.Cleanup(func() {
		forge.SetBalanceRoot(prevRoot)
		forge.SetClientLanguages(prevLangs)
		forge.ResetClientScriptsForTest()
	})

	// Without an overlay (BF_BALANCE_ROOT): no route, and "lang" changes nothing.
	if r := do(s, http.MethodGet, "/bf/scripts/digests?lang=fr", ""); r.status != 404 || !bytes.Equal(r.body, notFoundPage) {
		t.Fatalf("digests without an overlay: %d %q", r.status, r.body)
	}
	plain := do(s, http.MethodGet, "/content/event/map1-dungeon1.txt?v=7", "")
	if plain.status != 200 || string(plain.body) != script || plain.header.Get("Cache-Control") != "public, max-age=86400, no-transform" {
		t.Fatalf("original: %d %q %v", plain.status, plain.body, plain.header)
	}
	sameAsPlain := func(what, target string) {
		t.Helper()
		r := do(s, http.MethodGet, target, "")
		if r.status != plain.status || !bytes.Equal(r.body, plain.body) {
			t.Fatalf("%s: %d %q", what, r.status, r.body)
		}
		for _, h := range []string{"Content-Type", "Content-Length", "Cache-Control", "Last-Modified", "Accept-Ranges", "Server"} {
			if !slices.Equal(r.header.Values(h), plain.header.Values(h)) {
				t.Errorf("%s: header %s %q, want %q", what, h, r.header.Values(h), plain.header.Values(h))
			}
		}
	}
	sameAsPlain("lang without a file", "/content/event/map1-dungeon1.txt?v=7&lang=fr")

	s.d.BalanceRoot = balance
	s.routeScriptDigests()
	layer := `{"format": 1, "language": "fr", "group": "map1", "scripts": {
		"map1-dungeon1.txt": {"names": {"Soldier": "Soldat"}, "lines": [{"en": "<wait=40>Yes.", "text": "<wait=40>Oui\u00a0!"}]},
		"tuto5.txt": {"lines": [{"en": "Stay here.", "text": "Reste ici."}]},
		"map9-absent.txt": {"lines": [{"en": "Yes.", "text": "Oui."}]}}}`
	dir := filepath.Join(balance, filepath.FromSlash(forge.ClientScriptsDir), "fr")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "map1.json"), []byte(layer), 0o644); err != nil {
		t.Fatal(err)
	}
	forge.ResetClientScriptsForTest()

	french := strings.NewReplacer("param=Soldier,#", "param=Soldat,#", "msg=<wait=40>Yes.,#", "msg=<wait=40>Oui\u00a0!,#").Replace(script)
	for _, target := range []string{"/content/event/map1-dungeon1.txt?v=7&lang=fr", "/content/event/map1-dungeon1.txt?lang=fr",
		"//content/event/map1-dungeon1.txt?lang=fr&v=7", "/content/map1-dungeon1.txt?lang=fr"} {
		r := do(s, http.MethodGet, target, "", "If-Modified-Since", "Mon, 02 Jan 2090 15:04:05 GMT", "Range", "bytes=0-3")
		if r.status != 200 || string(r.body) != french {
			t.Fatalf("%s: %d %q, want %q", target, r.status, r.body, french)
		}
		if r.header.Get("Cache-Control") != "no-cache, no-transform" || r.header.Get("Content-Length") != strconv.Itoa(len(french)) ||
			r.header.Get("Content-Type") != plain.header.Get("Content-Type") || r.header.Get("Last-Modified") != "" ||
			!slices.Equal(r.header.Values("Server"), plain.header.Values("Server")) {
			t.Errorf("%s: headers %v", target, r.header)
		}
	}
	// HEAD: the size of the script put together, no body.
	if r := do(s, http.MethodHead, "/content/event/map1-dungeon1.txt?lang=fr", ""); r.status != 200 || len(r.body) != 0 ||
		r.header.Get("Content-Length") != strconv.Itoa(len(french)) {
		t.Errorf("HEAD: %d %q %v", r.status, r.body, r.header)
	}
	// A script of another folder, by its name; the line the file does not hold stays in English.
	if r := do(s, http.MethodGet, "/content/tuto/tuto5.txt?lang=fr", ""); r.status != 200 ||
		string(r.body) != strings.Replace(script, "msg=Stay here.,#", "msg=Reste ici.,#", 1) {
		t.Errorf("tuto5: %d %q", r.status, r.body)
	}

	// Everything else is the answer of before.
	sameAsPlain("no lang", "/content/event/map1-dungeon1.txt?v=7")
	sameAsPlain("a script without texts", "/content/event/map1-dungeon2.txt?v=7&lang=fr")
	sameAsPlain("a language without texts", "/content/event/map1-dungeon1.txt?v=7&lang=es")
	sameAsPlain("no language", "/content/event/map1-dungeon1.txt?v=7&lang=")
	sameAsPlain("a language that is none", "/content/event/map1-dungeon1.txt?v=7&lang=../fr")
	sameAsPlain("uppercase", "/content/event/map1-dungeon1.txt?v=7&lang=FR")
	// Texts for a script the game does not have: the 404 of always.
	absent := do(s, http.MethodGet, "/content/event/map9-absent.txt?v=7", "")
	if r := do(s, http.MethodGet, "/content/event/map9-absent.txt?v=7&lang=fr", ""); r.status != 404 || absent.status != 404 || !bytes.Equal(r.body, absent.body) {
		t.Errorf("absent script: %d %q", r.status, r.body)
	}

	// The list of digests.
	r := do(s, http.MethodGet, "/bf/scripts/digests?lang=fr", "")
	var list struct {
		Format   int               `json:"format"`
		Language string            `json:"language"`
		Scripts  map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(r.body, &list); err != nil || r.status != 200 || r.header.Get("Content-Type") != ctJSON ||
		r.header.Get("Cache-Control") != "no-store" || list.Format != 1 || list.Language != "fr" || len(list.Scripts) != 3 ||
		len(list.Scripts["map1-dungeon1.txt"]) != 16 || list.Scripts["tuto5.txt"] == "" {
		t.Fatalf("digests: %d %v %q %v", r.status, err, r.body, r.header)
	}
	if r := do(s, http.MethodGet, "/bf/scripts/digests?lang=es", ""); r.status != 200 || string(r.body) != `{"format":1,"language":"es","scripts":{}}` {
		t.Errorf("digests of a language without texts: %d %q", r.status, r.body)
	}
	for _, target := range []string{"/bf/scripts/digests", "/bf/scripts/digests?lang=", "/bf/scripts/digests?lang=french", "/bf/scripts/digests?lang=FR"} {
		if r := do(s, http.MethodGet, target, ""); r.status != 404 || !bytes.Equal(r.body, notFoundPage) {
			t.Errorf("%s: %d %q", target, r.status, r.body)
		}
	}
	if r := do(s, http.MethodPost, "/bf/scripts/digests?lang=fr", ""); r.status != 405 {
		t.Errorf("POST: %d", r.status)
	}
}
