package main

// "Search" module of the web admin (batch W2, docs/web/catalog.md; batch 133): the searches
// of the entity pickers (/search/{kind}), the command palette and the search page, over
// the in-memory catalogue, the cache's reference tables and the database's players.

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/search"
	webworkshop "bfserver/internal/webadmin/workshop"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := search.Config{Engine: d.Engine, Catalog: catalog.Current, Refs: searchRefs,
			Players: admincore.New(admincore.Options{DB: d.DB, Log: d.Log}), Log: d.Log}
		if d.Content != nil {
			cfg.HasContent = d.Content.Has
			cfg.ContentDir = d.Content.Dir
		}
		cfg.Workshop = workshopImages
		// The workshop's contents in the pickers of its forms (docs/web/workshop.md § "Pickers"); a
		// content published since this startup waits for the next one.
		cfg.WorkshopEntries = webworkshop.SearchEntries(workshopService, time.Now(), workshopPlaceName)
		return search.Module(cfg)
	})
}

var (
	searchRefsMu  sync.Mutex
	searchRefsVal *search.Refs
)

// searchRefs returns the cache's reference tables, read once (they change only on restart);
// empty while the cache is not loaded.
func searchRefs() *search.Refs {
	searchRefsMu.Lock()
	defer searchRefsMu.Unlock()
	if searchRefsVal != nil {
		return searchRefsVal
	}
	c := cache.Instance()
	if c == nil {
		return &search.Refs{}
	}
	r := &search.Refs{}
	for _, k := range c.DungeonKeyMst() {
		thumb, _, _ := strings.Cut(k.ThumbnailImg, ",")
		notes := []i18n.Msg{search.NoteCap(int(int32(k.PossessionLimit)))}
		if k.DungeonID != 0 {
			notes = append(notes, search.NoteDungeon(int(int32(k.DungeonID))))
		}
		r.Keys = append(r.Keys, search.Ref{ID: strconv.Itoa(int(int32(k.ID))), Name: k.Name, Notes: notes,
			Thumb: refThumb("dungeon_key/", thumb)})
	}
	for _, md := range c.MedalMst() {
		r.Medals = append(r.Medals, search.Ref{ID: strconv.Itoa(int(int32(md.MedalID))), Name: md.Name,
			Notes: []i18n.Msg{search.NoteCap(int(int32(md.PossessionLimit)))}, Thumb: refThumb("medal/", md.ThumbnailImg)})
	}
	for _, t := range c.UserInfoResp().SummonTicketV2 {
		if t.ID == nil || int32(*t.ID) == 0 {
			continue
		}
		ref := search.Ref{ID: strconv.Itoa(int(int32(*t.ID)))}
		if t.Name != nil {
			ref.Name = *t.Name
		}
		if t.TargetGacha != nil && *t.TargetGacha != "" {
			ref.Notes = []i18n.Msg{search.NoteGate(*t.TargetGacha)}
		}
		if t.Image != nil {
			ref.Thumb = refThumb("summon_ticket_v2/", *t.Image)
		}
		r.TicketsV2 = append(r.TicketsV2, ref)
	}
	for _, s := range c.UnitSelectorGacha() {
		r.Selectors = append(r.Selectors, search.Ref{ID: strconv.Itoa(int(int32(s.SelectorID))), Name: s.Name,
			Notes: []i18n.Msg{search.NoteUnits(len(s.UnitPool)), search.NoteGate(strconv.Itoa(int(int32(s.GachaID))))},
			Thumb: refThumb("summon_ticket_v2/", s.Image)})
	}
	for _, a := range c.SummonerArmMst() {
		r.Arms = append(r.Arms, search.Ref{ID: strconv.Itoa(int(int32(a.ID))), Name: a.Name,
			Notes: []i18n.Msg{search.NoteRarity(int(int32(a.Rarity)))}, Thumb: refThumb("item/", a.ThumbnailImg)})
	}
	for _, s := range c.InitializeResp().ExtraPassiveSkills {
		ref := search.Ref{ID: strconv.Itoa(int(int32(s.ID)))}
		// A name left as a dictionary key (MST_EXTRAPASSIVESKILL_<id>_NAME) is not shown.
		if !strings.HasPrefix(s.SkillName, "MST_") {
			ref.Name = s.SkillName
		}
		if d := strings.TrimSpace(s.Description); d != "" && !strings.HasPrefix(d, "MST_") {
			ref.Info = web.Shorten(110, d)
		}
		r.Skills = append(r.Skills, ref)
	}
	r.Bursts, r.Leaders = burstRefs(c), leaderRefs(c)
	r.RaidQuests, r.RaidBosses, r.RaidMaps = raidRefs(c) // batch AT8b
	searchRefsVal = r
	return r
}

// burstRefs (batch AT5, workshop: a unit's skills) returns the Brave Bursts the client keeps
// for the whole session (ToZj4zyn 1: those of units, not of monsters), each with the unit that
// carries it.
func burstRefs(c *cache.ServerCache) []search.Ref {
	owners := map[int32]i18n.Msg{}
	for _, u := range c.UnitMst() {
		for _, x := range []struct {
			id   int32
			what string
		}{{int32(u.SkillID), "BB"}, {int32(u.ExtraSkillID), "SBB"}, {int32(u.UltimateSkillID), "UBB"}} {
			if _, seen := owners[x.id]; x.id != 0 && !seen {
				owners[x.id] = search.NoteBurstOf(x.what, u.UnitName)
			}
		}
	}
	var out []search.Ref
	for _, s := range c.SkillMst() {
		if s.Permanent != "1" {
			continue
		}
		id := int32(s.ID)
		ref := search.Ref{ID: strconv.Itoa(int(id))}
		if !strings.HasPrefix(s.SkillName, "MST_") {
			ref.Name = s.SkillName
		}
		if owner, ok := owners[id]; ok {
			ref.Notes = []i18n.Msg{owner}
		}
		if d := strings.TrimSpace(s.Description); d != "" && !strings.HasPrefix(d, "MST_") {
			ref.Info = web.Shorten(90, d)
		}
		out = append(out, ref)
	}
	return out
}

// leaderRefs (batch AT5) returns the leader skills.
func leaderRefs(c *cache.ServerCache) []search.Ref {
	var out []search.Ref
	for _, l := range c.LeaderSkillMst() {
		ref := search.Ref{ID: strconv.Itoa(int(int32(l.LeaderSkillID)))}
		if !strings.HasPrefix(l.Name, "MST_") {
			ref.Name = l.Name
		}
		if d := strings.TrimSpace(l.Description); d != "" && !strings.HasPrefix(d, "MST_") {
			ref.Info = web.Shorten(110, d)
		}
		out = append(out, ref)
	}
	return out
}

// raidRefs (batch AT8b, workshop: the templates of raid quests, bosses and maps) returns the
// quests (class, map, target), the bosses (parts) and the maps (points) of the raid tables.
func raidRefs(c *cache.ServerCache) (quests, bosses, maps []search.Ref) {
	mapNames := map[int32]string{}
	points := map[int32]int{}
	for _, p := range c.RaidPointMst() {
		points[int32(p.MapID)]++
	}
	for _, m := range c.RaidMapMst() {
		mapNames[int32(m.MapID)] = m.Name
		maps = append(maps, search.Ref{ID: strconv.Itoa(int(int32(m.MapID))), Name: m.Name,
			Notes: []i18n.Msg{search.NotePoints(points[int32(m.MapID)])}})
	}
	parts := map[int32]int{}
	for _, p := range c.RaidBossPartsMst() {
		parts[int32(p.BossID)]++
	}
	for _, b := range c.RaidBossMst() {
		bosses = append(bosses, search.Ref{ID: strconv.Itoa(int(int32(b.ID))), Name: b.Name,
			Notes: []i18n.Msg{search.NoteParts(parts[int32(b.ID)])}})
	}
	for _, q := range c.RaidMissionMst() {
		ref := search.Ref{ID: strconv.Itoa(int(int32(q.ID))), Name: q.Name,
			Notes: []i18n.Msg{search.NoteRaidClass(int(int32(q.RcID)), mapNames[int32(q.MapID)])}}
		if t := strings.TrimSpace(q.Comment); t != "" {
			ref.Info = web.Shorten(80, stripRaidMarkup(t))
		}
		quests = append(quests, ref)
	}
	return quests, bosses, maps
}

// stripRaidMarkup returns the text without the client's <color=…> tags.
func stripRaidMarkup(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// refThumb returns the thumbnail relative to content/ ("" without a declared file).
func refThumb(dir, file string) string {
	file = strings.TrimSpace(file)
	if file == "" || strings.Contains(file, "..") || strings.HasPrefix(file, "/") {
		return ""
	}
	return dir + file
}
