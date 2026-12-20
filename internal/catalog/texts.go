package catalog

// The game data in a language (multilingual, batch B4; docs/web/public-site.md,
// docs/web/catalog.md). The catalog keeps the English of the server's tables; another
// language comes from the column in service: server/client_texts.json (extension X13), taken
// at startup by the forge, read through internal/storage. Its texts are stored by key of the
// client's dictionaries (MST_UNIT_<id>_NAME…); each name is looked up at its key, with the
// catalog's English as a fallback, key by key. With no file taken for the language: all in
// English. Read-only: nothing here changes a game response.

import (
	"strconv"
	"sync/atomic"

	"bfserver/internal/forge"
)

var textsFunc atomic.Pointer[func(lang string) map[string]string]

// SetTexts sets where the texts of a language come from (nil: the column in service,
// forge.ClientTextsFor). For tests.
func SetTexts(f func(lang string) map[string]string) {
	if f == nil {
		textsFunc.Store(nil)
		return
	}
	textsFunc.Store(&f)
}

func textsFor(lang string) map[string]string {
	if lang == "" || lang == "en" {
		return nil
	}
	if f := textsFunc.Load(); f != nil {
		return (*f)(lang)
	}
	return forge.ClientTextsFor(lang)
}

// Names is the game's names and descriptions in a language; the catalog's English as fallback.
// The zero value returns English.
type Names struct {
	s *Snapshot
	t map[string]string
}

// In returns the names of this snapshot in language lang ("en", a language without a column
// in service, or "": English). Cheap: call it per page.
func (s *Snapshot) In(lang string) Names { return Names{s: s, t: textsFor(lang)} }

// Translated reports whether the language has texts (a column in service).
func (n Names) Translated() bool { return len(n.t) > 0 }

// text returns the text of key in the language, otherwise en.
func (n Names) text(key, en string) string {
	if v, ok := n.t[key]; ok && v != "" {
		return v
	}
	return en
}

// Has reports whether the key has a text in the language.
func (n Names) Has(key string) bool {
	v, ok := n.t[key]
	return ok && v != ""
}

func mstKey(kind string, id int32, field string) string {
	return "MST_" + kind + "_" + strconv.Itoa(int(id)) + "_" + field
}

// Keys of the client's dictionaries (sgtext), collected from the dump
// (data/game/assets/content/sgtext).
//
//	unit                 MST_UNIT_<id>_NAME                         sgtext_units
//	BB, SBB, UBB         MST_SKILLS_<id>_NAME, _DESCRIPTION         sgtext_skillName, sgtext_SkillDescription
//	leader skill         MST_LEADERSKILLS_<id>_NAME, _DESCRIPTION   sgtext_leaderSkillName, …Description
//	extra skill          MST_EXTRAPASSIVESKILL_<id>_NAME, _DESCRIPTION
//	lore                 MST_UNITCOMMENT_<unit>_DESCRIPTION         sgtext_unitComments_D
//	area, dungeon        MST_DUNGEONS_AREA_<id>_NAME, MST_DUNGEONS_DUNGEON_<id>_NAME
//	mission              MST_DUNGEONS_MISSION_<id>_NAME             sgtext_Dungeons_M_NAME
//	Bazaar offer         the name of the unit it gives (MST_UNIT_<id>_NAME)
//	token                EVENT_TOKEN_<id>_NAME                      sgtext_Exchange_Token

// UnitKey returns the key of a unit's name.
func UnitKey(id int32) string { return mstKey("UNIT", id, "NAME") }

// UnitName returns the name of a unit in the language ("#<id>" if it is unknown).
func (n Names) UnitName(id int32) string {
	en := ""
	if n.s != nil {
		en = n.s.UnitName(id)
	} else {
		en = "#" + strconv.Itoa(int(id))
	}
	return n.text(UnitKey(id), en)
}

// Unit returns the name en of unit id in the language (en: the one the caller already shows).
func (n Names) Unit(id int32, en string) string { return n.text(UnitKey(id), en) }

// SkillKind is the table of a skill.
type SkillKind int

const (
	SkillLeader SkillKind = iota // leader_skill_mst
	SkillBurst                   // skill_mst: BB, SBB, UBB
	SkillExtra                   // extra_passive_skill_mst
)

func (k SkillKind) prefix() string {
	switch k {
	case SkillLeader:
		return "LEADERSKILLS"
	case SkillExtra:
		return "EXTRAPASSIVESKILL"
	}
	return "SKILLS"
}

// Skill returns the skill in the language (nil stays nil); the name and the description
// each fall back to English.
func (n Names) Skill(kind SkillKind, sk *Skill) *Skill {
	if sk == nil || len(n.t) == 0 {
		return sk
	}
	out := *sk
	out.Name = n.text(mstKey(kind.prefix(), sk.ID, "NAME"), sk.Name)
	out.Desc = n.text(mstKey(kind.prefix(), sk.ID, "DESCRIPTION"), sk.Desc)
	return &out
}

// SkillDescTranslated reports whether the description of a skill has a text in the language
// (false: the English one stands in for it).
func (n Names) SkillDescTranslated(kind SkillKind, id int32) bool {
	return n.Has(mstKey(kind.prefix(), id, "DESCRIPTION"))
}

// LoreTranslated reports whether a unit's lore has a text in the language.
func (n Names) LoreTranslated(unit int32) bool {
	return n.Has(mstKey("UNITCOMMENT", unit, "DESCRIPTION"))
}

// Detail returns a unit's page in the language: its skills and its lore.
func (n Names) Detail(unit int32, d UnitDetail) UnitDetail {
	if len(n.t) == 0 {
		return d
	}
	d.Leader = n.Skill(SkillLeader, d.Leader)
	d.Burst = n.Skill(SkillBurst, d.Burst)
	d.Super = n.Skill(SkillBurst, d.Super)
	d.Ultimate = n.Skill(SkillBurst, d.Ultimate)
	d.Extra = n.Skill(SkillExtra, d.Extra)
	d.Lore = n.text(mstKey("UNITCOMMENT", unit, "DESCRIPTION"), d.Lore)
	return d
}

// Mission returns the name of a mission in the language (en: the catalog's one).
func (n Names) Mission(id int32, en string) string {
	return n.text(mstKey("DUNGEONS_MISSION", id, "NAME"), en)
}

// Dungeon returns the name of a dungeon in the language.
func (n Names) Dungeon(id int32, en string) string {
	return n.text(mstKey("DUNGEONS_DUNGEON", id, "NAME"), en)
}

// Area returns the name of an area in the language.
func (n Names) Area(id int32, en string) string {
	return n.text(mstKey("DUNGEONS_AREA", id, "NAME"), en)
}

// Place returns the area and dungeon of a mission ("Mistral · Adventurer's Prairie"), like
// UnitSource.Place, in the language; en if the mission is unknown.
func (n Names) Place(mission int32, en string) string {
	if len(n.t) == 0 || n.s == nil {
		return en
	}
	m, ok := n.s.Mission(mission)
	if !ok {
		return en
	}
	m.AreaName = n.Area(m.Area, m.AreaName)
	m.DungeonName = n.Dungeon(m.Dungeon, m.DungeonName)
	return n.s.place(m)
}

// Offer returns the name of a Bazaar offer in the language: that of the unit it gives. The
// offers of event_exchange.json have their own ids ("13-6-730312"), not those of the
// client's MST_ET_EXCHANGE_<id>_NAME keys: the other offers stay in English.
func (n Names) Offer(o BazaarOffer) string {
	if o.RewardType == 6 && o.Target != 0 {
		return n.text(UnitKey(o.Target), o.Name)
	}
	return o.Name
}

// Token returns the name of an event token in the language.
func (n Names) Token(id int32, en string) string {
	return n.text("EVENT_TOKEN_"+strconv.Itoa(int(id))+"_NAME", en)
}
