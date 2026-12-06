package main

// Go code generation. The mapping table reproduces get_glz_mapper
// (packet-generator/src/generators/cpp/glaze.rs): the glaze "mapper" of a field depends on its
// KDL type, then glaze applies its default encoding to the C++ type (convert_datatype in
// cpp/mod.rs). A type the schemas do not use yet is rejected with an explicit message rather
// than guessed.

import (
	"bytes"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type genFile struct {
	name    string
	content []byte
}

// Hand-written identifiers of the package (runtime.go): a KDL type must not have the same
// name.
var reserved = map[string]bool{
	"New": true, "TypeNames": true,
	"Packet": true, "Error": true, "Marshal": true, "AppendJSON": true, "Unmarshal": true,
	"UnmarshalStrict": true, "UnmarshalWith": true, "Options": true, "Ptr": true, "I32Str": true, "U32Str": true, "I64Str": true,
	"U64Str": true, "F32Str": true, "I32Int": true, "U32Int": true, "I64Int": true,
	"U64Int": true, "F32Int": true, "BoolInt": true, "BoolStr": true, "Datetime": true,
	"DatetimeUnix": true, "DatetimeOf": true, "DatetimeUnixOf": true, "I32CommaList": true,
	"I32ColonList": true, "I32AtList": true, "U32ColonList": true, "StrCommaList": true,
	"StrColonList": true, "StrAtList": true, "AiParam": true,
}

// fieldTypeOverrides lists fields whose Go type is not the KDL one, as an intended deviation
// from the C++ server (docs/intended-deviations.md). Key "Structure.champ_kdl", value: a
// hand-written runtime type. The comparison with the C++ headers (-cpp) keeps the KDL type.
//
//   - SelfCondition.parameter -> AiParam (extension X11): an integer like u32::int, or a
//     text "a,b" that the client reads as is (AIMst::getActTermList keeps the parameter as a
//     string).
var fieldTypeOverrides = map[string]string{
	"SelfCondition.parameter": "AiParam",
}

// Methods generated on each structure: a field cannot have these names.
var methodNames = map[string]bool{"MarshalJSON": true, "UnmarshalJSON": true}

// goFieldName converts a KDL name to CamelCase ("present_id" -> "PresentID"): split on "_",
// initial uppercase, id/url/ip in uppercase.
func goFieldName(kdl string) string {
	var b strings.Builder
	for _, part := range strings.Split(kdl, "_") {
		if part == "" {
			continue
		}
		switch strings.ToLower(part) {
		case "id":
			b.WriteString("ID")
		case "url":
			b.WriteString("URL")
		case "ip":
			b.WriteString("IP")
		default:
			r, n := utf8.DecodeRuneInString(part)
			b.WriteRune(unicode.ToUpper(r))
			b.WriteString(part[n:])
		}
	}
	return b.String()
}

// goVariantName converts an enum variant to CamelCase (split on "_" and "-").
func goVariantName(kdl string) string {
	return goFieldName(strings.ReplaceAll(kdl, "-", "_"))
}

func isGoIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || unicode.IsLetter(r) || (i > 0 && unicode.IsDigit(r))) {
			return false
		}
	}
	return true
}

func isExported(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsUpper(r)
}

// codec describes a field: Go type, write, read, omission if nil.
type codec struct {
	goType  string
	encode  string // statements appending the value of %[1]s to b
	decode  string // statements reading into %[1]s
	skipNil bool   // std::optional with a "nullable" mapper: omitted if empty
}

// Scalar types: "type::encoding" form -> Go type of runtime.go.
var quotedTypes = map[typeKind]string{tI32: "I32Str", tU32: "U32Str", tI64: "I64Str", tF32: "F32Str"}
var plainNumTypes = map[typeKind]string{tI32: "I32Int", tU32: "U32Int", tI64: "I64Int", tU64: "U64Int", tF32: "F32Int"}

func methodCodec(goType string) codec {
	return codec{goType: goType, encode: "b = %[1]s.appendJSON(b)", decode: "%[1]s.decodeJSON(d)"}
}

func optMethodCodec(goType string) codec {
	return codec{goType: "*" + goType, encode: "b = %[1]s.appendJSON(b)", decode: "decodePtr(d, &%[1]s)", skipNil: true}
}

// elemType returns the Go type of a std::vector element, encoded by glaze without mapper.
func elemType(t *dataType) (string, error) {
	switch t.kind {
	case tI32, tU32, tI64, tU64, tF32:
		return plainNumTypes[t.kind], nil
	case tCustom:
		if t.enc == encStr {
			return "", fmt.Errorf("type %s::str (JSON in a string) not handled by the C++ generator", t.name)
		}
		switch d := t.def.(type) {
		case *jsonDef:
			return d.name, nil
		case *enumDef:
			if !d.isString {
				return d.name, nil
			}
		}
	}
	return "", fmt.Errorf("array element %s not handled (add it to runtime.go and gen.go)", t)
}

// fieldCodec reproduces get_glz_mapper then glaze's default encoding.
func fieldCodec(f *field) (codec, error) {
	t := f.typ
	unsupported := func() (codec, error) {
		opt := ""
		if f.optional {
			opt = " optional"
		}
		return codec{}, fmt.Errorf("type %s%s not handled (add it to runtime.go and gen.go)", t, opt)
	}
	switch t.kind {
	case tI32, tU32, tI64, tU64, tF32:
		if t.enc == encStr && t.kind != tU64 {
			// glz::quoted_num
			goType := quotedTypes[t.kind]
			if !f.optional {
				return methodCodec(goType), nil
			}
			switch t.kind {
			case tI32, tU32:
				return codec{goType: "*" + goType, encode: "b = %[1]s.appendJSON(b)",
					decode: "decodeOpt" + goType + "(d, &%[1]s)", skipNil: true}, nil
			}
			return unsupported()
		}
		// glz_write_f32 (f32::int), or &T::x: bare number. Identical to the C++: u64::str too.
		goType := plainNumTypes[t.kind]
		if t.kind == tU64 && t.enc == encStr {
			goType = "U64Str"
		}
		if f.optional {
			return optMethodCodec(goType), nil
		}
		return methodCodec(goType), nil
	case tF64:
		return unsupported()
	case tBool:
		switch t.enc {
		case encStr: // pkg::glaze::bool_as_string
			if f.optional {
				return unsupported()
			}
			return methodCodec("BoolStr"), nil
		case encInt: // glz::bools_as_numbers
			if f.optional {
				return optMethodCodec("BoolInt"), nil
			}
			return methodCodec("BoolInt"), nil
		}
		if f.optional {
			return codec{goType: "*bool", encode: "b = appendBool(b, *%[1]s)", decode: "d.readOptBool(&%[1]s)", skipNil: true}, nil
		}
		return codec{goType: "bool", encode: "b = appendBool(b, %[1]s)", decode: "d.readBool(&%[1]s)"}, nil
	case tString:
		return stringCodec(f.optional), nil
	case tDatetime, tDatetimeUnix:
		if f.optional {
			return unsupported() // the glaze helper does not accept std::optional (does not compile)
		}
		if t.kind == tDatetime {
			return methodCodec("Datetime"), nil
		}
		return methodCodec("DatetimeUnix"), nil
	case tArray:
		if t.size == 1 { // pkg::glaze::single_array: the C++ member is the element itself
			if t.inner.kind != tCustom {
				return unsupported()
			}
			et, err := elemType(t.inner)
			if err != nil {
				return codec{}, err
			}
			if f.optional {
				return codec{goType: "*" + et, encode: "b = appendOptSingle(b, %[1]s)", decode: "decodeOptSingle(d, &%[1]s)"}, nil
			}
			return codec{goType: et, encode: "b = appendSingle(b, &%[1]s)", decode: "decodeSingle(d, &%[1]s)"}, nil
		}
		if t.size > 1 {
			return unsupported()
		}
		et, err := elemType(t.inner)
		if err != nil {
			return codec{}, err
		}
		if f.optional {
			return codec{goType: "*[]" + et, encode: "b = appendSlice(b, *%[1]s)", decode: "decodeOptSlice(d, &%[1]s)", skipNil: true}, nil
		}
		return codec{goType: "[]" + et, encode: "b = appendSlice(b, %[1]s)", decode: "decodeSlice(d, &%[1]s)"}, nil
	case tStringArray:
		if t.size != 0 || f.optional {
			return unsupported()
		}
		var elem string
		switch {
		case t.inner.kind == tI32:
			elem = "I32"
		case t.inner.kind == tU32:
			elem = "U32"
		case t.inner.kind == tString:
			elem = "Str"
		case t.inner.kind == tCustom:
			if e, ok := t.inner.def.(*enumDef); ok && e.isString {
				elem = "Str" // str-enum: std::string
			}
		}
		sep := map[byte]string{',': "Comma", ':': "Colon", '@': "At", '|': "Pipe"}[t.sep]
		name := elem + sep + "List"
		if elem == "" || !reserved[name] {
			return unsupported()
		}
		return methodCodec(name), nil
	case tCustom:
		if t.enc == encStr {
			return unsupported()
		}
		switch d := t.def.(type) {
		case *jsonDef:
			if f.optional {
				return optMethodCodec(d.name), nil
			}
			return methodCodec(d.name), nil
		case *enumDef:
			if d.isString {
				return stringCodec(f.optional), nil
			}
			if f.optional {
				return optMethodCodec(d.name), nil
			}
			return methodCodec(d.name), nil
		}
	}
	return unsupported()
}

func stringCodec(optional bool) codec {
	if optional {
		return codec{goType: "*string", encode: "b = appendString(b, *%[1]s)", decode: "d.readOptString(&%[1]s)", skipNil: true}
	}
	return codec{goType: "string", encode: "b = appendString(b, %[1]s)", decode: "d.readString(&%[1]s)"}
}

// ---------------------------------------------------------------------------

type genField struct {
	f     *field
	name  string
	codec codec
}

type writer struct{ bytes.Buffer }

func (w *writer) p(format string, args ...any) { fmt.Fprintf(&w.Buffer, format, args...) }

// comment writes doc as a Go comment, prefixed with indent.
func (w *writer) comment(indent, doc string) {
	doc = strings.TrimRight(doc, " \t\n")
	for _, line := range strings.Split(doc, "\n") {
		line = strings.TrimRight(line, " \t")
		if line == "" {
			w.p("%s//\n", indent)
			continue
		}
		w.p("%s// %s\n", indent, line)
	}
}

// generate produces one Go file per KDL file containing definitions. In test mode, the files
// are *_gen_test.go (test structures, without registry).
func generate(s *schema, test bool) ([]genFile, error) {
	if err := checkNames(s); err != nil {
		return nil, err
	}
	suffix := "_gen.go"
	if test {
		suffix = "_gen_test.go"
	}
	byFile := map[string][]any{}
	var order []string
	for _, def := range s.defs {
		file := defFile(def)
		if _, ok := byFile[file]; !ok {
			order = append(order, file)
		}
		byFile[file] = append(byFile[file], def)
	}
	var files []genFile
	var errs []string
	for _, file := range order {
		w := &writer{}
		w.p("// Code generated by cmd/genpackets. DO NOT EDIT.\n\n")
		if test {
			w.p("// Test structures generated from %s (see glaze_vectors_test.go).\n", file)
			w.p("// To regenerate: scripts/go.sh run ./cmd/genpackets -test \\\n")
			w.p("//   -in internal/packets/testdata/vectors.kdl -out internal/packets\n\n")
		} else {
			w.p("// Generated from %s: KDL schemas by joppe2001 (bf-private-server,\n", file)
			w.p("// server/packet-generator/assets, MPL-2.0 license).\n")
			w.p("// To regenerate: scripts/go.sh run ./cmd/genpackets\n\n")
		}
		w.p("package packets\n")
		for _, def := range byFile[file] {
			switch d := def.(type) {
			case *enumDef:
				genEnum(w, d)
			case *jsonDef:
				if err := genStruct(w, d); err != nil {
					errs = append(errs, err.Error())
				}
			}
		}
		src, err := format.Source(w.Bytes())
		if err != nil {
			return nil, fmt.Errorf("%s: gofmt: %w", file, err)
		}
		name := strings.ReplaceAll(strings.TrimSuffix(file, ".kdl"), "/", "_") + suffix
		files = append(files, genFile{name: name, content: src})
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("%d field(s) cannot be generated:\n  %s", len(errs), strings.Join(errs, "\n  "))
	}
	// Registry: KDL name -> constructor (tools, tests, bfdiff).
	w := &writer{}
	w.p("// Code generated by cmd/genpackets. DO NOT EDIT.\n\n")
	regName, regFile := "registry", "registry_gen.go"
	if test {
		regName, regFile = "testRegistry", "registry_gen_test.go"
		w.p("// Registry of the test structures.\n\n")
	} else {
		w.p("// Registry of the structures generated from the KDL schemas by joppe2001 (MPL-2.0).\n")
		w.p("// To regenerate: scripts/go.sh run ./cmd/genpackets\n\n")
	}
	w.p("package packets\n\n")
	w.p("// %s maps each KDL structure name to its constructor.\n", regName)
	w.p("var %s = map[string]func() Packet{\n", regName)
	names := make([]string, 0, len(s.jsons))
	for _, j := range s.jsons {
		names = append(names, j.name)
	}
	sort.Strings(names)
	for _, n := range names {
		w.p("\t%s: func() Packet { return new(%s) },\n", strconv.Quote(n), n)
	}
	w.p("}\n")
	src, err := format.Source(w.Bytes())
	if err != nil {
		return nil, fmt.Errorf("registry: gofmt: %w", err)
	}
	files = append(files, genFile{name: regFile, content: src})
	return files, nil
}

func defFile(def any) string {
	switch d := def.(type) {
	case *enumDef:
		return d.file
	case *jsonDef:
		return d.file
	}
	return ""
}

// checkNames checks the Go identifiers: types, constants and fields.
func checkNames(s *schema) error {
	global := map[string]string{}
	add := func(name, where string) error {
		if !isGoIdent(name) || !isExported(name) {
			return fmt.Errorf("%s: %q is not an exported Go identifier", where, name)
		}
		if reserved[name] {
			return fmt.Errorf("%s: %q is reserved by runtime.go", where, name)
		}
		if prev, ok := global[name]; ok {
			return fmt.Errorf("%s: %q already used (%s)", where, name, prev)
		}
		global[name] = where
		return nil
	}
	for _, def := range s.defs {
		switch d := def.(type) {
		case *jsonDef:
			if err := add(d.name, fmt.Sprintf("%s:%d", d.file, d.line)); err != nil {
				return err
			}
		case *enumDef:
			if err := add(d.name, fmt.Sprintf("%s:%d", d.file, d.line)); err != nil {
				return err
			}
			for _, v := range d.variants {
				if err := add(d.name+goVariantName(v.name), fmt.Sprintf("%s:%d (%s.%s)", d.file, d.line, d.name, v.name)); err != nil {
					return err
				}
			}
		}
	}
	for _, j := range s.jsons {
		names := map[string]string{}
		keys := map[string]string{}
		for _, f := range j.fields {
			gn := goFieldName(f.name)
			where := fmt.Sprintf("%s:%d (%s.%s)", j.file, f.line, j.name, f.name)
			if !isGoIdent(gn) || !isExported(gn) {
				return fmt.Errorf("%s: invalid Go field name %q", where, gn)
			}
			if methodNames[gn] {
				return fmt.Errorf("%s: field %q would hide a generated method", where, gn)
			}
			if prev, ok := names[gn]; ok {
				return fmt.Errorf("%s: duplicate Go field %q (%s)", where, gn, prev)
			}
			names[gn] = f.name
			if prev, ok := keys[f.key]; ok {
				return fmt.Errorf("%s: duplicate key %q (%s)", where, f.key, prev)
			}
			keys[f.key] = f.name
		}
	}
	return nil
}

func genEnum(w *writer, e *enumDef) {
	w.p("\n")
	w.comment("", e.name+": "+e.doc)
	w.p("//\n// KDL: %s:%d.\n", e.file, e.line)
	if e.isString {
		w.p("// String enumeration: in C++ a plain std::string (%s::Type).\n", e.name)
		w.p("type %s = string\n\n", e.name)
		w.p("const (\n")
		for _, v := range e.variants {
			w.comment("\t", v.doc)
			w.p("\t%s%s = %s\n", e.name, goVariantName(v.name), strconv.Quote(v.value))
		}
		w.p(")\n")
		return
	}
	w.p("// enum class without glz::meta: written as a bare integer.\n")
	w.p("type %s int32\n\n", e.name)
	w.p("const (\n")
	for _, v := range e.variants {
		w.comment("\t", v.doc)
		w.p("\t%s%s %s = %d\n", e.name, goVariantName(v.name), e.name, v.ival)
	}
	w.p(")\n\n")
	w.p("func (v %s) appendJSON(b []byte) []byte { return I32Int(v).appendJSON(b) }\n", e.name)
	w.p("func (v *%s) decodeJSON(d *decoder) { *v = %s(decodeEnum(d)) }\n", e.name, e.name)
	w.p("func (v %s) MarshalJSON() ([]byte, error) { return v.appendJSON(nil), nil }\n", e.name)
	w.p("func (v *%s) UnmarshalJSON(b []byte) error { return Unmarshal(b, v) }\n", e.name)
}

func genStruct(w *writer, j *jsonDef) error {
	var fields []genField
	var errs []string
	for _, f := range j.fields {
		c, err := fieldCodec(f)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s:%d %s.%s: %v", j.file, f.line, j.name, f.name, err))
			continue
		}
		if o, ok := fieldTypeOverrides[j.name+"."+f.name]; ok {
			c = methodCodec(o)
		}
		fields = append(fields, genField{f: f, name: goFieldName(f.name), codec: c})
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "\n  "))
	}

	w.p("\n")
	w.comment("", j.name+": "+j.doc)
	w.p("//\n// KDL: %s:%d.", j.file, j.line)
	if c := pascalCase(j.name); c != j.name {
		w.p(" C++ name (to_pascal_case): %s.", c)
	}
	w.p("\n")
	w.p("type %s struct {\n", j.name)
	for i, gf := range fields {
		if i > 0 {
			w.p("\n")
		}
		w.comment("\t", gf.f.doc)
		if gf.f.typ.kind == tArray && gf.f.typ.size == 1 {
			w.p("\t//\n\t// KDL %s: on the wire, an array of a single element.\n", gf.f.typeText)
		}
		if c := snakeCase(gf.f.name); c != gf.f.name {
			w.p("\t//\n\t// C++ member: %s.\n", c)
		}
		w.p("\t%s %s `json:%s kdl:%s`\n", gf.name, gf.codec.goType, strconv.Quote(gf.f.key), strconv.Quote(gf.f.name))
	}
	w.p("}\n\n")

	// Write: members in KDL order, empty std::optional omitted (skip_null_members, true by
	// default in glz::opts).
	w.p("func (v *%s) appendJSON(b []byte) []byte {\n", j.name)
	w.p("\tb = append(b, '{')\n")
	const (
		none   = iota // nothing could be written
		maybe         // only omittable members precede
		always        // an always-written member precedes
	)
	// The comma is conditional only if only omittable members precede.
	state := none
	for _, gf := range fields {
		if state == maybe {
			w.p("\tn := len(b)\n")
			break
		}
		if !gf.codec.skipNil {
			break
		}
		state = maybe
	}
	state = none
	for _, gf := range fields {
		expr := "v." + gf.name
		key := strconv.Quote(strconv.Quote(gf.f.key) + ":")
		commaKey := strconv.Quote("," + strconv.Quote(gf.f.key) + ":")
		indent := "\t"
		if gf.codec.skipNil {
			w.p("\tif %s != nil {\n", expr)
			indent = "\t\t"
		}
		switch state {
		case none:
			w.p("%sb = append(b, %s...)\n", indent, key)
		case maybe:
			w.p("%sif len(b) != n {\n%s\tb = append(b, ',')\n%s}\n", indent, indent, indent)
			w.p("%sb = append(b, %s...)\n", indent, key)
		case always:
			w.p("%sb = append(b, %s...)\n", indent, commaKey)
		}
		w.p("%s%s\n", indent, fmt.Sprintf(gf.codec.encode, expr))
		if gf.codec.skipNil {
			w.p("\t}\n")
			if state == none {
				state = maybe
			}
		} else {
			state = always
		}
	}
	w.p("\treturn append(b, '}')\n}\n\n")

	// Read: key compared byte by byte, unknown key skipped (or rejected in strict mode).
	// error_on_missing_keys: the required members (not "nullable" in glaze's sense, so everything
	// except the optionals omitted on write) are recorded in a bit mask and checked when the
	// object closes.
	var masks []uint64
	for i, gf := range fields {
		if !gf.codec.skipNil {
			for len(masks) <= i/64 {
				masks = append(masks, 0)
			}
			masks[i/64] |= 1 << (i % 64)
		}
	}
	w.p("func (v *%s) decodeJSON(d *decoder) {\n", j.name)
	w.p("\tif !d.objectStart() {\n\t\treturn\n\t}\n")
	if len(masks) > 0 {
		w.p("\tvar seen [%d]uint64\n", len(masks))
	}
	w.p("\tfor first := true; ; {\n")
	if len(fields) == 0 {
		w.p("\t\tif _, ok := d.nextKey(&first); !ok {\n\t\t\treturn\n\t\t}\n")
		w.p("\t\td.unknownKey()\n")
	} else {
		w.p("\t\tkey, ok := d.nextKey(&first)\n\t\tif !ok {\n")
		if len(masks) > 0 {
			var conds []string
			for k, m := range masks {
				if m != 0 {
					conds = append(conds, fmt.Sprintf("seen[%d]&%#x != %#x", k, m, m))
				}
			}
			w.p("\t\t\tif d.missingKeys && d.err == nil && (%s) {\n\t\t\t\td.missingKey()\n\t\t\t}\n", strings.Join(conds, " || "))
		}
		w.p("\t\t\treturn\n\t\t}\n")
		w.p("\t\tswitch string(key) {\n")
		for i, gf := range fields {
			w.p("\t\tcase %s:\n\t\t\t%s\n", strconv.Quote(gf.f.key), fmt.Sprintf(gf.codec.decode, "v."+gf.name))
			if !gf.codec.skipNil {
				w.p("\t\t\tseen[%d] |= 1 << %d\n", i/64, i%64)
			}
		}
		w.p("\t\tdefault:\n\t\t\td.unknownKey()\n\t\t}\n")
	}
	w.p("\t\td.endMember()\n\t}\n}\n\n")

	w.p("// MarshalJSON writes like glaze (see Marshal).\n")
	w.p("func (v %s) MarshalJSON() ([]byte, error) { return v.appendJSON(nil), nil }\n\n", j.name)
	w.p("// UnmarshalJSON reads like glaze, unknown keys ignored (see Unmarshal).\n")
	w.p("func (v *%s) UnmarshalJSON(b []byte) error { return Unmarshal(b, v) }\n", j.name)
	return nil
}

// writeFiles replaces the generated files of the directory (*_gen.go, or *_gen_test.go in test
// mode) with the produced files.
func writeFiles(dir string, files []genFile, test bool) error {
	pattern := "*_gen.go"
	if test {
		pattern = "*_gen_test.go"
	}
	old, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, f := range files {
		keep[f.name] = true
	}
	sort.Strings(old)
	for _, p := range old {
		if !keep[filepath.Base(p)] {
			if err := os.Remove(p); err != nil {
				return err
			}
		}
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f.name), f.content, 0o644); err != nil {
			return err
		}
	}
	return nil
}
