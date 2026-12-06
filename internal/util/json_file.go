package util

// Port of utils/JsonFile.hpp (LoadJson) and of the glaze reads around it: a packet, a
// std::vector<T> at the top level, or an auto_cache wrapper ({"<key>": [T…]},
// drogon/ServerCacheMst.hpp). glz::read_file_json takes the default options: an unknown key is
// an error, a missing key leaves the default value, text after the value is ignored.
//
// The elements are read by the glaze decoders of internal/packets (packets.UnmarshalStrict);
// JSONReader only walks the enclosing structure (array, object, std::map) and delimits each
// value.

import (
	"errors"
	"fmt"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"

	"bfserver/internal/packets"
	"bfserver/internal/storage"
)

// PacketPtr constrains *T to be a packet of internal/packets.
type PacketPtr[T any] interface {
	*T
	packets.Packet
}

// JSONError is a read error: Code takes the name of glz::error_code.
type JSONError struct {
	Code   string
	Offset int
}

func (e *JSONError) Error() string {
	return e.Code + " (octet " + strconv.Itoa(e.Offset) + ")"
}

// LoadError is the exception of LoadJson: "Cannot read JSON file "<path>", error: …".
type LoadError struct {
	Path string
	Err  error
}

func (e *LoadError) Error() string {
	return fmt.Sprintf("Cannot read JSON file \"%s\", error:\n%v", e.Path, e.Err)
}

func (e *LoadError) Unwrap() error { return e.Err }

// JoinRoot is the path of LoadJson(root, file): root + "/" + file.
func JoinRoot(root, file string) string { return root + "/" + file }

// readJSONFile reads the file like glz::file_to_buffer (disk or S3 bucket: internal/storage).
func readJSONFile(path string) ([]byte, error) {
	data, err := storage.ReadFile(path)
	if err != nil {
		return nil, &LoadError{Path: path, Err: &JSONError{Code: "file_open_failure"}}
	}
	return data, nil
}

// DecodeJSON reads data into a T: glz::read<glz::opts{}>.
func DecodeJSON[T any, P PacketPtr[T]](data []byte) (T, error) {
	var v T
	err := packets.UnmarshalStrict(data, P(&v))
	return v, err
}

// DecodeJSONSlice reads a std::vector<T> at the top level.
func DecodeJSONSlice[T any, P PacketPtr[T]](data []byte) ([]T, error) {
	var out []T
	r := NewJSONReader(data)
	err := r.Array(func() error {
		var v T
		err := r.Packet(P(&v))
		out = append(out, v)
		return err
	})
	return out, err
}

// DecodeJSONWrapped reads an auto_cache wrapper {"<key>": [T…]}: another key is an error
// (unknown_key), a missing key leaves the list empty.
func DecodeJSONWrapped[T any, P PacketPtr[T]](data []byte, key string) ([]T, error) {
	var out []T
	r := NewJSONReader(data)
	err := r.Object(func(k []byte) error {
		if string(k) != key {
			return r.UnknownKey()
		}
		out = out[:0]
		return r.Array(func() error {
			var v T
			err := r.Packet(P(&v))
			out = append(out, v)
			return err
		})
	})
	return out, err
}

// LoadJSON is LoadJson<T>(path) for a packet.
func LoadJSON[T any, P PacketPtr[T]](path string) (T, error) {
	data, err := readJSONFile(path)
	if err != nil {
		var zero T
		return zero, err
	}
	v, err := DecodeJSON[T, P](data)
	if err != nil {
		return v, &LoadError{Path: path, Err: err}
	}
	return v, nil
}

// LoadJSONSlice is LoadJson<std::vector<T>>(path).
func LoadJSONSlice[T any, P PacketPtr[T]](path string) ([]T, error) {
	data, err := readJSONFile(path)
	if err != nil {
		return nil, err
	}
	v, err := DecodeJSONSlice[T, P](data)
	if err != nil {
		return v, &LoadError{Path: path, Err: err}
	}
	return v, nil
}

// LoadJSONWrapped is LoadJson<XxxCache>(path).data (auto_cache wrapper).
func LoadJSONWrapped[T any, P PacketPtr[T]](path, key string) ([]T, error) {
	data, err := readJSONFile(path)
	if err != nil {
		return nil, err
	}
	v, err := DecodeJSONWrapped[T, P](data, key)
	if err != nil {
		return v, &LoadError{Path: path, Err: err}
	}
	return v, nil
}

// LoadJSONBytes reads the raw file, with the LoadJson error if it is missing; for the glz::meta
// structures written by hand (JSONReader).
func LoadJSONBytes(path string) ([]byte, error) { return readJSONFile(path) }

// ---------------------------------------------------------------------------
// JSONReader

// JSONReader walks a JSON document like the glaze reader: JSON whitespace, objects, arrays. Each
// leaf value is delimited then handed to internal/packets (Packet, Uint32…) or to String.
type JSONReader struct {
	data []byte
	pos  int
}

// NewJSONReader creates a reader positioned at the start of data.
func NewJSONReader(data []byte) *JSONReader { return &JSONReader{data: data} }

// Offset returns the current position.
func (r *JSONReader) Offset() int { return r.pos }

func (r *JSONReader) fail(code string) error { return &JSONError{Code: code, Offset: r.pos} }

// UnknownKey returns the unknown_key error (a key the structure does not know).
func (r *JSONReader) UnknownKey() error { return r.fail("unknown_key") }

func (r *JSONReader) skipWS() {
	for r.pos < len(r.data) {
		switch r.data[r.pos] {
		case ' ', '\t', '\n', '\r':
			r.pos++
		default:
			return
		}
	}
}

// Peek returns the next significant byte (0 at the end of the text).
func (r *JSONReader) Peek() byte {
	r.skipWS()
	if r.pos >= len(r.data) {
		return 0
	}
	return r.data[r.pos]
}

// Null consumes "null" if it follows; true in that case.
func (r *JSONReader) Null() bool {
	if r.Peek() == 'n' && r.pos+4 <= len(r.data) && string(r.data[r.pos:r.pos+4]) == "null" {
		r.pos += 4
		return true
	}
	return false
}

// Object walks an object: member receives the raw key (bytes between quotes, without
// unescaping: this is how glaze compares structure keys) and must consume the value.
func (r *JSONReader) Object(member func(rawKey []byte) error) error {
	if r.Peek() != '{' {
		if r.pos >= len(r.data) {
			return r.fail("unexpected_end")
		}
		return r.fail("expected_brace")
	}
	r.pos++
	if r.Peek() == '}' {
		r.pos++
		return nil
	}
	for {
		if r.Peek() != '"' {
			return r.fail("expected_quote")
		}
		start := r.pos + 1
		end, err := r.stringEnd(start)
		if err != nil {
			return err
		}
		key := r.data[start:end]
		r.pos = end + 1
		if r.Peek() != ':' {
			return r.fail("expected_colon")
		}
		r.pos++
		r.skipWS()
		if err := member(key); err != nil {
			return err
		}
		switch r.Peek() {
		case ',':
			r.pos++
		case '}':
			r.pos++
			return nil
		case 0:
			return r.fail("unexpected_end")
		default:
			return r.fail("expected_comma")
		}
	}
}

// Array walks an array: elem is called for each element and must consume it.
func (r *JSONReader) Array(elem func() error) error {
	if r.Peek() != '[' {
		if r.pos >= len(r.data) {
			return r.fail("unexpected_end")
		}
		return r.fail("expected_bracket")
	}
	r.pos++
	if r.Peek() == ']' {
		r.pos++
		return nil
	}
	for {
		r.skipWS()
		if err := elem(); err != nil {
			return err
		}
		switch r.Peek() {
		case ',':
			r.pos++
		case ']':
			r.pos++
			return nil
		case 0:
			return r.fail("unexpected_end")
		default:
			return r.fail("expected_bracket")
		}
	}
}

// stringEnd returns the position of the closing quote of a string started at start (after the
// opening quote).
func (r *JSONReader) stringEnd(start int) (int, error) {
	for i := start; i < len(r.data); i++ {
		switch r.data[i] {
		case '\\':
			i++
		case '"':
			return i, nil
		}
	}
	r.pos = len(r.data)
	return 0, r.fail("unexpected_end")
}

// Value delimits the next value and consumes it; returns its bytes.
func (r *JSONReader) Value() ([]byte, error) {
	r.skipWS()
	start := r.pos
	if err := r.skipValue(); err != nil {
		return nil, err
	}
	return r.data[start:r.pos], nil
}

// Skip consumes the next value without reading it.
func (r *JSONReader) Skip() error {
	_, err := r.Value()
	return err
}

func (r *JSONReader) skipValue() error {
	if r.pos >= len(r.data) {
		return r.fail("unexpected_end")
	}
	switch c := r.data[r.pos]; c {
	case '"':
		end, err := r.stringEnd(r.pos + 1)
		if err != nil {
			return err
		}
		r.pos = end + 1
	case '{', '[':
		depth := 0
		for r.pos < len(r.data) {
			switch r.data[r.pos] {
			case '"':
				end, err := r.stringEnd(r.pos + 1)
				if err != nil {
					return err
				}
				r.pos = end
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					r.pos++
					return nil
				}
			}
			r.pos++
		}
		return r.fail("unexpected_end")
	default:
		// Number or literal: up to the next separator.
		start := r.pos
		for r.pos < len(r.data) {
			switch r.data[r.pos] {
			case ',', '}', ']', ' ', '\t', '\n', '\r':
				if r.pos == start {
					return r.fail("syntax_error")
				}
				return nil
			}
			r.pos++
		}
	}
	return nil
}

// Packet reads the next value into p (glz::opts{}: unknown key = error).
func (r *JSONReader) Packet(p packets.Packet) error {
	return r.PacketWith(p, packets.Options{ErrorOnUnknownKeys: true})
}

// PacketWith reads the next value into p with the given glaze options.
func (r *JSONReader) PacketWith(p packets.Packet, o packets.Options) error {
	start := r.pos
	raw, err := r.Value()
	if err != nil {
		return err
	}
	if err := packets.UnmarshalWith(raw, p, o); err != nil {
		var pe *packets.Error
		if errors.As(err, &pe) {
			return &JSONError{Code: pe.Code, Offset: start + pe.Offset}
		}
		return err
	}
	return nil
}

// Uint32 reads a bare uint32_t (glz::atoi).
func (r *JSONReader) Uint32() (uint32, error) {
	var v packets.U32Int
	err := r.Packet(&v)
	return uint32(v), err
}

// Int32 reads a bare int32_t.
func (r *JSONReader) Int32() (int32, error) {
	var v packets.I32Int
	err := r.Packet(&v)
	return int32(v), err
}

// String reads a JSON string (standard escapes).
func (r *JSONReader) String() (string, error) {
	if r.Peek() != '"' {
		return "", r.fail("expected_quote")
	}
	start := r.pos + 1
	end, err := r.stringEnd(start)
	if err != nil {
		return "", err
	}
	s, ok := UnescapeJSONString(r.data[start:end])
	if !ok {
		return "", r.fail("invalid_escape")
	}
	r.pos = end + 1
	return s, nil
}

// UnescapeJSONString decodes the content of a JSON string (without the quotes): \" \\ \/ \b \f
// \n \r \t and \uXXXX (surrogate pairs).
func UnescapeJSONString(raw []byte) (string, bool) {
	out := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c != '\\' {
			out = append(out, c)
			continue
		}
		i++
		if i >= len(raw) {
			return "", false
		}
		switch raw[i] {
		case '"', '\\', '/':
			out = append(out, raw[i])
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'u':
			cp, n, ok := hex4(raw[i+1:])
			if !ok {
				return "", false
			}
			i += n
			r := rune(cp)
			if utf16.IsSurrogate(r) {
				if i+2 < len(raw) && raw[i+1] == '\\' && raw[i+2] == 'u' {
					lo, n2, ok := hex4(raw[i+3:])
					if ok {
						if d := utf16.DecodeRune(r, rune(lo)); d != utf8.RuneError {
							r = d
							i += 2 + n2
						}
					}
				}
			}
			out = utf8.AppendRune(out, r)
		default:
			return "", false
		}
	}
	return string(out), true
}

func hex4(b []byte) (uint32, int, bool) {
	if len(b) < 4 {
		return 0, 0, false
	}
	v, err := strconv.ParseUint(string(b[:4]), 16, 32)
	if err != nil {
		return 0, 0, false
	}
	return uint32(v), 4, true
}
