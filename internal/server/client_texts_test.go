package server

// Extension X13 (docs/intended-deviations.md): F_RESOURCE_MST and the dictionaries that
// server/client_texts.json has published, served under /mst/ and /content/sgtext/ from
// memory; without the file taken, nothing answers.

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bfserver/internal/forge"
)

func writeTestFile(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestClientTextsServed(t *testing.T) {
	dir := t.TempDir()
	mst, assets, balance := filepath.Join(dir, "mst"), filepath.Join(dir, "assets"), filepath.Join(dir, "balance")
	writeTestFile(t, filepath.Join(mst, "version_info_mst.json"),
		[]byte(`{"W": [{"moWQ30GH": "F_RESOURCE_MST", "d2RFtP8T": "3275", "H6k1LIxC": "1"}]}`))
	rows := []json.RawMessage{json.RawMessage(`{"ZwstRU92":"\/sgtext\/sgtext_en_338.zip"}`), json.RawMessage(`{"ZwstRU92":"\/a\/b.png"}`)}
	writeTestFile(t, filepath.Join(assets, "mst", "Ver3275_hdt2N6mr.dat"), forge.EncodeClientPart(rows, "z5dp9GX8"))
	var z bytes.Buffer
	zw := zip.NewWriter(&z)
	w, _ := zw.Create("sgtext_en_338.csv")
	_, _ = w.Write([]byte(base64.StdEncoding.EncodeToString([]byte("sgtext_en^^^^^^\nBACK^Back^b^c^d^e^f\n")) + "\n"))
	_ = zw.Close()
	writeTestFile(t, filepath.Join(assets, "content", "sgtext", "sgtext_en_338.zip"), z.Bytes())
	writeTestFile(t, filepath.Join(balance, "server", "client_texts.json"),
		[]byte(`{"format": 1, "language": "fr", "texts": {"sgtext_en": {"BACK": "Retour"}}}`))

	forge.SetLogger(quiet)
	forge.SetBalanceRoot(balance)
	forge.SetClientAssetRoots([]string{assets})
	forge.SetClientLanguages([]string{"fr"})
	forge.ResetClientTextsForTest()
	t.Cleanup(func() {
		forge.SetBalanceRoot("")
		forge.SetClientAssetRoots(nil)
		forge.SetClientLanguages(nil)
		forge.ResetClientTextsForTest()
	})
	forge.LoadClientTextsAtBoot(mst)
	st := forge.GetClientTextsStatus()
	if !st.Applied {
		t.Fatalf("file rejected: %+v", st)
	}
	part := "/mst/" + st.Resource.PartName(1)
	file := forge.ClientTextsDictionaries()["sgtext_en_338.zip"]

	s, _ := testServer(t, nil)
	r := do(s, http.MethodGet, part, "")
	if r.status != 200 || r.header.Get("Content-Type") != ctOctet {
		t.Fatalf("%s: %d %q", part, r.status, r.header.Get("Content-Type"))
	}
	got, err := forge.DecodeClientPart(r.body, "z5dp9GX8")
	if err != nil || len(got) != 2 || string(got[0]) != `{"ZwstRU92":"\/sgtext\/`+file+`"}` || string(got[1]) != string(rows[1]) {
		t.Fatalf("%s: %v %s", part, err, got)
	}
	want, _ := forge.ClientTextsZip("/content/sgtext/" + file)
	for _, p := range []string{"/content/sgtext/" + file} {
		r = do(s, http.MethodGet, p, "")
		if r.status != 200 || r.header.Get("Content-Type") != "application/zip" || !bytes.Equal(r.body, want) || len(want) == 0 {
			t.Fatalf("%s: %d %q, %d byte(s)", p, r.status, r.header.Get("Content-Type"), len(r.body))
		}
	}
	// No new route: /sgtext/ stays the C++ 404 (the client asks under /content/).
	if r = do(s, http.MethodGet, "/sgtext/"+file, ""); r.status != 404 {
		t.Fatalf("/sgtext/: %d", r.status)
	}
	zr, err := zip.NewReader(bytes.NewReader(want), int64(len(want)))
	if err != nil || len(zr.File) != 1 || zr.File[0].Name != strings.TrimSuffix(file, ".zip")+".csv" {
		t.Fatalf("served zip: %v", err)
	}
	// The old name is not served by the extension (this test server's content does not have it).
	if r = do(s, http.MethodGet, "/content/sgtext/sgtext_en_338.zip", ""); r.status != 404 {
		t.Fatalf("old dictionary: %d", r.status)
	}

	// Without the file taken: nothing answers.
	forge.ResetClientTextsForTest()
	for _, p := range []string{part, "/content/sgtext/" + file} {
		if r = do(s, http.MethodGet, p, ""); r.status != 404 {
			t.Errorf("no file, %s: %d", p, r.status)
		}
	}
}
