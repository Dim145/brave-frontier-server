package forge

// The memory of the tables read by the X9 dry-run validation (batch AT4b, docs/web/workshop.md).
// Validating client_units.json (and client_units_workshop.json, extension X17) reloads eleven
// server tables (43 MB of JSON on the game data) and decrypts as many client tables: more
// than three seconds for the batch of 328 units of the layers, redone at each validation
// (the workshop asks for several in a row: draft, preview, publication). The rows read are
// kept by the SHA-256 digest of the bytes read (text of a server table, encrypted part of a
// client table, and its key): different bytes are reread, the verdict never changes. The
// memory empties two minutes after its last use; startup (LoadClientUnitsAtBoot) does not
// use it.

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"sync"
	"time"
)

// cuMemoIdle: the memory empties after this much time without use.
var cuMemoIdle = 2 * time.Minute

type cuServerParsed struct {
	rows  []cuRow
	names []string
}

// cuMergedText is a merged table; ok false: the merge is rejected or cannot be read (the cache
// then loads the image).
type cuMergedText struct {
	text []byte
	ok   bool
}

// cuPart is a part of a client table, decrypted; its rows are parsed on demand.
type cuPart struct {
	raws []json.RawMessage
	once sync.Once
	rows []cuRow
	err  error // cuParseRows(raws)
}

// parsed returns cuParseRows(raws), once.
func (p *cuPart) parsed() ([]cuRow, error) {
	p.once.Do(func() { p.rows, p.err = cuParseRows(p.raws) })
	return p.rows, p.err
}

var cuMemo struct {
	sync.Mutex
	server map[[32]byte]cuServerParsed
	client map[[32]byte]*cuPart
	// merged: the server tables merged with their override (extension X20,
	// client_places.go), by the digest of the table and of the override.
	merged map[[32]byte]cuMergedText
	idle   *time.Timer
	// hits, misses: the reads served by the memory, and the others (tests).
	hits, misses int
}

// cuMemoKey returns the digest of a read (what names it, then the bytes read).
func cuMemoKey(what string, b []byte) [32]byte {
	h := sha256.New()
	h.Write([]byte(what))
	h.Write([]byte{0})
	h.Write(b)
	var k [32]byte
	h.Sum(k[:0])
	return k
}

// cuMemoTouch: the memory is in use; it will empty cuMemoIdle later. Under the lock.
func cuMemoTouch() {
	if cuMemo.server == nil {
		cuMemo.server, cuMemo.client = map[[32]byte]cuServerParsed{}, map[[32]byte]*cuPart{}
		cuMemo.merged = map[[32]byte]cuMergedText{}
	}
	if cuMemo.idle == nil {
		cuMemo.idle = time.AfterFunc(cuMemoIdle, func() {
			cuMemo.Lock()
			defer cuMemo.Unlock()
			cuMemo.server, cuMemo.client, cuMemo.merged, cuMemo.idle = nil, nil, nil, nil
		})
		return
	}
	cuMemo.idle.Reset(cuMemoIdle)
}

// cuServerRowsOf returns cuServerRows(b, spec), kept in memory when memo is true. The rows
// returned are a copy of the list: the validation replaces and adds rows.
func cuServerRowsOf(b []byte, spec clientTableSpec, memo bool) ([]cuRow, []string, error) {
	if !memo {
		return cuServerRows(b, spec)
	}
	k := cuMemoKey("server\x00"+spec.File+"\x00"+spec.Wrapper, b)
	cuMemo.Lock()
	p, ok := cuMemo.server[k]
	if ok {
		cuMemo.hits++
		cuMemoTouch()
	}
	cuMemo.Unlock()
	if ok {
		return slices.Clone(p.rows), p.names, nil
	}
	rows, names, err := cuServerRows(b, spec)
	if err != nil {
		return nil, nil, err // a rejection is validated again (rare, and its text stays the same)
	}
	cuMemo.Lock()
	cuMemo.misses++
	cuMemoTouch()
	cuMemo.server[k] = cuServerParsed{rows: slices.Clone(rows), names: names}
	cuMemo.Unlock()
	return rows, names, nil
}

// cuClientPartOf returns the encrypted part blob of the client's table decrypted with key,
// kept in memory when memo is true. Returns the error of cuDecryptPart.
func cuClientPartOf(blob []byte, key string, memo bool) (*cuPart, error) {
	if !memo {
		raws, err := cuDecryptPart(blob, key)
		if err != nil {
			return nil, err
		}
		return &cuPart{raws: raws}, nil
	}
	k := cuMemoKey("client\x00"+key, blob)
	cuMemo.Lock()
	p, ok := cuMemo.client[k]
	if ok {
		cuMemo.hits++
		cuMemoTouch()
	}
	cuMemo.Unlock()
	if ok {
		return p, nil
	}
	raws, err := cuDecryptPart(blob, key)
	if err != nil {
		return nil, err
	}
	p = &cuPart{raws: raws}
	cuMemo.Lock()
	cuMemo.misses++
	cuMemoTouch()
	cuMemo.client[k] = p
	cuMemo.Unlock()
	return p, nil
}

// resetClientUnitsMemo empties the memory (tests).
func resetClientUnitsMemo() {
	cuMemo.Lock()
	defer cuMemo.Unlock()
	if cuMemo.idle != nil {
		cuMemo.idle.Stop()
	}
	cuMemo.server, cuMemo.client, cuMemo.merged, cuMemo.idle = nil, nil, nil, nil
	cuMemo.hits, cuMemo.misses = 0, 0
}
