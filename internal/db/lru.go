package db

// Bounded cache, indexed by the text of a query: the prepared statements of SQLite
// (sqlite3_connection.go) and the translations for PostgreSQL (postgres_translate.go).
//
// Review 127, findings 4-01 and 4-02: drogon keeps each text without bound. Yet the game
// code writes into the text lists of ids received from the client (UnitSell, UnitMix…) and
// amounts (BumpArchiveCounters): each new text stayed kept until shutdown, more than
// a megabyte per forged list. Here, beyond the bound, the least recently served entry
// leaves first; the texts of the code, served again and again, stay.

import "container/list"

// lruCache holds at most maxEntries entries and maxBytes bytes of key text.
type lruCache[V any] struct {
	maxEntries int
	maxBytes   int
	bytes      int
	items      map[string]*list.Element
	order      list.List // from the most recent to the oldest
	evict      func(V)   // frees a value that leaves the cache (may be nil)
}

type lruEntry[V any] struct {
	key string
	val V
}

func newLRU[V any](maxEntries, maxBytes int, evict func(V)) *lruCache[V] {
	return &lruCache[V]{maxEntries: maxEntries, maxBytes: maxBytes, items: map[string]*list.Element{}, evict: evict}
}

// get returns the value kept under key, moved back to the front.
func (c *lruCache[V]) get(key string) (V, bool) {
	if e, ok := c.items[key]; ok {
		c.order.MoveToFront(e)
		return e.Value.(*lruEntry[V]).val, true
	}
	var zero V
	return zero, false
}

// put keeps val under key (absent from the cache), then frees the oldest ones beyond
// the bounds. A key longer than maxBytes is not kept: put returns false, and
// the caller stays responsible for val.
func (c *lruCache[V]) put(key string, val V) bool {
	if len(key) > c.maxBytes {
		return false
	}
	c.items[key] = c.order.PushFront(&lruEntry[V]{key: key, val: val})
	c.bytes += len(key)
	for c.order.Len() > c.maxEntries || c.bytes > c.maxBytes {
		c.remove(c.order.Back())
	}
	return true
}

// clear frees all the entries.
func (c *lruCache[V]) clear() {
	for c.order.Len() > 0 {
		c.remove(c.order.Back())
	}
}

func (c *lruCache[V]) remove(e *list.Element) {
	ent := e.Value.(*lruEntry[V])
	c.order.Remove(e)
	delete(c.items, ent.key)
	c.bytes -= len(ent.key)
	if c.evict != nil {
		c.evict(ent.val)
	}
}

// len returns the number of entries kept.
func (c *lruCache[V]) len() int { return c.order.Len() }
