package catalog

import (
	"strconv"

	"bfserver/internal/gme"
)

// Unit is a unit of unit_mst (balance overlay applied).
type Unit struct {
	ID        int32
	Name      string
	Rarity    int32  // 1 to 7; 8: Omni
	Element   string // fire, water, earth, thunder, light, dark; "" unknown
	Cost      int32
	MaxLevel  int32
	HP        int32 // stats at max level
	ATK       int32
	DEF       int32
	REC       int32
	LeaderID  int32 // leader_skill_id
	SkillID   int32 // skill_id (BB)
	ExtraID   int32 // extra_skill_id
	InArchive bool  // present in the unit archive (a gift can give it)
	Gates     []int32
	// Kind and Sex: the type (kind: 0 battle unit, 1 fusion material, 2 evolution material,
	// beyond that other materials) and the gender (sex: 1 male, 2 female, 0 none) from
	// unit_mst (batch 132: facets of the public site's list, KindKey and GenderKey).
	Kind int32
	Sex  int32
	// AltArt: the species has an alternate artwork (the five alternate frames of its unit_mst
	// row, gme.UnitHasAltArt), unit_ills_*_<id>_2.png (AltThumb, AltIllustration).
	AltArt bool
}

// Thumb returns the thumbnail, relative to content/.
func (u Unit) Thumb() string { return "unit/img/unit_ills_thum_" + strconv.Itoa(int(u.ID)) + ".png" }

// Illustration returns the full-body artwork, relative to content/.
func (u Unit) Illustration() string {
	return "unit/img/unit_ills_full_" + strconv.Itoa(int(u.ID)) + ".png"
}

// AltThumb returns the thumbnail of the alternate artwork, relative to content/.
func (u Unit) AltThumb() string {
	return "unit/img/unit_ills_thum_" + strconv.Itoa(int(u.ID)) + "_2.png"
}

// AltIllustration returns the alternate full-body artwork, relative to content/.
func (u Unit) AltIllustration() string {
	return "unit/img/unit_ills_full_" + strconv.Itoa(int(u.ID)) + "_2.png"
}

// elementNames is the element 1..6 of unit_mst (forge.ElementName), as a key.
var elementNames = [...]string{"fire", "water", "earth", "thunder", "light", "dark"}

// ElementKey returns the key of a unit_mst element (1 fire … 6 dark), "" out of bounds.
func ElementKey(element int32) string {
	if element >= 1 && element <= 6 {
		return elementNames[element-1]
	}
	return ""
}

func (s *Snapshot) buildUnits(src Sources) {
	s.unitIdx = map[int32]int{}
	for _, row := range src.Units {
		id := int32(row.ID)
		if id == 0 {
			continue
		}
		if _, seen := s.unitIdx[id]; seen {
			continue // the first row of an id wins, like the in-game pages
		}
		s.unitIdx[id] = len(s.units)
		s.units = append(s.units, Unit{ID: id, Name: row.UnitName, Rarity: int32(row.Rarity),
			Element: ElementKey(int32(row.Element)), Cost: int32(row.Cost), MaxLevel: int32(row.MaxLv),
			HP: int32(row.MaxHp), ATK: int32(row.MaxAtk), DEF: int32(row.MaxDef), REC: int32(row.MaxRec),
			LeaderID: int32(row.LeaderSkillID), SkillID: int32(row.SkillID), ExtraID: int32(row.ExtraSkillID),
			InArchive: src.ArchiveUnits[uint32(id)], Kind: int32(row.Kind), Sex: int32(row.Sex), AltArt: gme.UnitHasAltArt(&row)})
	}
}

// Units returns all the units, in unit_mst order. The slice is the snapshot's: do not
// modify it.
func (s *Snapshot) Units() []Unit { return s.units }

// Unit returns a unit by its id.
func (s *Snapshot) Unit(id int32) (Unit, bool) {
	i, ok := s.unitIdx[id]
	if !ok {
		return Unit{}, false
	}
	return s.units[i], true
}

// UnitName returns the name of a unit, "#<id>" if it is unknown.
func (s *Snapshot) UnitName(id int32) string {
	if u, ok := s.Unit(id); ok && u.Name != "" {
		return u.Name
	}
	return "#" + strconv.Itoa(int(id))
}
