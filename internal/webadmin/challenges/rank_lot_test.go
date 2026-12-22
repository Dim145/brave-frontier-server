package challenges

import (
	"net/http"
	"net/url"
	"testing"

	"bfserver/internal/overlay"
)

// TestRankLot: the reward of a row is composed with pictures and pickers; another kind comes
// back in the form, without a script and without a write.
func TestRankLot(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	const page = "/challenges/frontier-hunter/rewards"
	r := b.get(page + "?line=7002")
	checkPage(t, "an item", r, 200, "What this place wins", "Which item?", `name="type" id="type" value="4"`, `name="target_id" value="21000" data-pick="items"`,
		`name="op" value="kind:6"`, `name="op" value="kind:8005"`)
	absent(t, "an item", r, "<select class=\"select\" id=\"type\"")
	r = b.get(page + "?line=new")
	checkPage(t, "Hunter Rank", r, 200, "The quantity is the number of ranks earned.", `type="hidden" name="target_id" value="0"`)

	f := url.Values{"id": {"7002"}, "ranking": {"1"}, "place_min": {"1"}, "place_max": {"10"}, "type": {"4"}, "target_id": {"21000"},
		"quantity": {"3"}, "param": {" "}, "quote": {"Wow"}, "op": {"kind:6"}}
	r = b.post(page+"?line=7002", page, f)
	checkPage(t, "a unit instead", r, 200, "Which unit?", `name="type" id="type" value="6"`, `name="target_id" value="" data-pick="units"`, `inputmode="numeric" value="3"`, "Wow")
	f.Set("op", "kind:99")
	checkPage(t, "a kind that does not exist", b.post(page+"?line=7002", page, f), 200, `name="type" id="type" value="4"`)
	f.Set("type", "6")
	f.Set("target_id", "")
	f.Set("op", "save")
	checkPage(t, "nothing chosen", b.post(page+"?line=7002", page, f), http.StatusUnprocessableEntity, `id="target-err"`)
	if e.read(overlay.PathRankRewardMst) != "" {
		t.Fatal("choosing a kind wrote")
	}
}
