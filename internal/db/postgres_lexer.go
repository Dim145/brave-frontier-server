package db

// Lexical analysis of the C++ SQL (SQLite dialect), first step of the translation
// to PostgreSQL. The rules are those of SQLite's tokenize.c: identifiers between
// "", `` or [], strings between '', blobs x'…', parameters ?NNN, :nom, @nom, $nom,
// comments -- and /* */.

import (
	"fmt"
	"strings"
)

type tokKind int

const (
	tkEOF         tokKind = iota
	tkIdent               // bare identifier or keyword
	tkQuotedIdent         // "x", `x`, [x]
	tkString              // 'x'
	tkBlob                // x'00ff'
	tkInteger             // 123, 0x1f
	tkFloat               // 1.5, 1e3, .5
	tkParam               // $1, ?, ?2, :nom, @nom
	tkOp                  // operators and punctuation (except ;)
	tkSemi                // ;
)

// token is a lexeme and its position in the source text.
type token struct {
	kind     tokKind
	text     string // raw text
	val      string // decoded value (string, unquoted identifier, blob bytes)
	pos, end int    // bytes [pos, end) in the request
}

// upper returns the keyword (bare identifier in ASCII uppercase), "" otherwise.
func (t token) upper() string {
	if t.kind != tkIdent {
		return ""
	}
	return strings.ToUpper(t.val)
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}

func isIdentChar(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9') || c == '$'
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHexDigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// lexSQL splits a request into lexemes, whitespace and comments dropped.
func lexSQL(src string) ([]token, error) {
	var toks []token
	i := 0
	n := len(src)
	for i < n {
		c := src[i]
		start := i
		switch {
		case cIsSpace(c):
			i++
			continue
		case c == '-' && i+1 < n && src[i+1] == '-':
			for i < n && src[i] != '\n' {
				i++
			}
			continue
		case c == '/' && i+1 < n && src[i+1] == '*':
			i += 2
			for i < n && !(src[i] == '*' && i+1 < n && src[i+1] == '/') {
				i++
			}
			i += 2
			if i > n {
				i = n
			}
			continue
		case c == ';':
			i++
			toks = append(toks, token{kind: tkSemi, text: ";", pos: start, end: i})
			continue
		case c == '\'':
			val, j, err := lexQuoted(src, i, '\'')
			if err != nil {
				return nil, err
			}
			i = j
			toks = append(toks, token{kind: tkString, text: src[start:i], val: val, pos: start, end: i})
			continue
		case c == '"' || c == '`':
			val, j, err := lexQuoted(src, i, c)
			if err != nil {
				return nil, err
			}
			i = j
			toks = append(toks, token{kind: tkQuotedIdent, text: src[start:i], val: val, pos: start, end: i})
			continue
		case c == '[':
			j := strings.IndexByte(src[i:], ']')
			if j < 0 {
				return nil, fmt.Errorf("unrecognized token: \"%s\"", src[i:])
			}
			i += j + 1
			toks = append(toks, token{kind: tkQuotedIdent, text: src[start:i], val: src[start+1 : i-1], pos: start, end: i})
			continue
		case (c == 'x' || c == 'X') && i+1 < n && src[i+1] == '\'':
			j := i + 2
			for j < n && isHexDigit(src[j]) {
				j++
			}
			if j >= n || src[j] != '\'' || (j-i-2)%2 != 0 {
				return nil, fmt.Errorf("unrecognized token: \"%s\"", src[start:min(j+1, n)])
			}
			hex := src[i+2 : j]
			i = j + 1
			b := make([]byte, len(hex)/2)
			for k := range b {
				b[k] = hexVal(hex[2*k])<<4 | hexVal(hex[2*k+1])
			}
			toks = append(toks, token{kind: tkBlob, text: src[start:i], val: string(b), pos: start, end: i})
			continue
		case isDigit(c) || (c == '.' && i+1 < n && isDigit(src[i+1])):
			kind, j := lexNumber(src, i)
			i = j
			if i < n && isIdentChar(src[i]) {
				for i < n && isIdentChar(src[i]) {
					i++
				}
				return nil, fmt.Errorf("unrecognized token: \"%s\"", src[start:i])
			}
			toks = append(toks, token{kind: kind, text: src[start:i], val: src[start:i], pos: start, end: i})
			continue
		case c == '?':
			i++
			for i < n && isDigit(src[i]) {
				i++
			}
			toks = append(toks, token{kind: tkParam, text: src[start:i], val: src[start:i], pos: start, end: i})
			continue
		case c == '$' || c == ':' || c == '@' || c == '#':
			j := i + 1
			for j < n && isIdentChar(src[j]) {
				j++
			}
			if j == i+1 {
				return nil, fmt.Errorf("unrecognized token: \"%c\"", c)
			}
			i = j
			toks = append(toks, token{kind: tkParam, text: src[start:i], val: src[start:i], pos: start, end: i})
			continue
		case isIdentStart(c):
			for i < n && isIdentChar(src[i]) {
				i++
			}
			toks = append(toks, token{kind: tkIdent, text: src[start:i], val: src[start:i], pos: start, end: i})
			continue
		}
		// Operators.
		op := ""
		two := ""
		if i+1 < n {
			two = src[i : i+2]
		}
		switch two {
		case "||", "<=", ">=", "==", "!=", "<>", "<<", ">>", "->":
			op = two
			if two == "->" && i+2 < n && src[i+2] == '>' {
				op = "->>"
			}
		}
		if op == "" {
			switch c {
			case '(', ')', ',', '.', '+', '-', '*', '/', '%', '<', '>', '=', '&', '|', '~':
				op = string(c)
			default:
				return nil, fmt.Errorf("unrecognized token: \"%c\"", c)
			}
		}
		i += len(op)
		toks = append(toks, token{kind: tkOp, text: op, val: op, pos: start, end: i})
	}
	toks = append(toks, token{kind: tkEOF, pos: n, end: n})
	return toks, nil
}

// lexQuoted reads a string or an identifier between q, a doubled quote standing for
// a quote. Returns the value and the position after the closing quote.
func lexQuoted(src string, i int, q byte) (string, int, error) {
	var b strings.Builder
	j := i + 1
	for {
		if j >= len(src) {
			return "", 0, fmt.Errorf("unrecognized token: \"%s\"", src[i:])
		}
		if src[j] == q {
			if j+1 < len(src) && src[j+1] == q {
				b.WriteByte(q)
				j += 2
				continue
			}
			return b.String(), j + 1, nil
		}
		b.WriteByte(src[j])
		j++
	}
}

// lexNumber reads a numeric literal (integer, hexadecimal or float).
func lexNumber(src string, i int) (tokKind, int) {
	n := len(src)
	if src[i] == '0' && i+2 < n && (src[i+1] == 'x' || src[i+1] == 'X') && isHexDigit(src[i+2]) {
		j := i + 2
		for j < n && isHexDigit(src[j]) {
			j++
		}
		return tkInteger, j
	}
	kind := tkInteger
	j := i
	for j < n && isDigit(src[j]) {
		j++
	}
	if j < n && src[j] == '.' {
		kind = tkFloat
		j++
		for j < n && isDigit(src[j]) {
			j++
		}
	}
	if j < n && (src[j] == 'e' || src[j] == 'E') {
		k := j + 1
		if k < n && (src[k] == '+' || src[k] == '-') {
			k++
		}
		if k < n && isDigit(src[k]) {
			kind = tkFloat
			j = k
			for j < n && isDigit(src[j]) {
				j++
			}
		}
	}
	return kind, j
}

func hexVal(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	default:
		return c - 'A' + 10
	}
}
