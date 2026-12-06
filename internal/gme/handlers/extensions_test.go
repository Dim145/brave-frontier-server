package handlers

import (
	"context"
	"slices"
	"testing"

	"bfserver/internal/crypto"
	"bfserver/internal/packets"
	"bfserver/internal/protocol"
)

// Extension requests: outside the C++ table, keys from internal/protocol; closed, the C++
// response to a missing request, byte for byte; open, served with their key.
func TestExtensions(t *testing.T) {
	saveRegistrations(t)
	t.Cleanup(func() {
		RegisterExtension("BundlePurchase", nil, nil)
		RegisterExtension("BundleCategoryRefresh", nil, nil)
	})
	for _, e := range ExtensionEntries() {
		info, ok := protocol.Lookup(e.ID)
		if !ok || info.Key != e.Key {
			t.Errorf("%s (%s): key %q, protocol %+v", e.ID, e.Name, e.Key, info)
		}
		if _, ok := Lookup(e.ID); ok {
			t.Errorf("%s in the C++ table", e.ID)
		}
		if slices.ContainsFunc(Entries(), func(c Entry) bool { return c.ID == e.ID || c.Name == e.Name }) {
			t.Errorf("%s in Entries", e.ID)
		}
	}
	if len(OpenExtensions()) != 0 {
		t.Fatalf("open at start: %v", OpenExtensions())
	}

	envelope := func(id, key, plain string) *packets.GmeAction {
		return &packets.GmeAction{Header: packets.GmeHeader{ID: id, ClientID: "2165147"},
			Body: &packets.GmeBody{Body: crypto.EncryptECB(key, []byte(plain))}}
	}
	// Closed: exactly the response to a missing request (BuyCoin, checked on the oracle).
	for _, id := range []string{"D3gyT3b3", "swarOb4u"} {
		resp := Handle(context.Background(), nil, envelope(id, "a8pE3x39", "{}"))
		want := `{"F4q6i9xe":{"Hhgi79M1":"` + id + `","aV6cLn3v":"---"},"b5PH6mZa":{"3e9aGpus":1,"iPD12YCr":6,` +
			`"ZC0msu2L":"This feature isn't available on this server yet. Returning to Home.","zcJeTx18":""}}`
		if got := string(packets.Marshal(&resp)); got != want {
			t.Errorf("%s closed:\n%s\n%s", id, got, want)
		}
	}

	var gotBody, gotTag string
	called := false
	served := false // the extension's condition
	RegisterExtension("BundlePurchase", func(ctx context.Context, _ *Session, body string) (HandleResult, error) {
		called = true
		gotBody, gotTag = body, RequestTag(ctx)
		return Success(`{"ok":"1"}`), nil
	}, func() bool { return served })
	if !slices.Equal(OpenExtensions(), []string{"BundlePurchase"}) {
		t.Errorf("registered: %v", OpenExtensions())
	}
	// Registered but its condition false: the C++ path, handler not called.
	resp := Handle(context.Background(), NewSession("s"), envelope("D3gyT3b3", "a8pE3x39", "{}"))
	want := `{"F4q6i9xe":{"Hhgi79M1":"D3gyT3b3","aV6cLn3v":"---"},"b5PH6mZa":{"3e9aGpus":1,"iPD12YCr":6,` +
		`"ZC0msu2L":"This feature isn't available on this server yet. Returning to Home.","zcJeTx18":""}}`
	if got := string(packets.Marshal(&resp)); got != want || called {
		t.Errorf("false condition: %s (handler called: %v)", got, called)
	}
	served = true
	resp = Handle(context.Background(), NewSession("s"), envelope("D3gyT3b3", "a8pE3x39", `{"K72eC4nz":[{"j10diyl9":"1001"}]}`))
	if got := decrypt(t, resp, "a8pE3x39"); got != `{"ok":"1"}` || gotBody != `{"K72eC4nz":[{"j10diyl9":"1001"}]}` || gotTag != "2165147" {
		t.Errorf("open: %q, body %q, tag %q", got, gotBody, gotTag)
	}
	if resp.Header.ID != "D3gyT3b3" || resp.Header.ClientID != "---" {
		t.Errorf("header %+v", resp.Header)
	}
	// The other one stays closed; no dispatch by hash for an extension.
	resp = Handle(context.Background(), nil, envelope("swarOb4u", "GeJa9uTe", "{}"))
	checkError(t, resp, packets.GmeErrorCommandReturnToGame, featureUnavailableMessage)
	resp = Handle(context.Background(), nil, envelope("\x00D3gyT3b3", "a8pE3x39", "{}"))
	checkError(t, resp, packets.GmeErrorCommandReturnToGame, featureUnavailableMessage)
	// Closed again: missing again.
	RegisterExtension("BundlePurchase", nil, nil)
	resp = Handle(context.Background(), nil, envelope("D3gyT3b3", "a8pE3x39", "{}"))
	checkError(t, resp, packets.GmeErrorCommandReturnToGame, featureUnavailableMessage)
	mustPanic(t, "unknown extension", func() { RegisterExtension("BuyCoin", nil, nil) })
	mustPanic(t, "C++ handler", func() { RegisterExtension("HomeInfo", nil, nil) })
}

// TestInjectNativeBundles checks that without a source, without a block or on error, the
// response is returned as is.
func TestInjectNativeBundles(t *testing.T) {
	t.Cleanup(func() { SetNativeBundles(nil) })
	body := `{"fEi17cnx":[{"a":"1"}]}`
	if got := InjectNativeBundles(context.Background(), "P1", body); got != body {
		t.Errorf("without a source: %s", got)
	}
	var blocks packets.BundleBlocks
	var err error
	SetNativeBundles(func(context.Context, string) (packets.BundleBlocks, error) { return blocks, err })
	if got := InjectNativeBundles(context.Background(), "P1", body); got != body {
		t.Errorf("without block: %s", got)
	}
	blocks = packets.BundleBlocks{
		Categories: []packets.BundleCategory{{ID: "4", Image: "/bundleshop/b.png", Order: 2, BundleIDs: "3001", Start: 10, End: 20}},
		Packs: []packets.BundlePack{{ID: 3001, Name: "Zel \"bag\"", Desc: "d", Order: 1, Start: "2027-01-15 09:00:00",
			End: "2028-01-15 09:00:00", Cost: 10, Image: "i.png", Icon: "chest_thum.png", TimeLeft: 99, Remaining: 1}},
		Items: []packets.BundlePackItem{{BundleID: 3001, Type: 3, Qty: 5000}},
	}
	want := `{"fEi17cnx":[{"a":"1"}],"7itHlDro":[{"T2bifltU":"4","In7lGGLn":"/bundleshop/b.png","2r4EoNt4":"2",` +
		`"fru8e2rL":"3001","qA7M9EjP":"10","SzV0Nps7":"20"}],"K72eC4nz":[{"j10diyl9":"3001","23L78yG5":"Zel \"bag\"",` +
		`"b5z9dFdk":"d","XuJL4pc5":"1","qA7M9EjP":"2027-01-15 09:00:00","SzV0Nps7":"2028-01-15 09:00:00","v7xaO3qi":"0",` +
		`"h1g93csR":"10","l8DijpA5":"i.png","u5W8kvoT":"chest_thum.png","u3bDi9sT":"99","uK391dP3":"1","wXTxs50z":"",` +
		`"Ku193P3d":"","2kd932d9":""}],"yT8fs6jL":[{"j10diyl9":"3001","h0K7wjeH":"3","kixHbe54":"0","ad3c72d9":"5000",` +
		`"2kd649bD":"","b63Hk2lT":"0"}]}`
	if got := InjectNativeBundles(context.Background(), "P1", body); got != want {
		t.Errorf("with blocks:\n%s\n%s", got, want)
	}
	if got := InjectNativeBundles(context.Background(), "P1", "{}"); got != "{"+want[len(body):] {
		t.Errorf("empty object: %s", got)
	}
	if got := InjectNativeBundles(context.Background(), "P1", "[1]"); got != "[1]" {
		t.Errorf("not an object: %s", got)
	}
	err = context.Canceled
	if got := InjectNativeBundles(context.Background(), "P1", body); got != body {
		t.Errorf("on error: %s", got)
	}
}
