package main

// Scenario format (JSON file). See README.md for the full description.
//
//	{
//	  "name": "…", "description": "…", "source": "…",
//	  "login": {"dn": "SM-F946B"},          // overrides of the guest login parameters
//	  "vars": {"unit_1001": "1001"},        // default values of the variables
//	  "normalize": [ rules… ],              // added to the default rules, for the whole scenario
//	  "steps": [
//	    {"kind": "login"},
//	    {"name": "CreateUser", "request": "uV6yH5MX", "seq": "2094712",
//	     "body": {"IKqx1Cn9": [{"iN7buP2h": "{{gumi_user_id}}", "iN7buP1i": "{{token}}"}], …},
//	     "capture": {"user_id": "IKqx1Cn9[0].h7eY3sAK"},
//	     "normalize": [ rules of the step… ],
//	     "note": "…"},
//	    {"kind": "http", "method": "GET", "path": "/dls?…", "decode": "dls"}
//	  ]
//	}
//
// Templates: in the strings of the body (and the path or body of an http step),
// "{{name}}" is replaced by the value of the variable of the side played (text); a string
// that is exactly "{{json:name}}" is replaced by the JSON value itself (number…).
// Variables provided by bfdiff: gumi_user_id and token (last guest login), altvid
// and android_id (device of the run). The others come from the captures.
//
// "wait": "1.1s" on a step waits that long before playing it, on both sides.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"bfserver/internal/protocol"
)

// maxStepWait bounds the wait of a step.
const maxStepWait = time.Minute

// Scenario is a sequence of steps played on both sides.
type Scenario struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Source      string            `json:"source,omitempty"`
	Login       map[string]string `json:"login,omitempty"`
	Vars        map[string]string `json:"vars,omitempty"`
	Normalize   []*Rule           `json:"normalize,omitempty"`
	Steps       []*Step           `json:"steps"`
}

// Step is a step: game request (default), guest login or plain HTTP call.
type Step struct {
	Name      string            `json:"name,omitempty"`
	Kind      string            `json:"kind,omitempty"`    // game (default), login, http
	Request   string            `json:"request,omitempty"` // game: id or class
	Seq       string            `json:"seq,omitempty"`     // game: client counter aV6cLn3v
	Method    string            `json:"method,omitempty"`  // http: GET (default) or POST
	Path      string            `json:"path,omitempty"`    // http; game: /bf/gme/action.php by default
	Decode    string            `json:"decode,omitempty"`  // http: json (default), text, dls, base64json
	Body      json.RawMessage   `json:"body,omitempty"`    // game: groups; http: string
	Capture   map[string]string `json:"capture,omitempty"` // variable -> path in the response
	Normalize []*Rule           `json:"normalize,omitempty"`
	Note      string            `json:"note,omitempty"`
	// Wait is a duration ("1.1s") waited before the step, on both sides. More than a second
	// puts the step's timestamps and those of the steps before it in distinct seconds on both
	// servers, whatever their clocks: lists sorted by a time to the second then come out in
	// the same order on both sides.
	Wait string `json:"wait,omitempty"`

	// prepared at load time
	wait     time.Duration
	id       string // request id (game)
	info     protocol.RequestInfo
	body     *Value    // body template (game)
	bodyText string    // body (http)
	captures []capture // parsed captures
}

type capture struct {
	name string
	path []pseg
	raw  string
}

// Step kinds.
const (
	StepGame  = "game"
	StepLogin = "login"
	StepHTTP  = "http"
)

// Label returns the displayed name of the step.
func (s *Step) Label() string {
	if s.Name != "" {
		return s.Name
	}
	switch s.Kind {
	case StepLogin:
		return "login"
	case StepHTTP:
		p, _, _ := strings.Cut(s.Path, "?")
		return p
	}
	return s.info.Name()
}

// Names returns the names that designate the step in the rules (id, classes…).
func (s *Step) Names() []string {
	switch s.Kind {
	case StepLogin:
		return []string{"login"}
	case StepHTTP:
		p, _, _ := strings.Cut(s.Path, "?")
		return []string{p, "http"}
	}
	names := []string{s.id}
	names = append(names, s.info.Classes...)
	if s.Name != "" {
		names = append(names, s.Name)
	}
	return names
}

// loadScenario reads and prepares a scenario.
func loadScenario(path, keysTSV string) (*Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var sc Scenario
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&sc); err != nil {
		return nil, fmt.Errorf("scenario %s: %w", path, err)
	}
	if err := compileRules(sc.Normalize); err != nil {
		return nil, fmt.Errorf("scenario %s: %w", path, err)
	}
	var classes map[string]string // class -> id, loaded when needed
	for i, st := range sc.Steps {
		where := fmt.Sprintf("scenario %s, step %d", path, i+1)
		if st.Kind == "" {
			st.Kind = StepGame
		}
		switch st.Kind {
		case StepGame:
			id := st.Request
			if _, ok := protocol.Lookup(id); !ok {
				if classes == nil {
					if classes, err = loadClassIndex(keysTSV); err != nil {
						return nil, fmt.Errorf("%s: %q is not a request id, and the class table is unreadable: %w", where, id, err)
					}
				}
				cid, ok := classes[strings.ToLower(strings.TrimSuffix(id, "Request"))]
				if !ok {
					return nil, fmt.Errorf("%s: unknown request %q (id or class)", where, id)
				}
				id = cid
			}
			st.id = id
			st.info, _ = protocol.Lookup(id)
			if st.info.Key == "" || st.info.Key == "?" {
				return nil, fmt.Errorf("%s: request %q without a known AES key", where, st.Request)
			}
			if len(st.Body) == 0 {
				st.body = NewObject()
			} else if st.body, err = ParseJSON(st.Body); err != nil {
				return nil, fmt.Errorf("%s: body: %w", where, err)
			} else if st.body.Kind != KObject {
				return nil, fmt.Errorf("%s: the body must be an object of groups", where)
			}
		case StepLogin:
		case StepHTTP:
			if st.Path == "" {
				return nil, fmt.Errorf("%s: http step without a path", where)
			}
			if len(st.Body) > 0 {
				if err := json.Unmarshal(st.Body, &st.bodyText); err != nil {
					return nil, fmt.Errorf("%s: the body of an http step is a string", where)
				}
			}
			switch st.Decode {
			case "", "json", "text", "dls", "base64json":
			default:
				return nil, fmt.Errorf("%s: unknown decoding %q (json, text, dls, base64json)", where, st.Decode)
			}
		default:
			return nil, fmt.Errorf("%s: unknown step kind %q (game, login, http)", where, st.Kind)
		}
		if st.Wait != "" {
			if st.wait, err = time.ParseDuration(st.Wait); err != nil || st.wait <= 0 || st.wait > maxStepWait {
				return nil, fmt.Errorf("%s: wait %q: a positive duration of at most %s", where, st.Wait, maxStepWait)
			}
		}
		for name, p := range st.Capture {
			pp, err := parsePath(p)
			if err != nil {
				return nil, fmt.Errorf("%s: capture %s: %w", where, name, err)
			}
			st.captures = append(st.captures, capture{name: name, path: pp, raw: p})
		}
		if err := compileRules(st.Normalize); err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
	}
	return &sc, nil
}

// loadClassIndex reads analysis/global_requests.tsv (class, url, request_id, aes_key) to
// find the id of a request designated by its class.
func loadClassIndex(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for i, line := range strings.Split(string(data), "\n") {
		cols := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if i == 0 || len(cols) < 4 || cols[2] == "" {
			continue
		}
		out[strings.ToLower(strings.TrimSuffix(cols[0], "Request"))] = cols[2]
	}
	return out, nil
}

// saveScenario writes a scenario as indented JSON.
func saveScenario(path string, sc *Scenario) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(sc); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

var placeholder = regexp.MustCompile(`\{\{\s*(json:)?([A-Za-z0-9_.:-]+)\s*\}\}`)

// vars resolves the variables of one side: captures and identity, then default values.
type vars struct {
	values   map[string]*Value
	defaults map[string]string
	missing  []string // missing variables replaced by their default value
}

func (v *vars) get(name string) (*Value, error) {
	if val, ok := v.values[name]; ok {
		return val, nil
	}
	if def, ok := v.defaults[name]; ok {
		v.missing = append(v.missing, name)
		return NewString(def), nil
	}
	return nil, fmt.Errorf("unknown variable {{%s}}", name)
}

// expandString replaces the templates of a string.
func (v *vars) expandString(s string) (string, error) {
	if !strings.Contains(s, "{{") {
		return s, nil
	}
	var firstErr error
	out := placeholder.ReplaceAllStringFunc(s, func(m string) string {
		sub := placeholder.FindStringSubmatch(m)
		val, err := v.get(sub[2])
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			return m
		}
		return val.Text()
	})
	return out, firstErr
}

// expand returns a copy of the body template with its templates replaced.
func (v *vars) expand(t *Value) (*Value, error) {
	switch t.Kind {
	case KString:
		if m := placeholder.FindStringSubmatch(t.Str); m != nil && m[1] == "json:" && m[0] == strings.TrimSpace(t.Str) {
			val, err := v.get(m[2])
			if err != nil {
				return nil, err
			}
			return val.Clone(), nil
		}
		s, err := v.expandString(t.Str)
		if err != nil {
			return nil, err
		}
		return NewString(s), nil
	case KArray:
		out := &Value{Kind: KArray, Arr: make([]*Value, len(t.Arr))}
		for i, e := range t.Arr {
			x, err := v.expand(e)
			if err != nil {
				return nil, err
			}
			out.Arr[i] = x
		}
		return out, nil
	case KObject:
		out := &Value{Kind: KObject, Obj: make([]Member, len(t.Obj))}
		for i, m := range t.Obj {
			x, err := v.expand(m.Val)
			if err != nil {
				return nil, err
			}
			out.Obj[i] = Member{Key: m.Key, Val: x}
		}
		return out, nil
	}
	return t.Clone(), nil
}
