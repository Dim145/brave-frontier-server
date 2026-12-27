package overlay

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"bfserver/internal/forge"
)

// scriptsFile returns a file of quest dialogues: for each script, one line "Yes." -> text.
func scriptsFile(language, group string, scripts map[string]string) string {
	doc := map[string]any{"format": 1, "language": language, "group": group}
	list := map[string]any{}
	for name, text := range scripts {
		list[name] = map[string]any{"lines": []map[string]any{{"en": "Yes.", "text": text}}}
	}
	doc["scripts"] = list
	b, _ := json.Marshal(doc)
	return string(b)
}

// Extension X41: the files of quest dialogues through the admin. The path of a lone file comes
// from its shape; the verdict is the server's, on all the files of the proposed state; a refused
// file blocks the write, a script two files hold does not; the state follows what is in service.
func TestClientScriptsFiles(t *testing.T) {
	prevRoot, prevLangs := forge.BalanceRoot(), forge.ClientLanguages()
	f := newFixture(t, nil)
	forge.SetBalanceRoot(f.root)
	forge.SetClientLanguages([]string{"fr"})
	forge.ResetClientScriptsForTest()
	t.Cleanup(func() {
		forge.SetBalanceRoot(prevRoot)
		forge.SetClientLanguages(prevLangs)
		forge.SetClientScriptNames(nil)
		forge.ResetClientScriptsForTest()
	})
	const pMap1, pMap2 = ClientScriptsDir + "/fr/map1.json", ClientScriptsDir + "/fr/map2.json"

	// The registry.
	spec, ok := Lookup(pMap1)
	if !ok || spec.Kind.ID != KindClientScripts || spec.Kind.Apply != ApplyHot || !spec.Writable || spec.Domain != DomainBalance ||
		inEN(spec.Label) != `Quest dialogues of map1 in "fr"` || spec.Label.In("fr") != `Dialogues des quêtes de map1 en « fr »` {
		t.Fatalf("registry: %+v %v", spec, ok)
	}
	for _, p := range []string{ClientScriptsDir + "/fr/Map1.json", ClientScriptsDir + "/french/map1.json", ClientScriptsDir + "/fr/notes.txt", ClientScriptsDir + "/map1.json"} {
		if spec, ok := Lookup(p); !ok || spec.Unread == "" || spec.Writable || IsClientScripts(p) {
			t.Errorf("%s: %+v %v", p, spec, ok)
		}
	}
	if !IsClientScripts(pMap1) || IsClientScripts(PathClientTexts) || KindByID(KindClientScripts).Pattern != ClientScriptsDir+"/<language>/<group>.json" {
		t.Fatal("IsClientScripts or the kind")
	}
	if m := ClientScriptsInService(); !m.IsZero() {
		t.Fatalf("in service without a file: %q", inEN(m))
	}

	state := func(p string) FileState {
		t.Helper()
		st, err := f.s.State(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	parse := func(doc string) []Change {
		t.Helper()
		imp, err := f.s.ParseImport([]byte(doc), "")
		if err != nil {
			t.Fatal(err)
		}
		changes, err := f.s.Changes(imp)
		if err != nil {
			t.Fatal(err)
		}
		return changes
	}
	apply := func(doc string) *Report {
		t.Helper()
		imp, err := f.s.ParseImport([]byte(doc), "")
		if err != nil {
			t.Fatal(err)
		}
		changes, err := f.s.Changes(imp)
		if err != nil {
			t.Fatal(err)
		}
		_, rep, err := f.s.ApplyImport(ctx, f.actor, imp, changes)
		if err != nil {
			t.Fatal(err)
		}
		return rep
	}

	// A lone file names its path; the preview says it is taken live.
	map1 := `{"format": 1, "language": "fr", "group": "map1", "scripts": {
		"map1-dungeon1.txt": {"names": {"Soldier": "Soldat"}, "lines": [{"en": "Yes.", "text": "Oui."}, {"en": "<wait=40>No.", "text": "<wait=40>Non."}]},
		"map1-dungeon2.txt": {"lines": [{"en": "Go.", "text": "Va."}]}}}`
	forge.GetClientScriptsStatus() // the server has just looked at the folder
	rep := apply(map1)
	if len(rep.Files) != 1 || rep.Files[0].Spec.Path != pMap1 || rep.Blocked || !rep.Hot() ||
		inEN(rep.Files[0].After.Summary) != `2 "fr" scripts, 3 lines, 1 name of a speaker` ||
		rep.Files[0].After.Summary.In("fr") != `2 scripts « fr », 3 lignes, 1 nom de personnage` {
		t.Fatalf("lone file: %+v", rep.Files)
	}
	if st := state(pMap1); st.State != StateReload || st.Pending || inEN(st.Detail) != "Written, taken by the server within 2 s." {
		t.Fatalf("before the server looks again: %+v", st)
	}
	forge.ResetClientScriptsForTest() // two seconds later
	if st := state(pMap1); st.State != StateApplied || inEN(st.Detail) != `In service (read again when it changes): 2 "fr" scripts, 3 lines, 1 name of a speaker.` {
		t.Fatalf("in service: %+v %q", st, inEN(st.Detail))
	}

	// A refused file blocks the write, with the server's words.
	bad := strings.Replace(map1, `"<wait=40>Non."`, `"Non."`, 1)
	v, err := f.s.Validate(ctx, parse(bad))
	if err != nil || !v.Blocked || !v.Files[0].Blocking || !strings.Contains(v.Files[0].After.Error, "Script map1-dungeon1.txt: line 2: the engine's tags are none instead of <wait=40>") {
		t.Fatalf("refused file: %v %+v", err, v.Files)
	}

	// A second file holds one of the scripts: taken for the rest, and it says so.
	map2 := `{"format": 1, "language": "fr", "group": "map2", "scripts": {
		"map1-dungeon2.txt": {"lines": [{"en": "Go.", "text": "Allez."}]},
		"map2-dungeon1.txt": {"lines": [{"en": "Now.", "text": "Maintenant."}]}}}`
	rep = apply(map2)
	after := rep.Files[0].After
	if rep.Blocked || rep.Files[0].Spec.Path != pMap2 || after.Status != VerdictPartial || inEN(after.Summary) != `1 "fr" script, 1 line` ||
		len(after.Rejected) != 1 || after.Rejected[0].ID != "map1-dungeon2.txt" || !strings.Contains(after.Rejected[0].Reason, "already given by "+pMap1) {
		t.Fatalf("second file: %+v", rep.Files)
	}
	forge.ResetClientScriptsForTest()
	if st := state(pMap2); st.State != StatePartial || !strings.Contains(inEN(st.Detail), `In service (read again when it changes): 1 "fr" script, 1 line.`) ||
		!strings.Contains(inEN(st.Detail), "1 element set aside.") {
		t.Fatalf("second file in service: %+v %q", st, inEN(st.Detail))
	}
	if m := ClientScriptsInService(); inEN(m) != `3 "fr" scripts, 4 lines in 2 files` || m.In("fr") != `3 scripts « fr », 4 lignes dans 2 fichiers` {
		t.Fatalf("in service: %q / %q", inEN(m), m.In("fr"))
	}

	// The dry run names a script the game does not have.
	forge.SetClientScriptNames(func(name string) bool { return name != "map2-dungeon1.txt" })
	v, err = f.s.Validate(ctx, parse(strings.Replace(map2, "Maintenant.", "Tout de suite.", 1)))
	if err != nil || v.Blocked || len(v.Files[0].After.Rejected) != 2 || !strings.Contains(v.Files[0].After.Rejected[1].Reason, "no script of this name") {
		t.Fatalf("unknown script: %v %+v", err, v.Files[0].After)
	}
	forge.SetClientScriptNames(nil)

	// An envelope with several files; a deleted file gives its scripts back to the English.
	env := fmt.Sprintf(`{"format": "bf-web-export", "version": 1, "files": {%q: %s, %q: %s}}`,
		ClientScriptsDir+"/fr/map3.json", scriptsFile("fr", "map3", map[string]string{"map3-dungeon1.txt": "Oui."}),
		ClientScriptsDir+"/fr/map4.json", scriptsFile("fr", "map4", map[string]string{"map4-dungeon1.txt": "Oui."}))
	if rep = apply(env); len(rep.Files) != 2 || rep.Blocked {
		t.Fatalf("envelope: %+v", rep.Files)
	}
	if _, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "test", []Change{{Path: pMap1, Delete: true, AnyBase: true}}); err != nil {
		t.Fatal(err)
	}
	forge.ResetClientScriptsForTest()
	if st := state(pMap1); st.State != StateAbsent || inEN(st.Detail) != "Its scripts are served in English." {
		t.Fatalf("deleted file: %+v", st)
	}
	// The second file now gives the script the first one had.
	if st := state(pMap2); st.State != StateApplied || !strings.Contains(inEN(st.Detail), `2 "fr" scripts, 2 lines`) {
		t.Fatalf("second file after the deletion: %+v %q", st, inEN(st.Detail))
	}
	if texts, from, ok := forge.ClientScriptTexts("fr", "map1-dungeon2.txt"); !ok || from != pMap2 || texts.Lines[0].Text != "Allez." {
		t.Fatalf("texts after the deletion: %+v from %q", texts, from)
	}

	// A preview folds the family when it has many files.
	few := &Report{Files: []FileReport{{Spec: spec}, {Spec: spec}, {Spec: spec}}}
	if few.FoldedScripts() != nil || len(few.Unfolded()) != 3 {
		t.Fatal("three files folded")
	}
	other, _ := Lookup("server/tuning.json")
	many := &Report{Files: []FileReport{{Spec: spec}, {Spec: other}, {Spec: spec}, {Spec: spec}, {Spec: spec}, {Spec: spec, Blocking: true}}}
	if len(many.FoldedScripts()) != 4 || len(many.Unfolded()) != 2 || many.Unfolded()[0].Spec.Path != "server/tuning.json" || !many.Unfolded()[1].Blocking {
		t.Fatalf("fold: %d folded, %d shown", len(many.FoldedScripts()), len(many.Unfolded()))
	}
}
