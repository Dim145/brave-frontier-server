// Package protocol handles the envelope of game requests (POST .../action.php).
//
//	request:  {"F4q6i9xe": {"Hhgi79M1": <request id>, "aV6cLn3v": <client counter>},
//	           "a3vSYuq2": {"Kn51uR4Y": Base64(AES-ECB(JSON of the groups))}}
//	response: {"F4q6i9xe": {"Hhgi79M1": <id>, "aV6cLn3v": "---"}, "a3vSYuq2": {"Kn51uR4Y": ...}}
//	error:    {"F4q6i9xe": {...}, "b5PH6mZa": {"3e9aGpus": 1, "iPD12YCr": <command>, "ZC0msu2L": <message>, "zcJeTx18": ""}}
//
// Each request ID has its own AES key (table generated from analysis/global_requests.tsv).
package protocol

//go:generate go run ../../cmd/genkeys -in ../../analysis/global_requests.tsv -out keys_gen.go

import (
	"encoding/json"
	"errors"
	"fmt"

	"bfserver/internal/crypto"
)

// Obfuscated keys of the envelope.
const (
	GroupHeader     = "F4q6i9xe"
	GroupBody       = "a3vSYuq2"
	GroupError      = "b5PH6mZa"
	FieldPayload    = "Kn51uR4Y"
	FieldRequestID  = "Hhgi79M1"
	FieldClientSeq  = "aV6cLn3v"
	serverSeqMarker = "---"
)

// Error commands (enum GmeErrorCommand): what the client does after "OK".
const (
	ErrorRetry    = 2
	ErrorContinue = 3
	ErrorClose    = 4
)

// RequestInfo describes a request id: its AES key and the client classes that use it.
type RequestInfo struct {
	Key     string
	Classes []string
}

// Name returns the readable name (first class, without the "Request" suffix).
func (i RequestInfo) Name() string {
	if len(i.Classes) == 0 {
		return "?"
	}
	n := i.Classes[0]
	if len(n) > 7 && n[len(n)-7:] == "Request" {
		n = n[:len(n)-7]
	}
	return n
}

// Lookup returns the key and the classes of a request id.
func Lookup(id string) (RequestInfo, bool) {
	info, ok := requestTable[id]
	return info, ok
}

// Count returns the number of known ids (diagnostics).
func Count() int { return len(requestTable) }

// Request is a decrypted game request.
type Request struct {
	ID     string
	Seq    string
	Info   RequestInfo
	Groups map[string]json.RawMessage // decrypted groups, obfuscated keys
}

var (
	ErrUnknownRequest = errors.New("protocol: unknown request id")
	ErrMalformed      = errors.New("protocol: invalid envelope")
)

type envelope struct {
	Header map[string]string          `json:"F4q6i9xe"`
	Body   map[string]json.RawMessage `json:"a3vSYuq2,omitempty"`
	Error  json.RawMessage            `json:"b5PH6mZa,omitempty"`
}

// ParseRequest reads the raw envelope, finds the key and decrypts the groups.
func ParseRequest(raw []byte) (*Request, error) {
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil || env.Header == nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	req := &Request{ID: env.Header[FieldRequestID], Seq: env.Header[FieldClientSeq]}
	info, ok := Lookup(req.ID)
	if !ok {
		return req, fmt.Errorf("%w: %q", ErrUnknownRequest, req.ID)
	}
	req.Info = info
	req.Groups = map[string]json.RawMessage{}

	var payload string
	if p, ok := env.Body[FieldPayload]; ok {
		if err := json.Unmarshal(p, &payload); err != nil {
			return req, fmt.Errorf("%w: non-text payload", ErrMalformed)
		}
	}
	if payload == "" {
		return req, nil // some requests have no body
	}
	plain, err := crypto.DecryptECB(info.Key, payload)
	if err != nil {
		return req, fmt.Errorf("protocol: decrypting %s: %w", req.ID, err)
	}
	if err := json.Unmarshal(plain, &req.Groups); err != nil {
		return req, fmt.Errorf("%w: decrypted body is not JSON", ErrMalformed)
	}
	return req, nil
}

// Group decodes a group of the request (e.g. "IKqx1Cn9": login info).
func (r *Request) Group(key string, v any) error {
	raw, ok := r.Groups[key]
	if !ok {
		return fmt.Errorf("protocol: group %s absent from %s", key, r.ID)
	}
	return json.Unmarshal(raw, v)
}

// EncodeResponse encrypts the response groups with the request's key.
func EncodeResponse(req *Request, groups any) ([]byte, error) {
	plain, err := json.Marshal(groups)
	if err != nil {
		return nil, err
	}
	payload, _ := json.Marshal(crypto.EncryptECB(req.Info.Key, plain))
	return json.Marshal(envelope{
		Header: map[string]string{FieldRequestID: req.ID, FieldClientSeq: serverSeqMarker},
		Body:   map[string]json.RawMessage{FieldPayload: payload},
	})
}

// GameError is the error group (GmeError) displayed by the client.
type GameError struct {
	Flag    int    `json:"3e9aGpus"`
	Command int    `json:"iPD12YCr"`
	Message string `json:"ZC0msu2L"`
	URL     string `json:"zcJeTx18"`
}

// EncodeError produces an unencrypted error response (like the original server).
func EncodeError(reqID string, command int, message string) []byte {
	e, _ := json.Marshal(GameError{Flag: 1, Command: command, Message: message})
	out, _ := json.Marshal(envelope{
		Header: map[string]string{FieldRequestID: reqID, FieldClientSeq: serverSeqMarker},
		Error:  e,
	})
	return out
}
