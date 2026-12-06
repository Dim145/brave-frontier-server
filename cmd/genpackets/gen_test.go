package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoFieldName(t *testing.T) {
	for in, want := range map[string]string{
		"present_id":   "PresentID",
		"url":          "URL",
		"user_ip":      "UserIP",
		"mst_url_list": "MstURLList",
		"loginInfo":    "LoginInfo",
		"missionId":    "MissionId", // no "_": no split
		"ID":           "ID",
		"_x__y":        "XY",
		"unk_13HeZJ0o": "Unk13HeZJ0o",
	} {
		if got := goFieldName(in); got != want {
			t.Errorf("goFieldName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := goVariantName("first-variant"); got != "FirstVariant" {
		t.Errorf("goVariantName = %q", got)
	}
}

func TestSnakeCase(t *testing.T) {
	// Forms found in packets/all.hpp (stringcase::to_snake_case).
	for in, want := range map[string]string{
		"loginInfo":     "login_info",
		"unk_13HeZJ0o":  "unk_13_he_zj0_o",
		"unk_8vHibp6o":  "unk_8_v_hibp6_o",
		"unk_2IHBUL5i":  "unk_2_ihbul5_i",
		"AIMst":         "ai_mst",
		"PermitPlaceSP": "permit_place_sp",
		"user_id":       "user_id",
	} {
		if got := snakeCase(in); got != want {
			t.Errorf("snakeCase(%q) = %q, want %q", in, got, want)
		}
	}
	if got := pascalCase("AIMst"); got != "AiMst" {
		t.Errorf("pascalCase(AIMst) = %q", got)
	}
}

func TestParseType(t *testing.T) {
	for in, want := range map[string]string{
		"i32::str":                  "i32::str",
		"i32::{int, foo}":           "i32::int",
		"u64::str":                  "u64::str",
		"bool":                      "bool",
		"bool::bool":                "bool",
		"bool::{str, int}":          "bool::int",
		"datetime-unix::str":        "datetime-unix",
		"[Foo]::size(1)":            "[Foo]::size(1)",
		"[Foo]::size(n)":            "[Foo]",
		"[i32::str]::sep(comma)":    "[i32::str]::sep(,)",
		"[str]::{sep(at), size(n)}": "[str]::sep(@)",
		"%{ str => [Foo] }":         "%{ str => [Foo] }",
		"Foo::str":                  "Foo::str",
		" str":                      "str",
	} {
		typ, err := parseType(in)
		if err != nil {
			t.Errorf("parseType(%q): %v", in, err)
			continue
		}
		if got := typ.String(); got != want {
			t.Errorf("parseType(%q) = %s, want %s", in, got, want)
		}
	}
	for _, in := range []string{"i32", "[i32]", "intstr", "str ", "[Foo]::{size(1), size(2)}", "[str]::sep(dot)", "i32::{str,int}"} {
		if _, err := parseType(in); err == nil {
			t.Errorf("parseType(%q) should fail", in)
		}
	}
}

func TestParseKDL(t *testing.T) {
	src := "// comment\n" +
		"json Foo /* block */ {\n" +
		"    doc \"\"\"\n" +
		"    Line 1\n" +
		"\n" +
		"      Line \\\"2\\\"\n" +
		"    \"\"\"\n" +
		"    field bar /*type=X*/ type=/*\"Y\"*/\"str\" { key \"k\"; doc TODO; optional #true; }\n" +
		"    /-field skipped type=str { key \"z\"; doc \".\"; }\n" +
		"    field n type=i32::int { key \"n\"; doc \".\" }\n" +
		"}\n" +
		"int-enum E start=3 { doc \".\"; variant a { doc \".\"; }; variant b { doc \".\"; value 10; }; variant c { doc \".\"; } }\n"
	nodes, err := parseKDL("test.kdl", src)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 2 {
		t.Fatalf("%d nodes", len(nodes))
	}
	j, err := parseJSONDef(nodes[0], "test.kdl")
	if err != nil {
		t.Fatal(err)
	}
	if j.doc != "Line 1\n\n  Line \"2\"" {
		t.Errorf("doc = %q", j.doc)
	}
	if len(j.fields) != 2 || j.fields[0].typeText != "str" || !j.fields[0].optional || j.fields[0].doc != "TODO" ||
		j.fields[1].typeText != "i32::int" {
		t.Errorf("unexpected fields: %+v", j.fields)
	}
	e, err := parseEnumDef(nodes[1], "test.kdl")
	if err != nil {
		t.Fatal(err)
	}
	var vals []int64
	for _, v := range e.variants {
		vals = append(vals, v.ival)
	}
	if len(vals) != 3 || vals[0] != 3 || vals[1] != 10 || vals[2] != 11 {
		t.Errorf("values = %v, want [3 10 11]", vals)
	}
}

func repoRoot() string { return filepath.Join("..", "..") }

func upstreamEntries(t *testing.T) []string {
	var entries []string
	for _, e := range strings.Split(defaultEntries, ",") {
		p := filepath.Join(repoRoot(), e)
		if _, err := os.Stat(p); err != nil {
			t.Skip("KDL schemas missing (upstream/, see scripts/sources.env)")
		}
		entries = append(entries, p)
	}
	return entries
}

// TestGeneratedUpToDate checks that internal/packets matches the generator and the pinned
// schemas.
func TestGeneratedUpToDate(t *testing.T) {
	s, err := loadSchema(upstreamEntries(t))
	if err != nil {
		t.Fatal(err)
	}
	files, err := generate(s, false)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(repoRoot(), "internal", "packets")
	onDisk, _ := filepath.Glob(filepath.Join(dir, "*_gen.go"))
	if len(onDisk) != len(files) {
		t.Errorf("%d files generated, %d on disk", len(files), len(onDisk))
	}
	for _, f := range files {
		cur, err := os.ReadFile(filepath.Join(dir, f.name))
		if err != nil || !bytes.Equal(cur, f.content) {
			t.Errorf("%s is not up to date: scripts/go.sh run ./cmd/genpackets", f.name)
		}
	}
	ts, err := loadSchema([]string{filepath.Join(dir, "testdata", "vectors.kdl")})
	if err != nil {
		t.Fatal(err)
	}
	tfiles, err := generate(ts, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range tfiles {
		cur, err := os.ReadFile(filepath.Join(dir, f.name))
		if err != nil || !bytes.Equal(cur, f.content) {
			t.Errorf("%s is not up to date (-test mode)", f.name)
		}
	}
}

// TestCppHeaders compares the schema with the headers generated by the Rust packet-generator.
func TestCppHeaders(t *testing.T) {
	entries := upstreamEntries(t)
	headers := []string{
		filepath.Join(repoRoot(), "upstream/bf-private-server/server/gimuserver/packets/all.hpp"),
		filepath.Join(repoRoot(), "upstream/bf-private-server/server/gimuserver/archive/archive.hpp"),
	}
	for _, h := range headers {
		if _, err := os.Stat(h); err != nil {
			t.Skip("C++ headers missing (generated by the oracle build)")
		}
	}
	s, err := loadSchema(entries)
	if err != nil {
		t.Fatal(err)
	}
	problems, renamed, err := checkCpp(s, headers)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
	t.Logf("%d structures compared; differing C++ names: %v", len(s.jsons), renamed)
}
