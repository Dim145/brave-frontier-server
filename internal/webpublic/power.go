package webpublic

// Unit power rating (BF_WEB_POWER_FILE, docs/web/public-site.md): an optional JSON file,
// provided by the operator, that gives each unit a rating (out of 100) and a tier (S, A, B…),
// computed outside the server. A unit page shows them; the source the configuration names
// (BF_WEB_POWER_SOURCE, link BF_WEB_POWER_SOURCE_URL) is cited below. The server embeds no
// rating.
//
// The file is read once, when the site is created, through internal/storage (disk or bucket):
// only the rating and tier of each unit stay in memory. Without the variable or without the
// file, nothing is shown and no page changes; an unreadable or malformed file shows nothing
// either and leaves a warning in the log.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"

	"bfserver/internal/storage"
)

// maxPowerFile is the size beyond which the file is rejected (a rating for each of the game's
// roughly 2,600 units fits in under 300 KiB).
const maxPowerFile = 8 << 20

// powerRating is the rating of a unit (0 to 100) and its tier (index in powerTable.tiers).
type powerRating struct {
	score uint8
	tier  uint8
}

// powerTable holds the ratings of the file, by unit. nil: none.
type powerTable struct {
	tiers []string
	units map[int32]powerRating
}

// rating returns the rating and tier of unit id; ok false without a file or for a missing unit.
func (p *powerTable) rating(id int32) (score int, tier string, ok bool) {
	if p == nil {
		return 0, "", false
	}
	r, ok := p.units[id]
	if !ok {
		return 0, "", false
	}
	return int(r.score), p.tiers[r.tier], true
}

// rate returns the rating and tier (index in tiers, 0 the best) of unit id, for the filters
// and the sort of the list (catalog.Rating).
func (p *powerTable) rate(id int32) (score, tier int, ok bool) {
	if p == nil {
		return 0, 0, false
	}
	r, ok := p.units[id]
	return int(r.score), int(r.tier), ok
}

// index returns the index of tier name in tiers; -1 if it is not there.
func (p *powerTable) index(name string) int {
	for i, t := range p.tiers {
		if t == name {
			return i
		}
	}
	return -1
}

// loadPower returns the file name read once. nil without a name, without a file, or for an
// unreadable or malformed file (a warning in the log).
func loadPower(name string, log *slog.Logger) *powerTable {
	if name == "" {
		return nil
	}
	data, err := readPower(name)
	if errors.Is(err, fs.ErrNotExist) {
		log.Info("public site: no power rating, file missing", "file", name)
		return nil
	}
	var p *powerTable
	if err == nil {
		p, err = parsePower(data)
	}
	if err != nil {
		log.Warn("public site: power rating unreadable or malformed, nothing is displayed", "file", name, "error", err)
		return nil
	}
	log.Info("public site: power rating", "file", name, "units", len(p.units))
	return p
}

// readPower returns the content of the file, maxPowerFile bytes at most.
func readPower(name string) ([]byte, error) {
	f, err := storage.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPowerFile+1))
	if err == nil && len(data) > maxPowerFile {
		err = fmt.Errorf("more than %d bytes", maxPowerFile)
	}
	return data, err
}

// parsePower is the strict reading of the file. schema 1; named tiers (tiers: [["S", 80],
// …]); for each unit (key: its id), an array whose first two fields are the rating, an integer
// from 0 to 100, and a tier of the list. The rest of an entry (the rating breakdown) is not
// read; a single faulty entry rejects the whole file.
func parsePower(data []byte) (*powerTable, error) {
	var doc struct {
		Schema *int                         `json:"schema"`
		Tiers  [][]json.RawMessage          `json:"tiers"`
		Units  map[string][]json.RawMessage `json:"units"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Schema == nil || *doc.Schema != 1 {
		return nil, errors.New("schema 1 expected")
	}
	if len(doc.Tiers) == 0 || len(doc.Tiers) > 16 {
		return nil, fmt.Errorf("tiers: 1 to 16 ranks expected, %d received", len(doc.Tiers))
	}
	if doc.Units == nil {
		return nil, errors.New("units absent")
	}
	p := &powerTable{units: make(map[int32]powerRating, len(doc.Units))}
	index := map[string]uint8{}
	for i, t := range doc.Tiers {
		var name string
		if len(t) == 0 || json.Unmarshal(t[0], &name) != nil || !validTier(name) {
			return nil, fmt.Errorf("tiers: rank %d malformed", i+1)
		}
		if _, dup := index[name]; dup {
			return nil, fmt.Errorf("tiers: duplicate rank %q", name)
		}
		index[name] = uint8(len(p.tiers))
		p.tiers = append(p.tiers, name)
	}
	for key, fields := range doc.Units {
		id, ok := parseID(key)
		if !ok {
			return nil, fmt.Errorf("units: unit id %q", key)
		}
		var score int
		if len(fields) < 2 || isNull(fields[0]) || json.Unmarshal(fields[0], &score) != nil || score < 0 || score > 100 {
			return nil, fmt.Errorf("unit %s: integer rating from 0 to 100 expected as first field", key)
		}
		var tier string // null or anything other than a string: "", which is not a tier
		_ = json.Unmarshal(fields[1], &tier)
		n, known := index[tier]
		if !known {
			return nil, fmt.Errorf("unit %s: rank from the tiers list expected as second field", key)
		}
		p.units[id] = powerRating{score: uint8(score), tier: n}
	}
	return p, nil
}

// validTier reports whether s is a tier name, shown as is: 1 to 3 characters, capital letters,
// "+" or "-" ("S", "A+"). null or "": no.
func validTier(s string) bool {
	if s == "" || len(s) > 3 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'A' || c > 'Z') && c != '+' && c != '-' {
			return false
		}
	}
	return true
}

// isNull reports the JSON value null, which Unmarshal accepts without error for an integer
// (left at 0).
func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }
