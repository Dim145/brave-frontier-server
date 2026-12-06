package catalog

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/gme/summon"
)

// PoolUnit is a unit of a gate's pool and its chance.
type PoolUnit struct {
	UnitID  int32
	Name    string // the name of the pull (gacha.json), otherwise that of unit_mst
	Rarity  int32  // unit_mst; 0 if the unit is not there
	Element string
	Weight  uint64  // sum of its positive weights
	Percent float64 // 100 × Weight ÷ TotalWeight (the uniform pull of SummonFrom)
}

// RarityShare is the share of a rarity in a gate.
type RarityShare struct {
	Rarity  int32
	Units   int
	Weight  uint64
	Percent float64
}

// Gate is a summon gate (gacha.json and gacha_mst).
type Gate struct {
	ID          int32
	Name        string // gacha_mst.name
	Title       string // the legend title (summonRotation.php), otherwise Name
	Type        int32  // gacha_mst.type
	Gems        int32  // need_gems
	Honor       int32  // need_friend_point
	Priority    int32
	Button      string // images relative to content/ ("" without an image)
	Background  string
	Door        string
	Banner      string
	Caption     string  // caption_msg (game tags included)
	Detail      string  // detail_msg
	Tiles       []int32 // static rail tiles that name it
	Rotating    bool    // in the pool of the weekly rotation
	RotationArt string  // image of its featured tile, relative to content/
	TotalWeight uint64
	Pool        []PoolUnit    // descending rarity, then descending chance, then id
	ByRarity    []RarityShare // descending rarity
}

// Tile is a tile of the static rail (gacha_category_mst).
type Tile struct {
	ID    int32
	Order int32
	Art   string // relative to content/
	Gates []int32
}

// Rotation is the weekly rotation of the featured gates (summon_rotation.json).
type Rotation struct {
	FirstWeek    string
	GraceSeconds int64
	SlotTiles    []int32
	AfterTile    int32
	Pool         []int32 // the order is the calendar
}

// gachaArt returns the path of a gate image under content/ ("" for an empty or suspicious
// name).
func gachaArt(name string) string {
	if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, "\\\x00") {
		return ""
	}
	return "gacha/" + strings.TrimPrefix(name, "/")
}

func (s *Snapshot) buildGates(src Sources) {
	s.tutorialGate = src.TutorialGate
	// The static rail: tile -> gates.
	tilesOf := map[int32][]int32{}
	for _, t := range src.Tiles {
		tile := Tile{ID: int32(t.ID), Order: int32(t.DispOrder), Art: gachaArt(t.Img)}
		for _, f := range strings.Split(t.GachaIDList, ",") {
			if n, err := strconv.ParseInt(f, 10, 32); err == nil {
				tile.Gates = append(tile.Gates, int32(n))
				tilesOf[int32(n)] = append(tilesOf[int32(n)], tile.ID)
			}
		}
		s.tiles = append(s.tiles, tile)
	}
	sort.SliceStable(s.tiles, func(i, j int) bool { return s.tiles[i].Order < s.tiles[j].Order })

	s.rotation = Rotation{FirstWeek: src.Rotation.FirstWeek, GraceSeconds: src.Rotation.GraceSeconds,
		SlotTiles: slices.Clone(src.Rotation.SlotTiles), AfterTile: src.Rotation.AfterTile}
	rotArt := map[int32]string{}
	for _, e := range src.Rotation.Pool {
		s.rotation.Pool = append(s.rotation.Pool, int32(e.Gate))
		art := e.Art
		if art == "" {
			art = src.Rotation.DefaultArt
		}
		rotArt[int32(e.Gate)] = gachaArt(art)
	}

	s.gateIdx = map[int32]int{}
	for _, g := range src.Gates {
		id := int32(g.Info.ID)
		if _, seen := s.gateIdx[id]; seen {
			continue
		}
		gate := Gate{ID: id, Name: g.Info.Name, Type: int32(g.Info.Type), Gems: int32(g.Info.Gems),
			Honor: int32(g.Info.FriendPoints), Priority: int32(g.Info.Priority),
			Button: gachaArt(g.Info.Button), Background: gachaArt(g.Info.Background), Door: gachaArt(g.Info.Door),
			Caption: g.Info.CaptionMsg, Detail: g.Info.DetailMsg, Tiles: tilesOf[id]}
		if g.Record.Banner != nil {
			gate.Banner = gachaArt(*g.Record.Banner)
		}
		gate.Title = summon.CaptionTitle(gate.Caption)
		if strings.TrimSpace(gate.Title) == "" {
			gate.Title = gate.Name
		}
		if art, ok := rotArt[id]; ok {
			gate.Rotating, gate.RotationArt = true, art
		}
		s.fillPool(&gate, g)
		s.gateIdx[id] = len(s.gates)
		s.gates = append(s.gates, gate)
	}
	sort.SliceStable(s.gates, func(i, j int) bool { return s.gates[i].ID < s.gates[j].ID })
	for i, g := range s.gates {
		s.gateIdx[g.ID] = i
	}
	// The gates that give each unit.
	for _, g := range s.gates {
		for _, p := range g.Pool {
			if i, ok := s.unitIdx[p.UnitID]; ok {
				s.units[i].Gates = append(s.units[i].Gates, g.ID)
			}
		}
	}
}

// fillPool fills the gate's pool, its chances per unit and per rarity. P(unit) = sum of its
// weights ÷ total of positive weights, like the pull of SummonFrom.
func (s *Snapshot) fillPool(gate *Gate, g GateSource) {
	weights := map[int32]uint64{}
	names := map[int32]string{}
	var order []int32
	for _, pull := range g.Record.Pool {
		if pull.Weight == 0 {
			continue
		}
		id := int32(uint32(pull.UnitID))
		if _, seen := weights[id]; !seen {
			order = append(order, id)
		}
		weights[id] += uint64(pull.Weight)
		gate.TotalWeight += uint64(pull.Weight)
		if pull.Name != "" {
			names[id] = pull.Name
		}
	}
	shares := map[int32]*RarityShare{}
	for _, id := range order {
		p := PoolUnit{UnitID: id, Name: names[id], Weight: weights[id]}
		if u, ok := s.Unit(id); ok {
			p.Rarity, p.Element = u.Rarity, u.Element
			if p.Name == "" {
				p.Name = u.Name
			}
		}
		if gate.TotalWeight > 0 {
			p.Percent = 100 * float64(p.Weight) / float64(gate.TotalWeight)
		}
		gate.Pool = append(gate.Pool, p)
		sh := shares[p.Rarity]
		if sh == nil {
			sh = &RarityShare{Rarity: p.Rarity}
			shares[p.Rarity] = sh
		}
		sh.Units++
		sh.Weight += p.Weight
		sh.Percent += p.Percent
	}
	sort.SliceStable(gate.Pool, func(i, j int) bool {
		a, b := gate.Pool[i], gate.Pool[j]
		if a.Rarity != b.Rarity {
			return a.Rarity > b.Rarity
		}
		if a.Weight != b.Weight {
			return a.Weight > b.Weight
		}
		return a.UnitID < b.UnitID
	})
	for _, r := range sortedKeys(shares) {
		gate.ByRarity = append(gate.ByRarity, *shares[r])
	}
	slices.Reverse(gate.ByRarity)
}

// Gates returns all the gates of gacha.json, by id.
func (s *Snapshot) Gates() []Gate { return s.gates }

// Gate returns a gate by its id.
func (s *Snapshot) Gate(id int32) (Gate, bool) {
	i, ok := s.gateIdx[id]
	if !ok {
		return Gate{}, false
	}
	return s.gates[i], true
}

// GateTitle returns the title of a gate, "#<id>" if it is unknown.
func (s *Snapshot) GateTitle(id int32) string {
	if g, ok := s.Gate(id); ok && g.Title != "" {
		return g.Title
	}
	return "#" + strconv.Itoa(int(id))
}

// Tiles returns the static rail, in display order.
func (s *Snapshot) Tiles() []Tile { return s.tiles }

// Rotation returns the weekly rotation of the featured gates (Pool empty without a rotation).
func (s *Snapshot) Rotation() Rotation { return s.rotation }
