package main

// Reading of the KDL definitions (json, int-enum, str-enum), following the "import" statements
// in the same order as the Rust parser (packet-generator/src/kdl_parser): the imported files
// come before the definitions of the file that imports them.

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// jsonDef is a "json" definition: a structure and its glaze table.
type jsonDef struct {
	name   string
	doc    string
	file   string // path relative to the assets directory
	line   int
	fields []*field
}

// field is a field of a json definition.
type field struct {
	name     string // KDL name
	key      string // key on the wire
	typ      *dataType
	typeText string // type as written in the KDL
	optional bool
	doc      string
	line     int
}

// enumVariant is an enum variant.
type enumVariant struct {
	name  string
	doc   string
	value string // str-enum: value; int-enum: explicit value or ""
	ival  int64  // int-enum: computed value
}

// enumDef is an "int-enum" or "str-enum" definition.
type enumDef struct {
	name     string
	doc      string
	file     string
	line     int
	isString bool
	start    int64
	variants []*enumVariant
}

// schema gathers all the definitions reached from the entry file.
type schema struct {
	root   string // assets directory
	jsons  []*jsonDef
	enums  []*enumDef
	defs   []any    // *jsonDef and *enumDef in reading order
	files  []string // files read, in reading order
	byName map[string]any
}

// loadSchema reads each entry point and its imports. The entry points each correspond to a C++
// header (all.kdl -> packets/all.hpp, archive.kdl -> archive/archive.hpp); their definitions
// are gathered in a single Go package, which requires distinct names. The types of an entry
// point see only the definitions of that entry point, like the Rust generator.
func loadSchema(entries []string) (*schema, error) {
	all := &schema{byName: map[string]any{}}
	seen := map[string]bool{}
	for _, entry := range entries {
		abs, err := filepath.Abs(entry)
		if err != nil {
			return nil, err
		}
		s := &schema{root: filepath.Dir(abs), byName: map[string]any{}}
		if all.root == "" {
			all.root = s.root
		}
		visited := map[string]bool{abs: true}
		if err := s.parseFile(abs, visited); err != nil {
			return nil, err
		}
		if err := s.finish(); err != nil {
			return nil, err
		}
		for _, f := range s.files {
			if seen[f] {
				return nil, fmt.Errorf("%s: read from two entry points", f)
			}
			seen[f] = true
		}
		all.files = append(all.files, s.files...)
		all.jsons = append(all.jsons, s.jsons...)
		all.enums = append(all.enums, s.enums...)
		all.defs = append(all.defs, s.defs...)
		for name, def := range s.byName {
			if _, ok := all.byName[name]; ok {
				return nil, fmt.Errorf("%s: definition %q present in two entry points", entry, name)
			}
			all.byName[name] = def
		}
	}
	return all, nil
}

// finish registers the names and resolves the custom types.
func (s *schema) finish() error {
	for _, def := range s.defs {
		switch d := def.(type) {
		case *jsonDef:
			if err := s.register(d.name, d, d.file, d.line); err != nil {
				return err
			}
		case *enumDef:
			if err := s.register(d.name, d, d.file, d.line); err != nil {
				return err
			}
		}
	}
	// Resolution of the custom types: an unknown name is an error, as in
	// DefinitionRegistry::finalize.
	for _, j := range s.jsons {
		for _, f := range j.fields {
			if err := s.resolve(f.typ); err != nil {
				return fmt.Errorf("%s:%d: %s.%s: %w", j.file, f.line, j.name, f.name, err)
			}
		}
	}
	return nil
}

func (s *schema) register(name string, def any, file string, line int) error {
	if prev, ok := s.byName[name]; ok {
		pf := ""
		switch p := prev.(type) {
		case *jsonDef:
			pf = fmt.Sprintf("%s:%d", p.file, p.line)
		case *enumDef:
			pf = fmt.Sprintf("%s:%d", p.file, p.line)
		}
		return fmt.Errorf("%s:%d: definition %q already seen in %s", file, line, name, pf)
	}
	s.byName[name] = def
	return nil
}

func (s *schema) resolve(t *dataType) error {
	switch t.kind {
	case tArray, tStringArray:
		return s.resolve(t.inner)
	case tMap:
		if err := s.resolve(t.key); err != nil {
			return err
		}
		return s.resolve(t.value)
	case tCustom:
		def, ok := s.byName[t.name]
		if !ok {
			return fmt.Errorf("definition %q not found", t.name)
		}
		t.def = def
	}
	return nil
}

// parseFile reproduces parse_single_document: the imports not yet visited are read first (in
// order), then the file's definitions.
func (s *schema) parseFile(path string, visited map[string]bool) error {
	src, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	rel, _ := filepath.Rel(s.root, path)
	rel = filepath.ToSlash(rel)
	nodes, err := parseKDL(rel, string(src))
	if err != nil {
		return err
	}
	s.files = append(s.files, rel)

	// Like extract_unvisited_filepaths: the list is computed before reading the imports, with the
	// current "visited" state.
	var imports []string
	for _, n := range nodes {
		if n.name != "import" {
			continue
		}
		target, ok := n.stringArg(0)
		if !ok {
			return fmt.Errorf("%s:%d: import without a path", rel, n.line)
		}
		p := filepath.Clean(filepath.Join(filepath.Dir(path), target))
		if !visited[p] {
			imports = append(imports, p)
		}
	}
	for _, p := range imports {
		if visited[p] {
			// The Rust parser would read this file again; the definitions would then be
			// duplicated, which the C++ would refuse to compile.
			return fmt.Errorf("%s: imported twice from %s", p, rel)
		}
		visited[p] = true
		if err := s.parseFile(p, visited); err != nil {
			return err
		}
	}

	for _, n := range nodes {
		switch n.name {
		case "json":
			j, err := parseJSONDef(n, rel)
			if err != nil {
				return err
			}
			s.jsons = append(s.jsons, j)
			s.defs = append(s.defs, j)
		case "int-enum", "str-enum":
			e, err := parseEnumDef(n, rel)
			if err != nil {
				return err
			}
			s.enums = append(s.enums, e)
			s.defs = append(s.defs, e)
		case "import", "http", "xml", "plist":
		default:
			fmt.Fprintf(os.Stderr, "%s:%d: warning: node %q ignored\n", rel, n.line, n.name)
		}
	}
	return nil
}

func childString(n *kdlNode, name string) (string, bool) {
	c := n.child(name)
	if c == nil {
		return "", false
	}
	return c.stringArg(0)
}

func parseJSONDef(n *kdlNode, file string) (*jsonDef, error) {
	name, ok := n.stringArg(0)
	if !ok {
		return nil, fmt.Errorf("%s:%d: json without a name", file, n.line)
	}
	if n.children == nil {
		return nil, fmt.Errorf("%s:%d: json %s without children", file, n.line, name)
	}
	doc, ok := childString(n, "doc")
	if !ok {
		return nil, fmt.Errorf("%s:%d: json %s without doc", file, n.line, name)
	}
	j := &jsonDef{name: name, doc: doc, file: file, line: n.line}
	for _, c := range n.children {
		if c.name != "field" {
			continue
		}
		f, err := parseField(c, file, name)
		if err != nil {
			return nil, err
		}
		j.fields = append(j.fields, f)
	}
	return j, nil
}

func parseField(n *kdlNode, file, owner string) (*field, error) {
	name, ok := n.stringArg(0)
	if !ok {
		return nil, fmt.Errorf("%s:%d: unnamed field in %s", file, n.line, owner)
	}
	tv, ok := n.props["type"]
	if !ok || tv.kind != kdlString {
		return nil, fmt.Errorf("%s:%d: %s.%s: type property missing or not text", file, n.line, owner, name)
	}
	typ, err := parseType(tv.str)
	if err != nil {
		return nil, fmt.Errorf("%s:%d: %s.%s: type %q: %w", file, n.line, owner, name, tv.str, err)
	}
	if n.children == nil {
		return nil, fmt.Errorf("%s:%d: %s.%s without children", file, n.line, owner, name)
	}
	f := &field{name: name, typ: typ, typeText: tv.str, line: n.line}
	if c := n.child("optional"); c != nil {
		if len(c.args) == 0 || c.args[0].kind != kdlBool {
			return nil, fmt.Errorf("%s:%d: %s.%s: optional expects #true or #false", file, c.line, owner, name)
		}
		f.optional = c.args[0].b
	}
	if f.key, ok = childString(n, "key"); !ok {
		return nil, fmt.Errorf("%s:%d: %s.%s without a key", file, n.line, owner, name)
	}
	if f.doc, ok = childString(n, "doc"); !ok {
		return nil, fmt.Errorf("%s:%d: %s.%s without doc", file, n.line, owner, name)
	}
	return f, nil
}

func parseEnumDef(n *kdlNode, file string) (*enumDef, error) {
	name, ok := n.stringArg(0)
	if !ok {
		return nil, fmt.Errorf("%s:%d: enum without a name", file, n.line)
	}
	e := &enumDef{name: name, file: file, line: n.line, isString: n.name == "str-enum"}
	if !e.isString {
		sv, ok := n.props["start"]
		if !ok || sv.kind != kdlNumber {
			return nil, fmt.Errorf("%s:%d: int-enum %s without start", file, n.line, name)
		}
		start, err := strconv.ParseInt(sv.str, 0, 64)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: int-enum %s: start %q", file, n.line, name, sv.str)
		}
		e.start = start
	}
	if n.children == nil {
		return nil, fmt.Errorf("%s:%d: enum %s without children", file, n.line, name)
	}
	if e.doc, ok = childString(n, "doc"); !ok {
		return nil, fmt.Errorf("%s:%d: enum %s without doc", file, n.line, name)
	}
	// int-enum values like the C++ enum class: the first is its value or start, the
	// following ones their value or the previous one + 1.
	next := e.start
	for _, c := range n.children {
		if c.name != "variant" {
			continue
		}
		vname, ok := c.stringArg(0)
		if !ok {
			return nil, fmt.Errorf("%s:%d: unnamed variant in %s", file, c.line, name)
		}
		v := &enumVariant{name: vname}
		if v.doc, ok = childString(c, "doc"); !ok {
			return nil, fmt.Errorf("%s:%d: %s.%s without doc", file, c.line, name, vname)
		}
		if e.isString {
			if v.value, ok = childString(c, "value"); !ok {
				return nil, fmt.Errorf("%s:%d: %s.%s without a value", file, c.line, name, vname)
			}
		} else {
			if vc := c.child("value"); vc != nil && len(vc.args) > 0 {
				if vc.args[0].kind != kdlNumber {
					return nil, fmt.Errorf("%s:%d: %s.%s: non-integer value", file, c.line, name, vname)
				}
				iv, err := strconv.ParseInt(vc.args[0].str, 0, 64)
				if err != nil {
					return nil, fmt.Errorf("%s:%d: %s.%s: value %q", file, c.line, name, vname, vc.args[0].str)
				}
				v.value = vc.args[0].str
				next = iv
			}
			v.ival = next
			next++
		}
		e.variants = append(e.variants, v)
	}
	return e, nil
}

// ---------------------------------------------------------------------------
// Type language (packet-generator/src/kdl_parser/parser/type_parser.rs).

type typeKind int

const (
	tI32 typeKind = iota
	tU32
	tI64
	tU64
	tF32
	tF64
	tBool
	tString
	tDatetime
	tDatetimeUnix
	tArray
	tStringArray
	tMap
	tCustom
)

// Encodings: integers and floats (int/str), booleans (bool/int/str), custom types
// (json/str).
type encoding int

const (
	encInt encoding = iota
	encStr
	encBool
	encJSON
)

type dataType struct {
	kind  typeKind
	enc   encoding
	size  int  // arrays: 0 = dynamic (size(n)), otherwise fixed size
	sep   byte // string arrays: ',', '@', ':' or '|'
	inner *dataType
	key   *dataType // maps
	value *dataType
	name  string // custom type
	def   any    // *jsonDef or *enumDef once resolved
}

type modifier struct {
	name   string
	params []string
	named  bool
}

type typeParser struct {
	s   string
	pos int
}

type typeError string

func (e typeError) Error() string { return string(e) }

func parseType(s string) (t *dataType, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(typeError); ok {
				err = e
				return
			}
			panic(r)
		}
	}()
	p := &typeParser{s: s}
	t = p.datatype()
	if p.pos != len(p.s) {
		return nil, fmt.Errorf("unexpected text %q", p.s[p.pos:])
	}
	return t, nil
}

func (p *typeParser) fail(format string, args ...any) {
	panic(typeError(fmt.Sprintf(format, args...)))
}

func isAlpha(c byte) bool        { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
func isAlnum(c byte) bool        { return isAlpha(c) || (c >= '0' && c <= '9') }
func (p *typeParser) more() bool { return p.pos < len(p.s) }

func (p *typeParser) spaces0() {
	for p.more() && (p.s[p.pos] == ' ' || p.s[p.pos] == '\t') {
		p.pos++
	}
}

// keyword recognises kw followed by a character that is not in follow.
func (p *typeParser) keyword(kw string, alphaOnly bool) bool {
	if !strings.HasPrefix(p.s[p.pos:], kw) {
		return false
	}
	end := p.pos + len(kw)
	if end < len(p.s) {
		c := p.s[end]
		if (alphaOnly && isAlpha(c)) || (!alphaOnly && isAlnum(c)) {
			return false
		}
	}
	p.pos = end
	return true
}

func (p *typeParser) alnum1() string {
	start := p.pos
	for p.more() && isAlnum(p.s[p.pos]) {
		p.pos++
	}
	if p.pos == start {
		p.fail("identifier expected at position %d", start)
	}
	return p.s[start:p.pos]
}

func (p *typeParser) datatype() *dataType {
	p.spaces0()
	switch {
	case strings.HasPrefix(p.s[p.pos:], "%{"):
		p.pos += 2
		p.spaces0()
		k := p.datatype()
		if !strings.HasPrefix(p.s[p.pos:], " => ") {
			p.fail("separator \"=>\" expected in a dictionary")
		}
		p.pos += 4
		p.spaces0()
		v := p.datatype()
		p.spaces0()
		if !p.more() || p.s[p.pos] != '}' {
			p.fail("\"}\" expected")
		}
		p.pos++
		p.optModifiers()
		return &dataType{kind: tMap, key: k, value: v}
	case p.more() && p.s[p.pos] == '[':
		p.pos++
		inner := p.datatype()
		if !p.more() || p.s[p.pos] != ']' {
			p.fail("\"]\" expected")
		}
		p.pos++
		return p.arrayModifiers(inner)
	}
	for _, it := range []struct {
		kw   string
		kind typeKind
	}{{"i32", tI32}, {"i64", tI64}, {"u32", tU32}, {"u64", tU64}, {"f32", tF32}} {
		if p.keyword(it.kw, true) {
			mods := p.optModifiers()
			if mods == nil {
				p.fail("type %s requires an encoding (::int or ::str)", it.kw)
			}
			enc, ok := lastEncoding(mods)
			if !ok {
				p.fail("type %s requires an encoding (::int or ::str)", it.kw)
			}
			return &dataType{kind: it.kind, enc: enc}
		}
	}
	if p.keyword("f64", false) {
		p.optModifiers()
		return &dataType{kind: tF64}
	}
	if p.keyword("bool", true) {
		enc := encBool
		if e, ok := lastEncoding(p.optModifiers()); ok {
			enc = e
		}
		return &dataType{kind: tBool, enc: enc}
	}
	if p.keyword("str", false) {
		p.optModifiers()
		return &dataType{kind: tString}
	}
	if p.keyword("datetime-unix", false) {
		p.optModifiers() // ::str and the others have no effect
		return &dataType{kind: tDatetimeUnix}
	}
	if p.keyword("datetime", false) {
		p.optModifiers()
		return &dataType{kind: tDatetime}
	}
	name := p.alnum1()
	if p.more() && isAlnum(p.s[p.pos]) {
		p.fail("invalid identifier")
	}
	switch name {
	case "int", "intstr", "long", "longstr", "float", "floatstr", "double", "doublestr",
		"boolint", "intbool", "boolstr", "strbool", "commalist", "atlist", "colonlist", "datetimeunix":
		p.fail("legacy Python type %q", name)
	}
	enc := encJSON
	for _, m := range p.optModifiers() {
		if !m.named && m.name == "str" {
			enc = encStr
		} else if !m.named && m.name == "json" {
			enc = encJSON
		}
	}
	return &dataType{kind: tCustom, name: name, enc: enc}
}

// lastEncoding returns the last int/str encoding of the list.
func lastEncoding(mods []modifier) (encoding, bool) {
	found, enc := false, encInt
	for _, m := range mods {
		if m.named {
			continue
		}
		switch m.name {
		case "str":
			found, enc = true, encStr
		case "int":
			found, enc = true, encInt
		}
	}
	return enc, found
}

func (p *typeParser) arrayModifiers(inner *dataType) *dataType {
	mods := p.optModifiers()
	size, nsize := 0, 0
	var sep byte
	nsep := 0
	for _, m := range mods {
		switch m.name {
		case "size":
			if m.named {
				p.fail("the size modifier takes no name")
			}
			if len(m.params) == 0 {
				p.fail("size requires a number of elements")
			}
			nsize++
			if m.params[0] == "n" {
				size = 0
			} else {
				n, err := strconv.ParseUint(m.params[0], 10, 63)
				if err != nil {
					p.fail("invalid size %q", m.params[0])
				}
				if n == 0 {
					p.fail("zero size")
				}
				size = int(n)
			}
		case "sep":
			if m.named {
				p.fail("the sep modifier takes no name")
			}
			if len(m.params) == 0 {
				p.fail("sep requires a separator")
			}
			nsep++
			switch m.params[0] {
			case "at":
				sep = '@'
			case "colon":
				sep = ':'
			case "comma":
				sep = ','
			case "pipe":
				sep = '|'
			default:
				p.fail("unknown separator %q", m.params[0])
			}
		}
	}
	if nsize > 1 {
		p.fail("several sizes for an array")
	}
	if nsep > 1 {
		p.fail("several separators for an array")
	}
	if nsep == 1 {
		return &dataType{kind: tStringArray, inner: inner, sep: sep, size: size}
	}
	return &dataType{kind: tArray, inner: inner, size: size}
}

// optModifiers reads "::mod" or "::{a, b(c)}" if present (nil otherwise).
func (p *typeParser) optModifiers() []modifier {
	if !strings.HasPrefix(p.s[p.pos:], "::") {
		return nil
	}
	p.pos += 2
	if p.more() && p.s[p.pos] == '{' {
		p.pos++
		var mods []modifier
		for {
			mods = append(mods, p.modifier())
			if p.more() && p.s[p.pos] == ',' {
				p.pos++
				if !p.more() || (p.s[p.pos] != ' ' && p.s[p.pos] != '\t') {
					p.fail("modifiers are separated by a comma and a space")
				}
				p.spaces0()
				continue
			}
			break
		}
		if !p.more() || p.s[p.pos] != '}' {
			p.fail("\"}\" expected after the modifiers")
		}
		p.pos++
		return mods
	}
	return []modifier{p.modifier()}
}

func (p *typeParser) modifier() modifier {
	m := modifier{name: p.alnum1()}
	if !p.more() || p.s[p.pos] != '(' {
		return m
	}
	save := p.pos
	// unnamed form: (a, b)
	p.pos++
	var params []string
	ok := true
	for {
		if !p.more() || !isAlnum(p.s[p.pos]) {
			ok = false
			break
		}
		params = append(params, p.alnum1())
		if strings.HasPrefix(p.s[p.pos:], ", ") {
			p.pos += 2
			continue
		}
		break
	}
	if ok && p.more() && p.s[p.pos] == ')' {
		p.pos++
		m.params = params
		return m
	}
	// named form: (k: v, k2: v2)
	p.pos = save + 1
	params = nil
	for {
		k := p.alnum1()
		if !strings.HasPrefix(p.s[p.pos:], ": ") {
			p.pos = save
			return m // the caller will fail on the parenthesis
		}
		p.pos += 2
		v := p.alnum1()
		params = append(params, k+":"+v)
		if strings.HasPrefix(p.s[p.pos:], ", ") {
			p.pos += 2
			continue
		}
		break
	}
	if !p.more() || p.s[p.pos] != ')' {
		p.fail("\")\" expected")
	}
	p.pos++
	m.params = params
	m.named = true
	return m
}

func (t *dataType) String() string {
	switch t.kind {
	case tI32, tU32, tI64, tU64, tF32:
		base := map[typeKind]string{tI32: "i32", tU32: "u32", tI64: "i64", tU64: "u64", tF32: "f32"}[t.kind]
		if t.enc == encStr {
			return base + "::str"
		}
		return base + "::int"
	case tF64:
		return "f64"
	case tBool:
		switch t.enc {
		case encStr:
			return "bool::str"
		case encInt:
			return "bool::int"
		}
		return "bool"
	case tString:
		return "str"
	case tDatetime:
		return "datetime"
	case tDatetimeUnix:
		return "datetime-unix"
	case tArray:
		if t.size > 0 {
			return fmt.Sprintf("[%s]::size(%d)", t.inner, t.size)
		}
		return "[" + t.inner.String() + "]"
	case tStringArray:
		return fmt.Sprintf("[%s]::sep(%c)", t.inner, t.sep)
	case tMap:
		return fmt.Sprintf("%%{ %s => %s }", t.key, t.value)
	case tCustom:
		if t.enc == encStr {
			return t.name + "::str"
		}
		return t.name
	}
	return "?"
}
