package boot

import (
	"os"
	"path/filepath"
	"testing"

	"bfserver/internal/forge"
	"bfserver/internal/themes"
)

// Extension X19: F_RELOAD_FILE_MST of a theme switch announced by Initialize; nothing without
// a switch.
func TestMstVersionsThemes(t *testing.T) {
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
	themes.Use(nil)
	if rows := MstVersions(); len(rows) != 0 {
		t.Fatalf("without a service: %+v", rows)
	}
	restore := themes.SetServedForTest(themes.TableInfo{ID: themes.ReloadTableID, Version: 467593, FileCount: 1, RecordNum: 563,
		FileKey: "kpN3M6tK"}, []byte("partie"), nil, "")
	defer restore()
	rows := MstVersions()
	if len(rows) != 1 || rows[0].ID != "F_RELOAD_FILE_MST" || rows[0].Version != 467593 || rows[0].FileCount != 1 || rows[0].RecordNum != 563 {
		t.Fatalf("with a toggle: %+v", rows)
	}
}
