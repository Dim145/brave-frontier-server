package themes

import (
	"strings"
	"testing"
)

// TestRepairRowsShown (extension X25): the state of the themes says which repair rows of
// F_RELOAD_FILE_MST the table carries, even without a switch.
func TestRepairRowsShown(t *testing.T) {
	e := newEnv(t)
	if _, err := e.db.Exec(ctx, "INSERT INTO admin_reload_repairs(reload_id, name, created_at) VALUES(500000, 'unit_ills_full_1.png', $1),"+
		" (500000, 'unit_ills_thum_1.png', $1);", e.clock.Load()); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	r := e.owner().get("/themes")
	checkPage(t, "/themes", r, "Repair rows", "1 row(s) naming 2 image(s), the last one 500000 on",
		"announced to the phones (version 500000)", `href="/operations/missing-files"`)
	if strings.Contains(r.body, "responses of the C++ server") {
		t.Error("the C++ responses announced while the table carries a repair row")
	}
}
