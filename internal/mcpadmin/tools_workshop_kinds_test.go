package mcpadmin

import (
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// testWorkshopKinds checks workshop_kinds on the kinds of the server: the list is short, the pages
// and the sections of each form give every field once. It returns the recipe of an item.
func testWorkshopKinds(t *testing.T, cs *mcp.ClientSession) (map[string]any, string) {
	t.Helper()
	out, msg := callTool(t, cs, "workshop_kinds", nil)
	if msg != "" {
		t.Fatal(msg)
	}
	if n := size(t, out); n > 6_000 || strings.Contains(toJSON(out), `"fields"`) {
		t.Errorf("the list of the kinds has %d characters", n)
	}
	var list struct {
		Kinds []struct {
			Kind   string `json:"kind"`
			Fields int    `json:"field_count"`
		} `json:"kinds"`
	}
	decode(t, out, &list)
	if len(list.Kinds) < 11 {
		t.Fatalf("kinds: %+v", list.Kinds)
	}
	type form struct {
		listPage
		Fields   int           `json:"field_count"`
		Required []string      `json:"required_fields"`
		Sections []kindSection `json:"sections"`
		List     []struct {
			Name     string `json:"name"`
			Required bool   `json:"required"`
		} `json:"fields"`
	}
	for _, k := range list.Kinds {
		var names, required []string
		var sections int
		for offset := 0; ; {
			out, msg := callTool(t, cs, "workshop_kinds", map[string]any{"kind": k.Kind, "offset": offset})
			if n := size(t, out); msg != "" || n > 14_000 {
				t.Fatalf("%s: %d characters, %s", k.Kind, n, msg)
			}
			var got form
			decode(t, out, &got)
			for _, f := range got.List {
				names = append(names, f.Name)
				if f.Required {
					required = append(required, f.Name)
				}
			}
			if offset = got.NextOffset; offset > 0 {
				continue
			}
			for _, s := range got.Sections {
				sections += s.Fields
				out, msg := callTool(t, cs, "workshop_kinds", map[string]any{"kind": k.Kind, "section": s.ID, "limit": 200})
				var part form
				decode(t, out, &part)
				if msg != "" || part.Total != s.Fields || len(part.List) != s.Fields {
					t.Errorf("%s, section %s: %d of %d fields %s", k.Kind, s.ID, len(part.List), s.Fields, msg)
				}
			}
			if !slices.Equal(required, got.Required) {
				t.Errorf("%s: required %v, said %v", k.Kind, required, got.Required)
			}
			break
		}
		slices.Sort(names)
		if len(slices.Compact(names)) != k.Fields || sections != k.Fields {
			t.Errorf("%s: %d fields over the pages, %d over the sections, %d expected", k.Kind, len(names), sections, k.Fields)
		}
	}
	if out, msg := callTool(t, cs, "workshop_kinds", map[string]any{"kind": "token", "query": "name"}); msg != "" || out["total"] != float64(1) {
		t.Errorf("field by its name: %s %v", msg, out)
	}
	for want, args := range map[string]map[string]any{
		"unknown kind: dragon (unit": {"kind": "dragon"}, "unknown section": {"kind": "item", "section": "bb"}, "go with kind": {"section": "recipe"},
	} {
		if _, msg := callTool(t, cs, "workshop_kinds", args); !strings.Contains(msg, want) {
			t.Errorf("%v: %q, expected %q", args, msg, want)
		}
	}
	return callTool(t, cs, "workshop_kinds", map[string]any{"kind": "item", "section": "recipe"})
}
