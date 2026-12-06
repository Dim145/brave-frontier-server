package forge

// Port of forge/ReadError.hpp: a glaze read error as one line that a balancer can
// fix.

import (
	"errors"
	"reflect"
	"strings"

	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// readErrorParts returns what plainReadError reads from glz::error_ctx: code,
// custom_error_message and count.
func readErrorParts(err error) (code, detail string, count int, ok bool) {
	var ge *GlzError
	if errors.As(err, &ge) {
		return ge.Code, ge.Detail, ge.Offset, true
	}
	var pe *packets.Error
	if errors.As(err, &pe) {
		return pe.Code, "", pe.Offset, true
	}
	var je *util.JSONError
	if errors.As(err, &je) {
		return je.Code, "", je.Offset, true
	}
	return "", "", 0, false
}

// PlainReadError is forge::plainReadError(ec, text): the missing or unknown field by
// its name when glaze knows it, otherwise the error and the text around it (60 bytes
// starting 40 before the position).
func PlainReadError(err error, text []byte) string {
	code, detail, count, ok := readErrorParts(err)
	if !ok {
		return err.Error()
	}
	at := min(count, len(text))
	if code == "missing_key" && detail != "" {
		return "\"" + detail + "\" is missing."
	}
	if code == "unknown_key" && at > 0 {
		// glaze stops on the key it does not know (inside it or just after): the
		// string followed by ":" around that point names it.
		keyAt := func(open int) string {
			rel := strings.IndexByte(string(text[open+1:]), '"')
			if rel < 0 {
				return ""
			}
			closing := open + 1 + rel
			if closing+1 >= len(text) || text[closing+1] != ':' {
				return ""
			}
			return string(text[open+1 : closing])
		}
		quote := strings.LastIndexByte(string(text[:at]), '"')
		key := ""
		if quote >= 0 {
			key = keyAt(quote)
		}
		if key == "" && quote > 0 {
			if open := strings.LastIndexByte(string(text[:quote]), '"'); open >= 0 {
				key = keyAt(open)
			}
		}
		if key != "" {
			return "\"" + key + "\" is not a field it takes."
		}
	}
	from := 0
	if at > 40 {
		from = at - 40
	}
	near := string(text[from : from+min(60, len(text)-from)])
	if detail != "" {
		code += " " + detail
	}
	return code + " near \"" + near + "\"."
}

// withMissingKey completes a missing_key error from internal/packets (which does not
// keep the member name) with glaze's custom_error_message: the first required member
// absent from the object closed at the error position.
func withMissingKey[T any](err error, text []byte) error {
	var pe *packets.Error
	if !errors.As(err, &pe) || pe.Code != "missing_key" {
		return err
	}
	ge := &GlzError{Code: pe.Code, Offset: pe.Offset}
	if key, ok := missingKeyOf(typeOf[T](), text, pe.Offset); ok {
		ge.Detail = key
	}
	return ge
}

func typeOf[T any]() reflect.Type { return reflect.TypeOf((*T)(nil)).Elem() }

// missingKeyOf looks, in text read as root, for the object that closes just before
// offset (internal/packets reports missing_key after "}") and returns its first absent
// required member, in declaration order (that of glz::meta). Required: any field that
// is not a pointer (the "nullable" std::optional; the archives have no optional
// [T]::size(1)).
func missingKeyOf(root reflect.Type, text []byte, offset int) (string, bool) {
	n, _, ok := scanJSONNode(text, skipJSONSpaces(text, 0), 0)
	if !ok && n == nil {
		return "", false
	}
	return n.missingKey(root, offset)
}

// jsonNode is a node of JSON text and its positions (end = after the closing).
type jsonNode struct {
	kind  byte // '{', '[', or 0 for a scalar
	start int
	end   int
	keys  []string
	kids  []*jsonNode
}

func skipJSONSpaces(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\n' || b[i] == '\r') {
		i++
	}
	return i
}

// scanJSONNode reads the value starting at i (tolerant reading: it stops at the first
// inconsistency and returns what it saw).
func scanJSONNode(b []byte, i, depth int) (*jsonNode, int, bool) {
	if i >= len(b) || depth > 512 {
		return nil, i, false
	}
	switch b[i] {
	case '{':
		n := &jsonNode{kind: '{', start: i}
		i = skipJSONSpaces(b, i+1)
		if i < len(b) && b[i] == '}' {
			n.end = i + 1
			return n, i + 1, true
		}
		for i < len(b) {
			if b[i] != '"' {
				return n, i, false
			}
			j := jsonStringEnd(b, i+1)
			if j < 0 {
				return n, i, false
			}
			key := string(b[i+1 : j])
			i = skipJSONSpaces(b, j+1)
			if i >= len(b) || b[i] != ':' {
				return n, i, false
			}
			i = skipJSONSpaces(b, i+1)
			kid, next, ok := scanJSONNode(b, i, depth+1)
			if kid == nil {
				return n, next, false
			}
			n.keys = append(n.keys, key)
			n.kids = append(n.kids, kid)
			if !ok {
				return n, next, false
			}
			i = skipJSONSpaces(b, next)
			if i < len(b) && b[i] == ',' {
				i = skipJSONSpaces(b, i+1)
				continue
			}
			if i < len(b) && b[i] == '}' {
				n.end = i + 1
				return n, i + 1, true
			}
			return n, i, false
		}
		return n, i, false
	case '[':
		n := &jsonNode{kind: '[', start: i}
		i = skipJSONSpaces(b, i+1)
		if i < len(b) && b[i] == ']' {
			n.end = i + 1
			return n, i + 1, true
		}
		for i < len(b) {
			kid, next, ok := scanJSONNode(b, i, depth+1)
			if kid == nil {
				return n, next, false
			}
			n.kids = append(n.kids, kid)
			if !ok {
				return n, next, false
			}
			i = skipJSONSpaces(b, next)
			if i < len(b) && b[i] == ',' {
				i = skipJSONSpaces(b, i+1)
				continue
			}
			if i < len(b) && b[i] == ']' {
				n.end = i + 1
				return n, i + 1, true
			}
			return n, i, false
		}
		return n, i, false
	case '"':
		j := jsonStringEnd(b, i+1)
		if j < 0 {
			return &jsonNode{start: i, end: len(b)}, len(b), false
		}
		return &jsonNode{start: i, end: j + 1}, j + 1, true
	}
	j := i
	for j < len(b) && !strings.ContainsRune(",}] \t\n\r", rune(b[j])) {
		j++
	}
	return &jsonNode{start: i, end: j}, j, j > i
}

// jsonStringEnd returns the position of the closing quote of a string started at i
// (after the opening quote), or -1.
func jsonStringEnd(b []byte, i int) int {
	for ; i < len(b); i++ {
		switch b[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

// fieldByTag returns the field of struct t whose json tag is key.
func fieldByTag(t reflect.Type, key string) (reflect.StructField, bool) {
	for i := 0; i < t.NumField(); i++ {
		if jsonTag(t.Field(i)) == key {
			return t.Field(i), true
		}
	}
	return reflect.StructField{}, false
}

// missingKey looks for the object closed at offset by following type t. The keys
// already read by glaze before the error (values that start before offset) must all be
// members of the type, otherwise the strict reading would have stopped earlier: an
// inconsistent type does not answer.
func (n *jsonNode) missingKey(t reflect.Type, offset int) (string, bool) {
	if n == nil {
		return "", false
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch n.kind {
	case '{':
		if t.Kind() != reflect.Struct {
			return "", false
		}
		var inside *jsonNode
		var insideType reflect.Type
		for k, key := range n.keys {
			kid := n.kids[k]
			if kid.start >= offset {
				break
			}
			f, ok := fieldByTag(t, key)
			if !ok {
				return "", false
			}
			if kid.end >= offset && n.end != offset {
				inside, insideType = kid, f.Type
			}
		}
		if n.end == offset {
			present := map[string]bool{}
			for _, k := range n.keys {
				present[k] = true
			}
			for i := 0; i < t.NumField(); i++ {
				f := t.Field(i)
				key := jsonTag(f)
				if key == "" || f.Type.Kind() == reflect.Pointer {
					continue
				}
				if !present[key] {
					return key, true
				}
			}
			return "", false
		}
		if inside != nil {
			return inside.missingKey(insideType, offset)
		}
	case '[':
		elem := t
		if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
			elem = t.Elem()
		}
		for _, kid := range n.kids {
			if kid.start < offset && kid.end >= offset {
				return kid.missingKey(elem, offset)
			}
		}
	}
	return "", false
}

func jsonTag(f reflect.StructField) string {
	tag := f.Tag.Get("json")
	if i := strings.IndexByte(tag, ','); i >= 0 {
		tag = tag[:i]
	}
	return tag
}
