package server

// Extension X19 (docs/intended-deviations.md): the F_RELOAD_FILE_MST part of a seasonal theme
// switch, served under /mst/ from memory; without a switch, nothing responds.

import (
	"bytes"
	"net/http"
	"testing"

	"bfserver/internal/themes"
)

func TestThemesReloadPartServed(t *testing.T) {
	themes.Use(nil)
	s, _ := testServer(t, nil)
	if r := do(s, http.MethodGet, "/mst/Ver467593_kpN3M6tK.dat", ""); r.status == 200 && bytes.Equal(r.body, []byte("partie")) {
		t.Fatal("part served without switchover")
	}
	restore := themes.SetServedForTest(themes.TableInfo{ID: themes.ReloadTableID, Version: 467593, FileCount: 1, RecordNum: 563,
		FileKey: "kpN3M6tK"}, []byte("partie"), nil, "")
	defer restore()
	r := do(s, http.MethodGet, "/mst/Ver467593_kpN3M6tK.dat", "")
	if r.status != 200 || r.header.Get("Content-Type") != ctOctet || !bytes.Equal(r.body, []byte("partie")) {
		t.Fatalf("part: %d %q %q", r.status, r.header.Get("Content-Type"), r.body)
	}
	// Another version is not served by the extension.
	if r = do(s, http.MethodGet, "/mst/Ver467592_kpN3M6tK.dat", ""); bytes.Equal(r.body, []byte("partie")) {
		t.Fatal("another version served")
	}
}
