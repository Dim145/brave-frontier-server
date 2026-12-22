package workshop

import (
	"os"
	"regexp"
	"testing"

	"bfserver/internal/workshop"
)

// TestSlotStateClasses: every state class of a file slot in admin.css (.at-slot.is-<state>)
// is a state the page writes (class "at-slot is-{{.State}}", workshop.File*), or the class the
// script adds to a slot receiving a drop (is-incoming). The rule of "manquant" stayed after the
// state was renamed "missing": the missing files lost their outline.
func TestSlotStateClasses(t *testing.T) {
	css, err := os.ReadFile("../../web/static/css/workshop.css")
	if err != nil {
		t.Fatal(err)
	}
	known := map[string]bool{"incoming": true}
	for _, s := range []string{workshop.FileToWrite, workshop.FilePublished, workshop.FileInGame, workshop.FileMissing,
		workshop.FileConflict, workshop.FileOptional} {
		known[s] = true
	}
	found := 0
	for _, m := range regexp.MustCompile(`\.at-slot\.is-([a-z-]+)`).FindAllStringSubmatch(string(css), -1) {
		found++
		if !known[m[1]] {
			t.Errorf("workshop.css: .at-slot.is-%s matches no slot state", m[1])
		}
	}
	if found == 0 {
		t.Fatal("workshop.css: no slot state rule")
	}
}

// TestStepStateNames: the step states the content page compares (eq .State "<state>" in the
// at-step-pill template) are those flow.go gives the steps. "a-faire" stayed after the state was
// renamed "todo": a step to do showed the grey pill instead of the amber one.
func TestStepStateNames(t *testing.T) {
	page, err := os.ReadFile("templates/_form.html")
	if err != nil {
		t.Fatal(err)
	}
	def := regexp.MustCompile(`(?s)\{\{define "at-step-pill"\}\}.*?\{\{end\}\}\{\{end\}\}`).Find(page)
	if def == nil {
		t.Fatal("_form.html: no at-step-pill template")
	}
	known := map[string]bool{stepDone: true, stepTodo: true, stepErr: true, stepInfo: true, stepLocked: true}
	for _, m := range regexp.MustCompile(`eq \.State "([^"]+)"`).FindAllSubmatch(def, -1) {
		if !known[string(m[1])] {
			t.Errorf("at-step-pill compares the state %q, which no step has", m[1])
		}
	}
}
