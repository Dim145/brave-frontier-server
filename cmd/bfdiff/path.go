package main

// Simple JSON paths.
//
// Concrete path (reports, captures): keys separated by dots, indices in
// brackets: "a3vSYuq2.4ceMWH6k[3].edy7fq3L". The generic form replaces the indices
// with [*]: "a3vSYuq2.4ceMWH6k[*].edy7fq3L".
//
// Capture (reading a value in a response):
//   - key: "IKqx1Cn9";
//   - index: "[0]", "[-1]" (last element);
//   - filter: "[S1B82FHK=6]", first element (object) whose field has this text.
//
// Pattern (normalization rules):
//   - exact key, "*" (any one key), "**" (zero, one or several steps);
//   - "[*]" (any index), "[3]" (this index);
//   - an array index of the path can be skipped without being written in the pattern:
//     "IKqx1Cn9.h7eY3sAK" covers "IKqx1Cn9[0].h7eY3sAK";
//   - a pattern is searched at any depth (implicit "**." at the head):
//     "s8TCo2MS.eip3MS5L" covers "a3vSYuq2.s8TCo2MS[1].eip3MS5L". A pattern that starts
//     with "$" starts from the document root: "$._http.status".

import (
	"fmt"
	"strconv"
	"strings"
)

// seg is a step of a concrete path: a key or an index.
type seg struct {
	key   string
	index int
	isIdx bool
}

// pathBuf is the current path during a walk (stack of steps).
type pathBuf []seg

func (p pathBuf) String() string { return formatPath(p, false) }

// Generic returns the generic form (indices replaced by [*]).
func (p pathBuf) Generic() string { return formatPath(p, true) }

func formatPath(p []seg, generic bool) string {
	var b strings.Builder
	for i, s := range p {
		if s.isIdx {
			if generic {
				b.WriteString("[*]")
			} else {
				b.WriteByte('[')
				b.WriteString(strconv.Itoa(s.index))
				b.WriteByte(']')
			}
			continue
		}
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(s.key)
	}
	if b.Len() == 0 {
		return "$"
	}
	return b.String()
}

// lastKey returns the last key of the path (indices ignored), or "".
func (p pathBuf) lastKey() string {
	for i := len(p) - 1; i >= 0; i-- {
		if !p[i].isIdx {
			return p[i].key
		}
	}
	return ""
}

// Step types of a parsed path (capture or pattern).
const (
	pKey      = iota // exact key
	pAnyKey          // *
	pAnySeq          // **
	pIndex           // [n]
	pAnyIndex        // [*]
	pFilter          // [key=value]
)

type pseg struct {
	kind  int
	key   string // key (pKey) or filter field
	val   string // filter value
	index int
}

// parsePath parses a capture path or a pattern.
func parsePath(s string) ([]pseg, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "$")
	s = strings.TrimPrefix(s, ".")
	var out []pseg
	i := 0
	for i < len(s) {
		switch s[i] {
		case '.':
			i++
			if i >= len(s) || s[i] == '.' || s[i] == '[' {
				return nil, fmt.Errorf("path %q: empty key", s)
			}
		case '[':
			end := strings.IndexByte(s[i:], ']')
			if end < 0 {
				return nil, fmt.Errorf("path %q: unclosed bracket", s)
			}
			inner := s[i+1 : i+end]
			i += end + 1
			switch {
			case inner == "*":
				out = append(out, pseg{kind: pAnyIndex})
			case strings.Contains(inner, "="):
				k, v, _ := strings.Cut(inner, "=")
				if k == "" {
					return nil, fmt.Errorf("path %q: filter without a field", s)
				}
				out = append(out, pseg{kind: pFilter, key: k, val: v})
			default:
				n, err := strconv.Atoi(inner)
				if err != nil {
					return nil, fmt.Errorf("path %q: invalid index %q", s, inner)
				}
				out = append(out, pseg{kind: pIndex, index: n})
			}
			continue
		}
		j := i
		for j < len(s) && s[j] != '.' && s[j] != '[' {
			j++
		}
		if j == i {
			continue
		}
		switch k := s[i:j]; k {
		case "*":
			out = append(out, pseg{kind: pAnyKey})
		case "**":
			out = append(out, pseg{kind: pAnySeq})
		default:
			out = append(out, pseg{kind: pKey, key: k})
		}
		i = j
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("empty path")
	}
	return out, nil
}

// parsePattern parses a rule pattern, searched at any depth unless it starts with "$".
func parsePattern(s string) ([]pseg, error) {
	anchored := strings.HasPrefix(strings.TrimSpace(s), "$")
	p, err := parsePath(s)
	if err != nil {
		return nil, err
	}
	for _, x := range p {
		if x.kind == pFilter {
			return nil, fmt.Errorf("pattern %q: [key=value] filters are reserved for captures", s)
		}
	}
	if !anchored && p[0].kind != pAnySeq {
		p = append([]pseg{{kind: pAnySeq}}, p...)
	}
	return p, nil
}

// matchPattern says whether a concrete path matches the pattern.
func matchPattern(pat []pseg, path []seg) bool {
	if len(pat) == 0 {
		for _, s := range path { // final indices skipped implicitly
			if !s.isIdx {
				return false
			}
		}
		return true
	}
	p := pat[0]
	if p.kind == pAnySeq {
		for i := 0; i <= len(path); i++ {
			if matchPattern(pat[1:], path[i:]) {
				return true
			}
		}
		return false
	}
	if len(path) == 0 {
		return false
	}
	s := path[0]
	if s.isIdx {
		if (p.kind == pAnyIndex || (p.kind == pIndex && p.index == s.index)) && matchPattern(pat[1:], path[1:]) {
			return true
		}
		return matchPattern(pat, path[1:]) // index skipped implicitly
	}
	switch p.kind {
	case pKey:
		return p.key == s.key && matchPattern(pat[1:], path[1:])
	case pAnyKey:
		return matchPattern(pat[1:], path[1:])
	}
	return false
}

// patternLastKey returns the last exact key of a pattern (quick filter), or "".
func patternLastKey(pat []pseg) string {
	for i := len(pat) - 1; i >= 0; i-- {
		switch pat[i].kind {
		case pKey:
			return pat[i].key
		case pIndex, pAnyIndex:
			continue
		}
		return ""
	}
	return ""
}

// lookup reads the value designated by a capture path.
func lookup(v *Value, p []pseg) (*Value, error) {
	cur := v
	for _, s := range p {
		switch s.kind {
		case pKey:
			if cur.Kind == KArray && len(cur.Arr) == 1 {
				cur = cur.Arr[0] // one-element group: implicit [0]
			}
			next, ok := cur.Get(s.key)
			if !ok {
				return nil, fmt.Errorf("key %q missing", s.key)
			}
			cur = next
		case pIndex:
			if cur.Kind != KArray {
				return nil, fmt.Errorf("index [%d] on a %s", s.index, cur.Kind)
			}
			n := s.index
			if n < 0 {
				n += len(cur.Arr)
			}
			if n < 0 || n >= len(cur.Arr) {
				return nil, fmt.Errorf("index [%d] out of the array (%d elements)", s.index, len(cur.Arr))
			}
			cur = cur.Arr[n]
		case pFilter:
			if cur.Kind != KArray {
				return nil, fmt.Errorf("filtre [%s=%s] sur un(e) %s", s.key, s.val, cur.Kind)
			}
			var found *Value
			for _, e := range cur.Arr {
				if f, ok := e.Get(s.key); ok && f.Kind != KObject && f.Kind != KArray && f.Text() == s.val {
					found = e
					break
				}
			}
			if found == nil {
				return nil, fmt.Errorf("no element with %s=%s", s.key, s.val)
			}
			cur = found
		default:
			return nil, fmt.Errorf("wildcards (*, **, [*]) are reserved for rule patterns")
		}
	}
	return cur, nil
}
