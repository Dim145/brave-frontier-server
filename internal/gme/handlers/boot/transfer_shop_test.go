package boot

// Go extension (shop, batch B5, docs/web/shop.md § 9): the Gems button of the patched
// client --shop, a TransferCodeIssue with the password "#shop" (or "#boutique", that of the
// clients built before 2026-12-06: both open the page, with the same response).

import (
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/playeraccount"
)

var shopURLRe = regexp.MustCompile(`^\{"6FrKacq7":\[\{"Kn51uR4Y":"5EdKHavF"\}\],"IKqx1Cn9":\[\{"LZ2PfNm4":"","4WSu1irc":"",` +
	`"iyJH5k6p":"http://10\.0\.2\.2:9960/bf/web/shop\?t=([0-9a-f]{64})"\}\]\}$`)

func TestTransferCodeIssueShopPage(t *testing.T) {
	for _, pw := range []string{playeraccount.ShopPassword, playeraccount.ShopPasswordLegacy} {
		t.Run(pw, func(t *testing.T) { checkShopPage(t, pw) })
	}
}

func checkShopPage(t *testing.T, password string) {
	c := useEmptyCache(t)
	c.ServerConfig().RequireSessionToken = true
	c.ServerConfig().TransferPbkdf2Iterations = 1000
	d := newTestDB(t)
	freezeClock(t, 1_800_000_000)
	t.Cleanup(func() { playeraccount.SetPageBase("", ""); playeraccount.SetShopPage(false) })
	playeraccount.SetPageBase("", "")
	old := insertPlayer(t, d, "uOld", "gOld")
	shopBody := transferBody(old, `,"4WSu1irc":"`+password+`"`)

	// Shop page not declared (BF_SHOP=false, or a server that does not serve it): today's
	// rejection, that of the C++ (password outside the rule), and nothing in the database.
	playeraccount.SetShopPage(false)
	res, err := callHost(t, TransferCodeIssue, "10.0.2.2:9960", shopBody)
	expectRefusal(t, res, err, kBadPasswordMessage)
	for _, q := range []string{"SELECT COUNT(*) FROM account_page_tokens;", "SELECT COUNT(*) FROM account_transfer_codes;",
		"SELECT COUNT(*) FROM account_transfer_attempts;"} {
		if n := scalar(t, d, q); n != 0 {
			t.Errorf("page disabled: %s -> %d", q, n)
		}
	}

	// Page served: the shop address, with a token for the player's Account page; no code nor
	// counted issue, and an empty password in the response.
	playeraccount.SetShopPage(true)
	res, err = callHost(t, TransferCodeIssue, "10.0.2.2:9960", shopBody)
	if err != nil || res.IsError() {
		t.Fatalf("boutique: %+v %v", res, err)
	}
	m := shopURLRe.FindStringSubmatch(res.SuccessJSON)
	if m == nil {
		t.Fatalf("response: %s", res.SuccessJSON)
	}
	if user, err := playeraccount.PageUser(ctx, d, m[1], 1_800_000_000); user != "uOld" || err != nil {
		t.Fatalf("jeton: %q %v", user, err)
	}
	if user, _ := playeraccount.PageUser(ctx, d, m[1], 1_800_000_000+playeraccount.PageTokenSeconds); user != "" {
		t.Errorf("token still valid after %d s", playeraccount.PageTokenSeconds)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM account_transfer_codes;"); n != 0 {
		t.Errorf("%d code(s) issued", n)
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM account_transfer_attempts;"); n != 0 {
		t.Errorf("%d attempt(s) counted", n)
	}

	// The shop tokens and the Account page tokens are the same: five live per player.
	for i := 0; i < 6; i++ {
		body := shopBody
		if i%2 == 1 {
			body = transferBody(old, `,"4WSu1irc":""`)
		}
		if res, err := callHost(t, TransferCodeIssue, "10.0.2.2:9960", body); err != nil || res.IsError() {
			t.Fatalf("page %d: %+v %v", i, res, err)
		}
	}
	if n := scalar(t, d, "SELECT COUNT(*) FROM account_page_tokens WHERE user_id = 'uOld';"); n != playeraccount.MaxPageTokens {
		t.Errorf("%d live tokens", n)
	}

	// The other paths do not change: empty password, Account page; real password, a code; a
	// password close to "#shop" or "#boutique", the original rejection.
	res, _ = callHost(t, TransferCodeIssue, "10.0.2.2:9960", transferBody(old, `,"4WSu1irc":""`))
	if !strings.Contains(res.SuccessJSON, `"iyJH5k6p":"http://10.0.2.2:9960/bf/web/account?t=`) {
		t.Errorf("page Account: %s", res.SuccessJSON)
	}
	issued := success(t, TransferCodeIssue, transferBody(old, `,"4WSu1irc":"pass1234"`))
	if code := first(t, issued, "IKqx1Cn9")["LZ2PfNm4"].(string); len(code) != 10 {
		t.Errorf("code: %q", code)
	}
	for _, p := range []string{"#Boutique", "#boutique ", " #boutique", "boutique", "#boutiques", "#Shop", " #shop", "#shop ", "#shops"} {
		res, err = callHost(t, TransferCodeIssue, "10.0.2.2:9960", transferBody(old, `,"4WSu1irc":"`+p+`"`))
		if p == "boutique" {
			// 8 letters: a real transfer password, a code.
			if err != nil || res.IsError() || !strings.Contains(res.SuccessJSON, `"4WSu1irc":"boutique"`) {
				t.Errorf("%q: %+v %v", p, res, err)
			}
			continue
		}
		expectRefusal(t, res, err, kBadPasswordMessage)
	}

	// Base of the address: that of the Account page (BF_WEB_BASE_URL, then BF_PUBLIC_HOST, then
	// the requested host); without a usable base, the server error.
	playeraccount.SetPageBase("https://bf.example.com/jeu", "192.0.2.23:9960")
	res, _ = callHost(t, TransferCodeIssue, "10.0.2.2:9960", shopBody)
	if !strings.Contains(res.SuccessJSON, `"iyJH5k6p":"https://bf.example.com/jeu/bf/web/shop?t=`) {
		t.Errorf("BF_WEB_BASE_URL: %s", res.SuccessJSON)
	}
	playeraccount.SetPageBase("", "")
	res, err = callHost(t, TransferCodeIssue, "", shopBody)
	expectRefusal(t, res, err, kServerErrorMessage)

	// Without a session: the original rejection, before the shop.
	res, err = callHost(t, TransferCodeIssue, "10.0.2.2:9960", `{"IKqx1Cn9":[{"iN7buP2h":"unknown","4WSu1irc":"`+password+`"}]}`)
	expectRefusal(t, res, err, kNoSessionMessage)
	fresh := insertGumi(t, d, "gNoPlayer")
	res, err = callHost(t, TransferCodeIssue, "10.0.2.2:9960", transferBody(fresh, `,"4WSu1irc":"`+password+`"`))
	expectRefusal(t, res, err, kNoSessionMessage)
}
