package packets

// Replays testdata/glaze_vectors.golden: each case was run by glaze 6.5.1 with the helpers of
// the C++ server (testdata/glaze_vectors.cpp, regen_vectors.sh). The Go read must succeed or
// fail like glaze, and the resulting value (even partial after an error) must be rewritten
// byte for byte as glaze rewrote it.

import (
	"bufio"
	"encoding/hex"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

// sameError compares the read result: "ok" or the name of glz::error_code.
// The code appears only in the server logs, but it is identical.
func sameError(glaze, ours string) bool { return glaze == ours }

// Cases where glaze reads undefined behavior: single_array reads into an uninitialized
// std::array<T, 1>, whose integers absent from the JSON (or the whole value, for "[]" and
// errors) remain indeterminate in C++; they are zero in Go. Only success or failure is
// compared.
var indeterminate = map[string]bool{
	`TvSingle {"v":[]}`:                                   true,
	`TvSingle {"v":[{}]}`:                                 true,
	`TvSingle {"v":{"x":"5"}}`:                            true,
	`TvSingle {"v":null}`:                                 true,
	`TvSingle {"v":[null]}`:                               true,
	`TvSingle {"v":[{"x":5}]}`:                            true,
	`TvMulti {"o3":"z","a":2,"b":[{}]}`:                   true,
	`TvMulti {"o1":"x","o2":"3","a":1,"o3":"y","b":[{}]}`: true,
}

func TestGlazeVectors(t *testing.T) {
	f, err := os.Open("testdata/glaze_vectors.golden")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	cases := 0
	for line := 1; sc.Scan(); line++ {
		cols := strings.Split(sc.Text(), "\t")
		if len(cols) != 5 {
			t.Fatalf("line %d: %d columns", line, len(cols))
		}
		mode, name, wantErr := cols[0], cols[1], cols[3]
		arg, err1 := hex.DecodeString(cols[2])
		want, err2 := hex.DecodeString(cols[4])
		if err1 != nil || err2 != nil {
			t.Fatalf("line %d: invalid hexadecimal", line)
		}
		cases++
		var got []byte
		gotErr := "ok"
		switch mode {
		case "R", "RX", "S", "O", "C":
			mk, ok := testRegistry[name]
			if !ok {
				t.Fatalf("line %d: unknown type %s", line, name)
			}
			p := mk()
			opts := map[string]Options{
				"S": {ErrorOnUnknownKeys: true},
				"O": {ErrorOnUnknownKeys: true, ErrorOnMissingKeys: true, ValidateTrailingWhitespace: true},
				"C": {ValidateTrailingWhitespace: true},
			}[mode]
			err := UnmarshalWith(arg, p, opts)
			if err != nil {
				gotErr = err.(*Error).Code
			}
			got = Marshal(p)
		case "WF":
			bits, err := strconv.ParseUint(string(arg), 16, 32)
			if err != nil {
				t.Fatalf("line %d: %v", line, err)
			}
			f := math.Float32frombits(uint32(bits))
			if name == "TvF32Int" {
				got = Marshal(&TvF32Int{V: F32Int(f)})
			} else {
				got = Marshal(&TvF32Str{V: F32Str(f)})
			}
		case "WS":
			s, err := hex.DecodeString(string(arg))
			if err != nil {
				t.Fatalf("line %d: %v", line, err)
			}
			got = Marshal(&TvStr{V: string(s)})
		case "WD":
			ms, err := strconv.ParseInt(string(arg), 10, 64)
			if err != nil {
				t.Fatalf("line %d: %v", line, err)
			}
			if name == "TvDatetime" {
				got = Marshal(&TvDatetime{V: Datetime(ms)})
			} else {
				got = Marshal(&TvDatetimeUnix{V: DatetimeUnix(ms)})
			}
		default:
			t.Fatalf("line %d: mode %s", line, mode)
		}
		if indeterminate[name+" "+string(arg)] {
			want = got
		}
		if !sameError(wantErr, gotErr) || string(got) != string(want) {
			t.Errorf("line %d %s %s %q:\n  glaze: %s %q\n  Go:    %s %q", line, mode, name, arg, wantErr, want, gotErr, got)
			continue
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d cases compared with glaze", cases)
}
