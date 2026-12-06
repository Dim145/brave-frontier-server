package util

import (
	"cmp"
	"iter"
	"slices"
)

// SortedSet is std::set<K>: unique elements, iterated in ascending order. The zero value is an
// empty set ready to use. Meant for sets built at startup and then read: insertion costs O(n).
type SortedSet[K cmp.Ordered] struct {
	v []K
}

// NewSortedSet creates a set from values (duplicates ignored).
func NewSortedSet[K cmp.Ordered](values ...K) SortedSet[K] {
	var s SortedSet[K]
	for _, v := range values {
		s.Insert(v)
	}
	return s
}

// Insert adds k; false if it was already there (set::insert(k).second).
func (s *SortedSet[K]) Insert(k K) bool {
	i, found := slices.BinarySearch(s.v, k)
	if found {
		return false
	}
	s.v = slices.Insert(s.v, i, k)
	return true
}

// Erase removes k; true if it was there (set::erase(k) == 1).
func (s *SortedSet[K]) Erase(k K) bool {
	i, found := slices.BinarySearch(s.v, k)
	if !found {
		return false
	}
	s.v = slices.Delete(s.v, i, i+1)
	return true
}

// Contains is set::contains.
func (s *SortedSet[K]) Contains(k K) bool {
	_, found := slices.BinarySearch(s.v, k)
	return found
}

// Len is set::size.
func (s *SortedSet[K]) Len() int { return len(s.v) }

// Empty is set::empty.
func (s *SortedSet[K]) Empty() bool { return len(s.v) == 0 }

// Values returns the elements in order. The slice is the set's own: do not modify it.
func (s *SortedSet[K]) Values() []K { return s.v }

// All iterates over the elements in order.
func (s *SortedSet[K]) All() iter.Seq[K] { return slices.Values(s.v) }

// Clear empties the set.
func (s *SortedSet[K]) Clear() { s.v = nil }

// SortedMap is std::map<K, V>: lookup by key, iteration in ascending key order. The zero value
// is an empty map ready to use.
type SortedMap[K cmp.Ordered, V any] struct {
	keys []K
	m    map[K]V
}

// Get is find: the value and true if the key exists.
func (m *SortedMap[K, V]) Get(k K) (V, bool) {
	v, ok := m.m[k]
	return v, ok
}

// At is map::at: panics with *Exception std::out_of_range if the key is missing.
func (m *SortedMap[K, V]) At(k K) V {
	v, ok := m.m[k]
	if !ok {
		Throw(OutOfRange, "map::at")
	}
	return v
}

// Contains is map::contains.
func (m *SortedMap[K, V]) Contains(k K) bool {
	_, ok := m.m[k]
	return ok
}

// Set is insert_or_assign (and operator[] = v).
func (m *SortedMap[K, V]) Set(k K, v V) {
	if m.m == nil {
		m.m = make(map[K]V)
	}
	if _, ok := m.m[k]; !ok {
		i, _ := slices.BinarySearch(m.keys, k)
		m.keys = slices.Insert(m.keys, i, k)
	}
	m.m[k] = v
}

// Emplace is emplace / try_emplace: inserts only if the key is missing; true if the insertion
// took place.
func (m *SortedMap[K, V]) Emplace(k K, v V) bool {
	if _, ok := m.m[k]; ok {
		return false
	}
	m.Set(k, v)
	return true
}

// Erase removes the key; true if it existed.
func (m *SortedMap[K, V]) Erase(k K) bool {
	if _, ok := m.m[k]; !ok {
		return false
	}
	delete(m.m, k)
	i, _ := slices.BinarySearch(m.keys, k)
	m.keys = slices.Delete(m.keys, i, i+1)
	return true
}

// Len is map::size.
func (m *SortedMap[K, V]) Len() int { return len(m.keys) }

// Empty is map::empty.
func (m *SortedMap[K, V]) Empty() bool { return len(m.keys) == 0 }

// Keys returns the keys in order (shared slice: do not modify it).
func (m *SortedMap[K, V]) Keys() []K { return m.keys }

// All iterates over (key, value) in key order.
func (m *SortedMap[K, V]) All() iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		for _, k := range m.keys {
			if !yield(k, m.m[k]) {
				return
			}
		}
	}
}

// Clear empties the map.
func (m *SortedMap[K, V]) Clear() {
	m.keys = nil
	m.m = nil
}
