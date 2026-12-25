package mcpadmin

// Two steps for destructive and bulk operations (deleting a player, starting a campaign,
// writing and rolling back the overlay, restart…): a first call without "confirmation"
// returns a preview and a token; a second call, with the same arguments and that token,
// applies. The token is short-lived (5 minutes), single-use (spent on the first attempt,
// successful or not), bound to the key, the tool and the exact arguments (SHA-256 digest of
// their JSON, confirmation excluded). In memory: a restart, or another instance, forces the
// preview to be redone.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// ConfirmTTL is the lifetime of a confirmation token.
const ConfirmTTL = 5 * time.Minute

// maxPending is the maximum number of pending tokens; maxPendingPerKey, those of one key.
// When full, the expired ones go first, then the oldest of the key that holds the most: one
// key cannot evict another key's previews (MCP-4).
const (
	maxPending       = 1024
	maxPendingPerKey = 64
)

// Token rejections.
var (
	ErrConfirmUnknown = errors.New("unknown or already used confirmation token: redo the preview")
	ErrConfirmExpired = errors.New("expired confirmation token: redo the preview")
	ErrConfirmOther   = errors.New("confirmation token of another operation: redo the preview with these arguments")
)

type pendingOp struct {
	key     int64
	tool    string
	digest  [32]byte
	expires time.Time
	state   string // what the preview saw (fingerprint of a file…), taken up again at application
	// payload: what the preview prepared and the application takes up as is (an import read
	// and its changes, like the admin preview); maxPayloads at most.
	payload any
}

// maxPayloads: the previews that keep what they prepared (imports: up to 4 MiB each, 32
// with client texts); maxPayloadsPerKey, those of one key.
const (
	maxPayloads       = 8
	maxPayloadsPerKey = 2
)

type confirmations struct {
	now func() time.Time
	mu  sync.Mutex
	m   map[string]pendingOp
}

func newConfirmations(now func() time.Time) *confirmations {
	return &confirmations{now: now, m: map[string]pendingOp{}}
}

// digest is the digest of the arguments (without the confirmation), bound to the tool.
func digest(tool string, args any) [32]byte {
	b, _ := json.Marshal(args)
	var m map[string]any
	if json.Unmarshal(b, &m) == nil {
		delete(m, "confirmation")
		b, _ = json.Marshal(m) // sorted keys: canonical form
	}
	return sha256.Sum256(append([]byte(tool+"\x00"), b...))
}

// issue returns a token for (key, tool, arguments); state: what the preview saw.
func (c *confirmations) issue(key int64, tool string, args any, state string) (string, time.Time) {
	return c.issueWith(key, tool, args, state, nil)
}

// issueWith is issue, with what the preview prepared.
func (c *confirmations) issueWith(key int64, tool string, args any, state string, payload any) (string, time.Time) {
	var b [18]byte
	_, _ = rand.Read(b[:])
	token := "bfconf_" + base64.RawURLEncoding.EncodeToString(b[:])
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.makeRoom(now, key, false, maxPendingPerKey, maxPending)
	if payload != nil {
		c.makeRoom(now, key, true, maxPayloadsPerKey, maxPayloads)
	}
	exp := now.Add(ConfirmTTL)
	c.m[token] = pendingOp{key: key, tool: tool, digest: digest(tool, args), expires: exp, state: state, payload: payload}
	return token, exp
}

// redeem checks whether the token is the one for (key, tool, arguments). It is consumed in
// every case. Returns what the preview had seen.
func (c *confirmations) redeem(key int64, tool string, args any, token string) (string, error) {
	c.mu.Lock()
	p, ok := c.m[token]
	delete(c.m, token)
	c.mu.Unlock()
	switch {
	case !ok || p.key != key:
		return "", ErrConfirmUnknown
	case c.now().After(p.expires):
		return "", ErrConfirmExpired
	case p.tool != tool || p.digest != digest(tool, args):
		return "", ErrConfirmOther
	}
	return p.state, nil
}

// Preview is the response of a preview (first step).
type Preview struct {
	Status       string `json:"status"` // "preview"
	Operation    string `json:"operation"`
	Confirmation string `json:"confirmation"`
	Expire       int64  `json:"expires"` // Unix seconds
	Instruction  string `json:"instruction"`
	Preview      any    `json:"preview"`
}

// preview is the first step of the tool t.
func (c *call) preview(args any, what string, data any, state string) (any, error) {
	token, exp := c.h.confirms.issue(c.key.ID, c.tool, args, state)
	c.step = "preview"
	return Preview{Status: "preview", Operation: what, Confirmation: token, Expire: exp.Unix(),
		Instruction: "Nothing has been done. Show this preview to the human; to apply, call " + c.tool +
			" again with exactly the same arguments and \"confirmation\" set to this token (single use, 5 minutes).",
		Preview: data}, nil
}

// confirm is the second step: the token of these arguments, consumed. Returns what the
// preview had seen.
func (c *call) confirm(args any, token string) (string, error) {
	c.step = "apply"
	state, err := c.h.confirms.redeem(c.key.ID, c.tool, args, token)
	if err != nil {
		return "", refusal{err.Error()}
	}
	return state, nil
}

// makeRoom makes room for one more token of key (only those with a payload count when
// payloads): the expired ones go, then the oldest of key while key holds perKey, then, while
// all hold total, the oldest of the key that holds the most (key itself on a tie). c.mu held.
func (c *confirmations) makeRoom(now time.Time, key int64, payloads bool, perKey, total int) {
	for {
		n, count, oldest := 0, map[int64]int{}, map[int64]string{}
		for t, p := range c.m {
			if now.After(p.expires) {
				delete(c.m, t)
				continue
			}
			if payloads && p.payload == nil {
				continue
			}
			n++
			count[p.key]++
			if o, ok := oldest[p.key]; !ok || p.expires.Before(c.m[o].expires) {
				oldest[p.key] = t
			}
		}
		victim := key
		switch {
		case count[key] >= perKey:
		case n >= total:
			for k, v := range count {
				if v > count[victim] {
					victim = k
				}
			}
		default:
			return
		}
		delete(c.m, oldest[victim])
	}
}

// redeemWith is redeem, with what the preview had prepared.
func (c *confirmations) redeemWith(key int64, tool string, args any, token string) (string, any, error) {
	c.mu.Lock()
	p, ok := c.m[token]
	c.mu.Unlock()
	state, err := c.redeem(key, tool, args, token)
	if err != nil || !ok {
		return "", nil, err
	}
	return state, p.payload, nil
}

// previewWith is preview, keeping what the preview prepared for the application.
func (c *call) previewWith(args any, what string, data any, state string, payload any) (any, error) {
	token, exp := c.h.confirms.issueWith(c.key.ID, c.tool, args, state, payload)
	c.step = "preview"
	return Preview{Status: "preview", Operation: what, Confirmation: token, Expire: exp.Unix(),
		Instruction: "Nothing has been done. Show this preview to the human; to apply, call " + c.tool +
			" again with exactly the same arguments and \"confirmation\" set to this token (single use, 5 minutes).",
		Preview: data}, nil
}

// confirmWith is confirm, with what the preview had prepared.
func (c *call) confirmWith(args any, token string) (string, any, error) {
	c.step = "apply"
	state, payload, err := c.h.confirms.redeemWith(c.key.ID, c.tool, args, token)
	if err != nil {
		return "", nil, refusal{err.Error()}
	}
	return state, payload, nil
}
