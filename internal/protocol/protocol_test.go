package protocol

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"bfserver/internal/crypto"
)

func TestTableLoaded(t *testing.T) {
	info, ok := Lookup("MfZyu1q9") // Initialize
	if !ok || info.Key != "EmcshnQoDr20TZz1" {
		t.Fatalf("Initialize missing or wrong key: %+v", info)
	}
	if Count() < 200 {
		t.Fatalf("table too short: %d", Count())
	}
}

func TestRoundTrip(t *testing.T) {
	info, _ := Lookup("cTZ3W2JG")
	body, _ := json.Marshal(map[string]string{FieldPayload: crypto.EncryptECB(info.Key, []byte(`{"IKqx1Cn9":[{"iN7buP2h":"u1"}]}`))})
	raw, _ := json.Marshal(map[string]any{
		GroupHeader: map[string]string{FieldRequestID: "cTZ3W2JG", FieldClientSeq: "42"},
		GroupBody:   json.RawMessage(body),
	})
	req, err := ParseRequest(raw)
	if err != nil {
		t.Fatal(err)
	}
	var login []map[string]string
	if err := req.Group("IKqx1Cn9", &login); err != nil || login[0]["iN7buP2h"] != "u1" {
		t.Fatalf("group decrypted wrongly: %v %v", login, err)
	}
	out, err := EncodeResponse(req, map[string]any{"x": 1})
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Header map[string]string `json:"F4q6i9xe"`
		Body   map[string]string `json:"a3vSYuq2"`
	}
	_ = json.Unmarshal(out, &env)
	plain, err := crypto.DecryptECB(info.Key, env.Body[FieldPayload])
	if err != nil || string(plain) != `{"x":1}` || env.Header[FieldClientSeq] != "---" {
		t.Fatalf("incorrect response: %s %v %v", plain, err, env.Header)
	}
}

// TestCorpus replays the real requests captured in phase 0 (data/corpus, outside git): each
// encrypted request of the raw stream is not available here, but the requests decrypted by the
// proxy must re-encrypt and read back identically with the generated table.
func TestCorpus(t *testing.T) {
	files, _ := filepath.Glob("../../data/corpus/session-*.jsonl")
	if len(files) == 0 {
		t.Skip("no local corpus (data/corpus)")
	}
	n := 0
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(fh)
		sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
		for sc.Scan() {
			var e struct {
				Kind    string                     `json:"kind"`
				ReqID   string                     `json:"req_id"`
				Request map[string]json.RawMessage `json:"request"`
			}
			if json.Unmarshal(sc.Bytes(), &e) != nil || e.Kind != "game" || e.ReqID == "" {
				continue
			}
			info, ok := Lookup(e.ReqID)
			if !ok {
				t.Errorf("captured ID unknown to the table: %s", e.ReqID)
				continue
			}
			plain := e.Request[GroupBody]
			body, _ := json.Marshal(map[string]string{FieldPayload: crypto.EncryptECB(info.Key, plain)})
			raw, _ := json.Marshal(map[string]any{
				GroupHeader: map[string]string{FieldRequestID: e.ReqID, FieldClientSeq: "1"},
				GroupBody:   json.RawMessage(body),
			})
			req, err := ParseRequest(raw)
			if err != nil {
				t.Errorf("%s: %v", e.ReqID, err)
				continue
			}
			var want map[string]json.RawMessage
			_ = json.Unmarshal(plain, &want)
			if len(req.Groups) != len(want) {
				t.Errorf("%s: %d groups instead of %d", e.ReqID, len(req.Groups), len(want))
			}
			n++
		}
		fh.Close()
	}
	t.Logf("%d corpus requests read back", n)
}
