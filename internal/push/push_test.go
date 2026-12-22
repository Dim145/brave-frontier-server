package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bfserver/internal/db"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
)

func mustB64(t *testing.T, s string) []byte {
	t.Helper()
	b, err := decodeB64(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The full example of RFC 8291 (§ 5 and appendix A): same input, same output to the byte.
func TestEncryptRFC8291AppendixA(t *testing.T) {
	plaintext := mustB64(t, "V2hlbiBJIGdyb3cgdXAsIEkgd2FudCB0byBiZSBhIHdhdGVybWVsb24")
	asPriv, err := ecdh.P256().NewPrivateKey(mustB64(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	uaPublic := mustB64(t, "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcx aOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4")
	salt := mustB64(t, "DGv6ra1nlYgDCS1FRnbzlw")
	auth := mustB64(t, "BTBZMqHH6r4Tts7J_aSIgg")
	got, err := encrypt(plaintext, uaPublic, auth, asPriv, salt)
	if err != nil {
		t.Fatal(err)
	}
	want := append(mustB64(t, "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z 9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml"+
		"mlMoZIIgDll6e3vCYLocInmYWAmS6Tlz AC8wEqKK6PBru3jl7A8"),
		mustB64(t, "8pfeW0KbunFT06SuDKoJH9Ql87S1QUrd irN6GcG7sFz1y1sqLgVi1VhjVkHsUoEs bI_0LpXMuGvnzQ")...)
	if !bytes.Equal(got, want) {
		t.Fatalf("ciphertext differs from RFC 8291:\n got %s\nwant %s", b64.EncodeToString(got), b64.EncodeToString(want))
	}
}

// decrypt is the phone's decryptor (RFC 8291, agent side), for the tests.
func decrypt(t *testing.T, msg []byte, uaPriv *ecdh.PrivateKey, auth []byte) []byte {
	t.Helper()
	salt, rs, idlen := msg[:16], binary.BigEndian.Uint32(msg[16:20]), int(msg[20])
	if rs != RecordSize || idlen != 65 {
		t.Fatalf("header: rs=%d idlen=%d", rs, idlen)
	}
	asPub, err := ecdh.P256().NewPublicKey(msg[21 : 21+idlen])
	if err != nil {
		t.Fatal(err)
	}
	secret, err := uaPriv.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, auth)
	mac.Write(secret)
	info := append(append(append([]byte("WebPush: info\x00"), uaPriv.PublicKey().Bytes()...), asPub.Bytes()...), 1)
	mac = hmac.New(sha256.New, mac.Sum(nil))
	mac.Write(info)
	prk, _ := hkdf.Extract(sha256.New, mac.Sum(nil), salt)
	cek, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	nonce, _ := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, msg[21+idlen:], nil)
	if err != nil {
		t.Fatal(err)
	}
	if plain[len(plain)-1] != 2 {
		t.Fatal("missing delimiter")
	}
	return plain[:len(plain)-1]
}

func TestEncryptRoundTripAndLimit(t *testing.T) {
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	msg := []byte(`{"v":1,"c":"raid","t":"Raid","b":"Outpost taken"}`)
	enc, err := encrypt(msg, ua.PublicKey().Bytes(), auth, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := decrypt(t, enc, ua, auth); !bytes.Equal(got, msg) {
		t.Fatalf("round trip: %q", got)
	}
	big := bytes.Repeat([]byte("x"), MaxPlaintext)
	enc, err = encrypt(big, ua.PublicKey().Bytes(), auth, nil, nil)
	if err != nil || len(enc) != RecordSize {
		t.Fatalf("largest message: %d bytes, %v", len(enc), err)
	}
	if _, err := encrypt(append(big, 'x'), ua.PublicKey().Bytes(), auth, nil, nil); err == nil {
		t.Fatal("message too long accepted")
	}
}

func TestVAPID(t *testing.T) {
	pub, priv, err := GenerateVAPID()
	if err != nil {
		t.Fatal(err)
	}
	if len(pub) != 87 {
		t.Fatalf("public key of %d characters", len(pub))
	}
	if _, err := NewVAPID(pub, priv, "example.org"); err == nil {
		t.Fatal("subject without a scheme accepted")
	}
	pub2, _, _ := GenerateVAPID()
	if _, err := NewVAPID(pub2, priv, "mailto:admin@example.org"); err == nil {
		t.Fatal("mismatched pair accepted")
	}
	v, err := NewVAPID(pub, priv, "https://bf.example.org")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	h, err := v.Authorization("https://ntfy.example.org", now)
	if err != nil {
		t.Fatal(err)
	}
	tok, key, ok := strings.Cut(strings.TrimPrefix(h, "vapid t="), ", k=")
	if !ok || key != pub {
		t.Fatalf("header: %s", h)
	}
	parts := strings.Split(tok, ".")
	var claims map[string]any
	_ = json.Unmarshal(mustB64(t, parts[1]), &claims)
	if claims["aud"] != "https://ntfy.example.org" || claims["sub"] != "https://bf.example.org" ||
		int64(claims["exp"].(float64)) != now.Add(12*time.Hour).Unix() {
		t.Fatalf("claims: %v", claims)
	}
	pt := mustB64(t, pub)
	point, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pt)
	if err != nil {
		t.Fatal(err)
	}
	sig := mustB64(t, parts[2])
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(point, digest[:],
		new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("wrong ES256 signature")
	}
}

// ---------------------------------------------------------------------------------------

func testKeys(t *testing.T) (*ecdh.PrivateKey, []byte, string, string) {
	t.Helper()
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	return ua, auth, b64.EncodeToString(ua.PublicKey().Bytes()), b64.EncodeToString(auth)
}

func TestParseTokenRefusesHostileEndpoints(t *testing.T) {
	public, _ := url.Parse("https://ntfy.example.org")
	_, _, p, a := testKeys(t)
	ok := "https://ntfy.example.org/upAbCdEf012345?up=1"
	reg, err := ParseToken("up1|"+ok+"|"+p+"|"+a+"|31", public)
	if err != nil || reg.Target != "/upAbCdEf012345?up=1" || reg.Categories != 31 {
		t.Fatalf("valid address: %+v %v", reg, err)
	}
	// Without ?up=1, explicit port 443, uppercase host, gcm_ prefix: accepted.
	for _, raw := range []string{
		"up1|https://ntfy.example.org/upAbCdEf012345|" + p + "|" + a + "|5",
		"gcm_up1|https://NTFY.example.org:443/upAbCdEf012345|" + p + "=|" + a + "==|0",
	} {
		if reg, err := ParseToken(raw, public); err != nil || reg.Target != "/upAbCdEf012345?up=1" {
			t.Fatalf("%s: %+v %v", raw, reg, err)
		}
	}
	if reg, err := ParseToken("up1|-", public); err != nil || !reg.Unregister {
		t.Fatalf("unregistration: %+v %v", reg, err)
	}
	bad := []string{
		"up1|http://169.254.169.254/upAbCdEf012345|" + p + "|" + a + "|31",
		"up1|http://ntfy.example.org/upAbCdEf012345|" + p + "|" + a + "|31",       // other scheme
		"up1|https://ntfy.example.org:8443/upAbCdEf012345|" + p + "|" + a + "|31", // other port
		"up1|https://ntfy.example.org.evil.org/upAbCdEf012345|" + p + "|" + a + "|31",
		"up1|https://user:pw@ntfy.example.org/upAbCdEf012345|" + p + "|" + a + "|31",
		"up1|https://ntfy.example.org/upAbCdEf012345#x|" + p + "|" + a + "|31",
		"up1|https://ntfy.example.org/upAbCdEf012345?up=1&x=2|" + p + "|" + a + "|31",
		"up1|https://ntfy.example.org/v1/health|" + p + "|" + a + "|31",
		"up1|https://ntfy.example.org/up/../v1/account|" + p + "|" + a + "|31",
		"up1|https://ntfy.example.org/upCourt|" + p + "|" + a + "|31",
		"up1|https://ntfy.example.org/up" + strings.Repeat("a", 1000) + "|" + p + "|" + a + "|31",
		"up1|" + ok + "|AAAA|" + a + "|31",                             // p256dh too short
		"up1|" + ok + "|B" + strings.Repeat("A", 86) + "|" + a + "|31", // off the curve
		"up1|" + ok + "|" + p + "|AAAA|31",                             // auth too short
		"up1|" + ok + "|" + p + "|" + a + "|32",                        // mask
		"up1|" + ok + "|" + p + "|" + a,                                // missing field
		"up3|" + ok + "|" + p + "|" + a + "|31",                        // unknown contract
		"up0|" + ok + "|" + p + "|" + a + "|31",                        // unknown contract
		"up3|-",                                                        // unknown contract
		"",
	}
	for _, raw := range bad {
		if _, err := ParseToken(raw, public); err == nil {
			t.Errorf("accepted: %.120s", raw)
		}
	}
}

func TestTokenFromInitialize(t *testing.T) {
	for body, want := range map[string]string{
		`{"IKqx1Cn9":[{"Ma5GnU0H":"x","dzhBs92A":"up1|-"}],"KeC10fuL":[]}`: "up1|-",
		`{"IKqx1Cn9":{"dzhBs92A":"abc"}}`:                                  "abc",
		`{"IKqx1Cn9":[{"Ma5GnU0H":"x"}]}`:                                  "",
		`{"IKqx1Cn9":[{"dzhBs92A":12}]}`:                                   "",
		`not json`:                                                         "",
	} {
		if got := TokenFromInitialize(body); got != want {
			t.Errorf("%s: %q, want %q", body, got, want)
		}
	}
}

func testDB(t *testing.T) *db.DB {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	env := &db.MigrationEnv{
		UnixNow:             func() int64 { return 1_800_000_000 },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        db.DayClockKeys{DailyTasks: "daily_task_day_shift", DailySpin: "daily_spin_day_shift", Gifts: "gift_day_shift"},
		RandomElgifSkillSQL: func() string { return "1012700" },
		ElgifUnitID:         50792,
		AchievementTradeMst: func() []db.AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []db.UnitEvo { return nil },
	}
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRegisterWritesOnlyOnChangeAndMovesDevice(t *testing.T) {
	d := testDB(t)
	public, _ := url.Parse("https://ntfy.example.org")
	_, _, p, a := testKeys(t)
	raw := "up1|https://ntfy.example.org/upDevice00001?up=1|" + p + "|" + a + "|31"
	if out, err := Register(ctx, d, "u1", raw, public, 100); err != nil || out != Registered {
		t.Fatalf("first registration: %v %v", out, err)
	}
	if out, err := Register(ctx, d, "u1", raw, public, 200); err != nil || out != Unchanged {
		t.Fatalf("same string: %v %v", out, err)
	}
	// Same device, mask changed: the row is replaced.
	raw2 := strings.TrimSuffix(raw, "31") + "27"
	if out, _ := Register(ctx, d, "u1", raw2, public, 300); out != Registered {
		t.Fatal("changed mask not written")
	}
	ep, _ := Get(ctx, d, "u1")
	if ep == nil || ep.Categories != 27 || ep.CreatedAt != 100 || ep.UpdatedAt != 300 || ep.Target() != "/upDevice00001?up=1" {
		t.Fatalf("row: %+v", ep)
	}
	// The device moves to account u2: u1's row disappears.
	if out, err := Register(ctx, d, "u2", raw, public, 400); err != nil || out != Registered {
		t.Fatalf("account change: %v %v", out, err)
	}
	if ep, _ := Get(ctx, d, "u1"); ep != nil {
		t.Fatal("the old account keeps the device")
	}
	if n, _ := Count(ctx, d); n != 1 {
		t.Fatalf("%d registered", n)
	}
	// A rejected string touches nothing.
	if _, err := Register(ctx, d, "u2", "up1|http://169.254.169.254/upDevice00001|"+p+"|"+a+"|31", public, 500); err == nil {
		t.Fatal("hostile address accepted")
	}
	if ep, _ := Get(ctx, d, "u2"); ep == nil || ep.UpdatedAt != 400 {
		t.Fatalf("row touched by a refusal: %+v", ep)
	}
	if out, _ := Register(ctx, d, "u2", "up1|-", public, 600); out != Unregistered {
		t.Fatal("unregistration")
	}
	if n, _ := Count(ctx, d); n != 0 {
		t.Fatalf("%d registered after unregistration", n)
	}
}

// fakeNtfy is a test ntfy that records the sends and answers the requested code.
type fakeNtfy struct {
	mu    sync.Mutex
	codes map[string]int // path -> code (default 200)
	got   []*http.Request
	body  [][]byte
}

func (f *fakeNtfy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/v1/health" {
		_, _ = w.Write([]byte(`{"healthy":true}`))
		return
	}
	b, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.got = append(f.got, r)
	f.body = append(f.body, b)
	code := f.codes[r.URL.Path]
	f.mu.Unlock()
	if code == 0 {
		code = 200
	}
	w.WriteHeader(code)
}

func (f *fakeNtfy) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.got)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("waiting: " + what)
}

func TestNotifyEndToEnd(t *testing.T) {
	d := testDB(t)
	fake := &fakeNtfy{codes: map[string]int{"/upGoneDevice01": http.StatusGone}}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	pub, priv, _ := GenerateVAPID()
	s, err := New(Config{PublicURL: "https://ntfy.example.org", InternalURL: srv.URL, VAPIDPublic: pub,
		VAPIDPrivate: priv, Subject: "https://bf.example.org", PlayerHourly: 2}, d, quiet)
	if err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return time.Unix(1_800_000_000, 0) }
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.Start(cctx)
	if err := s.Health(ctx); err != nil {
		t.Fatalf("health: %v", err)
	}

	ua, auth, p, a := testKeys(t)
	_, _, p2, a2 := testKeys(t)
	mustRegister := func(user, path, mask, pk, ak string) {
		t.Helper()
		raw := "up1|https://ntfy.example.org/" + path + "?up=1|" + pk + "|" + ak + "|" + mask
		if _, err := Register(ctx, d, user, raw, s.public, 1); err != nil {
			t.Fatal(err)
		}
	}
	mustRegister("u1", "upDevice00001", "31", p, a)
	mustRegister("u2", "upDevice00002", "27", p2, a2) // gift (4) disabled
	mustRegister("u3", "upGoneDevice01", "31", p2, a2)
	if _, err := d.Exec(ctx, "INSERT INTO player_languages(user_id, lang, updated_at) VALUES('u1','fr',1);"); err != nil {
		t.Fatal(err)
	}
	SetInGame(func(id string) bool { return id == "u4" })
	defer SetInGame(nil)
	mustRegister("u4", "upDevice00004", "31", p2, a2)

	// The audience: the filters of Notify, without sending nor counting anything.
	for _, c := range []struct {
		cat  Category
		want Audience
	}{{Gift, Audience{Registered: 4, Reach: 2, TurnedOff: 1, InGame: 1}}, {Event, Audience{Registered: 4, Reach: 3, InGame: 1}},
		{Server, Audience{Registered: 4, Reach: 4}}} {
		for range 3 {
			if got, err := s.Audience(ctx, c.cat); err != nil || got != c.want {
				t.Fatalf("audience %s: %+v %v", c.cat, got, err)
			}
		}
	}
	s.mu.Lock()
	s.hourly["u1"] = []int64{s.now().Unix() - 10, s.now().Unix() - 20}
	s.mu.Unlock()
	if got, _ := s.Audience(ctx, Event); got.Limited != 1 || got.Reach != 2 {
		t.Fatalf("hourly limit: %+v", got)
	}
	s.mu.Lock()
	delete(s.hourly, "u1")
	s.mu.Unlock()

	n := Notification{Category: Gift, Tag: TagGift,
		Texts: map[string]Text{"en": {Title: "Gift", Body: "A gift is waiting"}, "fr": {Title: "Cadeau", Body: "Un cadeau vous attend"}}}
	rep := s.Notify(ctx, []string{"u1", "u2", "u3", "u4", "u9", "u1"}, n)
	if rep[resultQueued] != 2 || rep[resultFiltered] != 1 || rep[resultInGame] != 1 || rep[resultNoReg] != 1 {
		t.Fatalf("report: %v", rep)
	}
	waitFor(t, "two sends", func() bool { return fake.count() == 2 })
	waitFor(t, "row 410 deleted", func() bool { ep, _ := Get(ctx, d, "u3"); return ep == nil })

	fake.mu.Lock()
	var r1 *http.Request
	var b1 []byte
	for i, r := range fake.got {
		if r.URL.Path == "/upDevice00001" {
			r1, b1 = r, fake.body[i]
		}
	}
	fake.mu.Unlock()
	if r1 == nil || r1.URL.RawQuery != "up=1" || r1.Header.Get("Content-Encoding") != "aes128gcm" ||
		r1.Header.Get("TTL") != "86400" || r1.Header.Get("Urgency") != "normal" ||
		!strings.HasPrefix(r1.Header.Get("Authorization"), "vapid t=") {
		t.Fatalf("request: %+v", r1)
	}
	var msg map[string]any
	if err := json.Unmarshal(decrypt(t, b1, ua, auth), &msg); err != nil {
		t.Fatal(err)
	}
	if msg["v"] != float64(1) || msg["c"] != "cadeau" || msg["t"] != "Cadeau" || msg["b"] != "Un cadeau vous attend" || msg["g"] != "cadeau" {
		t.Fatalf("payload (player's language): %v", msg)
	}
	waitFor(t, "last_ok_at", func() bool { ep, _ := Get(ctx, d, "u1"); return ep != nil && ep.LastOKAt == 1_800_000_000 })

	// Hourly limit (2 here): the third send is held back, except the server category.
	s.Notify(ctx, []string{"u1"}, n)
	if rep := s.Notify(ctx, []string{"u1"}, n); rep[resultLimited] != 1 {
		t.Fatalf("limit: %v", rep)
	}
	if rep := s.Notify(ctx, []string{"u1"}, Notification{Category: Server, Body: "Restart"}); rep[resultQueued] != 1 {
		t.Fatalf("server over the limit: %v", rep)
	}
	// Forced test send: neither limit nor "in game".
	if rep := s.Notify(ctx, []string{"u1", "u4"}, Notification{Category: Gift, Body: "Test", Force: true}); rep[resultQueued] != 2 {
		t.Fatalf("forced attempt: %v", rep)
	}
	if rep := s.Broadcast(ctx, Notification{Category: Event, Body: "Week"}); rep[resultQueued] != 1 || rep[resultLimited] != 1 || rep[resultInGame] != 1 {
		t.Fatalf("broadcast: %v", rep)
	}
	if s.Stats()[Gift][resultOK] < 1 || s.Stats()[Gift][resultGone] != 1 {
		t.Fatalf("counters: %v", s.Stats())
	}
	// The totals of the metrics bf_push_sent_total and bf_push_filtered_total (cmd/bfserver):
	// they read the result names; French names there kept them at 0.
	if s.Sent() < 1 || s.Filtered() < 2 || s.Filtered() != s.Total(resultFiltered)+s.Total(resultInGame)+s.Total(resultLimited) {
		t.Fatalf("metric totals: sent %d, filtered %d (%v)", s.Sent(), s.Filtered(), s.Stats())
	}
}

// A network error must not write the secret topic to last_error (nor to the log).
func TestNetworkErrorHidesTopic(t *testing.T) {
	d := testDB(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	internal := srv.URL
	srv.Close() // nothing listens any more: the send fails with a network error
	pub, priv, _ := GenerateVAPID()
	s, err := New(Config{PublicURL: "https://ntfy.example.org", InternalURL: internal, VAPIDPublic: pub,
		VAPIDPrivate: priv, Subject: "https://bf.example.org"}, d, quiet)
	if err != nil {
		t.Fatal(err)
	}
	_, _, p, a := testKeys(t)
	raw := "up1|https://ntfy.example.org/upSecretTopic01?up=1|" + p + "|" + a + "|31"
	if _, err := Register(ctx, d, "u1", raw, s.public, 1); err != nil {
		t.Fatal(err)
	}
	ep, _ := Get(ctx, d, "u1")
	s.deliver(ctx, job{userID: "u1", endpoint: ep.Endpoint, target: ep.Target(), body: []byte("x"),
		ttl: time.Hour, urgency: "normal", category: Gift, retried: true})
	ep, _ = Get(ctx, d, "u1")
	if ep == nil || ep.LastError == "" || strings.Contains(ep.LastError, "upSecretTopic01") {
		t.Fatalf("last_error: %+v", ep)
	}
}

func TestClientNeverDialsAnotherHost(t *testing.T) {
	internal, _ := url.Parse("http://127.0.0.1:1")
	c := newClient(internal)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	if _, err := c.Get(srv.URL); err == nil || !strings.Contains(err.Error(), "host rejected") {
		t.Fatalf("other host reached: %v", err)
	}
	// A redirect is never followed.
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/", http.StatusFound)
	}))
	defer redir.Close()
	u, _ := url.Parse(redir.URL)
	resp, err := newClient(u).Get(redir.URL + "/upX")
	if err != nil || resp.StatusCode != http.StatusFound {
		t.Fatalf("redirect: %v %v", resp, err)
	}
	resp.Body.Close()
}

func TestPayloadIsCutUnderLimit(t *testing.T) {
	long := strings.Repeat("é", 3000)
	b := payload(Contract1, Raid, Text{Title: "t", Body: long}, "g")
	if len(b) > MaxPlaintext {
		t.Fatalf("%d bytes", len(b))
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
}

func TestConfigEndpoint(t *testing.T) {
	pub, priv, _ := GenerateVAPID()
	s, err := New(Config{PublicURL: "https://ntfy.example.org/", VAPIDPublic: pub, VAPIDPrivate: priv,
		Subject: "mailto:a@example.org"}, nil, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Match(ConfigPath) || s.Match("/bf/push/config/x") {
		t.Fatal("Match")
	}
	rec := httptest.NewRecorder()
	s.ServeWeb(rec, httptest.NewRequest(http.MethodGet, ConfigPath, nil), ConfigPath)
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got["vapid"] != pub {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	rec = httptest.NewRecorder()
	s.ServeWeb(rec, httptest.NewRequest(http.MethodPost, ConfigPath, nil), ConfigPath)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST: %d", rec.Code)
	}
	for _, bad := range []Config{
		{PublicURL: "ftp://x", VAPIDPublic: pub, VAPIDPrivate: priv, Subject: "mailto:a@b"},
		{PublicURL: "https://x/path", VAPIDPublic: pub, VAPIDPrivate: priv, Subject: "mailto:a@b"},
		{PublicURL: "https://x", Subject: "mailto:a@b"},
	} {
		if _, err := New(bad, nil, quiet); err == nil {
			t.Errorf("accepted: %+v", bad)
		}
	}
}
