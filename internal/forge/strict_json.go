package forge

import (
	"bytes"
	"encoding/json"
	"io"
	"strconv"
	"strings"
)

// strictObject reads a file that is one JSON object whose fields are among keys, each given
// once (arena_bots.json, comeback_gift.json): its fields, raw, or why the file is rejected
// (name is the file's name in the message).
func strictObject(name string, text []byte, maxBytes int, keys []string) (map[string]json.RawMessage, string) {
	if len(text) > maxBytes {
		return nil, name + " is larger than " + strconv.Itoa(maxBytes/1024) + " KiB."
	}
	unread := func(err error) string { return name + " does not read: " + err.Error() + "." }
	known := map[string]bool{}
	for _, k := range keys {
		known[k] = true
	}
	dec := json.NewDecoder(bytes.NewReader(text))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, unread(err)
	}
	if tok != json.Delim('{') {
		return nil, name + " must be a single JSON object."
	}
	fields := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, unread(err)
		}
		key, _ := tok.(string)
		if !known[key] {
			return nil, "unknown field " + strconv.Quote(key) + "; the fields read are " + strings.Join(keys, ", ") + "."
		}
		if _, twice := fields[key]; twice {
			return nil, key + " is given twice."
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, unread(err)
		}
		fields[key] = raw
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return nil, unread(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, name + " must be a single JSON object."
	}
	return fields, ""
}
