package missions

// Editable Vortex days (extension X6): from the matrix to the restart. The file written by
// the admin is reloaded by the real cache startup; without a file, the permits are the same
// as before, identical.

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
)

// vortexShape is the Vortex permits of a cache, to compare two startups.
type vortexShape struct {
	Always, AlwaysGated []int32
	Day, DayGated       [7][]int32
	Missions            [7][]int32
	AlwaysMissions      []int32
	Forced              []int32
	WeekendAll          bool
}

func shapeOf(c *cache.ServerCache) vortexShape {
	s := vortexShape{Always: slices.Clone(c.VortexPermits().Dungeons.Values()), AlwaysGated: slices.Clone(c.VortexPermits().GatedDungeons.Keys()),
		AlwaysMissions: slices.Clone(c.VortexPermits().Missions.Values()),
		Forced:         slices.Clone(c.ServerConfig().VortexAlwaysOpenDungeons.Values()), WeekendAll: c.ServerConfig().VortexWeekendOpensAll}
	for d := 0; d < 7; d++ {
		s.Day[d] = slices.Clone(c.VortexDayPermits(d).Dungeons.Values())
		s.DayGated[d] = slices.Clone(c.VortexDayPermits(d).GatedDungeons.Keys())
		s.Missions[d] = slices.Clone(c.VortexDayPermits(d).Missions.Values())
	}
	return s
}

// daysOf returns the days on which the dungeon id is offered (prerequisites included), and
// whether it is open permanently.
func (s vortexShape) daysOf(id int32) (days []int, always bool) {
	for d := 0; d < 7; d++ {
		if slices.Contains(s.Day[d], id) || slices.Contains(s.DayGated[d], id) {
			days = append(days, d)
		}
	}
	return days, slices.Contains(s.Always, id) || slices.Contains(s.AlwaysGated, id)
}

func TestVortexDays(t *testing.T) {
	e := newBootEnvWith(t, nil, false)
	b := e.owner()
	base := shapeOf(cache.Instance())
	if st := forge.GetVortexStatus(); st.Present || st.Applied {
		t.Fatalf("without a file, the status says %+v", st)
	}
	keyed := map[int32]bool{}
	for _, k := range cache.Instance().DungeonKeyMst() {
		keyed[int32(k.DungeonID)] = true
	}
	// d1: a weekday dungeon (a single day, Monday to Friday); d2: another one;
	// a1: a dungeon open permanently that the configuration does not name.
	var d1, d2, a1 int32
	for day := 0; day < 5 && d2 == 0; day++ {
		for _, id := range base.Day[day] {
			if days, _ := base.daysOf(id); len(days) != 1 || keyed[id] {
				continue
			}
			if d1 == 0 {
				d1 = id
			} else if d2 == 0 && id != d1 {
				d2 = id
			}
		}
	}
	for _, id := range base.Always {
		if !slices.Contains(base.Forced, id) && !keyed[id] {
			a1 = id
			break
		}
	}
	if d1 == 0 || d2 == 0 || a1 == 0 {
		t.Skipf("data without usable rotation or permanent dungeons (%d, %d, %d)", d1, d2, a1)
	}
	file := filepath.Join(e.root, "server", "vortex.json")
	page := "/missions/vortex"
	edit := func(id int32) string { return "/missions/vortex/edit?dungeon=" + strconv.Itoa(int(id)) }
	post := func(from string, form url.Values) resp {
		t.Helper()
		return b.post(from, "/missions/vortex/edit", form)
	}

	checkPage(t, "matrix", b.get(page+"?day=all"), 200, "Editable days", "no file: the original Vortex", edit(d1), "/missions/vortex/edit")
	checkPage(t, "form", b.get(edit(d1)), 200, "Its original days", "The ticked days", "Every day", "at startup")
	checkPage(t, "weekend", b.get("/missions/vortex/edit"), 200, "Like the configuration", "Saturday and Sunday")
	if r := b.get("/missions/vortex/edit?dungeon=424242"); r.code != http.StatusNotFound {
		t.Errorf("dungeon outside the Vortex: %d", r.code)
	}

	// Rejection without a write: no day checked; a key dungeon (forge message).
	sd1 := strconv.Itoa(int(d1))
	checkPage(t, "no day", post(edit(d1), url.Values{"dungeon": {sd1}, "mode": {"days"}, "op": {"save"}}), 422, "Tick at least one day")
	for id := range keyed {
		if _, ok := e.cat.MissionEval(catalog.ServerMissionLive(), testNow).Vortex().Dungeon(id); !ok {
			continue
		}
		r := post(edit(id), url.Values{"dungeon": {strconv.Itoa(int(id))}, "mode": {"always"}, "op": {"save"}})
		checkPage(t, "key dungeon", r, 422, "The server would reject this file", "opens with a dungeon key")
		break
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("a rejected request was written")
	}
	viewer := e.viewer()
	if r := viewer.post(edit(d1), "/missions/vortex/edit", url.Values{"dungeon": {sd1}, "mode": {"always"}, "op": {"save"}}); r.code != http.StatusForbidden {
		t.Errorf("write by a viewer: %d", r.code)
	}

	// Dry-run validation: the effects, nothing written.
	form := url.Values{"dungeon": {sd1}, "mode": {"days"}, "days": {"thu", "tue"}, "op": {"check"}}
	checkPage(t, "dry-run validation", post(edit(d1), form), 200, "The server would take this change", "Applied at the next startup",
		"Dungeon "+sd1, "→ Tue Thu", "its original days")
	if _, err := os.Stat(file); err == nil {
		t.Fatal("the dry-run validation wrote")
	}
	// Four requests: d1 Tuesday and Thursday, a1 on Saturday, d2 every day, weekend active.
	for _, c := range []struct {
		from string
		form url.Values
	}{
		{edit(d1), url.Values{"dungeon": {sd1}, "mode": {"days"}, "days": {"thu", "tue"}}},
		{edit(a1), url.Values{"dungeon": {strconv.Itoa(int(a1))}, "mode": {"days"}, "days": {"sat"}}},
		{edit(d2), url.Values{"dungeon": {strconv.Itoa(int(d2))}, "mode": {"always"}}},
		{"/missions/vortex/edit", url.Values{"mode": {"yes"}}},
	} {
		c.form.Set("op", "save")
		if r := post(c.from, c.form); r.code != http.StatusSeeOther || r.loc != "/missions/vortex?done=vortex" {
			t.Fatalf("write from %s: %d %s\n%s", c.from, r.code, r.loc, main(r.body))
		}
	}
	wf, _, werr := e.svc.Vortex()
	if werr != nil || !reflect.DeepEqual(wf.DaysOf(d1), []string{"tue", "thu"}) || !reflect.DeepEqual(wf.DaysOf(a1), []string{"sat"}) ||
		!wf.Always(d2) || wf.WeekendOpensAll == nil || !*wf.WeekendOpensAll {
		t.Fatalf("file written: %+v %v", wf, werr)
	}
	// Before the restart: the game still serves the original permits, the request waits.
	if got := shapeOf(cache.Instance()); !reflect.DeepEqual(got, base) {
		t.Fatal("the permits changed without a restart")
	}
	checkPage(t, "pending", b.get(page+"?day=all&done=vortex"), 200, "Written to server/vortex.json", "pending restart",
		"asked: Tue Thu", "asked: Sat", "asked: every day", "weekend effect: yes")
	// A conflict: the file has changed since the form was opened.
	stale := url.Values{"dungeon": {sd1}, "mode": {"always"}, "op": {"save"}, "base": {strings.Repeat("0", 64)}}
	checkPage(t, "conflict", post(edit(d1), stale), 409, "Conflict")

	// The restart: the real loader takes the file, the permits follow.
	verdict := e.svc.VerdictNow(overlay.PathVortex)
	c2 := e.reboot()
	st := forge.GetVortexStatus()
	if verdict.Status != overlay.VerdictOK || !st.Present || !st.Applied || st.Error != "" || st.Dungeons != 2 || st.AlwaysOpen != 1 {
		t.Fatalf("startup: dry-run verdict %+v, status %+v", verdict, st)
	}
	after := shapeOf(c2)
	if !after.WeekendAll {
		t.Error("the weekend effect is not active after the restart")
	}
	// d1: Tuesday and Thursday, plus Saturday and Sunday from the weekend effect.
	if days, always := after.daysOf(d1); !reflect.DeepEqual(days, []int{1, 3, 5, 6}) || always {
		t.Errorf("dungeon %d: days %v, permanent %v", d1, days, always)
	}
	// a1: Saturday only, no longer permanent.
	if days, always := after.daysOf(a1); !reflect.DeepEqual(days, []int{5}) || always {
		t.Errorf("dungeon %d: days %v, permanent %v", a1, days, always)
	}
	// d2: permanent, out of the rotation, named by the effective configuration.
	if days, always := after.daysOf(d2); len(days) != 0 || !always || !slices.Contains(after.Forced, d2) {
		t.Errorf("dungeon %d: days %v, permanent %v", d2, days, always)
	}
	// The other dungeons keep their weekdays.
	for day := 0; day < 5; day++ {
		for _, id := range base.Day[day] {
			if id != d1 && id != d2 && !slices.Contains(after.Day[day], id) {
				t.Errorf("dungeon %d lost its day %d", id, day)
			}
		}
	}
	checkPage(t, "after the restart", b.get(page+"?day=all"), 200, "applied", "2 dungeon(s) on chosen days, 1 always open",
		"days from vortex.json", "always open through vortex.json")

	// The requests removed one by one: the empty file is deleted (empty overlay).
	for _, c := range []struct {
		from string
		form url.Values
	}{
		{edit(d1), url.Values{"dungeon": {sd1}, "mode": {"image"}}},
		{edit(a1), url.Values{"dungeon": {strconv.Itoa(int(a1))}, "mode": {"image"}}},
		{edit(d2), url.Values{"dungeon": {strconv.Itoa(int(d2))}, "mode": {"image"}}},
		{"/missions/vortex/edit", url.Values{"mode": {"config"}}},
	} {
		c.form.Set("op", "save")
		if r := post(c.from, c.form); r.code != http.StatusSeeOther {
			t.Fatalf("removal from %s: %d\n%s", c.from, r.code, main(r.body))
		}
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("the empty file was not deleted")
	}
	// Without a file, the startup restores the original permits, identical.
	if got := shapeOf(e.reboot()); !reflect.DeepEqual(got, base) {
		t.Errorf("without a file, the permits differ from the original ones:\n%+v\n%+v", got, base)
	}
	if st := forge.GetVortexStatus(); st.Present || st.Applied {
		t.Errorf("without a file, the status says %+v", st)
	}

	// A file rejected at startup: same reason as the dry-run verdict, original permits.
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(`{"format": 1, "days": {"424242": ["mon"]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	dry := e.svc.VerdictNow(overlay.PathVortex)
	refused := shapeOf(e.reboot())
	st = forge.GetVortexStatus()
	if !st.Present || st.Applied || st.Error == "" || st.Error != dry.Error || dry.Status != overlay.VerdictRefused {
		t.Errorf("rejected file: status %+v, dry-run verdict %+v", st, dry)
	}
	if !reflect.DeepEqual(refused, base) {
		t.Error("a rejected file changed the permits")
	}
	checkPage(t, "rejected at startup", b.get(page), 200, "rejected", "Dungeon 424242 is not a Vortex dungeon the server offers.")
}

// TestVortexLinks: the game's tables hold Vortex dungeons whose area the area table does not
// know; the missions tree cannot show them. The Vortex page names them without a link, instead
// of a link to a page that answers "not found": every dungeon link of the page opens.
func TestVortexLinks(t *testing.T) {
	e := newEnv(t)
	b := e.owner()
	r := b.get("/missions/vortex")
	if r.code != http.StatusOK {
		t.Fatalf("Vortex page: %d", r.code)
	}
	links := regexp.MustCompile(`href="(/missions\?zone=[0-9]+&amp;dungeon=[0-9]+)#`).FindAllStringSubmatch(r.body, -1)
	if len(links) == 0 {
		t.Fatal("the Vortex page links no dungeon")
	}
	seen := map[string]bool{}
	for _, l := range links {
		u := strings.ReplaceAll(l[1], "&amp;", "&")
		if seen[u] {
			continue
		}
		seen[u] = true
		if g := b.get(u); g.code != http.StatusOK {
			t.Errorf("%s, linked from the Vortex page: %d", u, g.code)
		}
	}
}
