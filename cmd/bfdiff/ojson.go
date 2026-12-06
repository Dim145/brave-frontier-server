package main

// "Ordered" JSON value: unlike encoding/json into map[string]any, it keeps
// the key order, the exact text of numbers and duplicate keys. This is essential
// for a faithful port: the field order and the string/number difference are part of the
// response.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"unicode/utf8"
)

// Kind is the JSON type of a value.
type Kind uint8

const (
	KNull Kind = iota
	KBool
	KNumber
	KString
	KArray
	KObject
)

// String returns the name of the type, for reports.
func (k Kind) String() string {
	switch k {
	case KNull:
		return "null"
	case KBool:
		return "boolean"
	case KNumber:
		return "number"
	case KString:
		return "string"
	case KArray:
		return "array"
	case KObject:
		return "object"
	}
	return "?"
}

// Member is a key/value pair of an object.
type Member struct {
	Key string
	Val *Value
}

// Value is a JSON value. Str holds the text of a string or the literal of a number.
type Value struct {
	Kind Kind
	Bool bool
	Str  string
	Arr  []*Value
	Obj  []Member

	// Marks set by normalization (never serialized).
	ignored bool    // value not compared: only the type and the structure count
	opaque  bool    // content not compared: only presence and type count
	timeTol float64 // > 0: date compared within this tolerance (seconds)
	alias   *Rule   // id to rename (numbered on the second pass)
}

// ParseJSON reads a complete JSON document.
func ParseJSON(data []byte) (*Value, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := parseValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("JSON: extra data after the value")
	}
	return v, nil
}

func parseValue(dec *json.Decoder) (*Value, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			v := &Value{Kind: KObject, Obj: []Member{}}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := kt.(string)
				if !ok {
					return nil, fmt.Errorf("JSON: key expected, %v found", kt)
				}
				val, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				v.Obj = append(v.Obj, Member{Key: key, Val: val})
			}
			if _, err := dec.Token(); err != nil { // '}'
				return nil, err
			}
			return v, nil
		case '[':
			v := &Value{Kind: KArray, Arr: []*Value{}}
			for dec.More() {
				el, err := parseValue(dec)
				if err != nil {
					return nil, err
				}
				v.Arr = append(v.Arr, el)
			}
			if _, err := dec.Token(); err != nil { // ']'
				return nil, err
			}
			return v, nil
		}
		return nil, fmt.Errorf("JSON: unexpected delimiter %v", t)
	case string:
		return &Value{Kind: KString, Str: t}, nil
	case json.Number:
		return &Value{Kind: KNumber, Str: string(t)}, nil
	case bool:
		return &Value{Kind: KBool, Bool: t}, nil
	case nil:
		return &Value{Kind: KNull}, nil
	}
	return nil, fmt.Errorf("JSON: unexpected token %v", tok)
}

// NewString and NewObject are short constructors.
func NewString(s string) *Value { return &Value{Kind: KString, Str: s} }
func NewNumber(n int64) *Value  { return &Value{Kind: KNumber, Str: strconv.FormatInt(n, 10)} }
func NewObject() *Value         { return &Value{Kind: KObject, Obj: []Member{}} }

// Get returns the value of an object key (first occurrence).
func (v *Value) Get(key string) (*Value, bool) {
	if v == nil || v.Kind != KObject {
		return nil, false
	}
	for _, m := range v.Obj {
		if m.Key == key {
			return m.Val, true
		}
	}
	return nil, false
}

// Set replaces the value of a key (first occurrence) or appends it at the end.
func (v *Value) Set(key string, val *Value) {
	for i := range v.Obj {
		if v.Obj[i].Key == key {
			v.Obj[i].Val = val
			return
		}
	}
	v.Obj = append(v.Obj, Member{Key: key, Val: val})
}

// Clone deep-copies the value (without the normalization marks).
func (v *Value) Clone() *Value {
	if v == nil {
		return nil
	}
	c := &Value{Kind: v.Kind, Bool: v.Bool, Str: v.Str}
	if v.Arr != nil {
		c.Arr = make([]*Value, len(v.Arr))
		for i, e := range v.Arr {
			c.Arr[i] = e.Clone()
		}
	}
	if v.Obj != nil {
		c.Obj = make([]Member, len(v.Obj))
		for i, m := range v.Obj {
			c.Obj[i] = Member{Key: m.Key, Val: m.Val.Clone()}
		}
	}
	return c
}

// Text returns the textual form of a value, to insert it into a string: the text
// of a string, the literal of a number, otherwise the compact JSON.
func (v *Value) Text() string {
	switch v.Kind {
	case KString, KNumber:
		return v.Str
	case KNull:
		return ""
	}
	return string(v.AppendJSON(nil))
}

// AppendJSON writes the value as compact JSON, in the original key order.
func (v *Value) AppendJSON(b []byte) []byte {
	switch v.Kind {
	case KNull:
		return append(b, "null"...)
	case KBool:
		if v.Bool {
			return append(b, "true"...)
		}
		return append(b, "false"...)
	case KNumber:
		return append(b, v.Str...)
	case KString:
		return appendQuoted(b, v.Str)
	case KArray:
		b = append(b, '[')
		for i, e := range v.Arr {
			if i > 0 {
				b = append(b, ',')
			}
			b = e.AppendJSON(b)
		}
		return append(b, ']')
	case KObject:
		b = append(b, '{')
		for i, m := range v.Obj {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendQuoted(b, m.Key)
			b = append(b, ':')
			b = m.Val.AppendJSON(b)
		}
		return append(b, '}')
	}
	return b
}

// MarshalJSON lets a Value be written with encoding/json (order kept).
func (v *Value) MarshalJSON() ([]byte, error) { return v.AppendJSON(nil), nil }

// Indent returns the indented JSON (order kept), for output files.
func (v *Value) Indent() []byte {
	var out bytes.Buffer
	if err := json.Indent(&out, v.AppendJSON(nil), "", "  "); err != nil {
		return v.AppendJSON(nil)
	}
	return out.Bytes()
}

const hexDigits = "0123456789abcdef"

// appendQuoted writes a JSON string without HTML escaping (like the client and glaze).
func appendQuoted(b []byte, s string) []byte {
	b = append(b, '"')
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch {
			case c == '"' || c == '\\':
				b = append(b, '\\', c)
			case c == '\n':
				b = append(b, '\\', 'n')
			case c == '\r':
				b = append(b, '\\', 'r')
			case c == '\t':
				b = append(b, '\\', 't')
			case c < 0x20:
				b = append(b, '\\', 'u', '0', '0', hexDigits[c>>4], hexDigits[c&0xf])
			default:
				b = append(b, c)
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b = append(b, `�`...)
		} else {
			b = append(b, s[i:i+size]...)
		}
		i += size
	}
	return append(b, '"')
}

// Preview returns a short representation of a value for reports: the compact JSON
// truncated, strings in quotes (to see the difference with a number).
func (v *Value) Preview(max int) string {
	if v == nil {
		return "∅"
	}
	s := string(v.AppendJSON(nil))
	if len(s) > max {
		cut := max
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		s = s[:cut] + "…"
	}
	return s
}
