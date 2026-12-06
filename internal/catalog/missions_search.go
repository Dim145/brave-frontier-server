package catalog

// Search for dungeons and areas (batch W6), for the target pickers of the rules editor;
// same ranks as the other searches (search.go).

// SearchDungeons returns the dungeons that match q (name, then name of the area).
func (s *Snapshot) SearchDungeons(q Query, limit int) []Dungeon {
	var hits []ranked
	for i, d := range s.dungeons {
		sc, ok := q.Score(int64(d.ID), d.Name)
		if !ok {
			if a, found := s.Area(d.Area); found {
				if sc, ok = q.Score(-1, a.Name); ok {
					sc += 2
				}
			}
		}
		if ok {
			hits = append(hits, ranked{sc, int64(d.ID), i})
		}
	}
	out := []Dungeon{}
	for _, h := range rank(hits, limit) {
		out = append(out, s.dungeons[h.index])
	}
	return out
}

// SearchAreas returns the areas that match q.
func (s *Snapshot) SearchAreas(q Query, limit int) []Area {
	var hits []ranked
	for i, a := range s.areas {
		if sc, ok := q.Score(int64(a.ID), a.Name); ok {
			hits = append(hits, ranked{sc, int64(a.ID), i})
		}
	}
	out := []Area{}
	for _, h := range rank(hits, limit) {
		out = append(out, s.areas[h.index])
	}
	return out
}
