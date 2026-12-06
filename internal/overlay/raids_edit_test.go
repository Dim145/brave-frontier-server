package overlay

// The forms of server/raids.json (batch AT8a): reading entry by entry, merging a quest or the
// drops of a boss without touching the other entries, the files the forms cannot read, and the
// converted data set reloaded then rewritten byte for byte.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bfserver/internal/cache"
	"bfserver/internal/cache/cachetest"
)

// raidsEditFile holds two quests and the drops of two bosses, in the shape of the converted
// data set.
const raidsEditFile = `{
 "format": 1,
 "quests": [
  {
   "mission_id": 2000,
   "name": "Fire Eater",
   "route": [
    {
     "name": "groupe A",
     "monsters": [
      {
       "id": 33901,
       "name": "Leshy",
       "unit_id": 30052,
       "position": "180:302",
       "hp": 10500,
       "atk": 1100,
       "def": 300,
       "ai_id": 20,
       "act_min": 2,
       "act_max": 2
      }
     ]
    }
   ]
  },
  {
   "mission_id": 7001,
   "name": "Electric Menace",
   "bosses": [
    {
     "boss_id": 51800,
     "parts": [
      {
       "id": 218301,
       "name": "Tech Armor Beiorg",
       "element": 4,
       "hp": 26000000,
       "atk": 4500,
       "def": 3000,
       "ai_id": 860000001,
       "act_min": 3,
       "act_max": 3,
       "skills": [
        {
         "skill_id": 2000,
         "show_name": true
        }
       ],
       "ailment_resists": {
        "poison": 100,
        "weak": 20,
        "sick": 100,
        "injury": 50,
        "curse": 100,
        "paralysis": 100
       }
      }
     ]
    }
   ]
  }
 ],
 "drops": [
  {
   "boss_id": 10000,
   "parts": [
    {
     "monster_id": 210001,
     "guaranteed": [
      {
       "item_id": 10717,
       "count": 1
      }
     ],
     "random": [
      {
       "item_id": 10600,
       "rate": 5000,
       "count": 1
      }
     ]
    }
   ]
  },
  {
   "boss_id": 51800,
   "parts": [
    {
     "monster_id": 218301,
     "guaranteed": [
      {
       "item_id": 10717,
       "count": 2
      }
     ]
    }
   ]
  }
 ]
}
`

func TestRaidsFileEdit(t *testing.T) {
	f := newFixture(t, map[string]string{PathRaids: raidsEditFile})
	prev := cache.Instance()
	cache.SetInstance(nil) // only the shape is validated
	t.Cleanup(func() { cache.SetInstance(prev) })

	rf, err := f.s.Raids()
	if err != nil || !rf.Present || rf.SHA == "" {
		t.Fatalf("read: %+v %v", rf, err)
	}
	// Reloaded then rewritten without change: the same bytes.
	if b, err := rf.Encode(); err != nil || string(b) != raidsEditFile {
		t.Fatalf("rewrite without change:\n%s\n%v", b, err)
	}
	if got := rf.Quests(); len(got) != 2 || got[0].MissionID != 2000 || got[0].Groups != 1 || len(got[1].Bosses) != 1 ||
		got[1].Bosses[0] != 51800 || !reflect.DeepEqual(rf.DropBosses(), []int32{10000, 51800}) {
		t.Fatalf("summary: %+v %v", got, rf.DropBosses())
	}
	q, ok, err := rf.Quest(7001)
	if err != nil || !ok || q.Boss(51800) == nil || q.Boss(51800).Parts[0].Resists.Weak != 20 || !q.Boss(51800).Parts[0].Skills[0].ShowName {
		t.Fatalf("quest 7001: %+v %v %v", q, ok, err)
	}
	if _, ok, _ := rf.Quest(5004); ok {
		t.Fatal("missing quest found")
	}

	// Quest 2000 modified: only its entry changes, the others keep their bytes.
	q, _, _ = rf.Quest(2000)
	q.Route[0].Monsters[0].Hp = 12345
	if err := rf.SetQuest(q); err != nil {
		t.Fatal(err)
	}
	b, _ := rf.Encode()
	if strings.Replace(string(b), `"hp": 12345`, `"hp": 10500`, 1) != raidsEditFile {
		t.Fatalf("merging a quest:\n%s", b)
	}
	// A new quest goes at the end; new drops too.
	if err := rf.SetQuest(RaidsQuestDoc{MissionID: 5004, Name: "Echoing Howl", Route: q.Route}); err != nil {
		t.Fatal(err)
	}
	if err := rf.SetDrops(RaidsDropsDoc{BossID: 40500, Parts: []RaidsPartDropsDoc{{MonsterID: 1, Random: []RaidsDropDoc{{ItemID: 5, Rate: 2500, Count: 1}}}}}); err != nil {
		t.Fatal(err)
	}
	if got := rf.Quests(); len(got) != 3 || got[2].MissionID != 5004 || rf.DropBosses()[2] != 40500 {
		t.Fatalf("additions: %+v %v", got, rf.DropBosses())
	}
	// An emptied quest leaves the file; drops without a part too.
	if err := rf.SetQuest(RaidsQuestDoc{MissionID: 5004}); err != nil {
		t.Fatal(err)
	}
	if err := rf.SetDrops(RaidsDropsDoc{BossID: 10000}); err != nil {
		t.Fatal(err)
	}
	if got := rf.Quests(); len(got) != 2 || !reflect.DeepEqual(rf.DropBosses(), []int32{51800, 40500}) {
		t.Fatalf("removals: %+v %v", got, rf.DropBosses())
	}
	// The change is validated by the reader, then written.
	ch, err := f.s.RaidsChange(rf, rf.SHA)
	if err != nil || ch.Delete {
		t.Fatalf("change: %+v %v", ch, err)
	}
	rep, err := f.s.Validate(ctx, []Change{ch})
	if err != nil || rep.Blocked || !strings.Contains(inEN(rep.Files[0].After.Summary), "2 raid quests") {
		t.Fatalf("validation: %+v %v", rep, err)
	}
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "test", []Change{ch}); err != nil {
		t.Fatal(err)
	}
	var written struct {
		Drops []struct {
			BossID int32 `json:"boss_id"`
			Parts  []struct {
				Random []map[string]any `json:"random"`
			} `json:"parts"`
		} `json:"drops"`
	}
	text, _ := f.read(PathRaids)
	if err := json.Unmarshal([]byte(text), &written); err != nil || len(written.Drops) != 2 || written.Drops[1].BossID != 40500 ||
		written.Drops[1].Parts[0].Random[0]["rate"] != float64(2500) {
		t.Fatalf("file written: %v\n%s", err, text)
	}
	// A change prepared on the old hash: conflict.
	rf2, _ := f.s.Raids()
	rf2.RemoveQuest(7001)
	ch, _ = f.s.RaidsChange(rf2, rf.SHA)
	var conflict *ConflictError
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "test", []Change{ch}); !errors.As(err, &conflict) {
		t.Fatalf("conflict expected: %v", err)
	}
	// Everything removed: the file is deleted.
	rf3, _ := f.s.Raids()
	for _, sum := range rf3.Quests() {
		rf3.RemoveQuest(sum.MissionID)
	}
	for _, b := range rf3.DropBosses() {
		rf3.RemoveDrops(b)
	}
	if ch, _ := f.s.RaidsChange(rf3, rf3.SHA); !rf3.Empty() || !ch.Delete {
		t.Fatalf("file emptied: %+v", ch)
	}

	// What the forms cannot read: expert mode.
	var form *ErrForm
	for name, text := range map[string]string{
		"broken JSON":         `{"format": 1, "quests": [`,
		"unknown key":         `{"format": 1, "quests": [], "nope": 1}`,
		"format":              `{"format": 2, "drops": [{"boss_id": 1, "parts": []}]}`,
		"duplicate quest":     `{"format": 1, "quests": [{"mission_id": 1, "route": []}, {"mission_id": 1}]}`,
		"duplicate drops":     `{"format": 1, "drops": [{"boss_id": 1}, {"boss_id": 1}]}`,
		"without mission":     `{"format": 1, "quests": [{"name": "x"}]}`,
		"two objects":         `{"format": 1} {}`,
		"drops without boss":  `{"format": 1, "drops": [{"parts": []}]}`,
		"mission as text":     `{"format": 1, "quests": [{"mission_id": "2000"}]}`,
		"object at the root?": `[]`,
	} {
		write(t, filepath.Join(f.root, PathRaids), text)
		if _, err := f.s.Raids(); !errors.As(err, &form) || form.Path != PathRaids {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A quest that carries an unknown key is read in the list, not in a form.
	write(t, filepath.Join(f.root, PathRaids), `{"format": 1, "quests": [{"mission_id": 2000, "nope": true}]}`)
	rf4, err := f.s.Raids()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := rf4.Quest(2000); !errors.As(err, &form) || !strings.Contains(inEN(form.Why), "quest 2000") {
		t.Fatalf("unreadable quest: %v", err)
	}
	// Without a file: nothing.
	if err := os.Remove(filepath.Join(f.root, PathRaids)); err != nil {
		t.Fatal(err)
	}
	rf5, err := f.s.Raids()
	if err != nil || rf5.Present || !rf5.Empty() {
		t.Fatalf("without a file: %+v %v", rf5, err)
	}
}

// TestRaidsFileBatchBytes checks that the converted data set (outside git) is reloaded and
// rewritten byte for byte: a first save through a form changes only the modified entry.
func TestRaidsFileBatchBytes(t *testing.T) {
	path := cachetest.Layer("raids-origine-2026-11-12/server/raids.json")
	batch, err := os.ReadFile(path)
	if err != nil {
		t.Skip("batch of the original raids missing (scripts/raids_origin.py)")
	}
	rf := &RaidsFile{}
	if err := rf.parse(batch); err != nil {
		t.Fatal(err)
	}
	b, err := rf.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != string(batch) && string(b) != string(batch)+"\n" {
		t.Fatalf("the rewritten batch differs (%d bytes, %d read back)", len(b), len(batch))
	}
	// Each quest reloaded strictly then rewritten: the same bytes.
	for _, sum := range rf.Quests() {
		q, ok, err := rf.Quest(sum.MissionID)
		if err != nil || !ok {
			t.Fatalf("quest %d: %v", sum.MissionID, err)
		}
		if err := rf.SetQuest(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, boss := range rf.DropBosses() {
		d, _, err := rf.Drops(boss)
		if err != nil {
			t.Fatal(err)
		}
		if err := rf.SetDrops(d); err != nil {
			t.Fatal(err)
		}
	}
	if again, _ := rf.Encode(); string(again) != string(b) {
		t.Fatal("the entries read back and rewritten change the file")
	}
	t.Logf("batch: %d quests, drops of %d bosses, %d identical bytes", len(rf.Quests()), len(rf.DropBosses()), len(b))
}
