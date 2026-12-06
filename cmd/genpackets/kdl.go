package main

// Minimal KDL v2 parser: just what the joppe2001 schemas use.
//
// Supported:
//   - nodes (name, arguments, properties, children block), terminated by an end of line, ";"
//     or "}";
//   - comments "//", "/* ... */" (nestable, allowed between two entries of a node, even
//     right after "=") and "/-" (the next node, entry or block is ignored);
//   - quoted strings (KDL v2 escapes), multiline strings """ with the common indentation
//     removed, raw strings #"..."#, bare identifiers (type=str), numbers, #true, #false,
//     #null;
//   - type annotations "(t)", read and ignored;
//   - line continuation "\".

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type kdlKind int

const (
	kdlString kdlKind = iota
	kdlNumber
	kdlBool
	kdlNull
)

// kdlValue is an argument or property value.
type kdlValue struct {
	kind kdlKind
	str  string // string, or text of the number
	b    bool
}

// kdlNode is a KDL node.
type kdlNode struct {
	name     string
	args     []kdlValue
	props    map[string]kdlValue // the last occurrence wins, as in KDL
	children []*kdlNode
	line     int
}

// child returns the first child named name (like KdlDocument::get).
func (n *kdlNode) child(name string) *kdlNode {
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

// stringArg returns argument i if it is a string.
func (n *kdlNode) stringArg(i int) (string, bool) {
	if i >= len(n.args) || n.args[i].kind != kdlString {
		return "", false
	}
	return n.args[i].str, true
}

type kdlParser struct {
	file string
	src  string
	pos  int
	line int
}

type kdlError struct {
	file string
	line int
	msg  string
}

func (e *kdlError) Error() string { return fmt.Sprintf("%s:%d: %s", e.file, e.line, e.msg) }

func (p *kdlParser) fail(format string, args ...any) {
	panic(&kdlError{p.file, p.line, fmt.Sprintf(format, args...)})
}

// parseKDL parses a complete document.
func parseKDL(file, src string) (nodes []*kdlNode, err error) {
	defer func() {
		if r := recover(); r != nil {
			if e, ok := r.(*kdlError); ok {
				err = e
				return
			}
			panic(r)
		}
	}()
	src = strings.TrimPrefix(src, "\ufeff")
	p := &kdlParser{file: file, src: src, line: 1}
	nodes = p.nodes(false)
	if p.pos < len(p.src) {
		p.fail("unexpected character %q", p.peek())
	}
	return nodes, nil
}

func (p *kdlParser) eof() bool { return p.pos >= len(p.src) }

func (p *kdlParser) peek() rune {
	if p.eof() {
		return -1
	}
	r, _ := utf8.DecodeRuneInString(p.src[p.pos:])
	return r
}

func (p *kdlParser) next() rune {
	r, n := utf8.DecodeRuneInString(p.src[p.pos:])
	p.pos += n
	if r == '\n' {
		p.line++
	}
	return r
}

func (p *kdlParser) hasPrefix(s string) bool { return strings.HasPrefix(p.src[p.pos:], s) }

func isNewline(r rune) bool {
	switch r {
	case '\n', '\r', '\u0085', '\u000B', '\u000C', '\u2028', '\u2029':
		return true
	}
	return false
}

func isSpace(r rune) bool {
	if r == '\ufeff' {
		return true
	}
	return !isNewline(r) && unicode.IsSpace(r)
}

// blockComment consumes a "/* */" comment (nestable).
func (p *kdlParser) blockComment() {
	start := p.line
	p.pos += 2
	depth := 1
	for depth > 0 {
		if p.eof() {
			p.line = start
			p.fail("unclosed /* comment")
		}
		switch {
		case p.hasPrefix("/*"):
			p.pos += 2
			depth++
		case p.hasPrefix("*/"):
			p.pos += 2
			depth--
		default:
			p.next()
		}
	}
}

// lineComment consumes "//" up to the end of line (excluded).
func (p *kdlParser) lineComment() {
	for !p.eof() && !isNewline(p.peek()) {
		p.next()
	}
}

// ws consumes spaces and block comments on the current line.
// Returns true if something was consumed.
func (p *kdlParser) ws() bool {
	start := p.pos
	for !p.eof() {
		r := p.peek()
		switch {
		case isSpace(r):
			p.next()
		case p.hasPrefix("/*"):
			p.blockComment()
		case r == '\\':
			// line continuation: "\" spaces [comment] end of line
			save, saveLine := p.pos, p.line
			p.next()
			for !p.eof() && (isSpace(p.peek()) || p.hasPrefix("/*")) {
				if p.hasPrefix("/*") {
					p.blockComment()
				} else {
					p.next()
				}
			}
			if p.hasPrefix("//") {
				p.lineComment()
			}
			if p.eof() {
				return true
			}
			if !isNewline(p.peek()) {
				p.pos, p.line = save, saveLine
				return p.pos > start
			}
			p.newline()
		default:
			return p.pos > start
		}
	}
	return p.pos > start
}

func (p *kdlParser) newline() {
	if p.hasPrefix("\r\n") {
		p.pos++
	}
	p.next()
}

// lineSpace consumes spaces, line ends and comments between nodes.
func (p *kdlParser) lineSpace() {
	for !p.eof() {
		r := p.peek()
		switch {
		case isNewline(r):
			p.newline()
		case p.hasPrefix("//"):
			p.lineComment()
		case isSpace(r) || p.hasPrefix("/*") || r == '\\':
			if !p.ws() {
				return
			}
		default:
			return
		}
	}
}

// nodes reads a sequence of nodes up to the end of the text or a "}".
func (p *kdlParser) nodes(inBlock bool) []*kdlNode {
	var out []*kdlNode
	for {
		p.lineSpace()
		if p.eof() {
			if inBlock {
				p.fail("unclosed { block")
			}
			return out
		}
		if p.peek() == '}' {
			if !inBlock {
				p.fail("unexpected \"}\"")
			}
			return out
		}
		skip := false
		if p.hasPrefix("/-") {
			p.pos += 2
			p.lineSpace()
			skip = true
		}
		n := p.node()
		if !skip {
			out = append(out, n)
		}
	}
}

// node reads a complete node, terminator included.
func (p *kdlParser) node() *kdlNode {
	n := &kdlNode{line: p.line, props: map[string]kdlValue{}}
	p.typeAnnotation()
	name, ok := p.stringToken()
	if !ok {
		p.fail("node name expected, found %q", p.peek())
	}
	n.name = name
	hasBlock := false
	for {
		spaced := p.ws()
		if p.eof() {
			return n
		}
		r := p.peek()
		switch {
		case isNewline(r):
			p.newline()
			return n
		case r == ';':
			p.next()
			return n
		case r == '}':
			return n
		case p.hasPrefix("//"):
			p.lineComment()
			return n
		case r == '{' && !hasBlock:
			n.children = p.block()
			hasBlock = true
			continue
		}
		if hasBlock && !p.hasPrefix("/-") {
			p.fail("end of node expected after the children block, found %q", r)
		}
		if !spaced {
			p.fail("space expected before %q", r)
		}
		skip := false
		if p.hasPrefix("/-") {
			p.pos += 2
			p.ws()
			skip = true
			if p.peek() == '{' {
				p.block()
				continue
			}
		}
		p.entry(n, skip)
	}
}

// block reads "{ nodes }".
func (p *kdlParser) block() []*kdlNode {
	p.next() // {
	children := p.nodes(true)
	p.next() // }
	if children == nil {
		children = []*kdlNode{}
	}
	return children
}

// entry reads an argument or a "key=value" property.
func (p *kdlParser) entry(n *kdlNode, skip bool) {
	save, saveLine := p.pos, p.line
	if p.peek() != '(' {
		if key, ok := p.stringToken(); ok {
			p.ws()
			if p.peek() == '=' {
				p.next()
				p.ws()
				v := p.value()
				if !skip {
					n.props[key] = v
				}
				return
			}
		}
		p.pos, p.line = save, saveLine
	}
	v := p.value()
	if !skip {
		n.args = append(n.args, v)
	}
}

// typeAnnotation reads and ignores "(type)".
func (p *kdlParser) typeAnnotation() {
	if p.peek() != '(' {
		return
	}
	p.next()
	p.ws()
	if _, ok := p.stringToken(); !ok {
		p.fail("invalid type annotation")
	}
	p.ws()
	if p.peek() != ')' {
		p.fail("\")\" expected")
	}
	p.next()
	p.ws()
}

// value reads a value (string, number, keyword).
func (p *kdlParser) value() kdlValue {
	p.typeAnnotation()
	r := p.peek()
	switch {
	case r == '#' && (p.hasPrefix("#\"") || p.hasPrefix("##")):
		return kdlValue{kind: kdlString, str: p.rawString()}
	case r == '#':
		word := p.bareWord()
		switch word {
		case "#true":
			return kdlValue{kind: kdlBool, b: true}
		case "#false":
			return kdlValue{kind: kdlBool, b: false}
		case "#null":
			return kdlValue{kind: kdlNull}
		case "#inf", "#-inf", "#nan":
			return kdlValue{kind: kdlNumber, str: word[1:]}
		}
		p.fail("unknown keyword %q", word)
	case r == '"':
		return kdlValue{kind: kdlString, str: p.quotedString()}
	case r >= '0' && r <= '9', (r == '-' || r == '+' || r == '.') && p.signedDigit():
		word := p.bareWord()
		return kdlValue{kind: kdlNumber, str: strings.ReplaceAll(word, "_", "")}
	}
	if s, ok := p.identifier(); ok {
		return kdlValue{kind: kdlString, str: s}
	}
	p.fail("value expected, found %q", r)
	return kdlValue{}
}

// signedDigit reports whether the current position (sign or dot) precedes a digit.
func (p *kdlParser) signedDigit() bool {
	i := p.pos + 1
	if i < len(p.src) && p.src[p.pos] != '.' && p.src[i] == '.' {
		i++
	}
	return i < len(p.src) && p.src[i] >= '0' && p.src[i] <= '9'
}

// stringToken reads a string used as a name (identifier, quoted or raw).
func (p *kdlParser) stringToken() (string, bool) {
	switch {
	case p.peek() == '"':
		return p.quotedString(), true
	case p.hasPrefix("#\"") || p.hasPrefix("##"):
		return p.rawString(), true
	}
	return p.identifier()
}

func isIdentChar(r rune) bool {
	if r < 0 || isNewline(r) || isSpace(r) {
		return false
	}
	switch r {
	case '\\', '/', '(', ')', '{', '}', ';', '[', ']', '=', '"', '#':
		return false
	}
	return !unicode.IsControl(r)
}

// bareWord reads a run of identifier characters (and a leading "#").
func (p *kdlParser) bareWord() string {
	start := p.pos
	if p.peek() == '#' {
		p.next()
	}
	for !p.eof() && isIdentChar(p.peek()) {
		p.next()
	}
	return p.src[start:p.pos]
}

// identifier reads a bare identifier; a word starting with a digit is not one.
func (p *kdlParser) identifier() (string, bool) {
	r := p.peek()
	if !isIdentChar(r) || (r >= '0' && r <= '9') {
		return "", false
	}
	if (r == '-' || r == '+' || r == '.') && p.signedDigit() {
		return "", false
	}
	start := p.pos
	for !p.eof() && isIdentChar(p.peek()) {
		p.next()
	}
	return p.src[start:p.pos], true
}

// rawString reads #"..."# (or ##"..."##, and the multiline variant).
func (p *kdlParser) rawString() string {
	hashes := 0
	for p.peek() == '#' {
		p.next()
		hashes++
	}
	if p.peek() != '"' {
		p.fail("invalid raw string")
	}
	multi := p.hasPrefix(`"""`)
	if multi {
		p.pos += 3
	} else {
		p.next()
	}
	closing := strings.Repeat("#", hashes)
	if multi {
		closing = `"""` + closing
	} else {
		closing = `"` + closing
	}
	end := strings.Index(p.src[p.pos:], closing)
	if end < 0 {
		p.fail("unclosed raw string")
	}
	body := p.src[p.pos : p.pos+end]
	for range strings.Count(body, "\n") {
		p.line++
	}
	p.pos += end + len(closing)
	if multi {
		return dedent(body, p)
	}
	return body
}

// quotedString reads "..." or """...""" and interprets the escapes.
func (p *kdlParser) quotedString() string {
	if p.hasPrefix(`"""`) {
		p.pos += 3
		var b strings.Builder
		for {
			if p.eof() {
				p.fail("unclosed multiline string")
			}
			if p.hasPrefix(`"""`) {
				p.pos += 3
				break
			}
			if p.peek() == '\\' {
				p.escape(&b)
				continue
			}
			b.WriteRune(p.next())
		}
		return dedent(b.String(), p)
	}
	p.next() // "
	var b strings.Builder
	for {
		if p.eof() {
			p.fail("unclosed string")
		}
		r := p.peek()
		switch {
		case r == '"':
			p.next()
			return b.String()
		case r == '\\':
			p.escape(&b)
		case isNewline(r):
			p.fail("end of line in a single-line string")
		default:
			b.WriteRune(p.next())
		}
	}
}

// escape interprets a KDL v2 escape (the "\" is at the current position).
func (p *kdlParser) escape(b *strings.Builder) {
	p.next() // \
	r := p.next()
	switch r {
	case 'n':
		b.WriteByte('\n')
	case 'r':
		b.WriteByte('\r')
	case 't':
		b.WriteByte('\t')
	case '\\':
		b.WriteByte('\\')
	case '"':
		b.WriteByte('"')
	case 'b':
		b.WriteByte('\b')
	case 'f':
		b.WriteByte('\f')
	case 's':
		b.WriteByte(' ')
	case 'u':
		if p.peek() != '{' {
			p.fail("invalid \\u escape")
		}
		p.next()
		start := p.pos
		for !p.eof() && p.peek() != '}' {
			p.next()
		}
		code, err := strconv.ParseUint(p.src[start:p.pos], 16, 32)
		if err != nil || code > unicode.MaxRune {
			p.fail("invalid \\u escape")
		}
		p.next() // }
		b.WriteRune(rune(code))
	default:
		if isSpace(r) || isNewline(r) {
			// whitespace escape: all the following whitespace is removed
			for !p.eof() && (isSpace(p.peek()) || isNewline(p.peek())) {
				p.next()
			}
			return
		}
		p.fail("unknown escape \\%c", r)
	}
}

// dedent applies the rules of KDL v2 multiline strings: the first line (empty) and the last
// (spaces before the closing """) are removed, and the prefix of the last line is stripped
// from each line.
func dedent(s string, p *kdlParser) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	if len(lines) < 2 || strings.TrimSpace(lines[0]) != "" {
		p.fail("multiline string: newline expected after \"\"\"")
	}
	prefix := lines[len(lines)-1]
	if strings.TrimSpace(prefix) != "" {
		p.fail("multiline string: the closing \"\"\" must be alone on its line")
	}
	lines = lines[1 : len(lines)-1]
	for i, l := range lines {
		if strings.TrimSpace(l) == "" {
			lines[i] = ""
			continue
		}
		if !strings.HasPrefix(l, prefix) {
			p.fail("multiline string: inconsistent indentation")
		}
		lines[i] = l[len(prefix):]
	}
	return strings.Join(lines, "\n")
}
