package overlay

// The Myers difference algorithm (1986, "An O(ND) Difference Algorithm and Its
// Variations"), written here: the shortest sequence of deletions and insertions that leads
// from a to b, in O((N+M)·D) time and O(D²) memory, bounded by maxD.

type editKind int

const (
	editKeep editKind = iota
	editDel
	editAdd
)

// edit is a line kept (a and b), deleted (a) or added (b).
type edit struct {
	kind editKind
	a, b int
}

// myers returns the operations that lead from a to b, or false if more than maxD differences.
func myers(a, b []string, maxD int) ([]edit, bool) {
	n, m := len(a), len(b)
	// Common prefix and suffix first: the usual case (small modification).
	pre := 0
	for pre < n && pre < m && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < n-pre && suf < m-pre && a[n-1-suf] == b[m-1-suf] {
		suf++
	}
	ca, cb := a[pre:n-suf], b[pre:m-suf]
	core, ok := myersCore(ca, cb, maxD)
	if !ok {
		return nil, false
	}
	out := make([]edit, 0, pre+len(core)+suf)
	for i := 0; i < pre; i++ {
		out = append(out, edit{editKeep, i, i})
	}
	for _, e := range core {
		out = append(out, edit{e.kind, e.a + pre, e.b + pre})
	}
	for i := 0; i < suf; i++ {
		out = append(out, edit{editKeep, n - suf + i, m - suf + i})
	}
	return out, true
}

func myersCore(a, b []string, maxD int) ([]edit, bool) {
	n, m := len(a), len(b)
	if n == 0 && m == 0 {
		return nil, true
	}
	limit := n + m
	if maxD > 0 && maxD < limit {
		limit = maxD
	}
	offset := limit + 1
	v := make([]int, 2*limit+3)
	// trace[d]: v at the start of step d, for k from -d-1 to d+1 only (memory in D²).
	var trace [][]int
	for d := 0; d <= limit; d++ {
		snap := make([]int, 2*d+3)
		copy(snap, v[offset-d-1:offset+d+2])
		trace = append(trace, snap)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1] // down: insertion
			} else {
				x = v[offset+k-1] + 1 // right: deletion
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[offset+k] = x
			if x >= n && y >= m {
				return backtrack(trace, n, m, d), true
			}
		}
	}
	return nil, false
}

// backtrack returns the path found, walked back from (n, m) to (0, 0).
func backtrack(trace [][]int, n, m, dEnd int) []edit {
	var rev []edit
	x, y := n, m
	for d := dEnd; d > 0; d-- {
		v := trace[d]
		at := func(k int) int { return v[k+d+1] }
		k := x - y
		var prevK int
		if k == -d || (k != d && at(k-1) < at(k+1)) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := at(prevK)
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			x--
			y--
			rev = append(rev, edit{editKeep, x, y})
		}
		if x == prevX {
			y--
			rev = append(rev, edit{editAdd, x, y})
		} else {
			x--
			rev = append(rev, edit{editDel, x, y})
		}
	}
	for x > 0 && y > 0 {
		x--
		y--
		rev = append(rev, edit{editKeep, x, y})
	}
	out := make([]edit, len(rev))
	for i := range rev {
		out[i] = rev[len(rev)-1-i]
	}
	return out
}
