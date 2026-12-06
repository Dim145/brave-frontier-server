package mcpadmin

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/shop"
	"bfserver/internal/webpublic"
)

// legacyEnvs returns the test servers that, together, carry every tool, and a client of
// each with all the scopes.
func legacyEnvs(t *testing.T) []*mcp.ClientSession {
	t.Helper()
	more := newEnv(t, func(c *Config) {
		snap := catalog.Build(catalog.Sources{})
		c.Catalog = func() *catalog.Snapshot { return snap }
		c.Schedules = func() []forge.ScheduleRule { return nil }
		c.Shop = shop.New(shop.Options{DB: c.DB, Log: quiet})
		c.Site = func() *webpublic.Site { return nil }
	}, false)
	w, _ := workshopEnv(t, false)
	var out []*mcp.ClientSession
	for _, e := range []*env{more, w, themesEnv(t, false)} {
		unlimited(e)
		_, secret := e.key(allScopes()...)
		cs, err := e.client(secret)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cs.Close() })
		out = append(out, cs)
	}
	return out
}

// unlimited lifts the rate limits of e (the tests below call every tool).
func unlimited(e *env) *env {
	e.h.keyLimit = newLimiter(Rate{Count: 1 << 20, Per: time.Minute}, e.h.now)
	e.h.ipLimit = newLimiter(Rate{Count: 1 << 20, Per: time.Minute}, e.h.now)
	return e
}

// masked is a tool's answer without what changes from one call to the next (tokens).
func masked(out map[string]any, msg string) string {
	delete(out, "confirmation")
	delete(out, "expires")
	return toJSON(out) + " / " + msg
}

// TestLegacyToolNames: tools/list shows no old name; every old name is served, as the new
// tool (same answer to the same arguments); each new name of the table is a tool.
func TestLegacyToolNames(t *testing.T) {
	seen := map[string]bool{}
	for _, cs := range legacyEnvs(t) {
		tools, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range tools.Tools {
			if _, old := legacyToolNames[tl.Name]; old {
				t.Errorf("tools/list shows the old name %s", tl.Name)
			}
			seen[tl.Name] = true
		}
		for old, name := range legacyToolNames {
			if !slices.ContainsFunc(tools.Tools, func(tl *mcp.Tool) bool { return tl.Name == name }) {
				continue
			}
			a, amsg := callTool(t, cs, name, map[string]any{})
			b, bmsg := callTool(t, cs, old, map[string]any{})
			if masked(a, amsg) != masked(b, bmsg) {
				t.Errorf("%s (old name of %s): %s\n  new name: %s", old, name, masked(b, bmsg), masked(a, amsg))
			}
		}
	}
	for old, name := range legacyToolNames {
		if !seen[name] {
			t.Errorf("%s: new name %s is not a tool", old, name)
		}
	}
	if len(legacyToolNames) != 103 {
		t.Errorf("%d old tool names, 103 renamed", len(legacyToolNames))
	}
}

// sample returns arguments for schema: every property (nested ones included) with a value
// of its type; the confirmation is left out (no second step).
func sample(schema map[string]any) map[string]any {
	out := map[string]any{}
	props, _ := schema["properties"].(map[string]any)
	for name, p := range props {
		if name == "confirmation" {
			continue
		}
		out[name] = sampleValue(p.(map[string]any))
	}
	return out
}

func sampleValue(p map[string]any) any {
	typ, _ := p["type"].(string)
	if list, ok := p["type"].([]any); ok { // ["null", "object"]…
		for _, v := range list {
			if v != "null" {
				typ, _ = v.(string)
			}
		}
	}
	switch typ {
	case "object":
		if _, ok := p["properties"]; ok {
			return sample(p)
		}
		return map[string]any{}
	case "array":
		if items, ok := p["items"].(map[string]any); ok {
			n, _ := p["minItems"].(float64)
			out := []any{sampleValue(items)}
			for len(out) < int(n) {
				out = append(out, sampleValue(items))
			}
			return out
		}
		return []any{}
	case "integer", "number":
		return 7
	case "boolean":
		return true
	}
	return "x"
}

// oldNames returns the arguments v of tool with the names it had before (legacyArgs read
// backwards: the inner ones first, so that their path still holds the new names).
func oldNames(tool string, v map[string]any) map[string]any {
	b, _ := json.Marshal(v)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	args := slices.Clone(legacyArgs[tool])
	slices.Reverse(args)
	for _, a := range args {
		for _, obj := range objectsAt(out, a.path) {
			if val, ok := obj[a.new]; ok {
				delete(obj, a.new)
				obj[a.old] = val
			}
		}
	}
	return out
}

// lastArguments returns the arguments of the last two mcp.tool.call lines of tool (the newest
// first), as decoded by the tool (auditArgs: the input once decoded, marshalled again).
func lastArguments(t *testing.T, e *env, tool string) []string {
	t.Helper()
	res, err := e.d.Exec(ctx, "SELECT after_json FROM admin_audit_log WHERE action = 'mcp.tool.call' AND target_id = $1 ORDER BY id DESC LIMIT 2;", tool)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range res.Rows() {
		var v map[string]any
		_ = json.Unmarshal([]byte(r.String("after_json")), &v)
		out = append(out, toJSON(v["arguments"]))
	}
	return out
}

// TestLegacyArguments: for each tool with renamed arguments, a call with the old names
// (and the old tool name) is decoded to the same input as the call with the new names; an
// old name given with its new one is refused.
func TestLegacyArguments(t *testing.T) {
	more := newEnv(t, func(c *Config) {
		snap := catalog.Build(catalog.Sources{})
		c.Catalog = func() *catalog.Snapshot { return snap }
		c.Schedules = func() []forge.ScheduleRule { return nil }
		c.Shop = shop.New(shop.Options{DB: c.DB, Log: quiet})
		c.Site = func() *webpublic.Site { return nil }
	}, false)
	w, _ := workshopEnv(t, false)
	oldTool := map[string]string{}
	for old, name := range legacyToolNames {
		oldTool[name] = old
	}
	done := map[string]bool{}
	for _, e := range []*env{more, w, themesEnv(t, false)} {
		unlimited(e)
		_, secret := e.key(allScopes()...)
		cs, err := e.client(secret)
		if err != nil {
			t.Fatal(err)
		}
		tools, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range tools.Tools {
			if len(legacyArgs[tl.Name]) == 0 || done[tl.Name] {
				continue
			}
			done[tl.Name] = true
			schema, _ := tl.InputSchema.(map[string]any)
			args := sample(schema)
			old := oldNames(tl.Name, args)
			if toJSON(old) == toJSON(args) {
				t.Errorf("%s: no old name in the sample", tl.Name)
			}
			_, nmsg := callTool(t, cs, tl.Name, args)
			_, omsg := callTool(t, cs, oldTool[tl.Name], old)
			got := lastArguments(t, e, tl.Name)
			if len(got) != 2 || got[0] != got[1] || got[0] == "null" {
				t.Errorf("%s: input decoded from the old names %v (%s / %s)", tl.Name, got, omsg, nmsg)
			}
			// The old name and the new one together: refused.
			for _, a := range legacyArgs[tl.Name] {
				if a.path != "" {
					continue
				}
				both := map[string]any{}
				for k, v := range args {
					both[k] = v
				}
				both[a.old] = args[a.new]
				if _, msg := callTool(t, cs, tl.Name, both); !strings.Contains(msg, "both given") {
					t.Errorf("%s: %s and %s together: %q", tl.Name, a.old, a.new, msg)
				}
				break
			}
		}
		cs.Close()
	}
	for name := range legacyArgs {
		if !done[name] {
			t.Errorf("%s: tool with renamed arguments not tried", name)
		}
	}
}

// TestLegacyValues: the old values of a renamed value reach the tool as the new ones.
func TestLegacyValues(t *testing.T) {
	plain := newEnv(t, nil, false)
	w, _ := workshopEnv(t, false)
	for tool, values := range legacyValues {
		e := plain
		if strings.HasPrefix(tool, "workshop_") {
			e = w
		}
		_, secret := e.key(allScopes()...)
		cs, err := e.client(secret)
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		for _, v := range values {
			args := map[string]any{"player": "P1", "reason": "test"}
			if strings.HasPrefix(tool, "workshop_") {
				args = map[string]any{"kind": "token"}
			}
			set := func(val string) {
				if v.path == "fields" {
					args["fields"] = map[string]any{v.name: val}
				} else {
					args[v.name] = val
				}
			}
			set(v.new)
			callTool(t, cs, tool, args)
			set(v.old)
			callTool(t, cs, tool, oldNames(tool, args))
			if got := lastArguments(t, e, tool); len(got) != 2 || got[0] != got[1] || !strings.Contains(got[0], `"`+v.new+`"`) {
				t.Errorf("%s: %s=%s decoded as %v", tool, v.name, v.old, got)
			}
		}
	}
}

// TestLegacyScopes: a key stored with the old scope ids (as the code before the English
// names wrote it) keeps its rights: it reads its new ids and lists its tools.
func TestLegacyScopes(t *testing.T) {
	e := newEnv(t, nil, false)
	k, secret := e.key(mcpkeys.ScopeServerRead)
	exec(t, e.d, "UPDATE admin_mcp_keys SET scopes = 'serveur.lire joueurs.lire jeu.ecrire' WHERE id = $1;", k.ID)
	got, _, _, err := e.keys.Authenticate(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{mcpkeys.ScopeServerRead, mcpkeys.ScopePlayersRead, mcpkeys.ScopeGameWrite}
	if !slices.Equal(got.Scopes, want) || !slices.Equal(mcpkeys.Effective(got, e.ops), want) {
		t.Errorf("scopes read %v, effective %v", got.Scopes, mcpkeys.Effective(got, e.ops))
	}
	for old, id := range mcpkeys.LegacyScopes {
		if s, ok := mcpkeys.LookupScope(old); !ok || s.ID != id {
			t.Errorf("old scope %s: %v %v", old, s.ID, ok)
		}
	}
	cs, err := e.client(secret)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if out, msg := callTool(t, cs, "joueur_fiche", map[string]any{"joueur": "P1"}); msg != "" || out["sheet"] == nil {
		t.Errorf("old tool and argument names with old scopes: %v %s", out, msg)
	}
	if _, msg := callTool(t, cs, "player_delete", map[string]any{"player": "P1", "reason": "x"}); msg == "" {
		t.Error("a scope the key does not have")
	}
}
