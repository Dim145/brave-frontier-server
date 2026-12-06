package webadmin

// Former admin addresses (rename step R2b, 2026-12): the routes, URL parameters and values of
// the admin were French. Every former GET route answers 301 to its English route for one
// release, so that a bookmark or a link kept by an operator still works; a former POST route
// is not kept (its form is served by the new page) and answers what an unknown route answers.
//
// The table (legacy_routes.tsv, generated from the rename mapping) holds four kinds of lines:
//
//	route    <former pattern>  <new pattern>    path variables carried over by name
//	segment  <variable>        <former> <new>   value of a one-segment path variable ({tab}, {kind}…)
//	param    <scope>           <former> <new>   URL parameter name; scope: "*" or a path prefix
//	value    <new parameter>   <former> <new>   value of a URL parameter ("prefix:" ends with ':';
//	                                            "<parameter>@<path>": on that path only)
//
// Unknown parameters and values are kept as they are. A current route reached with former
// parameters (or values) answers 301 too, to itself with the query string rewritten.

import (
	_ "embed"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

//go:embed legacy_routes.tsv
var legacyRoutesTSV string

// legacyRoute is a former route and the new pattern it redirects to.
type legacyRoute struct {
	old, new string
}

// legacyParam renames a URL parameter on the paths under scope ("*": everywhere).
type legacyParam struct {
	scope, old, new string
}

// legacyTable holds the redirects of the former routes.
type legacyTable struct {
	mux      *http.ServeMux
	routes   map[string]legacyRoute       // by former pattern
	segments map[string]map[string]string // by variable of the new pattern
	params   []legacyParam                // longest scope first
	values   map[string]map[string]string
	prefixes map[string][][2]string // values ending with ':' (a prefix of the value)
	scoped   []legacyValue          // values of a parameter on one path
}

// legacyValue renames a value of a parameter on one path (a filter of one page).
type legacyValue struct {
	scope, param, old, new string
}

// legacy is the table of the embedded file, parsed once.
var legacy = mustLegacyTable(legacyRoutesTSV)

func mustLegacyTable(text string) *legacyTable {
	t, err := parseLegacyTable(text)
	if err != nil {
		panic("webadmin: legacy_routes.tsv: " + err.Error())
	}
	return t
}

func parseLegacyTable(text string) (*legacyTable, error) {
	t := &legacyTable{mux: http.NewServeMux(), routes: map[string]legacyRoute{}, segments: map[string]map[string]string{},
		values: map[string]map[string]string{}, prefixes: map[string][][2]string{}}
	for n, line := range strings.Split(text, "\n") {
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		bad := fmt.Errorf("line %d: %q", n+1, line)
		switch {
		case f[0] == "route" && len(f) == 3:
			if _, dup := t.routes[f[1]]; dup {
				return nil, bad
			}
			rt := legacyRoute{old: f[1], new: f[2]}
			t.routes[f[1]] = rt
			// GET also matches HEAD. The handler is never called: Redirect looks the pattern up.
			t.mux.HandleFunc("GET "+f[1], func(http.ResponseWriter, *http.Request) {})
		case f[0] == "segment" && len(f) == 4:
			if t.segments[f[1]] == nil {
				t.segments[f[1]] = map[string]string{}
			}
			t.segments[f[1]][f[2]] = f[3]
		case f[0] == "param" && len(f) == 4:
			t.params = append(t.params, legacyParam{scope: f[1], old: f[2], new: f[3]})
		case f[0] == "value" && len(f) == 4:
			if name, scope, ok := strings.Cut(f[1], "@"); ok {
				t.scoped = append(t.scoped, legacyValue{scope: scope, param: name, old: f[2], new: f[3]})
				continue
			}
			if strings.HasSuffix(f[2], ":") {
				t.prefixes[f[1]] = append(t.prefixes[f[1]], [2]string{f[2], f[3]})
				continue
			}
			if t.values[f[1]] == nil {
				t.values[f[1]] = map[string]string{}
			}
			t.values[f[1]][f[2]] = f[3]
		default:
			return nil, bad
		}
	}
	sort.SliceStable(t.params, func(i, j int) bool { return len(t.params[i].scope) > len(t.params[j].scope) })
	return t, nil
}

// target returns the new address of a former GET or HEAD request (path and query, without the
// admin prefix): a former route, or a current one with former parameters; "" otherwise.
func (t *legacyTable) target(r *http.Request) string {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return ""
	}
	// The answer is a Location made of the request's own path, sent before authentication: a
	// path that a browser would read as another host ("//host/…", "/\host/…") gets no redirect
	// from this table. The router then answers it as it answers any unclean path.
	if p := r.URL.EscapedPath(); !strings.HasPrefix(p, "/") || strings.Contains(p, "//") ||
		strings.Contains(p, "\\") || strings.Contains(strings.ToLower(p), "%5c") {
		return ""
	}
	_, pattern := t.mux.Handler(r)
	if pattern == "" {
		// A current route reached with former parameters (/missions/vortex?jour=tous): the
		// same path, the query string rewritten.
		if r.URL.RawQuery == "" {
			return ""
		}
		if q := t.query(r.URL.Path, r.URL.RawQuery); q != r.URL.RawQuery {
			return r.URL.EscapedPath() + "?" + q
		}
		return ""
	}
	rt := t.routes[strings.TrimPrefix(pattern, "GET ")]
	// http.ServeMux.Handler does not fill the path values: match the pattern again, on the
	// escaped path so that the values keep their escaping.
	vals := matchPattern(rt.old, r.URL.EscapedPath())
	if vals == nil {
		return ""
	}
	path := t.fill(rt.old, rt.new, vals)
	if r.URL.RawQuery == "" {
		return path
	}
	return path + "?" + t.query(path, r.URL.RawQuery)
}

// matchPattern returns the values of the path variables of pattern in path (nil: no match).
func matchPattern(pattern, path string) map[string]string {
	ps, xs := strings.Split(pattern, "/"), strings.Split(path, "/")
	vals := map[string]string{}
	for i, p := range ps {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "...}") {
			vals[p[1:len(p)-4]] = strings.Join(xs[min(i, len(xs)):], "/")
			return vals
		}
		if i >= len(xs) {
			return nil
		}
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			vals[p[1:len(p)-1]] = xs[i]
			continue
		}
		if p != xs[i] {
			return nil
		}
	}
	if len(xs) != len(ps) {
		return nil
	}
	return vals
}

// fill builds the new path: the k-th variable of the new pattern takes the value of the k-th
// variable of the former one (names may differ: {onglet} became {tab}); a one-segment value
// is renamed if the table knows it for that variable.
func (t *legacyTable) fill(oldPattern, pattern string, vals map[string]string) string {
	order := patternVars(oldPattern)
	parts := strings.Split(pattern, "/")
	k := 0
	for i, p := range parts {
		if !strings.HasPrefix(p, "{") {
			continue
		}
		name := strings.TrimSuffix(strings.Trim(p, "{}"), "...")
		v := vals[order[k]] // escaped as in the request
		k++
		if nv, ok := t.segments[name][v]; ok {
			v = nv
		}
		parts[i] = v
	}
	return strings.Join(parts, "/")
}

// patternVars returns the names of the variables of pattern, in order.
func patternVars(pattern string) []string {
	var out []string
	for _, p := range strings.Split(pattern, "/") {
		if strings.HasPrefix(p, "{") {
			out = append(out, strings.TrimSuffix(strings.Trim(p, "{}"), "..."))
		}
	}
	return out
}

// query rewrites the parameters of a former address for the new path: known names and values
// renamed, the others kept, in their order.
func (t *legacyTable) query(path, raw string) string {
	var b strings.Builder
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		name, value, hasValue := strings.Cut(pair, "=")
		key, err := url.QueryUnescape(name)
		if err != nil {
			key = name
		}
		nk, renamed := t.param(path, key)
		if renamed {
			name = url.QueryEscape(nk)
		}
		if hasValue {
			if v, err := url.QueryUnescape(value); err == nil {
				if nv, ok := t.value(path, nk, v); ok {
					value = url.QueryEscape(nv)
				}
			}
		}
		if b.Len() > 0 {
			b.WriteByte('&')
		}
		b.WriteString(name)
		if hasValue {
			b.WriteByte('=')
			b.WriteString(value)
		}
	}
	return b.String()
}

func (t *legacyTable) param(path, name string) (string, bool) {
	for _, p := range t.params {
		if p.old == name && (p.scope == "*" || path == p.scope || strings.HasPrefix(path, p.scope+"/")) {
			return p.new, true
		}
	}
	return name, false
}

func (t *legacyTable) value(path, param, v string) (string, bool) {
	for _, sv := range t.scoped {
		if sv.param == param && sv.old == v && path == sv.scope {
			return sv.new, true
		}
	}
	if nv, ok := t.values[param][v]; ok {
		return nv, true
	}
	for _, pr := range t.prefixes[param] {
		if rest, ok := strings.CutPrefix(v, pr[0]); ok {
			return pr[1] + rest, true
		}
	}
	return v, false
}

// LegacyRoute is a former GET route and its new pattern.
type LegacyRoute struct {
	Old, New string
}

// LegacyRoutes lists the former GET routes that answer 301 (tests, docs).
func LegacyRoutes() []LegacyRoute {
	out := make([]LegacyRoute, 0, len(legacy.routes))
	for _, rt := range legacy.routes {
		out = append(out, LegacyRoute{Old: rt.old, New: rt.new})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Old < out[j].Old })
	return out
}

// LegacyTarget returns the new address of a former GET or HEAD request, "" if it is not one.
func LegacyTarget(r *http.Request) string { return legacy.target(r) }

// redirectLegacy answers 301 to a former GET route; false if r is not one.
func (s *Server) redirectLegacy(w http.ResponseWriter, r *http.Request) bool {
	to := legacy.target(r)
	if to == "" {
		return false
	}
	// Location without the prefix: statusWriter adds it.
	w.Header().Set("Location", to)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusMovedPermanently)
	return true
}
