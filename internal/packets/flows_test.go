package packets_test

// Byte-by-byte comparison with the raw responses of the C++ oracle, read back from the
// mitmproxy flow (data/corpus/flows.mitm, ignored by git): decrypted body (AES-128-ECB, key
// of the request) and GmeAction envelope. This test checks what the structural comparison of
// corpus_test.go cannot see: number formatting, string escaping, absence of spaces.

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/packets"
)

// tnet is a tnetstring value (format of mitmproxy flow files).
type tnet struct {
	kind byte // ',' bytes, ';' text, '#' integer, '^' float, '!' boolean, '~' null, ']' list, '}' dictionary
	data []byte
	list []*tnet
}

func readTnet(r *bufio.Reader) (*tnet, error) {
	head, err := r.ReadString(':')
	if err != nil {
		return nil, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(head[:len(head)-1]))
	if err != nil {
		return nil, fmt.Errorf("tnetstring: length %q", head)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	kind, err := r.ReadByte()
	if err != nil {
		return nil, err
	}
	t := &tnet{kind: kind, data: payload}
	if kind == ']' || kind == '}' {
		sub := bufio.NewReader(bytes.NewReader(payload))
		for {
			v, err := readTnet(sub)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return nil, err
			}
			t.list = append(t.list, v)
		}
	}
	return t, nil
}

// get returns the value of a dictionary.
func (t *tnet) get(key string) *tnet {
	if t == nil || t.kind != '}' {
		return nil
	}
	for i := 0; i+1 < len(t.list); i += 2 {
		if string(t.list[i].data) == key {
			return t.list[i+1]
		}
	}
	return nil
}

// header returns the value of an HTTP header (list of pairs).
func (t *tnet) header(name string) string {
	h := t.get("headers")
	if h == nil {
		return ""
	}
	for _, pair := range h.list {
		if len(pair.list) == 2 && strings.EqualFold(string(pair.list[0].data), name) {
			return string(pair.list[1].data)
		}
	}
	return ""
}

func httpBody(msg *tnet) ([]byte, error) {
	content := msg.get("content")
	if content == nil {
		return nil, nil
	}
	switch enc := msg.header("content-encoding"); enc {
	case "", "identity":
		return content.data, nil
	case "gzip":
		zr, err := gzip.NewReader(bytes.NewReader(content.data))
		if err != nil {
			return nil, err
		}
		return io.ReadAll(zr)
	default:
		return nil, fmt.Errorf("content-encoding %q not supported", enc)
	}
}

// requestKeys reads analysis/global_requests.tsv: id -> AES key.
func requestKeys(t *testing.T) map[string]string {
	f, err := os.Open(filepath.Join("..", "..", "analysis", "global_requests.tsv"))
	if err != nil {
		t.Skip("analysis/global_requests.tsv absent")
	}
	defer f.Close()
	keys := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		cols := strings.Split(sc.Text(), "\t")
		if len(cols) >= 4 && cols[2] != "" && cols[3] != "" && cols[2] != "request_id" {
			keys[cols[2]] = cols[3]
		}
	}
	return keys
}

// decryptECB: AES-128-ECB, text key padded with zeros, PKCS#7, Base64.
func decryptECB(key, b64 string) ([]byte, error) {
	k := make([]byte, 16)
	copy(k, key)
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data)%16 != 0 {
		return nil, errors.New("invalid encrypted size")
	}
	for i := 0; i < len(data); i += 16 {
		block.Decrypt(data[i:i+16], data[i:i+16])
	}
	n := int(data[len(data)-1])
	if n == 0 || n > 16 {
		return nil, errors.New("invalid padding")
	}
	return data[:len(data)-n], nil
}

func TestFlowsByteExact(t *testing.T) {
	path := filepath.Join("..", "..", "data", "corpus", "flows.mitm")
	f, err := os.Open(path)
	if err != nil {
		t.Skip("raw flow missing (data/corpus/flows.mitm, ignored by git)")
	}
	defer f.Close()
	keys := requestKeys(t)
	r := bufio.NewReaderSize(f, 1<<20)

	type stat struct{ records, ok int }
	stats := map[string]*stat{}
	count := func(label string, ok bool) {
		st := stats[label]
		if st == nil {
			st = &stat{}
			stats[label] = st
		}
		st.records++
		if ok {
			st.ok++
		}
	}
	var failures []string
	envelopes, envelopesOK := 0, 0
	for {
		flow, err := readTnet(r)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		req, resp := flow.get("request"), flow.get("response")
		if req == nil || resp == nil || string(req.get("method").data) != "POST" ||
			!strings.Contains(string(req.get("path").data), "action.php") {
			continue
		}
		reqBody, err := httpBody(req)
		if err != nil {
			t.Fatal(err)
		}
		respBody, err := httpBody(resp)
		if err != nil {
			t.Fatal(err)
		}
		var reqEnv packets.GmeAction
		if err := packets.UnmarshalStrict(reqBody, &reqEnv); err != nil {
			continue // not a game envelope
		}
		id := reqEnv.Header.ID

		// Response envelope: GmeAction (glz::write_json in GmeController).
		var env packets.GmeAction
		envelopes++
		if err := packets.UnmarshalStrict(respBody, &env); err != nil {
			failures = append(failures, fmt.Sprintf("envelope %s: %v", id, err))
			continue
		}
		if out := packets.Marshal(&env); !bytes.Equal(out, respBody) {
			failures = append(failures, fmt.Sprintf("envelope %s: %s", id, byteDiff(respBody, out)))
			continue
		}
		envelopesOK++
		if env.Body == nil {
			continue // error response
		}
		plain, err := decryptECB(keys[id], env.Body.Body)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: decryption: %v", id, err))
			continue
		}
		typeName, known := responseTypes[id]
		if !known {
			failures = append(failures, fmt.Sprintf("%s: unknown response type", id))
			continue
		}
		if typeName == "" {
			count(`"{}"`, string(plain) == "{}")
			if string(plain) != "{}" {
				failures = append(failures, fmt.Sprintf("%s: %s, expected {}", id, truncate(string(plain), 80)))
			}
			continue
		}
		p, _ := packets.New(typeName)
		if err := packets.Unmarshal(plain, p); err != nil {
			count(typeName, false)
			failures = append(failures, fmt.Sprintf("%s (%s): read: %v", id, typeName, err))
			continue
		}
		out, err := encodeLikeHandler(typeName, p, plain)
		if err != nil {
			count(typeName, false)
			failures = append(failures, fmt.Sprintf("%s (%s) : %v", id, typeName, err))
			continue
		}
		ok := bytes.Equal(out, plain)
		count(typeName, ok)
		if !ok {
			failures = append(failures, fmt.Sprintf("%s (%s) : %s", id, typeName, byteDiff(plain, out)))
		}
	}
	if envelopes == 0 {
		t.Skip("no game exchange in the flow")
	}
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
	t.Logf("envelopes: %d/%d identical; bodies: %d/%d byte-identical, %d types", envelopesOK, envelopes, okCount, total, len(stats))
	for _, f := range failures {
		t.Error(f)
	}
}

// byteDiff describes the first differing byte.
func byteDiff(want, got []byte) string {
	i := 0
	for i < len(want) && i < len(got) && want[i] == got[i] {
		i++
	}
	lo := max(i-60, 0)
	return fmt.Sprintf("byte %d (sizes %d/%d):\n    expected …%s…\n    got      …%s…",
		i, len(want), len(got), string(want[lo:min(i+60, len(want))]), string(got[lo:min(i+60, len(got))]))
}
