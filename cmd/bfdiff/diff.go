package main

// Comparison of two normalized documents.

import (
	"math"
	"strconv"
	"strings"
)

// Kinds of differences.
const (
	DiffValue  = "value"     // same type, different values
	DiffType   = "type"      // different JSON types (string and number, for example)
	DiffOrder  = "order"     // same keys, different order
	DiffOnlyA  = "absent-B"  // key present only in A
	DiffOnlyB  = "absent-A"  // key present only in B
	DiffLength = "length"    // arrays of different lengths
	DiffDupKey = "duplicate" // key repeated in an object on one side only
)

// Diff is a difference between A and B.
type Diff struct {
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Generic string `json:"generic"`
	A       string `json:"a,omitempty"`
	B       string `json:"b,omitempty"`
}

// maxStoredDiffs bounds the memory per step; the total count stays exact.
const maxStoredDiffs = 20000

type differ struct {
	diffs   []Diff
	total   int
	preview int
}

func (d *differ) add(kind string, path pathBuf, a, b string) {
	d.total++
	if len(d.diffs) < maxStoredDiffs {
		d.diffs = append(d.diffs, Diff{Kind: kind, Path: path.String(), Generic: path.Generic(), A: a, B: b})
	}
}

// compare compares two documents and returns the differences (in the order of document A).
func compare(a, b *Value, preview int) ([]Diff, int) {
	d := &differ{preview: preview}
	var path pathBuf
	d.cmp(a, b, &path)
	return d.diffs, d.total
}

func (d *differ) show(v *Value) string {
	if v == nil {
		return ""
	}
	return v.Preview(d.preview)
}

// showTyped shows the value with its type, for type differences.
func (d *differ) showTyped(v *Value) string {
	return v.Kind.String() + " " + d.show(v)
}

func (d *differ) cmp(a, b *Value, path *pathBuf) {
	if a.Kind != b.Kind {
		d.add(DiffType, *path, d.showTyped(a), d.showTyped(b))
		return
	}
	if a.opaque || b.opaque {
		return
	}
	switch a.Kind {
	case KObject:
		d.cmpObject(a, b, path)
	case KArray:
		n := min(len(a.Arr), len(b.Arr))
		for i := 0; i < n; i++ {
			*path = append(*path, seg{index: i, isIdx: true})
			d.cmp(a.Arr[i], b.Arr[i], path)
			*path = (*path)[:len(*path)-1]
		}
		if len(a.Arr) != len(b.Arr) {
			d.add(DiffLength, *path, lengthText(a, n, d.preview), lengthText(b, n, d.preview))
		}
	default:
		if a.ignored || b.ignored {
			return
		}
		if a.timeTol > 0 && b.timeTol > 0 {
			ta, okA := parseTime(a)
			tb, okB := parseTime(b)
			if okA && okB && math.Abs(ta-tb) <= a.timeTol {
				return
			}
		}
		if a.Str != b.Str || a.Bool != b.Bool {
			d.add(DiffValue, *path, d.show(a), d.show(b))
		}
	}
}

// lengthText describes the length of an array and the first extra element.
func lengthText(v *Value, common, preview int) string {
	s := strconv.Itoa(len(v.Arr)) + " element(s)"
	if len(v.Arr) > common {
		s += ", 1st extra: " + v.Arr[common].Preview(preview)
	}
	return s
}

// cmpObject compares two objects: keys missing on one side, values of the common keys, then
// order of the common keys. Only the first occurrence of a repeated key is compared.
func (d *differ) cmpObject(a, b *Value, path *pathBuf) {
	firstB := make(map[string]int, len(b.Obj))
	countB := make(map[string]int, len(b.Obj))
	for i, m := range b.Obj {
		if countB[m.Key] == 0 {
			firstB[m.Key] = i
		}
		countB[m.Key]++
	}
	countA := make(map[string]int, len(a.Obj))
	var orderA []string
	for _, m := range a.Obj {
		countA[m.Key]++
		if countA[m.Key] > 1 {
			continue
		}
		*path = append(*path, seg{key: m.Key})
		if j, ok := firstB[m.Key]; ok {
			orderA = append(orderA, m.Key)
			d.cmp(m.Val, b.Obj[j].Val, path)
		} else {
			d.add(DiffOnlyA, *path, d.show(m.Val), "")
		}
		*path = (*path)[:len(*path)-1]
	}
	var orderB []string
	for i, m := range b.Obj {
		if firstB[m.Key] != i {
			continue
		}
		if countA[m.Key] > 0 {
			orderB = append(orderB, m.Key)
			continue
		}
		*path = append(*path, seg{key: m.Key})
		d.add(DiffOnlyB, *path, "", d.show(m.Val))
		*path = (*path)[:len(*path)-1]
	}
	for _, m := range a.Obj { // keys repeated on one side only
		if ca, cb := countA[m.Key], countB[m.Key]; ca != cb && ca > 0 && cb > 0 && (ca > 1 || cb > 1) {
			*path = append(*path, seg{key: m.Key})
			d.add(DiffDupKey, *path, strconv.Itoa(ca)+" occurrence(s)", strconv.Itoa(cb)+" occurrence(s)")
			*path = (*path)[:len(*path)-1]
			countB[m.Key] = ca // reported only once
		}
	}
	if !equalStrings(orderA, orderB) {
		d.add(DiffOrder, *path, orderText(orderA, orderB), orderText(orderB, orderA))
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// orderText shows the order of the common keys from the first divergence.
func orderText(keys, other []string) string {
	first := 0
	for first < len(keys) && first < len(other) && keys[first] == other[first] {
		first++
	}
	start := max(0, first-1)
	end := min(len(keys), start+6)
	var b strings.Builder
	if start > 0 {
		b.WriteString("…,")
	}
	b.WriteString(strings.Join(keys[start:end], ","))
	if end < len(keys) {
		b.WriteString(",…")
	}
	b.WriteString(" (key #" + strconv.Itoa(first+1) + ")")
	return b.String()
}
