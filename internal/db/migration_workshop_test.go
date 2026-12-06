package db

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Tests of 06122026_WorkshopEnglish: drafts, files and publications written with the former
// names (as the code before the renaming wrote them) come out with the English ones; unknown
// keys and values stay; a second run and a resumed run give the same result; no row is lost.

const workshopMigration = "06122026_WorkshopEnglish"

func workshopFixture(t *testing.T, d *DB) {
	t.Helper()
	mustExec(t, d, `INSERT INTO admin_workshop_drafts(id, kind, ident, form, published_form, revision, verdict, verdict_text, created_at, created_by, updated_at, updated_by, published_at, publication_id) VALUES
		(1, 'jeton', '9001', '{"id":"9001","modele":"8112","nom":"A"}', '', 1, 'pret', '', 1, 1, 1, 1, 0, 0),
		(2, 'unite', '910011', '{"bb":"1","bb_copie":"copie","bb_nom":"X","chef_copie":"jeu","evo_vers_matieres":"10130, objet:800,objet:801","id":"910011","portrait":"generee","sprite_reglages":"taille:48|retourner:0|marche:saut|couleur:#ff8800","vignette":"envoyee"}', '{"id":"910011","nom":"U"}', 3, 'incomplet', '', 1, 1, 1, 1, 2, 1),
		(3, 'objet', '900001', '{"categorie":"2","nom":"I","recette_matiere1":"800","sorte":"1","intrus":"x"}', '', 1, 'refuse', '', 1, 1, 1, 1, 0, 0),
		(4, 'donjon', '970000', '{"banniere":"b.png","cle_paliers":"1","fond":"f.jpg","jours":"sat"}', '', 1, '', '', 1, 1, 1, 1, 0, 0),
		(5, 'quete_raid', '2000', '{"carte":"1","cible":"x","classe":"1"}', '', 1, '', '', 1, 1, 1, 1, 0, 0),
		(6, 'boss_raid', '3000', '{"pv":"10","ia":"1","butins":"[]","parties":"[]"}', '', 1, '', '', 1, 1, 1, 1, 0, 0),
		(7, 'carte_raid', '4000', '{"nom":"M","points":"[]"}', '', 1, '', '', 1, 1, 1, 1, 0, 0),
		(8, 'mission', '5000', '{"combat":"","donjon":"970000","energie":"5","name":"new already"}', '', 1, '', '', 1, 1, 1, 1, 0, 0),
		(9, 'token', '9001', '{"name":"T"}', '', 1, '', '', 1, 1, 1, 1, 0, 0),
		(10, 'autre', '1', '{"nom":"K"}', '', 1, '', '', 1, 1, 1, 1, 0, 0);`)
	mustExec(t, d, `INSERT INTO admin_workshop_files(id, draft_id, slot, path, sha256, size, width, height, source, created_at, created_by, published_at) VALUES
		(1, 4, 'banniere-b.png', 'dungeon/b.png', 'a', 1, 1, 1, 'depot', 1, 1, 0),
		(2, 4, 'fond-f.jpg', 'dungeon/f.jpg', 'b', 1, 1, 1, 'copie:dungeon/x.jpg', 1, 1, 0),
		(3, 4, 'cle-icone-petite-k.png', 'dungeon_key/k.png', 'c', 1, 1, 1, 'depot', 1, 1, 0),
		(4, 2, 'anime', 'unit/img/a.png', 'd', 1, 1, 1, 'repeint', 1, 1, 0),
		(5, 2, 'cgs-idle', 'unit/cgs/i.csv', 'e', 1, 1, 1, 'importee:gif', 1, 1, 0),
		(6, 2, 'ills-battle', 'unit/img/p.png', 'f', 1, 1, 1, 'generee:sprite', 1, 1, 0),
		(7, 3, 'icone-i.png', 'item/i.png', 'g', 1, 1, 1, 'ailleurs', 1, 1, 0),
		(8, 3, 'icon-i.png', 'item/i.png', 'h', 1, 1, 1, 'upload', 1, 1, 0);`)
	mustExec(t, d, `INSERT INTO admin_workshop_publications(id, created_at, actor_id, actor_login, summary, contents, files, versions) VALUES
		(1, 2, 1, 'admin', 's', '[{"sorte":"unite","id":"910011","brouillon":2,"revision":3,"nom":"U"}]',
		 '[{"chemin":"unit/img/a.png","sha256":"d","taille":1,"ecrit":true}]', '[{"fichier":"server/mst/unit_mst.json","sha256":"z","version":4}]');`)
}

var workshopWant = map[string]string{
	"SELECT id, kind, verdict, form, published_form FROM admin_workshop_drafts ORDER BY id;": `` +
		`[1 jeton ready {"id":"9001","name":"A","template":"8112"} ]` +
		`[2 unit incomplete {"bb":"1","bb_copy":"copy","bb_name":"X","evo_to_materials":"10130, item:800,item:801","id":"910011","leader_copy":"game","portrait":"generated","sprite_settings":"size:48|flip:0|walk:hop|color:#ff8800","thumbnail":"sent"} {"id":"910011","name":"U"}]` +
		`[3 item rejected {"category":"2","intrus":"x","kind":"1","name":"I","recipe_material1":"800"} ]` +
		`[4 dungeon  {"background":"f.jpg","banner":"b.png","days":"sat","key_tiers":"1"} ]` +
		`[5 raid_quest  {"class":"1","map":"1","target":"x"} ]` +
		`[6 raid_boss  {"ai":"1","drops":"[]","hp":"10","parts":"[]"} ]` +
		`[7 raid_map  {"name":"M","points":"[]"} ]` +
		`[8 mission  {"battle":"","dungeon":"970000","energy":"5","name":"new already"} ]` +
		`[9 token  {"name":"T"} ]` +
		`[10 autre  {"name":"K"} ]`,
	"SELECT id, slot, source FROM admin_workshop_files ORDER BY id;": `` +
		`[1 banner-b.png upload][2 background-f.jpg copy:dungeon/x.jpg][3 key-icon-small-k.png upload][4 anime repainted]` +
		`[5 cgs-idle imported:gif][6 ills-battle generated:sprite][7 icone-i.png ailleurs][8 icon-i.png upload]`,
	"SELECT id, contents, files, versions FROM admin_workshop_publications ORDER BY id;": `` +
		`[1 [{"kind":"unit","id":"910011","draft":2,"revision":3,"name":"U"}] [{"path":"unit/img/a.png","sha256":"d","size":1,"written":true}] [{"file":"server/mst/unit_mst.json","sha256":"z","version":4}]]`,
}

func checkWorkshopMigration(t *testing.T, d *DB, resume bool) {
	t.Helper()
	ctx := context.Background()
	oldStateDB(t, d, workshopMigration)
	workshopFixture(t, d)
	if resume {
		valuesBatch = 1
		valuesBatchHook = func(table string, n int) {
			if table == "admin_workshop_drafts" && n == 3 {
				panic(migrationError{fmt.Errorf("stopped in %s", table)})
			}
		}
		err := d.Migrate(ctx, testEnv())
		valuesBatch, valuesBatchHook = 500, nil
		if err == nil || !strings.Contains(err.Error(), "stopped in admin_workshop_drafts") {
			t.Fatalf("interrupted run: %v", err)
		}
		if got := valuesDump(t, d, "SELECT id, form FROM admin_workshop_drafts WHERE id IN (3, 4) ORDER BY id;"); !strings.Contains(got, `"recipe_material1"`) || !strings.Contains(got, `"banniere"`) {
			t.Fatalf("after the interruption: %s", got)
		}
	}
	for pass := 1; pass <= 2; pass++ {
		if pass == 2 {
			mustExec(t, d, "DELETE FROM go_migration_status WHERE hash = '"+workshopMigration+"';")
		}
		if err := d.Migrate(ctx, testEnv()); err != nil {
			t.Fatalf("pass %d: %v", pass, err)
		}
		for q, want := range workshopWant {
			if got := valuesDump(t, d, q); got != want {
				t.Errorf("pass %d, %s\n got  %s\n want %s", pass, q, got, want)
			}
		}
	}
}

func TestMigrateWorkshopEnglish(t *testing.T)       { checkWorkshopMigration(t, openTest(t), false) }
func TestMigrateWorkshopEnglishResume(t *testing.T) { checkWorkshopMigration(t, openTest(t), true) }
func TestPostgresMigrateWorkshopEnglish(t *testing.T) {
	checkWorkshopMigration(t, openPgTest(t), false)
}
func TestPostgresMigrateWorkshopEnglishResume(t *testing.T) {
	checkWorkshopMigration(t, openPgTest(t), true)
}
