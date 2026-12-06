package main

// Readable (text) report and JSON report.

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// Labels of the kinds of differences, at a fixed width to align the columns.
func kindLabel(k string) string {
	switch k {
	case DiffValue:
		return "value   "
	case DiffType:
		return "type    "
	case DiffOrder:
		return "order   "
	case DiffOnlyA:
		return "absent B"
	case DiffOnlyB:
		return "absent A"
	case DiffLength:
		return "length  "
	case DiffDupKey:
		return "duplicate "
	}
	return k
}

func statusLabel(s string) string {
	switch s {
	case statusOK:
		return "OK"
	case statusDiff:
		return "DIFF"
	}
	return "ERROR"
}

// printStep writes the result of a step.
func printStep(w io.Writer, r *stepResult, o *runOptions) {
	if o.quiet && r.Status == statusOK && len(r.Warnings) == 0 {
		return
	}
	title := r.Name
	if r.Request != "" && r.Request != r.Name {
		title += " (" + r.Request + ")"
	}
	line := fmt.Sprintf("#%03d %-42s %-6s", r.Index, title, statusLabel(r.Status))
	if r.Count > 0 {
		line += fmt.Sprintf(" %d difference(s)", r.Count)
	}
	fmt.Fprintln(w, strings.TrimRight(line, " "))
	for _, e := range r.Errors {
		fmt.Fprintln(w, "      ! "+e)
	}
	if r.GameA != "" || r.GameB != "" {
		if r.GameA != r.GameB {
			fmt.Fprintf(w, "      A: %s\n      B: %s\n", orDefault(r.GameA, "no error"), orDefault(r.GameB, "no error"))
		} else {
			fmt.Fprintf(w, "      A and B: %s\n", r.GameA)
		}
	}
	for _, wn := range r.Warnings {
		fmt.Fprintln(w, "      ~ "+wn)
	}
	if r.Count == 0 {
		return
	}
	if o.verbose {
		for i, d := range r.Diffs {
			if i >= o.maxGroups*20 {
				fmt.Fprintf(w, "      … %d autre(s)\n", r.Count-i)
				break
			}
			fmt.Fprintf(w, "      %s %s: A=%s  B=%s\n", kindLabel(d.Kind), d.Path, orDefault(d.A, "∅"), orDefault(d.B, "∅"))
		}
		return
	}
	groups := groupDiffs(r.Diffs)
	for i, g := range groups {
		if i >= o.maxGroups {
			rest := 0
			for _, h := range groups[i:] {
				rest += h.count
			}
			fmt.Fprintf(w, "      … %d more field(s), %d difference(s) (-v or -json to see all)\n", len(groups)-i, rest)
			break
		}
		d := g.first
		if g.count == 1 {
			fmt.Fprintf(w, "      %s %s: A=%s  B=%s\n", kindLabel(d.Kind), d.Path, orDefault(d.A, "∅"), orDefault(d.B, "∅"))
		} else {
			fmt.Fprintf(w, "      %s %s ×%d, e.g. %s: A=%s  B=%s\n", kindLabel(d.Kind), d.Generic, g.count, d.Path,
				orDefault(d.A, "∅"), orDefault(d.B, "∅"))
		}
	}
	if r.Count > len(r.Diffs) {
		fmt.Fprintf(w, "      (%d differences beyond the limit of %d not kept)\n", r.Count-len(r.Diffs), maxStoredDiffs)
	}
}

type diffGroup struct {
	first Diff
	count int
}

// groupDiffs groups the differences of a step by kind and generic path.
func groupDiffs(diffs []Diff) []diffGroup {
	idx := map[string]int{}
	var out []diffGroup
	for _, d := range diffs {
		k := d.Kind + "\x00" + d.Generic
		if i, ok := idx[k]; ok {
			out[i].count++
			continue
		}
		idx[k] = len(out)
		out = append(out, diffGroup{first: d, count: 1})
	}
	return out
}

// printSummary writes the summary and the fields that differ most often.
func printSummary(w io.Writer, rep *report, o *runOptions) {
	s := rep.Summary
	fmt.Fprintf(w, "\nSummary: %d step(s) in %s: %d identical, %d different, %d in error; %d difference(s).\n",
		s.Steps, rep.Duration, s.OK, s.Diff, s.Error, s.Differences)
	if rep.AccountA != "" || rep.AccountB != "" {
		fmt.Fprintf(w, "Accounts: A %s, B %s.\n", orDefault(rep.AccountA, "?"), orDefault(rep.AccountB, "?"))
	}
	if len(rep.ByPath) == 0 {
		return
	}
	n := min(len(rep.ByPath), max(o.maxGroups, 10))
	fmt.Fprintf(w, "\nDifferent fields (%d), by number of steps affected:\n", len(rep.ByPath))
	for _, p := range rep.ByPath[:n] {
		fmt.Fprintf(w, "  %s %-48s %3d step(s) %5d diff.  [%s]\n", kindLabel(p.Kind), p.Generic, len(p.Steps), p.Count, shorten(p.Names, 60))
	}
	if n < len(rep.ByPath) {
		fmt.Fprintf(w, "  … %d more (see -json)\n", len(rep.ByPath)-n)
	}
}

func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut] + "…"
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
