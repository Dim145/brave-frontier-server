package boot

import (
	"os"
	"path/filepath"
	"testing"

	"bfserver/internal/forge"
)

// TestMstVersionsClientTexts (extension X13) checks that F_RESOURCE_MST, which
// server/client_texts.json has published, is announced by MstVersions (KeC10fuL of
// Initialize); without an accepted file, nothing.
func TestMstVersionsClientTexts(t *testing.T) {
	c := useCache(t)
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "game_content", "content"), 0o755); err != nil {
		t.Fatal(err)
	}
	SetDirs(filepath.Join(base, "game_content"), base)
	t.Cleanup(func() { SetDirs("", "") })
	c.ServerConfig().BalanceRoot = ""
	forge.ResetClientTextsForTest()
	t.Cleanup(forge.ResetClientTextsForTest)
	if rows := MstVersions(); len(rows) != 0 {
		t.Fatalf("without a file: %+v", rows)
	}
	restore := forge.SetClientTextsForTest("fr", forge.ClientTableInfo{ID: "F_RESOURCE_MST", Version: 1234567, Base: 3275,
		FileCount: 2, RecordNum: 49342, FileKey: "hdt2N6mr"})
	defer restore()
	rows := MstVersions()
	if len(rows) != 1 || rows[0].ID != "F_RESOURCE_MST" || rows[0].Version != 1234567 || rows[0].FileCount != 2 || rows[0].RecordNum != 49342 {
		t.Fatalf("with the file: %+v", rows)
	}
}
