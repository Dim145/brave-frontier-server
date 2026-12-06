package util

import (
	"math/bits"
	"slices"
)

// Sort sorts s like libstdc++ 14's std::sort(s.begin(), s.end(), less) (bits/stl_algo.h):
// introsort (median-of-three pivot, heapsort fallback at depth 2*lg(n)) then a final insertion
// sort by blocks of 16. The sort is not stable: two elements that less does not separate end up
// in the same order as in C++, which matters as soon as they differ otherwise (an AreaMst row
// with a repeated area_id, a pointer…). std::ranges::sort follows the same algorithm.
func Sort[T any](s []T, less func(a, b T) bool) {
	if len(s) == 0 {
		return
	}
	introsortLoop(s, 0, len(s), 2*(bits.Len(uint(len(s)))-1), less)
	finalInsertionSort(s, 0, len(s), less)
}

// StableSort is std::stable_sort: any stable sort gives the same result.
func StableSort[T any](s []T, less func(a, b T) bool) {
	slices.SortStableFunc(s, func(a, b T) int {
		switch {
		case less(a, b):
			return -1
		case less(b, a):
			return 1
		}
		return 0
	})
}

// sThreshold is _S_threshold.
const sThreshold = 16

func introsortLoop[T any](s []T, first, last, depthLimit int, less func(a, b T) bool) {
	for last-first > sThreshold {
		if depthLimit == 0 {
			partialSortAll(s, first, last, less)
			return
		}
		depthLimit--
		cut := unguardedPartitionPivot(s, first, last, less)
		introsortLoop(s, cut, last, depthLimit, less)
		last = cut
	}
}

func unguardedPartitionPivot[T any](s []T, first, last int, less func(a, b T) bool) int {
	mid := first + (last-first)/2
	moveMedianToFirst(s, first, first+1, mid, last-1, less)
	return unguardedPartition(s, first+1, last, first, less)
}

func moveMedianToFirst[T any](s []T, result, a, b, c int, less func(a, b T) bool) {
	switch {
	case less(s[a], s[b]):
		switch {
		case less(s[b], s[c]):
			s[result], s[b] = s[b], s[result]
		case less(s[a], s[c]):
			s[result], s[c] = s[c], s[result]
		default:
			s[result], s[a] = s[a], s[result]
		}
	case less(s[a], s[c]):
		s[result], s[a] = s[a], s[result]
	case less(s[b], s[c]):
		s[result], s[c] = s[c], s[result]
	default:
		s[result], s[b] = s[b], s[result]
	}
}

func unguardedPartition[T any](s []T, first, last, pivot int, less func(a, b T) bool) int {
	for {
		for less(s[first], s[pivot]) {
			first++
		}
		last--
		for less(s[pivot], s[last]) {
			last--
		}
		if !(first < last) {
			return first
		}
		s[first], s[last] = s[last], s[first]
		first++
	}
}

func finalInsertionSort[T any](s []T, first, last int, less func(a, b T) bool) {
	if last-first > sThreshold {
		insertionSort(s, first, first+sThreshold, less)
		for i := first + sThreshold; i != last; i++ {
			unguardedLinearInsert(s, i, less)
		}
		return
	}
	insertionSort(s, first, last, less)
}

func insertionSort[T any](s []T, first, last int, less func(a, b T) bool) {
	if first == last {
		return
	}
	for i := first + 1; i != last; i++ {
		if less(s[i], s[first]) {
			val := s[i]
			copy(s[first+1:i+1], s[first:i])
			s[first] = val
		} else {
			unguardedLinearInsert(s, i, less)
		}
	}
}

func unguardedLinearInsert[T any](s []T, last int, less func(a, b T) bool) {
	val := s[last]
	next := last - 1
	for less(val, s[next]) {
		s[last] = s[next]
		last = next
		next--
	}
	s[last] = val
}

// partialSortAll is std::__partial_sort(first, last, last): the introsort fallback (make_heap
// then sort_heap).
func partialSortAll[T any](s []T, first, last int, less func(a, b T) bool) {
	makeHeap(s, first, last, less)
	for last-first > 1 {
		last--
		popHeap(s, first, last, last, less)
	}
}

func makeHeap[T any](s []T, first, last int, less func(a, b T) bool) {
	n := last - first
	if n < 2 {
		return
	}
	for parent := (n - 2) / 2; ; parent-- {
		adjustHeap(s, first, parent, n, s[first+parent], less)
		if parent == 0 {
			return
		}
	}
}

func popHeap[T any](s []T, first, last, result int, less func(a, b T) bool) {
	val := s[result]
	s[result] = s[first]
	adjustHeap(s, first, 0, last-first, val, less)
}

func adjustHeap[T any](s []T, first, hole, n int, val T, less func(a, b T) bool) {
	top := hole
	second := hole
	for second < (n-1)/2 {
		second = 2 * (second + 1)
		if less(s[first+second], s[first+second-1]) {
			second--
		}
		s[first+hole] = s[first+second]
		hole = second
	}
	if n&1 == 0 && second == (n-2)/2 {
		second = 2 * (second + 1)
		s[first+hole] = s[first+second-1]
		hole = second - 1
	}
	// __push_heap
	parent := (hole - 1) / 2
	for hole > top && less(s[first+parent], val) {
		s[first+hole] = s[first+parent]
		hole = parent
		parent = (hole - 1) / 2
	}
	s[first+hole] = val
}
