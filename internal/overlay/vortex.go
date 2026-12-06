package overlay

// server/vortex.json as seen by the admin forms (batch W6, extension X6:
// docs/intended-deviations.md, docs/web/missions.md): the Vortex days per dungeon, the dungeons
// always open and the weekend effect. The server reads the file at startup
// (forge.LoadVortexAtBoot); the dry-run verdict is that of its reader (forge.ValidateVortex),
// on the Vortex dungeons of the cache in service.

import (
	"bytes"
	"encoding/json"
	"slices"
	"sort"
	"strconv"

	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
)

// PathVortex is the Vortex days file; KindVortex is its kind.
const (
	PathVortex = "server/vortex.json"
	KindVortex = "vortex"
)

func init() { domainEffects = append(domainEffects, vortexDomainEffects) }

// VortexFile is vortex.json as written.
type VortexFile struct {
	Format          int                 `json:"format"`
	WeekendOpensAll *bool               `json:"weekend_opens_all,omitempty"`
	Days            map[string][]string `json:"days,omitempty"`
	AlwaysOpen      []int32             `json:"always_open,omitempty"`
}

// ParseVortexFile reads the file strictly for the forms; an error (*ErrForm) sends back
// to expert mode.
func ParseVortexFile(b []byte) (*VortexFile, error) {
	var f VortexFile
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, &ErrForm{PathVortex, tr.M("the file cannot be read (%s)", err.Error())}
	}
	return &f, nil
}

// Empty reports whether the file asks for nothing.
func (f *VortexFile) Empty() bool {
	return f.WeekendOpensAll == nil && len(f.Days) == 0 && len(f.AlwaysOpen) == 0
}

// DaysOf returns the days requested for dungeon id (nil: none); Always: it is requested
// to be always open.
func (f *VortexFile) DaysOf(id int32) []string { return f.Days[strconv.Itoa(int(id))] }

// Always reports whether dungeon id is in always_open.
func (f *VortexFile) Always(id int32) bool { return slices.Contains(f.AlwaysOpen, id) }

// Clear removes any request on dungeon id.
func (f *VortexFile) Clear(id int32) {
	delete(f.Days, strconv.Itoa(int(id)))
	f.AlwaysOpen = slices.DeleteFunc(f.AlwaysOpen, func(x int32) bool { return x == id })
}

// SetDays makes dungeon id open on these days (mon … sun).
func (f *VortexFile) SetDays(id int32, days []string) {
	f.Clear(id)
	if f.Days == nil {
		f.Days = map[string][]string{}
	}
	f.Days[strconv.Itoa(int(id))] = days
}

// SetAlways makes dungeon id open every day.
func (f *VortexFile) SetAlways(id int32) {
	f.Clear(id)
	f.AlwaysOpen = append(f.AlwaysOpen, id)
	slices.Sort(f.AlwaysOpen)
}

// Clone returns a copy of the file.
func (f *VortexFile) Clone() *VortexFile {
	out := &VortexFile{Format: 1, AlwaysOpen: slices.Clone(f.AlwaysOpen)}
	if f.WeekendOpensAll != nil {
		v := *f.WeekendOpensAll
		out.WeekendOpensAll = &v
	}
	if len(f.Days) > 0 {
		out.Days = make(map[string][]string, len(f.Days))
		for k, v := range f.Days {
			out.Days[k] = slices.Clone(v)
		}
	}
	return out
}

// Vortex returns vortex.json as written and its hash ("": absent, empty file).
func (s *Service) Vortex() (*VortexFile, string, error) {
	data, present, err := s.readFile(PathVortex)
	if err != nil {
		return nil, "", err
	}
	if !present {
		return &VortexFile{Format: 1}, "", nil
	}
	f, err := ParseVortexFile(data)
	if err != nil {
		return nil, sha(data), err
	}
	return f, sha(data), nil
}

// VortexChange returns the change that writes f; a file that no longer asks for anything
// is deleted (empty overlay: the original Vortex).
func (s *Service) VortexChange(f *VortexFile, baseSHA string) (Change, error) {
	if f.Empty() {
		return Change{Path: PathVortex, Delete: true, BaseSHA: baseSHA}, nil
	}
	out := f.Clone()
	b, err := encodeJSON(out)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathVortex, Content: b, BaseSHA: baseSHA}, nil
}

// VortexDungeonKind tells the vortex.json reader what the cache in service knows about a
// dungeon: in the Vortex (a tile the server offers, open on one day or on all), opened by a
// dungeon key. Same answer as the startup (cache.applyVortexOverride): every Vortex dungeon
// without a key is in the permits of a day or in the permanent permits, waiting for a
// prerequisite or not.
func VortexDungeonKind(id int32) (vortex, keyed bool) {
	c := cache.Instance()
	if c == nil {
		return false, false
	}
	for _, k := range c.DungeonKeyMst() {
		if int32(k.DungeonID) == id {
			keyed = true
			break
		}
	}
	in := func(p *cache.TopologyPermits) bool { return p.Dungeons.Contains(id) || p.GatedDungeons.Contains(id) }
	vortex = in(c.VortexPermits())
	for day := 0; day < 7 && !vortex; day++ {
		vortex = in(c.VortexDayPermits(day))
	}
	return vortex, keyed
}

// proposedVortexDungeons (batch AT7b) returns the Vortex dungeons that the proposed state
// adds to dungeon_mst (server/mst/dungeon_mst.json) and that the cache in service does not
// have: land 99, Vortex area of area_mst at the next startup (id under 200 000, or placed
// under such an area, as the cache does). nil without a dungeon_mst override. A new dungeon
// and its days are thus published at once.
func (e *env) proposedVortexDungeons() map[int32]bool {
	return memo(e, "vortexDungeons", func() map[int32]bool {
		if e.readOpt("server/mst/dungeon_mst.json") == nil {
			return nil
		}
		dungeons, ok := mergedRows[packets.DungeonMst](e, "dungeon_mst.json")
		if !ok {
			return nil
		}
		areas, ok := mergedRows[packets.AreaMst](e, "area_mst.json")
		if !ok {
			return nil
		}
		byID := map[int32]*packets.AreaMst{}
		for i := range areas {
			if _, dup := byID[int32(areas[i].AreaID)]; !dup {
				byID[int32(areas[i].AreaID)] = &areas[i]
			}
		}
		vortexArea := func(id int32) bool {
			a, ok := byID[id]
			if !ok || int32(a.LandID) != vortexLandID {
				return false
			}
			if id < vortexAreaIDMax {
				return true
			}
			for range 8 {
				if a.ParentAreaID == nil {
					return false
				}
				pid, err := strconv.Atoi(*a.ParentAreaID)
				if err != nil {
					return false
				}
				if a, ok = byID[int32(pid)]; !ok || int32(a.LandID) != vortexLandID {
					return false
				}
				if pid > 0 && pid < vortexAreaIDMax {
					return true
				}
			}
			return false
		}
		known := map[int32]bool{}
		if c := cache.Instance(); c != nil {
			for _, d := range c.DungeonMst() {
				known[int32(d.DungeonID)] = true
			}
		}
		out := map[int32]bool{}
		for _, d := range dungeons {
			id := int32(d.DungeonID)
			if !known[id] && int32(d.LandID) == vortexLandID && vortexArea(int32(d.AreaID)) {
				out[id] = true
			}
		}
		return out
	})
}

// Land and bound of the Vortex tiles (kVortexLandID, kVortexAreaIDMax of the cache).
const (
	vortexLandID    = 99
	vortexAreaIDMax = 200000
)

// vortexKind is VortexDungeonKind, plus the Vortex dungeons that the proposed state adds
// (batch AT7b).
func (e *env) vortexKind(id int32) (vortex, keyed bool) {
	if vortex, keyed = VortexDungeonKind(id); vortex || keyed {
		return vortex, keyed
	}
	return e.proposedVortexDungeons()[id], false
}

// vortexVerdict returns the startup verdict on these bytes; a dungeon that the proposed state
// adds to the Vortex is taken (it will be at the startup that follows the write, batch AT7b).
func (e *env) vortexVerdict(data []byte) Verdict {
	p := forge.ValidateVortex(data, e.vortexKind)
	if p.Days == nil {
		return refused(p.Error)
	}
	nd, na := len(p.Days.Days), len(p.Days.AlwaysOpen)
	sum := list(pluralMsg(nd, tr.M("%d dungeon with chosen days", nd), tr.M("%d dungeons with chosen days", nd)),
		pluralMsg(na, tr.M("%d dungeon always open", na), tr.M("%d dungeons always open", na)))
	if w := p.Days.WeekendOpensAll; w != nil {
		if *w {
			sum = list(sum, tr.N("weekend open to all the dungeons of the week"))
		} else {
			sum = list(sum, tr.N("weekend without effect"))
		}
	}
	return accepted(sum)
}

// ---- Effects in the preview -------------------------------------------------------------

// VortexDayLabels holds Mon … Sun, in bit order.
var VortexDayLabels = [7]i18n.Msg{tr.N("Mon"), tr.N("Tue"), tr.N("Wed"),
	tr.N("Thu"), tr.N("Fri"), tr.N("Sat"), tr.N("Sun")}

// VortexMaskText returns "Mon Wed" for a day mask.
func VortexMaskText(mask uint8) i18n.Msg {
	var out i18n.Msg
	for day := 0; day < 7; day++ {
		if mask&(1<<day) != 0 {
			out = then(out, VortexDayLabels[day])
		}
	}
	return out
}

func vortexDomainEffects(s *Service, spec Spec, cur, next *env) []i18n.Msg {
	if spec.Path != PathVortex {
		return nil
	}
	return capEffects(vortexEffects(cur.readOpt(PathVortex), next.readOpt(PathVortex), cur.vortexKind, next.vortexKind))
}

// vortexEffects returns what the next startup will change: dungeon by dungeon, and the
// weekend effect. A rejected file asks for nothing.
func vortexEffects(before, after []byte, kindBefore, kindAfter func(int32) (bool, bool)) []i18n.Msg {
	read := func(b []byte, kind func(int32) (bool, bool)) *forge.VortexDays {
		if len(b) == 0 {
			return &forge.VortexDays{}
		}
		if p := forge.ValidateVortex(b, kind); p.Days != nil {
			return p.Days
		}
		return &forge.VortexDays{}
	}
	old, nw := read(before, kindBefore), read(after, kindAfter)
	names := map[int32]string{}
	if c := cache.Instance(); c != nil {
		for _, d := range c.DungeonMst() {
			names[int32(d.DungeonID)] = d.Name
		}
	}
	ask := func(v *forge.VortexDays, id int32) i18n.Msg {
		if mask, ok := v.Days[id]; ok {
			return VortexMaskText(mask)
		}
		if slices.Contains(v.AlwaysOpen, id) {
			return tr.N("every day")
		}
		return tr.N("its original days (banner and configuration)")
	}
	ids := map[int32]bool{}
	for _, v := range []*forge.VortexDays{old, nw} {
		for id := range v.Days {
			ids[id] = true
		}
		for _, id := range v.AlwaysOpen {
			ids[id] = true
		}
	}
	sorted := make([]int32, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var out []i18n.Msg
	for _, id := range sorted {
		a, b := ask(old, id), ask(nw, id)
		if a.String() == b.String() {
			continue
		}
		label := tr.M("Dungeon %d", id)
		if n := names[id]; n != "" {
			label = tr.M("Dungeon %d \"%s\"", id, n)
		}
		out = append(out, tr.M("%s: %s → %s", label, a, b))
	}
	weekend := func(v *forge.VortexDays) i18n.Msg {
		switch {
		case v.WeekendOpensAll == nil:
			return tr.N("the configuration's")
		case *v.WeekendOpensAll:
			return tr.N("Saturday and Sunday also open the dungeons of the week")
		}
		return tr.N("none")
	}
	if a, b := weekend(old), weekend(nw); a.String() != b.String() {
		out = append(out, tr.M("Weekend effect: %s → %s", a, b))
	}
	if len(out) == 0 && !bytes.Equal(before, after) {
		out = append(out, tr.N("The Vortex days do not change."))
	}
	return out
}
