// Command bfdiff compares two Brave Frontier servers (the C++ oracle and the Go port) on
// the same sequence of game requests, a "scenario".
//
//	bfdiff extract [-o scenario.json] corpus.jsonl…      scenario taken from a captured corpus
//	bfdiff run -a URL -b URL [options] scenario.json     plays the scenario on both sides, compares
//	bfdiff verdict [-complete] report.json…               checks a run against the expected differences
//	bfdiff rules                                         prints the default normalization rules
//
// Each side plays with its own guest account, created for the run (unique device
// ids). The responses are decrypted, normalized (dates, generated ids, random
// draws), then compared field by field: values, types (string or
// number), missing keys, key order, array length.
//
// Exit code of run: 0 identical, 1 differences, 2 errors (network, scenario…).
// Exit code of verdict: 0 no unexpected difference, 1 unexpected differences, 2 errors.
// See cmd/bfdiff/README.md.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var code int
	switch os.Args[1] {
	case "extract":
		code = cmdExtract(os.Args[2:])
	case "run":
		code = cmdRun(os.Args[2:])
	case "verdict":
		code = cmdVerdict(os.Args[2:])
	case "rules":
		_, err := os.Stdout.Write(defaultRulesJSON)
		if err == nil {
			_, err = loadRules("") // checks that the embedded rules are valid
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "bfdiff:", err)
			code = 2
		}
	case "help", "-h", "--help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "bfdiff: unknown command %q\n", os.Args[1])
		usage()
		code = 2
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  bfdiff extract [-o scenario.json] [-game-only] [-skip Request,…] [-ids key=prefix,…] corpus.jsonl…
  bfdiff run -a URL -b URL [-json report.json] [-out dir] [-no-rules] [-rules rules.json]
             [-add rules.json] [-v] [-q] [-seq] [-stagger 2s] [-until N] scenario.json
  bfdiff verdict [-expected bench-expected.json] [-complete] [-window day|night] [-propose] report.json…
  bfdiff rules
`)
}
