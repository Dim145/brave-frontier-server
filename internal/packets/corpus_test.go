package packets_test

// Round trip on the real corpus: each response of the C++ oracle (data/corpus, ignored by
// git) is read into the response type of its handler then rewritten; the output must be
// identical to the original (same keys, same order, same values).
//
// The corpus (scripts/capture_addon.py) was rewritten by Python (json.dumps): the original
// bytes are no longer there, hence a structural comparison (key order included, numbers
// compared by value). The byte-by-byte comparison with the raw responses is done in
// flows_test.go (data/corpus/flows.mitm).

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"bfserver/internal/packets"
)

// responseTypes maps request id (Hhgi79M1) -> response type written by the C++ handler
// (gme/handlers/GmeControllerHandlers.cpp for the id, then the handler's glz::write_json).
// "": the handler responds with the literal "{}".
var responseTypes = map[string]string{
	"MfZyu1q9": "InitializeResp",              // Initialize.cpp
	"NiYWKdzs": "HomeInfoResp",                // HomeInfo.cpp
	"YPBU7MD8": "GetAchievementInfoResp",      // Achievement.cpp
	"ynB7X5P9": "UpdateInfoLightResp",         // UpdateInfoLight.cpp
	"f49als4D": "EventTokenInfoResp",          // EventTokenInfo.cpp
	"49zxdfl3": "ExchangeResp",                // Exchange.cpp (EventExchangeInfo)
	"nJ3A7qFp": "BadgeInfoResp",               // BadgeInfo.cpp
	"983D5Dii": "UserEnteredFeatureResp",      // UserEnteredFeature.cpp
	"jE6Sp0q4": "MissionStartResp",            // Mission.cpp
	"cTZ3W2JG": "UserInfoResp",                // UserInfo.cpp
	"Uo86DcRh": "GachaListResp",               // Gacha.cpp
	"2o4axPIC": "FriendGetResp",               // FriendGet.cpp
	"nhjvB52R": "PresentListResp",             // Present.cpp
	"bV5xa0ZW": "PresentReceiptResp",          // Present.cpp
	"Zw3WIoWu": "ChallengeArenaResetInfoResp", // ChallengeArenaResetInfo.cpp
	"F7JvPk5H": "GachaActionResp",             // Gacha.cpp
	"9TvyNR5H": "MissionEndResp",              // Mission.cpp
	"uYF93Mhc": "ControlCenterEnterResp",      // ControlCenterEnter.cpp
	"gLRIn74v": "GetGiftInfoResp",             // FixGiftInfo.cpp (or "{}")
	"d36DaiJl": "TutorialSkipResp",            // Tutorial.cpp
	"WUNi08YL": "FriendApplyResp",             // FriendApply.cpp (or "{}")
	"Mw08CIg2": "UnitMixResp",                 // UnitMix.cpp
	"4aClzokO": "DailyLoginResp",              // RewardsMenu.cpp
	"29slks49": "",                            // UserGemShardInfo.cpp
	"ruoB7bD8": "",                            // ItemEdit.cpp
	"m2Ve9PkJ": "",                            // DeckEdit.cpp
	"uV6yH5MX": "",                            // Tutorial.cpp (CreateUser)
	"rCB7ZI8x": "",                            // DungeonEventUpdate.cpp (UpdateEventInfo)
	"TA4MnZX8": "",                            // Tutorial.cpp (NgwordCheck)
	"T1nCVvx4": "",                            // Tutorial.cpp (TutorialUpdate)
	"BjAt1D6b": "",                            // DungeonEventUpdate.cpp
	"29s22s49": "",                            // VideoAdSlotsClaimBonus.cpp
}

func corpusFiles(t *testing.T) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("..", "..", "data", "corpus", "session-*.jsonl"))
	if len(files) == 0 {
		t.Skip("corpus missing (data/corpus/session-*.jsonl, ignored by git)")
	}
	return files
}

type corpusRecord struct {
	Seq      int                        `json:"seq"`
	Kind     string                     `json:"kind"`
	ReqID    string                     `json:"req_id"`
	ReqClass string                     `json:"req_class"`
	Request  map[string]json.RawMessage `json:"request"`
	Response map[string]json.RawMessage `json:"response"`
}

// eachGameRecord calls fn for each decrypted game exchange of the corpus.
func eachGameRecord(t *testing.T, fn func(file string, r *corpusRecord)) {
	for _, file := range corpusFiles(t) {
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 1<<20), 1<<30)
		for sc.Scan() {
			line := sc.Bytes()
			if !bytes.Contains(line, []byte(`"kind": "game"`)) {
				continue
			}
			var r corpusRecord
			if err := json.Unmarshal(line, &r); err != nil {
				t.Fatalf("%s : %v", filepath.Base(file), err)
			}
			fn(filepath.Base(file), &r)
		}
		f.Close()
		if err := sc.Err(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCorpusRoundTrip(t *testing.T) {
	type stat struct{ records, ok int }
	stats := map[string]*stat{}
	var failures []string
	eachGameRecord(t, func(file string, r *corpusRecord) {
		body, ok := r.Response["a3vSYuq2"]
		if !ok || r.ReqID == "" {
			return // error, or entry point outside the envelope (Daily_login.php)
		}
		typeName, known := responseTypes[r.ReqID]
		if !known {
			failures = append(failures, fmt.Sprintf("%s seq %d: id %s (%s) without a known response type", file, r.Seq, r.ReqID, r.ReqClass))
			return
		}
		label := typeName
		if label == "" {
			label = `"{}"`
		}
		st := stats[label]
		if st == nil {
			st = &stat{}
			stats[label] = st
		}
		st.records++
		if typeName == "" {
			if string(body) != "{}" {
				failures = append(failures, fmt.Sprintf("%s seq %d (%s): body %s, expected {}", file, r.Seq, r.ReqClass, truncate(string(body), 80)))
				return
			}
			st.ok++
			return
		}
		p, ok := packets.New(typeName)
		if !ok {
			t.Fatalf("type %s missing from the registry", typeName)
		}
		if err := packets.Unmarshal(body, p); err != nil {
			failures = append(failures, fmt.Sprintf("%s seq %d (%s): read: %v", file, r.Seq, typeName, err))
			return
		}
		out, err := encodeLikeHandler(typeName, p, body)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s seq %d (%s) : %v", file, r.Seq, typeName, err))
			return
		}
		if diff := jsonDiff(body, out); diff != "" {
			failures = append(failures, fmt.Sprintf("%s seq %d (%s) : %s", file, r.Seq, typeName, diff))
			return
		}
		st.ok++
	})
	names := make([]string, 0, len(stats))
	total, okCount := 0, 0
	for n, st := range stats {
		names = append(names, n)
		total += st.records
		okCount += st.ok
	}
	sort.Strings(names)
	for _, n := range names {
		t.Logf("%-30s %3d/%3d", n, stats[n].ok, stats[n].records)
	}
	t.Logf("corpus: %d/%d identical responses, %d types", okCount, total, len(stats))
	for _, f := range failures {
		t.Error(f)
	}
}

// encodeLikeHandler writes p then replays the text patches that some C++ handlers make
// after glz::write_json (the body is then no longer a single KDL type).
func encodeLikeHandler(typeName string, p packets.Packet, orig []byte) ([]byte, error) {
	switch typeName {
	case "UserInfoResp", "MissionEndResp":
		// gme::injectPermitPlace (PermitPlace.cpp): the three PermitPlace lists of the
		// KDL type are empty stubs; the snapshot, written by hand, replaces
		// `"yXNM8kL3":[]` and the SP/ML stubs are removed.
		for _, key := range []string{"yXNM8kL3", "Y73tHKS8", "Y73mHKS8"} {
			clearField(p, key)
		}
		out := packets.Marshal(p)
		for _, ph := range []string{`,"Y73tHKS8":[]`, `,"Y73mHKS8":[]`} {
			if i := bytes.Index(out, []byte(ph)); i >= 0 {
				out = append(out[:i:i], out[i+len(ph):]...)
			}
		}
		root, err := parseOrdered(orig)
		if err != nil {
			return nil, err
		}
		var permit []byte
		for i, key := range []string{"yXNM8kL3", "Y73tHKS8", "Y73mHKS8"} {
			v := root.member(key)
			if v == nil {
				return nil, fmt.Errorf("PermitPlace snapshot without %s", key)
			}
			if i > 0 {
				permit = append(permit, ',')
			}
			permit = append(permit, fmt.Sprintf("%q:", key)...)
			permit = v.appendCompact(permit)
		}
		ph := []byte(`"yXNM8kL3":[]`)
		i := bytes.Index(out, ph)
		if i < 0 {
			return nil, fmt.Errorf("yXNM8kL3 placeholder missing from the output")
		}
		return append(append(append([]byte{}, out[:i]...), permit...), out[i+len(ph):]...), nil
	case "ChallengeArenaResetInfoResp":
		// ChallengeArenaResetInfo.cpp: buffer[:-1] + "," + hub[1:], hub being a
		// ColosseumHubResp (gme::colosseum::hubBody) written by glz::write_json.
		out := packets.Marshal(p)
		hub, _ := packets.New("ColosseumHubResp")
		if err := packets.Unmarshal(orig, hub); err != nil {
			return nil, err
		}
		h := packets.Marshal(hub)
		if len(out) > 2 && len(h) > 2 {
			out = append(append(out[:len(out)-1:len(out)-1], ','), h[1:]...)
		}
		return out, nil
	}
	return packets.Marshal(p), nil
}

// clearField zeroes the field whose JSON key is key.
func clearField(p packets.Packet, key string) {
	v := reflect.ValueOf(p).Elem()
	for i := 0; i < v.NumField(); i++ {
		if strings.Split(v.Type().Field(i).Tag.Get("json"), ",")[0] == key {
			v.Field(i).Set(reflect.Zero(v.Field(i).Type()))
		}
	}
}

func (n *jnode) member(key string) *jnode {
	for i, k := range n.keys {
		if k == key {
			return n.vals[i]
		}
	}
	return nil
}

// appendCompact rewrites the node as compact JSON (strings escaped like glaze).
func (n *jnode) appendCompact(b []byte) []byte {
	switch n.kind {
	case '{':
		b = append(b, '{')
		for i, k := range n.keys {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendJSONString(b, k)
			b = append(b, ':')
			b = n.vals[i].appendCompact(b)
		}
		return append(b, '}')
	case '[':
		b = append(b, '[')
		for i, v := range n.vals {
			if i > 0 {
				b = append(b, ',')
			}
			b = v.appendCompact(b)
		}
		return append(b, ']')
	case 's':
		return appendJSONString(b, n.text)
	case '0':
		return append(b, "null"...)
	}
	return append(b, n.text...)
}

// appendJSONString escapes like glaze for strings without exotic control characters
// (only ", \ and \b \f \n \r \t are escaped).
func appendJSONString(b []byte, s string) []byte {
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"', '\\':
			b = append(b, '\\', c)
		case '\b':
			b = append(b, `\b`...)
		case '\f':
			b = append(b, `\f`...)
		case '\n':
			b = append(b, `\n`...)
		case '\r':
			b = append(b, `\r`...)
		case '\t':
			b = append(b, `\t`...)
		default:
			b = append(b, c)
		}
	}
	return append(b, '"')
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// ---------------------------------------------------------------------------
// Structural comparison with key order.

type jnode struct {
	kind byte // '{', '[', 's', 'n', 'b', '0' (null)
	text string
	keys []string
	vals []*jnode
}

func parseOrdered(data []byte) (*jnode, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	return parseNode(dec)
}

func parseNode(dec *json.Decoder) (*jnode, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch v := tok.(type) {
	case json.Delim:
		n := &jnode{kind: byte(v)}
		for dec.More() {
			if v == '{' {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				n.keys = append(n.keys, kt.(string))
			}
			child, err := parseNode(dec)
			if err != nil {
				return nil, err
			}
			n.vals = append(n.vals, child)
		}
		if _, err := dec.Token(); err != nil {
			return nil, err
		}
		return n, nil
	case string:
		return &jnode{kind: 's', text: v}, nil
	case json.Number:
		return &jnode{kind: 'n', text: string(v)}, nil
	case bool:
		return &jnode{kind: 'b', text: fmt.Sprint(v)}, nil
	case nil:
		return &jnode{kind: '0'}, nil
	}
	return nil, fmt.Errorf("jeton inattendu %v", tok)
}

// jsonDiff returns "" if want and got are identical (key order included), otherwise
// the first difference.
func jsonDiff(want, got []byte) string {
	w, err := parseOrdered(want)
	if err != nil {
		return "unreadable original: " + err.Error()
	}
	g, err := parseOrdered(got)
	if err != nil {
		return "unreadable output: " + err.Error() + " : " + truncate(string(got), 200)
	}
	return nodeDiff("$", w, g)
}

func sameNumber(a, b string) bool {
	if a == b {
		return true
	}
	x, _, err1 := big.ParseFloat(a, 10, 200, big.ToNearestEven)
	y, _, err2 := big.ParseFloat(b, 10, 200, big.ToNearestEven)
	return err1 == nil && err2 == nil && x.Cmp(y) == 0
}

func nodeDiff(path string, w, g *jnode) string {
	if w.kind != g.kind {
		return fmt.Sprintf("%s: expected %s, got %s", path, describe(w), describe(g))
	}
	switch w.kind {
	case '{':
		for i := 0; i < len(w.keys) || i < len(g.keys); i++ {
			switch {
			case i >= len(g.keys):
				return fmt.Sprintf("%s: key %q missing from the output", path, w.keys[i])
			case i >= len(w.keys):
				return fmt.Sprintf("%s: extra key %q in the output", path, g.keys[i])
			case w.keys[i] != g.keys[i]:
				return fmt.Sprintf("%s: key no. %d %q expected, %q got (order %v / %v)", path, i, w.keys[i], g.keys[i], w.keys, g.keys)
			}
			if d := nodeDiff(path+"."+w.keys[i], w.vals[i], g.vals[i]); d != "" {
				return d
			}
		}
	case '[':
		if len(w.vals) != len(g.vals) {
			return fmt.Sprintf("%s: %d elements expected, %d got", path, len(w.vals), len(g.vals))
		}
		for i := range w.vals {
			if d := nodeDiff(fmt.Sprintf("%s[%d]", path, i), w.vals[i], g.vals[i]); d != "" {
				return d
			}
		}
	case 'n':
		if !sameNumber(w.text, g.text) {
			return fmt.Sprintf("%s: number %s expected, %s got", path, w.text, g.text)
		}
	default:
		if w.text != g.text {
			return fmt.Sprintf("%s: %s expected, %s got", path, describe(w), describe(g))
		}
	}
	return ""
}

func describe(n *jnode) string {
	switch n.kind {
	case '{':
		return "objet"
	case '[':
		return "tableau"
	case 's':
		return fmt.Sprintf("string %q", truncate(n.text, 60))
	case 'n':
		return "number " + n.text
	case 'b':
		return n.text
	}
	return "null"
}

// requestTypes maps request id -> type read by the C++ handler
// (glz::read<glz::opts{.error_on_unknown_keys = false}>(req, json)).
var requestTypes = map[string]string{
	"MfZyu1q9": "InitializeReq",
	"NiYWKdzs": "HomeInfoReq",
	"YPBU7MD8": "GetAchievementInfoReq",
	"ynB7X5P9": "UpdateInfoLightReq",
	"f49als4D": "EventTokenInfoReq",
	"49zxdfl3": "EventExchangeReq",
	"nJ3A7qFp": "BadgeInfoReq",
	"983D5Dii": "UserEnteredFeatureReq",
	"jE6Sp0q4": "MissionStartReq",
	"cTZ3W2JG": "UserInfoReq",
	"Uo86DcRh": "GachaListReq",
	"2o4axPIC": "FriendGetReq",
	"ruoB7bD8": "ItemEditReq",
	"nhjvB52R": "PresentListReq",
	"m2Ve9PkJ": "DeckEditReq",
	"bV5xa0ZW": "PresentReceiptReq",
	"Zw3WIoWu": "ArenaPlainReq",
	"F7JvPk5H": "GachaActionReq",
	"9TvyNR5H": "MissionEndReq",
	"uV6yH5MX": "CreateUserReq",
	"gLRIn74v": "FixGiftInfoReq",
	"WUNi08YL": "FriendApplyReq",
	"T1nCVvx4": "TutorialUpdateReq",
	"Mw08CIg2": "UnitMixReq",
	"BjAt1D6b": "DungeonEventUpdateReq",
	"4aClzokO": "DailyLoginReq",
}

// TestCorpusRequests reads each client request into the handler's type: the read must
// succeed, and each value read back must be the one the client sent (keys that the type
// ignores, or that the client does not send, are excluded).
func TestCorpusRequests(t *testing.T) {
	checked, absent := 0, map[string]int{}
	eachGameRecord(t, func(file string, r *corpusRecord) {
		typeName, ok := requestTypes[r.ReqID]
		body, hasBody := r.Request["a3vSYuq2"]
		if !ok || !hasBody {
			return
		}
		p, _ := packets.New(typeName)
		if err := packets.Unmarshal(body, p); err != nil {
			t.Errorf("%s seq %d (%s): read: %v", file, r.Seq, typeName, err)
			return
		}
		orig, err := parseOrdered(body)
		if err != nil {
			t.Fatal(err)
		}
		out, err := parseOrdered(packets.Marshal(p))
		if err != nil {
			t.Fatal(err)
		}
		if d := subsetDiff("$", out, orig, typeName, absent); d != "" {
			t.Errorf("%s seq %d (%s) : %s", file, r.Seq, typeName, d)
			return
		}
		checked++
	})
	t.Logf("%d requests read back", checked)
	for k, n := range absent {
		t.Logf("key not sent by the client (default value): %s ×%d", k, n)
	}
}

// subsetDiff checks that each member of got exists in want with the same value (want
// may have others, in any order).
func subsetDiff(path string, got, want *jnode, typeName string, absent map[string]int) string {
	if got.kind != want.kind {
		return fmt.Sprintf("%s: %s read back, %s sent", path, describe(got), describe(want))
	}
	switch got.kind {
	case '{':
		for i, k := range got.keys {
			w := want.member(k)
			if w == nil {
				absent[typeName+" "+path+"."+k]++
				continue
			}
			if d := subsetDiff(path+"."+k, got.vals[i], w, typeName, absent); d != "" {
				return d
			}
		}
	case '[':
		if len(got.vals) != len(want.vals) {
			return fmt.Sprintf("%s: %d elements read back, %d sent", path, len(got.vals), len(want.vals))
		}
		for i := range got.vals {
			if d := subsetDiff(fmt.Sprintf("%s[%d]", path, i), got.vals[i], want.vals[i], typeName, absent); d != "" {
				return d
			}
		}
	case 'n':
		if !sameNumber(got.text, want.text) {
			return fmt.Sprintf("%s: %s read back, %s sent", path, got.text, want.text)
		}
	default:
		if got.text != want.text {
			return fmt.Sprintf("%s: %s read back, %s sent", path, describe(got), describe(want))
		}
	}
	return ""
}
