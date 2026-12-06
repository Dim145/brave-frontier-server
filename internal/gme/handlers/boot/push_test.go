package boot

// Push notifications (BF_PUSH): Initialize registers the player with the dzhBs92A string of
// the patched client, under its session, without changing anything in the response.

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"path/filepath"
	"testing"

	gmeboot "bfserver/internal/gme/boot"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/push"
)

func TestInitializeRegistersPush(t *testing.T) {
	l := useOracle(t)
	gmeboot.SetDirs(filepath.Join(l.File.Dir, "game_content"), l.File.Dir)
	t.Cleanup(func() { gmeboot.SetDirs("", "") })
	d := newTestDB(t)
	freezeClock(t, 1_793_907_150)
	p := insertGumi(t, d, "g-push")
	create := `{"IKqx1Cn9":[{"B5JQyV8j":"Hero","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + p.token +
		`"}],"9u45RGcV":[{"Kn51uR4Y":"2"}]}`
	if res, err := call(t, CreateUser, create); err != nil || res.SuccessJSON != "{}" {
		t.Fatalf("creation: %+v %v", res, err)
	}
	p.userID = exec(t, d, "SELECT id FROM user_info WHERE gumi_user_id = $1;", p.gumiID).At(0).String("id")

	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	b64 := base64.RawURLEncoding
	token := "up1|https://ntfy.example.org/upInitialize01?up=1|" + b64.EncodeToString(ua.PublicKey().Bytes()) +
		"|" + b64.EncodeToString(auth) + "|31"
	initialize := func(tok, sessionToken string) (string, bool) {
		t.Helper()
		extra := ""
		if tok != "" {
			extra = `,"dzhBs92A":"` + tok + `"`
		}
		body := `{"IKqx1Cn9":[{"h7eY3sAK":"` + p.userID + `","iN7buP2h":"` + p.gumiID + `","iN7buP1i":"` + sessionToken +
			`"` + extra + `}]}`
		res, err := Initialize(ctx, handlers.NewSession("test"), body)
		if err != nil { // session token rejected (gme.SessionError)
			return "", false
		}
		return res.SuccessJSON, !res.IsError()
	}
	registered := func() bool {
		t.Helper()
		ep, err := push.Get(ctx, d, p.userID)
		if err != nil {
			t.Fatal(err)
		}
		return ep != nil
	}

	// Module disabled: the key is ignored, nothing is written.
	plain, _ := initialize("", p.token)
	if withKey, _ := initialize(token, p.token); withKey != plain || registered() {
		t.Fatal("BF_PUSH disabled: response changed or registration written")
	}

	pub, priv, _ := push.GenerateVAPID()
	s, err := push.New(push.Config{PublicURL: "https://ntfy.example.org", InternalURL: "http://127.0.0.1:1",
		VAPIDPublic: pub, VAPIDPrivate: priv, Subject: "https://bf.example.org"}, d, nil)
	if err != nil {
		t.Fatal(err)
	}
	push.SetService(s)
	t.Cleanup(func() { push.SetService(nil) })

	// Wrong session token: Initialize rejects before any registration.
	if _, ok := initialize(token, "wrong"); ok || registered() {
		t.Fatal("registration without a valid session")
	}
	// Hostile address: rejected, Initialize succeeds anyway.
	hostile := "up1|http://169.254.169.254/upInitialize01|" + b64.EncodeToString(ua.PublicKey().Bytes()) + "|" + b64.EncodeToString(auth) + "|31"
	if resp, ok := initialize(hostile, p.token); !ok || resp != plain || registered() {
		t.Fatal("hostile address: Initialize fails or registers")
	}
	if resp, ok := initialize(token, p.token); !ok || resp != plain || !registered() {
		t.Fatal("registration: response changed or row missing")
	}
	if _, ok := initialize("up1|-", p.token); !ok || registered() {
		t.Fatal("unregistration")
	}
}
