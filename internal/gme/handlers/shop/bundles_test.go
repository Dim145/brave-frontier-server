package shop

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/cache"
	"bfserver/internal/crypto"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/handlers/boot"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
	shopsvc "bfserver/internal/shop"
)

var (
	ctx   = context.Background()
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	admin = admincore.AdminActor(1, "admin", "127.0.0.1")
)

func init() {
	gme.SetLogger(quiet)
	handlers.SetLogger(quiet)
	audit.SetLogger(quiet)
}

// t0 is Friday 15 January 2027, 09:00 in Paris.
const t0 int64 = 1_800_000_000

type fixture struct {
	d     *db.DB
	s     *shopsvc.Service
	login string // the IKqx1Cn9 group of player P1
}

// newFixture builds a fresh, migrated database (theDb), an empty cache, player P1 (500 gems)
// and its session, the shop service at time t0; the native channel closed at the end.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	prevCache := cache.Instance()
	cache.SetInstance(cache.New())
	t.Cleanup(func() { cache.SetInstance(prevCache) })
	d, err := db.Open(filepath.Join(t.TempDir(), "gme.sqlite"), db.WithLogger(quiet))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	env := &db.MigrationEnv{}
	gme.FillMigrationEnv(env)
	cache.Instance().FillMigrationEnv(env)
	if err := d.Migrate(ctx, env); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	prevH, prevG := handlers.TheDb(), gme.TheDb()
	handlers.SetDb(d)
	gme.SetDb(d)
	t.Cleanup(func() { handlers.SetDb(prevH); gme.SetDb(prevG) })
	t.Cleanup(func() { Enable(nil) })
	mustExec(t, d, "INSERT INTO gumi_live_users (id, device_key, token_hash) VALUES ('G1', 'dev', $1);", account.Sha256Hex("tok"))
	mustExec(t, d, "INSERT INTO user_info (id, gumi_user_id, device_id, username, level, gems, tutorial_end_flag)"+
		" VALUES ('P1', 'G1', '', 'Alice', 50, 500, 1);")
	s := shopsvc.New(shopsvc.Options{DB: d, Now: func() time.Time { return time.Unix(t0, 0) }, Log: quiet})
	return &fixture{d: d, s: s, login: `"IKqx1Cn9":[{"h7eY3sAK":"P1","iN7buP2h":"G1","iN7buP1i":"tok"}]`}
}

func mustExec(t *testing.T, d db.Database, sql string, args ...any) db.Result {
	t.Helper()
	res, err := d.Exec(ctx, sql, args...)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return res
}

// sellNative creates an active category and an active native offer (5,000 zel, gems gems, limit
// of one purchase per player); returns the bundle id.
func (f *fixture) sellNative(t *testing.T, gems int64) int64 {
	t.Helper()
	c, err := f.s.SaveCategory(ctx, admin, 0, shopsvc.CategoryInput{TitleEN: "Packs", Image: "bundleshop/banner_EvoMat.png"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetCategoryState(ctx, admin, c.ID, shopsvc.CategoryActive); err != nil {
		t.Fatal(err)
	}
	in := shopsvc.OfferInput{CategoryID: c.ID, Channels: shopsvc.ChannelNative, TitleEN: "Zel bag", TitleFR: "Sac de zel",
		Image: "bundle/bundle_homecoming.png", Rewards: []shopsvc.Line{{Type: "zel", Count: 5000}}, PlayerLimit: 1, Always: true}
	if gems > 0 {
		in.Cost = []shopsvc.Line{{Type: shopsvc.CostGems, Count: gems}}
	}
	o, err := f.s.SaveOffer(ctx, admin, 0, 0, in)
	if err != nil {
		t.Fatal(err)
	}
	if o, err = f.s.SetOfferState(ctx, admin, o.ID, shopsvc.StateActive); err != nil {
		t.Fatal(err)
	}
	return shopsvc.NativeBundleID(o.ID, o.Version)
}

// call calls a handler like the dispatcher does, with client_id tag and language lang.
func call(t *testing.T, fn handlers.Func, body, tag, lang string) handlers.HandleResult {
	t.Helper()
	s := handlers.NewSession("test")
	var res handlers.HandleResult
	err := handlers.Catch(func() error {
		var err error
		res, err = fn(handlers.WithRequestTag(handlers.WithRequestLanguage(ctx, lang), tag), s, body)
		return err
	})
	if err != nil {
		t.Fatalf("error: %v", err)
	}
	return res
}

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal([]byte(s), &out); err != nil {
		t.Fatalf("unreadable response: %v\n%s", err, s)
	}
	return out
}

// HomeInfo: the previous response, byte for byte, channel closed or with no native offer open;
// with an offer, the same followed by the three blocks. Both requests open only with Enable.
func TestNativeISO(t *testing.T) {
	// The C++ HomeInfo, with its list of units each time (E62, as in the bfdiff regressions).
	gme.SetKeepUnitChoices(false)
	t.Cleanup(func() { gme.SetKeepUnitChoices(true) })
	f := newFixture(t)
	body := "{" + f.login + "}"
	before := call(t, boot.HomeInfo, body, "1", "en").SuccessJSON
	if strings.Contains(before, "7itHlDro") {
		t.Fatalf("blocks without shop: %s", before)
	}
	Enable(f.s)
	if got := call(t, boot.HomeInfo, body, "2", "en").SuccessJSON; got != before {
		t.Errorf("without native offer:\n%s\n%s", got, before)
	}
	// An offer of the page only does not change anything either.
	page, err := f.s.SaveOffer(ctx, admin, 0, 0, shopsvc.OfferInput{TitleEN: "Page", Rewards: []shopsvc.Line{{Type: "zel", Count: 1}}, Always: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetOfferState(ctx, admin, page.ID, shopsvc.StateActive); err != nil {
		t.Fatal(err)
	}
	if got := call(t, boot.HomeInfo, body, "3", "en").SuccessJSON; got != before {
		t.Errorf("offer of the page:\n%s\n%s", got, before)
	}
	id := f.sellNative(t, 10)
	with := call(t, boot.HomeInfo, body, "4", "en").SuccessJSON
	if !strings.HasPrefix(with, before[:len(before)-1]+`,"7itHlDro":[{"T2bifltU":"1","In7lGGLn":"banner_EvoMat.png"`) ||
		!strings.Contains(with, `"j10diyl9":"`+itoa(id)+`","23L78yG5":"Zel bag"`) || !strings.HasSuffix(with, `"b63Hk2lT":"0"}]}`) {
		t.Errorf("with a native offer:\n%s", with)
	}
	// In French (Accept-Language): the French title.
	if fr := call(t, boot.HomeInfo, body, "5", "fr").SuccessJSON; !strings.Contains(fr, `"23L78yG5":"Sac de zel"`) {
		t.Errorf("French: %s", fr)
	}
	// Closed: no more blocks, the previous response.
	Enable(nil)
	if got := call(t, boot.HomeInfo, body, "6", "en").SuccessJSON; got != before {
		t.Errorf("closed:\n%s\n%s", got, before)
	}
}

// BundlePurchase: purchase (team_info and up-to-date blocks), replay of the same client_id,
// rejections shown to the player (limit, gems, version, no offer); BundleCategoryRefresh: the
// blocks.
func TestBundleHandlers(t *testing.T) {
	f := newFixture(t)
	Enable(f.s)
	id := f.sellNative(t, 100)
	purchase := func(bundle int64) string {
		return "{" + f.login + `,"K72eC4nz":[{"j10diyl9":"` + itoa(bundle) + `"}]}`
	}

	res := call(t, BundlePurchase, purchase(id), "2165147", "en")
	if res.IsError() {
		t.Fatalf("achat: %+v", res)
	}
	out := decode(t, res.SuccessJSON)
	team := out["fEi17cnx"].([]any)[0].(map[string]any)
	packs := out["K72eC4nz"].([]any)
	if len(out) != 4 || len(packs) != 1 || packs[0].(map[string]any)["uK391dP3"] != "0" {
		t.Errorf("response: %s", res.SuccessJSON)
	}
	gems := mustExec(t, f.d, "SELECT gems FROM user_info WHERE id = 'P1';").At(0).Int64("gems")
	if team["EfinBo65"] != "1" || gems != 400 {
		t.Errorf("header: gifts %v, gems in database %d (%v)", team["EfinBo65"], gems, team)
	}
	// The resend (same client_id): the same response, nothing charged.
	if again := call(t, BundlePurchase, purchase(id), "2165147", "en"); again.IsError() || again.SuccessJSON != res.SuccessJSON {
		t.Errorf("replay: %+v", again)
	}
	// New request: the limit, rejection shown, return to the home screen.
	refused := call(t, BundlePurchase, purchase(id), "2165200", "en")
	if !refused.ReturnHome || !strings.HasPrefix(refused.ErrorMsg, "Purchase limit reached.") {
		t.Errorf("limite: %+v", refused)
	}
	if fr := call(t, BundlePurchase, purchase(id), "2165201", "fr"); !fr.ReturnHome || !strings.HasPrefix(fr.ErrorMsg, "Limite d'achat atteinte.") {
		t.Errorf("limit in French: %+v", fr)
	}
	// A bundle of another version, or unknown; a number instead of a string.
	if r := call(t, BundlePurchase, purchase(id+1), "7", "en"); !r.ReturnHome || r.ErrorMsg != "This offer has changed. Please check it again." {
		t.Errorf("version: %+v", r)
	}
	if r := call(t, BundlePurchase, "{"+f.login+`,"K72eC4nz":[{"j10diyl9":99001}]}`, "8", "en"); !r.ReturnHome || r.ErrorMsg != "This offer is no longer on sale." {
		t.Errorf("unknown: %+v", r)
	}
	if r := call(t, BundlePurchase, "{"+f.login+"}", "9", "en"); !r.ReturnHome {
		t.Errorf("without a bundle: %+v", r)
	}
	// Insufficient gems: a second offer of 1,000 gems.
	big := f.sellNative(t, 1000)
	if r := call(t, BundlePurchase, purchase(big), "10", "en"); !r.ReturnHome || !strings.HasPrefix(r.ErrorMsg, "Not enough ") {
		t.Errorf("gems: %+v", r)
	}
	// Unknown player: the dispatcher's session error (the empty cache does not require the token).
	s := handlers.NewSession("x")
	if _, err := BundlePurchase(handlers.WithRequestTag(ctx, "11"), s, `{"IKqx1Cn9":[{"h7eY3sAK":"P9","iN7buP2h":"G9","iN7buP1i":"wrong"}],"K72eC4nz":[{"j10diyl9":"1001"}]}`); err == nil {
		t.Error("unknown player accepted")
	}

	// BundleCategoryRefresh: the blocks; with no open offer, "{}".
	refresh := call(t, BundleCategoryRefresh, "{"+f.login+"}", "12", "en")
	if r := decode(t, refresh.SuccessJSON); len(r["7itHlDro"].([]any)) != 2 || len(r["K72eC4nz"].([]any)) != 2 {
		t.Errorf("refresh: %s", refresh.SuccessJSON)
	}
	mustExec(t, f.d, "UPDATE shop_categories SET state = 'archived';")
	if r := call(t, BundleCategoryRefresh, "{"+f.login+"}", "13", "en"); r.SuccessJSON != "{}" {
		t.Errorf("without an offer: %+v", r)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// envelope builds a GME request encrypted with the request's key, as the client sends it.
func envelope(id, key, plain string) *packets.GmeAction {
	return &packets.GmeAction{Header: packets.GmeHeader{ID: id, ClientID: "30"},
		Body: &packets.GmeBody{Body: crypto.EncryptECB(key, []byte(plain))}}
}

// Step 30 of the bfdiff scenario "frame" (data/diff/frame-f.json, batch F): BundlePurchaseRequest
// with only the login (gumi, token), with no player or bundle. BF_SHOP on and no native offer
// on sale: the C++ response byte for byte and its log (request absent from the table).
// A native offer on sale: a rejection from the service, in the request's language, never
// "Something went wrong".
func TestFrameBundlePurchase(t *testing.T) {
	f := newFixture(t)
	Enable(f.s)
	var logs bytes.Buffer
	handlers.SetLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { handlers.SetLogger(quiet) })
	frame := `{"IKqx1Cn9":[{"iN7buP2h":"G1","iN7buP1i":"tok"}]}`
	send := func(id, key, body, lang string) string {
		resp := handlers.Handle(handlers.WithRequestLanguage(ctx, lang), handlers.NewSession("s"), envelope(id, key, body))
		return string(packets.Marshal(&resp))
	}
	cpp := func(id string) string {
		return `{"F4q6i9xe":{"Hhgi79M1":"` + id + `","aV6cLn3v":"---"},"b5PH6mZa":{"3e9aGpus":1,"iPD12YCr":6,` +
			`"ZC0msu2L":"This feature isn't available on this server yet. Returning to Home.","zcJeTx18":""}}`
	}
	refused := func(id, msg string) string {
		return `{"F4q6i9xe":{"Hhgi79M1":"` + id + `","aV6cLn3v":"---"},"b5PH6mZa":{"3e9aGpus":1,"iPD12YCr":6,` +
			`"ZC0msu2L":"` + msg + `","zcJeTx18":""}}`
	}
	closed := func(step string) {
		t.Helper()
		logs.Reset()
		if got := send("D3gyT3b3", "a8pE3x39", frame, "en"); got != cpp("D3gyT3b3") {
			t.Errorf("%s: BundlePurchase\n%s\nwant (C++)\n%s", step, got, cpp("D3gyT3b3"))
		}
		if got := send("swarOb4u", "GeJa9uTe", "{"+f.login+"}", "en"); got != cpp("swarOb4u") {
			t.Errorf("%s: BundleCategoryRefresh\n%s", step, got)
		}
		if !strings.Contains(logs.String(), "Unsupported request D3gyT3b3 — no handler registered") ||
			!strings.Contains(logs.String(), "Unsupported request swarOb4u — no handler registered") {
			t.Errorf("%s: C++ log expected:\n%s", step, logs.String())
		}
	}

	closed("no offer")
	// An offer of the page only, a native offer as a draft, in a draft category, or suspended:
	// nothing is on sale on the native channel.
	page, err := f.s.SaveOffer(ctx, admin, 0, 0, shopsvc.OfferInput{TitleEN: "Page", Rewards: []shopsvc.Line{{Type: "zel", Count: 1}}, Always: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetOfferState(ctx, admin, page.ID, shopsvc.StateActive); err != nil {
		t.Fatal(err)
	}
	draft, _ := f.s.SaveCategory(ctx, admin, 0, shopsvc.CategoryInput{TitleEN: "Draft", Image: "bundleshop/banner_EvoMat.png"})
	native := shopsvc.OfferInput{CategoryID: draft.ID, Channels: shopsvc.ChannelNative, TitleEN: "Zel bag",
		Image: "bundle/chest_thum.png", Rewards: []shopsvc.Line{{Type: "zel", Count: 5000}}, Always: true}
	o, err := f.s.SaveOffer(ctx, admin, 0, 0, native)
	if err != nil {
		t.Fatal(err)
	}
	closed("page offer, native one in draft")
	if _, err := f.s.SetOfferState(ctx, admin, o.ID, shopsvc.StateActive); err != nil {
		t.Fatal(err)
	}
	closed("native offer of a draft category")

	// A native offer on sale: served; the "frame" request is rejected cleanly.
	id := f.sellNative(t, 0)
	logs.Reset()
	if got := send("D3gyT3b3", "a8pE3x39", frame, "en"); got != refused("D3gyT3b3", "Unknown player. Reopen the shop from the game.") {
		t.Errorf("offer on sale, request from the frame:\n%s", got)
	}
	if got := send("D3gyT3b3", "a8pE3x39", frame, "fr"); got != refused("D3gyT3b3", "Joueur inconnu. Rouvrez la boutique depuis le jeu.") {
		t.Errorf("in French:\n%s", got)
	}
	if strings.Contains(logs.String(), "no handler registered") {
		t.Errorf("served, but log of a missing request:\n%s", logs.String())
	}
	// Unreadable body: the session (as for any request), not "Something went wrong";
	// unknown or unreadable bundle, player missing from the database: a rejection from the service.
	if got := send("D3gyT3b3", "a8pE3x39", "not JSON", "en"); strings.Contains(got, "Something went wrong") || !strings.Contains(got, "Your session has expired") {
		t.Errorf("unreadable body:\n%s", got)
	}
	stranger := `{"IKqx1Cn9":[{"h7eY3sAK":"P9","iN7buP2h":"G1","iN7buP1i":"tok"}],"K72eC4nz":[{"j10diyl9":"` + itoa(id) + `"}]}`
	for body, msg := range map[string]string{
		"{" + f.login + `,"K72eC4nz":[{"j10diyl9":"abc"}]}`:    "This offer is no longer on sale.",
		"{" + f.login + `,"K72eC4nz":[{"j10diyl9":"999001"}]}`: "This offer is no longer on sale.",
		stranger: "Unknown player. Reopen the shop from the game.",
	} {
		if got := send("D3gyT3b3", "a8pE3x39", body, "en"); got != refused("D3gyT3b3", msg) {
			t.Errorf("%s:\n%s", body, got)
		}
	}
	// And the normal purchase goes through the dispatcher.
	if got := send("D3gyT3b3", "a8pE3x39", "{"+f.login+`,"K72eC4nz":[{"j10diyl9":"`+itoa(id)+`"}]}`, "en"); strings.Contains(got, "b5PH6mZa") {
		t.Errorf("purchase rejected:\n%s", got)
	}
	// The archived category: nothing on sale any more, the C++ again.
	mustExec(t, f.d, "UPDATE shop_categories SET state = 'archived';")
	closed("archived category")
}
