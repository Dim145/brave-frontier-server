package mcpadmin

// The names of the releases before the English names (tools, arguments, argument values),
// still accepted at call time for one release: tools/list shows only the new names, and a
// tools/call that uses an old name is served as the new one. The tables are in
// legacy_names.go (generated from the applied renaming); remove both files, and the
// middleware in serverFor, in the release after.

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// legacyArg is an argument renamed: at path (the dot-separated property names from the
// top of the arguments, "[]" for the items of an array; "" at the top), old became new.
type legacyArg struct{ path, old, new string }

// legacyValue is an argument value renamed: the argument name (its new name) at path,
// value old became new.
type legacyValue struct{ path, name, old, new string }

// legacyCall rewrites a tools/call that uses old names: the tool's name, then its argument
// names and values, before the SDK decodes them. Other requests go through.
func (h *Handler) legacyCall(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if method != "tools/call" || !ok || call.Params == nil {
			return next(ctx, method, req)
		}
		if n, ok := legacyToolNames[call.Params.Name]; ok {
			h.log.Debug("mcp: old tool name used", "old", call.Params.Name, "new", n)
			call.Params.Name = n
		}
		args, used, err := legacyArguments(call.Params.Name, call.Params.Arguments)
		if err != nil {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
		}
		if used {
			h.log.Debug("mcp: old argument names used", "tool", call.Params.Name)
			call.Params.Arguments = args
		}
		return next(ctx, method, req)
	}
}

// legacyArguments returns the arguments of tool with its old names replaced by the new
// ones, and whether there was any. An old name given with its new one is refused.
func legacyArguments(tool string, raw json.RawMessage) (json.RawMessage, bool, error) {
	args, values := legacyArgs[tool], legacyValues[tool]
	if len(args) == 0 && len(values) == 0 || len(bytes.TrimSpace(raw)) == 0 {
		return raw, false, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return raw, false, nil // the SDK rejects it
	}
	used := false
	for _, a := range args {
		for _, obj := range objectsAt(v, a.path) {
			old, ok := obj[a.old]
			if !ok {
				continue
			}
			if _, both := obj[a.new]; both {
				return nil, false, refusal{"the arguments \"" + a.old + "\" (old name) and \"" + a.new + "\" are both given: use \"" + a.new + "\" only"}
			}
			delete(obj, a.old)
			obj[a.new], used = old, true
		}
	}
	for _, lv := range values {
		for _, obj := range objectsAt(v, lv.path) {
			if s, ok := obj[lv.name].(string); ok && s == lv.old {
				obj[lv.name], used = lv.new, true
			}
		}
	}
	if !used {
		return raw, false, nil
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw, false, nil
	}
	return out, true, nil
}

// objectsAt returns the JSON objects at path in v ("" : v itself; "a.b": the object of
// property b of property a; "a[]": each item of the array a).
func objectsAt(v any, path string) []map[string]any {
	cur := []any{v}
	if path != "" {
		for _, seg := range strings.Split(path, ".") {
			name, items := strings.CutSuffix(seg, "[]")
			var next []any
			for _, c := range cur {
				m, ok := c.(map[string]any)
				if !ok {
					continue
				}
				child, ok := m[name]
				if !ok {
					continue
				}
				if !items {
					next = append(next, child)
					continue
				}
				if list, ok := child.([]any); ok {
					next = append(next, list...)
				}
			}
			cur = next
		}
	}
	var out []map[string]any
	for _, c := range cur {
		if m, ok := c.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}
