package catalog

import "strconv"

// Area is an area of area_mst.
type Area struct {
	ID   int32
	Land int32
	Name string
	Type int32 // area_type
}

// Dungeon is a dungeon of dungeon_mst.
type Dungeon struct {
	ID       int32
	Area     int32
	Land     int32
	Name     string
	Type     int32 // dungeon_type: 1 Frontier Hunter, 2 and 8 laboratory, 6 training, 100 daily…
	Missions []int32
}

// Mission is a mission of mission_mst.
type Mission struct {
	ID          int32
	Name        string // name_key (the game's English name)
	Land        int32
	Area        int32
	Dungeon     int32
	AreaName    string
	DungeonName string
	DungeonType int32
	Energy      int32
	Battles     int32
	Exp         int32
	Zel         int32
	Karma       int32
	Vortex      bool // Vortex mission
}

func (s *Snapshot) buildMissions(src Sources) {
	s.areaIdx = map[int32]int{}
	for _, row := range src.Areas {
		id := int32(row.AreaID)
		if id == 0 {
			continue
		}
		if _, seen := s.areaIdx[id]; seen {
			continue
		}
		s.areaIdx[id] = len(s.areas)
		s.areas = append(s.areas, Area{ID: id, Land: int32(row.LandID), Name: row.Name, Type: int32(row.AreaType)})
	}
	s.dungeonIdx = map[int32]int{}
	for _, row := range src.Dungeons {
		id := int32(row.DungeonID)
		if id == 0 {
			continue
		}
		if _, seen := s.dungeonIdx[id]; seen {
			continue
		}
		s.dungeonIdx[id] = len(s.dungeons)
		s.dungeons = append(s.dungeons, Dungeon{ID: id, Area: int32(row.AreaID), Land: int32(row.LandID),
			Name: row.Name, Type: int32(row.DungeonType)})
	}
	s.missionIdx = map[int32]int{}
	for _, row := range src.Missions {
		id := int32(row.ID)
		if id == 0 {
			continue
		}
		if _, seen := s.missionIdx[id]; seen {
			continue
		}
		m := Mission{ID: id, Name: row.NameKey, Land: int32(row.LandID), Area: int32(row.AreaID),
			Dungeon: int32(row.DungeonID), Energy: int32(row.EnergyUse), Battles: int32(row.BattleCount),
			Exp: int32(row.Exp), Zel: int32(row.Zel), Karma: int32(row.Karma), Vortex: src.VortexMiss[id]}
		if a, ok := s.Area(m.Area); ok {
			m.AreaName = a.Name
		}
		if i, ok := s.dungeonIdx[m.Dungeon]; ok {
			d := &s.dungeons[i]
			m.DungeonName, m.DungeonType = d.Name, d.Type
			d.Missions = append(d.Missions, id)
		}
		s.missionIdx[id] = len(s.missions)
		s.missions = append(s.missions, m)
	}
}

// Missions returns all the missions, in mission_mst order.
func (s *Snapshot) Missions() []Mission { return s.missions }

// Mission returns a mission by its id.
func (s *Snapshot) Mission(id int32) (Mission, bool) {
	i, ok := s.missionIdx[id]
	if !ok {
		return Mission{}, false
	}
	return s.missions[i], true
}

// MissionName returns the name of a mission, "#<id>" if it is unknown.
func (s *Snapshot) MissionName(id int32) string {
	if m, ok := s.Mission(id); ok && m.Name != "" {
		return m.Name
	}
	return "#" + strconv.Itoa(int(id))
}

// Dungeons returns all the dungeons, in dungeon_mst order.
func (s *Snapshot) Dungeons() []Dungeon { return s.dungeons }

// Dungeon returns a dungeon by its id.
func (s *Snapshot) Dungeon(id int32) (Dungeon, bool) {
	i, ok := s.dungeonIdx[id]
	if !ok {
		return Dungeon{}, false
	}
	return s.dungeons[i], true
}

// DungeonName returns the name of a dungeon, "#<id>" if it is unknown.
func (s *Snapshot) DungeonName(id int32) string {
	if d, ok := s.Dungeon(id); ok && d.Name != "" {
		return d.Name
	}
	return "#" + strconv.Itoa(int(id))
}

// Areas returns all the areas, in area_mst order.
func (s *Snapshot) Areas() []Area { return s.areas }

// Area returns an area by its id.
func (s *Snapshot) Area(id int32) (Area, bool) {
	i, ok := s.areaIdx[id]
	if !ok {
		return Area{}, false
	}
	return s.areas[i], true
}
