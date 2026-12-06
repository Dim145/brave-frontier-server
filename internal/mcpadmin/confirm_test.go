package mcpadmin

import (
	"testing"
	"time"
)

// MCP-4: a key that floods previews evicts its own oldest tokens, never another key's.
func TestConfirmationsPerKey(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	c := newConfirmations(func() time.Time { return now })
	args := map[string]any{"id": 1}
	mine, _ := c.issue(1, "campaign_launch", args, "")
	minePayload, _ := c.issueWith(1, "overlay_import", args, "", "payload")
	for i := 0; i < 2*maxPending; i++ {
		c.issue(int64(2+i%20), "push_send", args, "")
	}
	// Four other keys flood import previews: together past maxPayloads, each capped.
	for k := int64(2); k < 6; k++ {
		for i := 0; i < 3; i++ {
			c.issueWith(k, "overlay_import", args, "", "payload")
		}
	}
	if len(c.m) > maxPending {
		t.Errorf("pending tokens: %d", len(c.m))
	}
	payloads := 0
	for _, p := range c.m {
		if p.payload != nil {
			payloads++
		}
	}
	if payloads > maxPayloads {
		t.Errorf("pending payloads: %d", payloads)
	}
	if _, err := c.redeem(1, "campaign_launch", args, mine); err != nil {
		t.Errorf("token of key 1 evicted by other keys: %v", err)
	}
	if _, p, err := c.redeemWith(1, "overlay_import", args, minePayload); err != nil || p != "payload" {
		t.Errorf("payload of key 1 evicted by other keys: %v %v", p, err)
	}
	// One key alone: its oldest token goes past maxPendingPerKey.
	now = now.Add(time.Millisecond)
	first, _ := c.issue(99, "push_send", args, "")
	for i := 0; i < maxPendingPerKey; i++ {
		now = now.Add(time.Millisecond)
		c.issue(99, "push_send", args, "")
	}
	if _, err := c.redeem(99, "push_send", args, first); err == nil {
		t.Error("a key holds more than maxPendingPerKey tokens")
	}
}

// MCP-5: a full per-address limiter makes room for a new address; the failure tracking
// keeps its cap.
func TestLimitersFull(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	l := newLimiter(Rate{Count: 10, Per: time.Minute}, clock)
	f := newFailures(clock)
	for i := 0; i < maxTracked+10; i++ {
		ip := "198.51.100." + itoa(int64(i))
		l.allow(ip)
		f.add(ip)
	}
	if ok, _ := l.allow("192.0.2.1"); !ok {
		t.Error("full limiter refuses a new address")
	}
	if len(l.m) > maxTracked || len(f.m) > maxTracked {
		t.Errorf("tracked: limiter %d, failures %d", len(l.m), len(f.m))
	}
}
