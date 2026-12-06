package db

// 06122026_I18nDomainsEnglish: the i18n domains that were French words or former package
// paths. A text stored by i18n.Encode ("i18n:1:{"d":"<domain>","id":…}") names the domain of
// its catalog, so the stored texts of the admin tables name the former ones (surcouche,
// atelier, internal/atelier…): they are rewritten to the new names (docs/web.md, "Language of
// the admin").
//
// The text columns of the admin tables listed below are read from the engine's catalog; in
// each, one UPDATE per domain replaces `"d":"<old>"` by `"d":"<new>"`, and its escaped form
// (`\"d\":\"<old>\"`, a stored text inside a JSON document), in the rows that hold a stored
// text. Each UPDATE is a single statement: a run interrupted between two resumes, and a second
// run finds nothing. The journal (admin_audit_log) is not rewritten: its reader accepts the
// former domains (internal/i18n, legacyDomains).

import (
	"maps"
	"slices"
	"strings"
)

// Frozen renaming of 06122026_I18nDomainsEnglish.
var (
	i18nDomainNames = map[string]string{"atelier": "workshop", "avis": "bounties", "calendrier": "calendar",
		"defis": "challenges", "evenements": "events", "cadeaux": "gifts", "raids-guilde": "guild-raids", "annonces": "news",
		"surcouche": "overlay", "joueurs": "players", "portails": "gates", "boutique": "shop", "site-public": "public-site",
		"recherche": "search", "internal/atelier": "internal/workshop", "internal/contenus": "internal/contentexport"}
	// i18nDomainTables: the admin tables whose text columns may hold a stored text. The overlay
	// versions are left out: their content is game files, and their summaries live in the journal.
	i18nDomainTables = []string{"admin_gift_campaigns", "admin_gift_deliveries", "web_bounties",
		"shop_categories", "shop_offers", "shop_purchases", "admin_mcp_keys", "admin_workshop_drafts", "admin_workshop_files",
		"admin_workshop_publications", "admin_themes", "admin_theme_files", "admin_theme_switches", "push_endpoints"}
)

// renameI18nDomains runs 06122026_I18nDomainsEnglish.
func renameI18nDomains(p *migrationClient) {
	olds := slices.Sorted(maps.Keys(i18nDomainNames))
	for _, table := range i18nDomainTables {
		if !p.hasTable(table) {
			continue
		}
		for _, col := range p.textColumns(table) {
			for _, old := range olds {
				n := i18nDomainNames[old]
				for _, q := range [][2]string{{`"d":"` + old + `"`, `"d":"` + n + `"`}, {`\"d\":\"` + old + `\"`, `\"d\":\"` + n + `\"`}} {
					// The column and table names come from the catalog of the frozen tables.
					p.execSqlSync("UPDATE "+table+" SET "+col+" = REPLACE("+col+", $1, $2) WHERE "+col+" LIKE '%i18n:1:%' AND REPLACE("+col+", $1, $2) <> "+col+";",
						q[0], q[1])
				}
			}
		}
	}
}

// textColumns returns the text columns of a table, whatever the engine.
func (p *migrationClient) textColumns(table string) []string {
	var out []string
	if pc, ok := p.db.conn.(*pgConnection); ok {
		if err := p.db.acquire(p.ctx); err != nil {
			panic(migrationError{err})
		}
		defer p.db.release()
		if err := pc.ensure(); err != nil {
			panic(migrationError{err})
		}
		res, err := pc.run("SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = '" +
			table + "' AND data_type IN ('text', 'character varying') ORDER BY ordinal_position")
		if err != nil {
			panic(migrationError{err})
		}
		for _, r := range res {
			for _, row := range r.rows {
				out = append(out, string(row[0]))
			}
		}
		return out
	}
	for _, r := range p.execSqlSync("SELECT name, type FROM pragma_table_info($1);", table).Rows() {
		if t := strings.ToUpper(r.String("type")); strings.Contains(t, "TEXT") || strings.Contains(t, "CHAR") {
			out = append(out, r.String("name"))
		}
	}
	return out
}
