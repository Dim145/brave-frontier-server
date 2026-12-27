package overlay

// Registry of the overlay files (plan, appendix C; docs/web/overlay.md): for each path
// relative to BF_BALANCE_ROOT, its kind, when the server reads it, its domain (export by
// domain) and the admin batch that edits it.

import (
	"path"
	"slices"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/i18n"
)

// Apply says when the server reads a file.
type Apply int

const (
	// ApplyHot: reloaded live (rules.json every 2 s, tuning.json when it changes…).
	ApplyHot Apply = iota
	// ApplyBoot: read at startup; a modification waits for the next restart.
	ApplyBoot
)

// Label returns "live" or "at startup".
func (a Apply) Label() i18n.Msg {
	if a == ApplyHot {
		return tr.N("live")
	}
	return tr.N("at startup")
}

// File kinds (Kind.ID).
const (
	KindRules    = "rules"
	KindTuning   = "tuning"
	KindCapture  = "capture"
	KindStarter  = "starter"
	KindUnitMst  = "unit_mst"
	KindMst      = "mst"
	KindRecords  = "records"
	KindWhole    = "whole"
	KindMission  = "mission"
	KindNews     = "news"
	KindUnread   = "unread" // a file the server does not read
	KindManifest = "content"
)

// Kind is a kind of overlay file.
type Kind struct {
	ID      string
	Label   i18n.Msg
	Pattern string // shape of the path
	Apply   Apply
	Reload  i18n.Msg // when the server reloads it
	Format  i18n.Msg // format, in one sentence
	Batches i18n.Msg // admin batches that edit it
}

var kinds = []Kind{
	{KindRules, tr.N("Rules (squads, unlocks, windows)"), "server/rules.json", ApplyHot,
		tr.N("every 2 s"),
		tr.N("strict: \"format\": 1, unknown key rejected, 1 MiB at most"), Raw("W6, W7")},
	{KindTuning, tr.N("Fusion and capture settings"), "server/tuning.json", ApplyHot,
		tr.N("when it changes"),
		tr.N("flat object of numbers, unknown key ignored"), Raw("W10")},
	{KindCapture, tr.N("Captures by unit and by mission"), "server/capture.json", ApplyHot,
		tr.N("when it changes"),
		tr.N("units and missions: enabled, rate"), Raw("W10, W6")},
	{KindStarter, tr.N("Starter pack (end of the tutorial)"), "server/starter.json", ApplyHot,
		tr.N("at each end of the tutorial"),
		tr.N("strict: \"format\": 1, 10 items and 10 units at most"), Raw("W10")},
	{KindUnitMst, tr.N("Unit balance"), "server/unit_mst.json", ApplyBoot, tr.N("at startup"),
		tr.N("complete UnitMst rows, replaced by id"), tr.N("expert mode")},
	{KindMst, tr.N("MST table"), "server/mst/<table>.json", ApplyBoot, tr.N("at startup"),
		tr.N("\"format\": 1, rows, groups or object"), tr.N("W6 to W9, W13, expert mode")},
	{KindRecords, tr.N("Archive by records"), "server/archive/<file>.json", ApplyBoot, tr.N("at startup"),
		tr.N("\"format\": 1, records (and delete)"), tr.N("W7, W8, expert mode")},
	{KindWhole, tr.N("Archive as a whole file"), "server/archive/<file>.json", ApplyBoot, tr.N("at startup"),
		tr.N("shape of the image's file, read strictly"), Raw("W7, W8, W10")},
	{KindMission, tr.N("Hand-made battle"), "server/missions/<id>.json", ApplyHot, tr.N("every 2 s"),
		tr.N("a MissionRecord"), Raw("W6")},
	{KindNews, tr.N("Game news"), "news/posts.json", ApplyHot, tr.N("at each login, if it changed"),
		tr.N("page and posts (UTC times)"), Raw("W9")},
	{KindManifest, tr.N("Published client table"), "content/<TABLE>/…", ApplyHot, tr.N("at each Initialize"),
		tr.N("manifest and .dat (AES)"), tr.N("W15 (read only)")},
	// The Go extensions, in the order of docs/web/overlay.md: X6, X7, X8, X9, X13, X17, X20, X21, then X18, X27, X29 and X41.
	// Declared here, not by the init() of their file: the order does not depend on file names.
	{KindVortex, tr.N("Vortex days (extension X6)"), PathVortex, ApplyBoot, tr.N("at startup"),
		tr.N("strict: \"format\": 1, days, always_open, weekend_opens_all; 64 KiB at most"), Raw("W6")},
	{KindHunterEvent, tr.N("Frontier Hunter event in service (extension X7)"), PathHunterEvent, ApplyBoot, tr.N("at startup"),
		tr.N("strict: \"format\": 1 and event, nothing else; 4 KiB at most"), Raw("W13")},
	{KindRaids, tr.N("Original raids (extension X8)"), PathRaids, ApplyHot, tr.N("within 2 s, and when the enemy AIs change (extension X23)"),
		tr.N("strict: \"format\": 1, quests (route, bosses) and drops; 4 MiB at most"), Raw("import")},
	{KindClientUnits, tr.N("Units published to the client (extension X9)"), PathClientUnits, ApplyBoot, tr.N("at startup"),
		tr.N("strict: \"format\": 1, units, rows (rows of the unit tables) and archive (records added to the unit archive, extension X10); 16 MiB at most"), Raw("import")},
	{KindClientTexts, tr.N("Client texts by language (extension X13)"), PathClientTexts, ApplyBoot, tr.N("at startup"),
		tr.N("strict: \"format\": 1, language (\"fr\") and texts (by dictionary sgtext_<name>, text by key, templates of the English); 32 MiB at most"), Raw("import")},
	{KindClientTextsDict, tr.N("Client texts, one file per dictionary (extension X13)"), ClientTextsDir + "/sgtext_<name>.json", ApplyBoot, tr.N("at startup"),
		tr.N("strict: \"format\": 2, language (\"fr\"), dictionary (the file's name), then texts, added and english; server.json: format, language and server. Replaces what client_texts.json says of the dictionary; 16 MiB at most"), Raw("import")},
	{KindClientUnitsWorkshop, tr.N("Workshop units and items (extension X17)"), PathClientUnitsWorkshop, ApplyBoot, tr.N("at startup"),
		tr.N("the shape of client_units.json (units may be missing with items), validated with it as a single file; written by the workshop at each publication"), tr.N("workshop")},
	{KindClientPlaces, tr.N("Dungeons, missions and recipes published to the client (extension X20)"), PathClientPlaces, ApplyBoot, tr.N("at startup"),
		tr.N("strict: \"format\": 1, dungeons, missions and recipes (ids of the server's tables), lands (rows of F_LAND_MST); 1 MiB at most; written by the workshop at each publication"), tr.N("workshop, import")},
	{KindClientRaids, tr.N("Raid quests, bosses and maps published to the client (extension X21)"), PathClientRaids, ApplyBoot, tr.N("at startup"),
		tr.N("strict: \"format\": 1, quests, bosses and maps (ids of the server's raid tables), elemental_locks (rows of F_RAID_ELEMENTAL_LOCK_MST); 1 MiB at most; written by the workshop at each publication"), tr.N("workshop, import")},
	{KindGuildRaid, tr.N("Guild raid data (extension X18)"), PathGuildRaid, ApplyBoot,
		tr.N("at startup if BF_GUILD_RAID is on, or \"Reload\" in Guild raids"),
		tr.N("strict: \"format\": 1, research, guardians and raid, references checked; 4 MiB at most"), Raw("import")},
	{KindArenaBots, tr.N("Generated Arena bots (extension X27)"), PathArenaBots, ApplyHot, tr.N("when it changes, at the next Arena search"),
		tr.N("strict: \"format\": 1 and enabled, then share, level, stats, rarities, style, elements and names; 16 KiB at most"), Raw("Arena")},
	{KindComebackGift, tr.N("Comeback gift (extension X29)"), PathComebackGift, ApplyHot, tr.N("when it changes, at the next login"),
		tr.N("strict: \"format\": 1, enabled and gifts (1 to 12), then absent_days and text; 16 KiB at most"), Raw("Gifts")},
	{KindClientScripts, tr.N("Quest dialogues by language (extension X41)"), ClientScriptsDir + "/<language>/<group>.json", ApplyHot, tr.N("when it changes, within 2 s"),
		tr.N("strict: \"format\": 1, language (the folder), group (the file's name) and scripts (by script name: names of the speakers, and lines with the English to the byte, its text and the occurrence n); 4 MiB at most"), Raw("import")},
	// The last one: the fallback of KindByID.
	{KindUnread, tr.N("File the server does not read"), "", ApplyBoot, tr.N("never"), i18n.Msg{}, i18n.Msg{}},
}

// KindByID returns the kind with id id.
func KindByID(id string) Kind {
	for _, k := range kinds {
		if k.ID == id {
			return k
		}
	}
	return kinds[len(kinds)-1]
}

// Kinds returns the kinds, in the order of appendix C.
func Kinds() []Kind { return slices.Clone(kinds) }

// Archive is an archive override the server reads (server/archive/<File>).
type archiveFile struct {
	File        string
	Records     bool // by records (otherwise whole file)
	AllowDelete bool
	Domain      string
	Label       i18n.Msg
}

var archiveFiles = []archiveFile{
	{"gacha.json", true, false, DomainSummon, tr.N("Gates (pools, visuals, captions)")},
	{"event_exchange.json", true, true, DomainEvents, tr.N("Event Bazaar")},
	{"ai.json", true, false, DomainMissions, tr.N("Enemy AI")},
	{"summon_rotation.json", false, false, DomainSummon, tr.N("Weekly gate rotation")},
	{"event_rotation.json", false, false, DomainEvents, tr.N("Featured event rotation")},
	{"login_campaign.json", false, false, DomainLogin, tr.N("Login calendar")},
	{"boss_drops.json", false, false, DomainBonus, tr.N("Boss captures")},
}

func archiveFileOf(name string) (archiveFile, bool) {
	for _, a := range archiveFiles {
		if a.File == name {
			return a, true
		}
	}
	return archiveFile{}, false
}

// Domains (export and import by domain).
const (
	DomainRules    = "rules"
	DomainMissions = "missions"
	DomainSummon   = "gates"
	DomainEvents   = "events"
	DomainLogin    = "login"
	DomainNews     = "news"
	DomainBonus    = "bonus"
	DomainChallens = "challenges"
	DomainBalance  = "balance"
	// DomainAll: the domain of a complete export.
	DomainAll = "all"
)

// legacyDomains maps the domain ids written before 2026-12-06 to their names since. The
// envelopes exported then carry them: an import reads them for good (operators keep backups).
var legacyDomains = map[string]string{"regles": DomainRules, "portails": DomainSummon, "evenements": DomainEvents,
	"connexion": DomainLogin, "annonces": DomainNews, "defis": DomainChallens, "equilibrage": DomainBalance, "tout": DomainAll}

// CanonDomain returns the current id of a domain id, former ones included; any other as is.
func CanonDomain(id string) string {
	if n, ok := legacyDomains[id]; ok {
		return n
	}
	return id
}

// Domain is an export domain.
type Domain struct {
	ID    string
	Label i18n.Msg
}

var domains = []Domain{
	{DomainRules, tr.N("Rules (rules.json)")},
	{DomainMissions, tr.N("Missions and battles")},
	{DomainSummon, tr.N("Gates and rotation")},
	{DomainEvents, tr.N("Events and bazaar")},
	{DomainLogin, tr.N("Login calendar")},
	{DomainNews, tr.N("News and links")},
	{DomainBonus, tr.N("Gifts and bonuses")},
	{DomainChallens, tr.N("Challenges (raids, Frontier, Colosseum)")},
	{DomainBalance, tr.N("Balance (other tables)")},
}

// Domains returns the export domains, in order.
func Domains() []Domain { return slices.Clone(domains) }

// DomainLabel returns the label of a domain, a zero Msg if it is unknown.
func DomainLabel(id string) i18n.Msg {
	for _, d := range domains {
		if d.ID == id {
			return d.Label
		}
	}
	return i18n.Msg{}
}

// mstDomains maps the MST tables the batches edit to their domain; the others: balance.
var mstDomains = map[string]string{
	"gacha_mst.json": DomainSummon, "gacha_category_mst.json": DomainSummon, "gacha_effect_mst.json": DomainSummon,
	"summon_ticket_v2_mst.json": DomainSummon, "unit_selector_gacha_ticket_mst.json": DomainSummon,
	"resummon_gacha_mst.json": DomainSummon,
	"mission_mst.json":        DomainMissions, "dungeon_mst.json": DomainMissions, "area_mst.json": DomainMissions,
	"gate_mst.json": DomainMissions, "dungeon_key_mst.json": DomainMissions,
	"login_campaign_mst.json": DomainLogin, "login_campaign_reward_mst.json": DomainLogin,
	"url_mst.json": DomainNews, "banner_info_mst.json": DomainNews, "information_mst.json": DomainNews,
	"help_mst.json": DomainNews, "help_sub_mst.json": DomainNews,
	"event_token_mst.json": DomainEvents, "general_event_mst.json": DomainEvents,
	"challenge_mst.json": DomainChallens, "challenge_rank_reward_mst.json": DomainChallens,
	"challenge_mvp_mst.json": DomainChallens, "challenge_hr_mst.json": DomainChallens,
	"colosseum_class_mst.json": DomainChallens, "colosseum_extra_rule_mst.json": DomainChallens,
	"colosseum_formation_mst.json": DomainChallens, "colosseum_support_mst.json": DomainChallens,
	"frontier_gate_mst.json": DomainChallens, "frontier_gate_reward_mst.json": DomainChallens,
	"frontier_gate_support_mst.json": DomainChallens, "arena_rank_mst.json": DomainChallens,
	// Batch AT8b: the raid tables (the workshop publishes its quests, bosses and maps there).
	"raid_world_mst.json": DomainChallens, "raid_map_mst.json": DomainChallens, "raid_point_mst.json": DomainChallens,
	"raid_rc_mst.json": DomainChallens, "raid_playstyle_mst.json": DomainChallens, "raid_boss_mst.json": DomainChallens,
	"raid_boss_parts_mst.json": DomainChallens, "raid_boss_route_mst.json": DomainChallens, "raid_mission_mst.json": DomainChallens,
	"raid_mission_boss_mst.json": DomainChallens, "raid_mission_clear_cnd_mst.json": DomainChallens,
	"raid_mission_point_mst.json": DomainChallens, "raid_user_route_mst.json": DomainChallens, "raid_battle_group_mst.json": DomainChallens,
}

// Spec is what the registry knows about a path of the overlay.
type Spec struct {
	Path   string // relative to BF_BALANCE_ROOT, separated by "/"
	Kind   Kind
	Domain string
	Label  i18n.Msg // label of the file
	// Table: for server/mst/<table>.json, the file of mst_root; Archive: for
	// server/archive/<file>, its name; Mission: the id of server/missions/<id>.json.
	Table   string
	Archive string
	Mission uint32
	// Records, AllowDelete: archive override by records.
	Records     bool
	AllowDelete bool
	// Unread: the reason why the server does not read this file ("" if it reads it).
	Unread string
	// Writable: the admin can write it.
	Writable bool
}

// ErrPath is a path outside the overlay, or one the admin does not write.
var ErrPath = localized(tr.N("invalid overlay path"))

// CleanPath returns a clean relative path ("server/rules.json"); it rejects absolute paths,
// "..", hidden components and control characters.
func CleanPath(p string) (string, error) {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if p == "" || strings.HasPrefix(p, "/") || len(p) > 256 || strings.ContainsAny(p, "\x00\r\n\t") {
		return "", ErrPath
	}
	clean := path.Clean(p)
	if clean != p || clean == "." {
		return "", ErrPath
	}
	for _, part := range strings.Split(clean, "/") {
		if part == "" || part == "." || part == ".." || strings.HasPrefix(part, ".") {
			return "", ErrPath
		}
	}
	return canonicalPath(clean), nil
}

// legacyPaths maps the overlay files whose name changed on 2026-12-06: path written now ->
// path the code before wrote. Nothing is moved: the old file is read while the new one is
// absent, a deletion removes both, an old path given to the admin, to MCP or in an import
// (CleanPath) and the versions recorded under it (admin_overlay_versions.path, read through
// canonicalPath) are the new path. There is no end date.
var legacyPaths = map[string]string{
	PathClientUnitsWorkshop: PathClientUnitsWorkshopLegacy,
}

// canonicalPath returns the path written now for p (p itself if its name did not change).
func canonicalPath(p string) string {
	for cur, old := range legacyPaths {
		if p == old {
			return cur
		}
	}
	return p
}

// legacyPath returns the old name of the overlay file p (false: its name did not change).
func legacyPath(p string) (string, bool) {
	old, ok := legacyPaths[p]
	return old, ok
}

// Lookup returns what the registry knows about p (already clean). False for a path nothing
// describes (it may exist on disk: kind KindUnread, not writable).
func Lookup(p string) (Spec, bool) {
	p = canonicalPath(p)
	s := Spec{Path: p, Kind: KindByID(KindUnread), Domain: DomainBalance}
	switch p {
	case "server/rules.json":
		return s.with(KindRules, DomainRules, tr.N("Rules")), true
	case "server/tuning.json":
		return s.with(KindTuning, DomainBonus, tr.N("Fusion and capture settings")), true
	case "server/capture.json":
		return s.with(KindCapture, DomainBonus, tr.N("Captures")), true
	case "server/starter.json":
		return s.with(KindStarter, DomainBonus, tr.N("Starter pack")), true
	case "server/unit_mst.json":
		return s.with(KindUnitMst, DomainBalance, tr.N("Unit balance")), true
	case "news/posts.json":
		return s.with(KindNews, DomainNews, tr.N("Game news")), true
	case PathVortex:
		return s.with(KindVortex, DomainMissions, tr.N("Vortex days")), true
	case PathHunterEvent:
		return s.with(KindHunterEvent, DomainChallens, tr.N("Frontier Hunter event in service")), true
	case PathRaids:
		return s.with(KindRaids, DomainChallens, tr.N("Original raids")), true
	case PathClientUnits:
		return s.with(KindClientUnits, DomainBalance, tr.N("Units published to the client")), true
	case PathClientUnitsWorkshop:
		return s.with(KindClientUnitsWorkshop, DomainBalance, tr.N("Workshop units and items")), true
	case PathClientTexts:
		return s.with(KindClientTexts, DomainBalance, tr.N("Client texts by language")), true
	case PathClientPlaces:
		return s.with(KindClientPlaces, DomainMissions, tr.N("Dungeons, missions and recipes published to the client")), true
	case PathClientRaids:
		return s.with(KindClientRaids, DomainChallens, tr.N("Raid quests, bosses and maps published to the client")), true
	case PathGuildRaid:
		return s.with(KindGuildRaid, DomainChallens, tr.N("Guild raid data")), true
	case PathArenaBots:
		return s.with(KindArenaBots, DomainChallens, tr.N("Generated Arena bots")), true
	case PathComebackGift:
		return s.with(KindComebackGift, DomainBonus, tr.N("Comeback gift")), true
	}
	dir, name := path.Split(p)
	switch dir {
	case "server/mst/":
		if path.Ext(name) != ".json" {
			return s, false
		}
		s = s.with(KindMst, DomainBalance, tr.M("Table %s", name))
		s.Table = name
		if d, ok := mstDomains[name]; ok {
			s.Domain = d
		}
		if _, read := mstTables[name]; !read {
			s.Unread = "the game server does not read " + name
			s.Writable = false
		}
		return s, true
	case "server/archive/":
		if path.Ext(name) != ".json" {
			return s, false
		}
		s.Archive = name
		if a, ok := archiveFileOf(name); ok {
			kind := KindWhole
			if a.Records {
				kind = KindRecords
			}
			s = s.with(kind, a.Domain, a.Label)
			s.Records, s.AllowDelete = a.Records, a.AllowDelete
			if name == "ai.json" {
				// Go extension X23: the AIs are merged again when the file changes, and the
				// hand-built battles checked again against them.
				s.Kind.Apply, s.Kind.Reload = ApplyHot, tr.N("within 2 s; the hand-made battles are checked again (extension X23)")
			}
			return s, true
		}
		s.Label = Raw(name)
		s.Unread = "the game server does not take an overlay of " + name
		return s, true
	case "server/missions/":
		id, ok := archive.MissionOverlayID(name)
		if !ok {
			s.Label = Raw(name)
			s.Unread = "only files named <mission id>.json are read"
			return s, true
		}
		s = s.with(KindMission, DomainMissions, tr.M("Hand-made battle of mission %s", strings.TrimSuffix(name, ".json")))
		s.Mission = id
		return s, true
	}
	if strings.HasPrefix(p, ClientTextsDir+"/") {
		return clientTextsSpec(s), true
	}
	if strings.HasPrefix(p, ClientScriptsDir+"/") {
		return clientScriptsSpec(s), true
	}
	if strings.HasPrefix(p, "content/") {
		s.Kind = KindByID(KindManifest)
		s.Label = Raw(p)
		s.Domain = ""
		return s, true
	}
	return s, false
}

func (s Spec) with(kind, domain string, label i18n.Msg) Spec {
	s.Kind = KindByID(kind)
	s.Domain = domain
	s.Label = label
	s.Writable = true
	return s
}

// FixedPaths returns the fixed paths of the registry (excluding MST tables, hand-made battles
// and archives), to offer a new file.
func FixedPaths() []string {
	out := []string{"server/rules.json", "server/tuning.json", "server/capture.json", "server/starter.json",
		"server/unit_mst.json", "news/posts.json", PathVortex, PathHunterEvent, PathRaids, PathClientUnits, PathClientTexts, PathArenaBots, PathComebackGift}
	for _, a := range archiveFiles {
		out = append(out, "server/archive/"+a.File)
	}
	return out
}

// MstTableNames returns the tables the server reads (a server/mst/<nom> override is possible).
func MstTableNames() []string {
	out := make([]string, 0, len(mstTables))
	for name := range mstTables {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}
