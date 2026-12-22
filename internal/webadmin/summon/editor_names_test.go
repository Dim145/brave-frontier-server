package summon

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestEditorScriptNames checks that every field name editor.js looks for exists in the weights
// template: a field renamed on one side only leaves the live rates wrong without an error.
func TestEditorScriptNames(t *testing.T) {
	gate, err := templatesFS.ReadFile("templates/weights.html")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, re := range []string{`input\[name=([a-z_]+)\]`, `target\.name === "([a-z_]+)"`} {
		for _, m := range regexp.MustCompile(re).FindAllStringSubmatch(string(editorJS), -1) {
			if !slices.Contains(names, m[1]) {
				names = append(names, m[1])
			}
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"removed", "weight"}) {
		t.Errorf("names read by the script: %v, want removed and weight", names)
	}
	for _, n := range names {
		if !strings.Contains(string(gate), `name="`+n+`"`) {
			t.Errorf("editor.js looks for the field %q, which weights.html does not have", n)
		}
	}
}
