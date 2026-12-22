package workshop

import (
	"net/http"
	"strconv"
	"testing"

	core "bfserver/internal/workshop"
)

// TestNoGameData: without any table or file of the game, no page of the workshop fails, those of
// drafts begun before the game went missing included.
func TestNoGameData(t *testing.T) {
	noGame = true
	t.Cleanup(func() { noGame = false })
	e := newEnv(t)
	b, v := e.owner(), e.viewer()
	pages := []string{"/workshop", "/workshop?state=draft", "/workshop/unit/new", "/workshop/unit/new?model=none", "/workshop/unit/new?model=10011",
		"/workshop/publish", "/workshop/publish?id=1", "/workshop/published/1"}
	for i, k := range core.New(core.Config{}).Kinds() {
		kind, id := k.Info().ID, strconv.Itoa(i+1)
		if _, err := e.db.Exec(ctx, "INSERT INTO admin_workshop_drafts(kind, ident, form, created_at, created_by, updated_at, updated_by) VALUES (?1, ?2, ?3, 1, 1, 1, 1)",
			kind, int64(960011+i), `{"id":"`+strconv.Itoa(960011+i)+`","name":"Lost","template":"10011"}`); err != nil {
			t.Fatal(err)
		}
		pages = append(pages, "/workshop/new?kind="+kind, "/workshop/new?kind="+kind+"&template=1", "/workshop/"+id, "/workshop/"+id+"/next/gate",
			"/workshop/"+id+"/next/player", "/workshop/"+id+"/file/icon", "/workshop/"+id+"/preview/x", "/workshop/publish?id="+id)
		for _, step := range []string{"identity", "images", "stats", "check"} {
			pages = append(pages, "/workshop/"+id+"/step/"+step)
		}
	}
	checkPage(t, "units", b.get("/workshop/unit/new"), "The units of the game are missing", "See the missing files", `href="/operations/missing-files"`)
	for _, p := range pages {
		for who, x := range map[string]*browser{"owner": b, "viewer": v} {
			if r := x.get(p); r.code >= http.StatusInternalServerError {
				t.Errorf("%s (%s): %d", p, who, r.code)
			}
		}
	}
}
