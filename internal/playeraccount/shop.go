package playeraccount

import "sync/atomic"

// Gems button of the --shop patched client (Go extension, batch B5 of the shop,
// docs/web/shop.md § 9, docs/accounts-client.md § 9). The Gems button of the Shop menu
// sends, like the Account button of --accounts, a TransferCodeIssue, but with the password
// ShopPassword. The response carries the address of the shop page (/bf/web/shop, batch
// B3), with an Account page token (NewPageToken): the shop page already authenticates
// with these tokens (same player, same lifetime, same revocation on transfer).
const (
	// ShopPassword is the password the patched client sets. The client does not let "#"
	// be typed in a field (filterText, mode 4): no typed password equals it, and the rule
	// for transfer passwords (account.ValidTransferPassword: 4 to 12 letters or digits)
	// rejects it, which the server does when the page is not served.
	ShopPassword = "#shop"
	// ShopPasswordLegacy is the password the --shop clients built before 2026-12-06 set. It
	// opens the shop page too, for good (there is no end date: those APKs stay installed).
	ShopPasswordLegacy = "#boutique"
	// ShopPagePath is the path of the shop page, under the base of its address
	// (internal/server.ShopPagePath).
	ShopPagePath = "/bf/web/shop"
)

// shopPageOn: is the shop page served? Disabled by default: a server that does not
// declare it (SetShopPage) rejects "#shop" and "#boutique" like the C++.
var shopPageOn atomic.Bool

// SetShopPage sets, at startup, whether the shop page is served (BF_SHOP and a database:
// server.Deps.Shop not nil).
func SetShopPage(on bool) { shopPageOn.Store(on) }

// IsShopPassword reports whether password is one of the shop passwords (ShopPassword, or
// ShopPasswordLegacy of the older clients).
func IsShopPassword(password string) bool {
	return password == ShopPassword || password == ShopPasswordLegacy
}

// ShopPageEnabled reports whether the shop page is served.
func ShopPageEnabled() bool { return shopPageOn.Load() }

// ShopPageURL returns the absolute address of the shop page for an Account page token,
// <base>/bf/web/shop?t=<token>.
func ShopPageURL(base, token string) string { return base + ShopPagePath + "?t=" + token }
