// Package shop serves the shop's native channel (extension X15, batch B4,
// docs/web/shop.md § 7): the bundles of the Global client's Shop menu, paid with gems or
// free, without patching the client.
//
//   - BundlePurchase (D3gyT3b3, BundlePurchaseRequest): buying a bundle;
//   - BundleCategoryRefresh (swarOb4u): the up-to-date blocks;
//   - the blocks 7itHlDro, K72eC4nz and yT8fs6jL in UserInfo and HomeInfo
//     (handlers.SetNativeBundles).
//
// None of this exists in the C++ server: these requests answer "feature unavailable" there.
// Everything registers through Enable, at startup, when BF_SHOP is on. Faithful by construction:
// with no native offer on sale, both requests follow the C++ path byte for byte (Enable), and a
// player with no native offer open to them receives no block; likewise with BF_SHOP disabled.
// An invalid request (unreadable body, missing player) receives a rejection from the service, in
// the request's language, never "Something went wrong".
package shop

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/i18n"
	"bfserver/internal/packets"
	shopsvc "bfserver/internal/shop"
)

var service *shopsvc.Service

// Enable opens the native channel on this service (BF_SHOP on); nil closes it (both
// requests become absent again, no more blocks). Call it at startup, before serving.
//
// Faithful by construction: both requests are served only if a native offer is on sale at
// that moment, for at least one player (Service.NativeOpen, reloaded on each request).
// Otherwise they follow the C++ path byte for byte (response, logs, flush), BF_SHOP on
// or not: with no native offer, the server serves nothing more than the C++ server. The blocks
// already follow this rule, player by player (no block with no offer open to them).
func Enable(s *shopsvc.Service) {
	service = s
	if s == nil {
		handlers.RegisterExtension("BundlePurchase", nil, nil)
		handlers.RegisterExtension("BundleCategoryRefresh", nil, nil)
		handlers.SetNativeBundles(nil)
		return
	}
	open := func() bool {
		ok, err := s.NativeOpen(context.Background())
		if err != nil {
			// The database does not respond: the C++ path, rather than a half-read purchase.
			handlers.Logger().Error("Shop: native channel state unavailable", "error", err)
			return false
		}
		return ok
	}
	handlers.RegisterExtension("BundlePurchase", BundlePurchase, open)
	handlers.RegisterExtension("BundleCategoryRefresh", BundleCategoryRefresh, open)
	handlers.SetNativeBundles(func(ctx context.Context, userID string) (packets.BundleBlocks, error) {
		return s.NativeBlocks(ctx, userID, requestLanguage(ctx))
	})
}

// requestLanguage returns the request's language (Accept-Language, X14), "en" or "fr"…; empty
// without a header (the service then uses the player's).
func requestLanguage(ctx context.Context) string {
	return gme.NormalizeLanguage(handlers.RequestLanguage(ctx))
}

// identity returns the request's player (gme::getUserIdentity). An unknown or expired session
// stays a session error ("Your session has expired…", as for any request), a database
// error stays a server error; the rest (unreadable body, player missing from the request or
// from the database) is an invalid request: refused, the service's rejection to show
// (player_not_found), never "Something went wrong".
func identity(ctx context.Context, name, body string) (who gme.UserIdentity, refused *shopsvc.Refusal, err error) {
	var req packets.HomeInfoReq // IKqx1Cn9 only: the rest is ignored
	_ = handlers.ReadRequest(name, body, &req)
	res, err := gme.GetUserIdentity(ctx, handlers.TheDb(), req.LoginInfo, false, false)
	if err == nil {
		who, err = res.NonEmpty()
	}
	var session handlers.SessionFailure
	var dbErr *db.Error
	switch {
	case err == nil:
		return who, nil, nil
	case errors.As(err, &session) && session.IsSessionError(), errors.As(err, &dbErr):
		return who, nil, err
	}
	// The detail is for the logs: the request's error, not a text of the catalogs.
	return who, &shopsvc.Refusal{Code: shopsvc.RefusePlayer, Detail: i18n.Msg{ID: name + ": " + err.Error()}}, nil
}

// refusal is a service rejection shown to the player, in the request's language (otherwise the
// player's if known), then a return to the home screen.
func refusal(ctx context.Context, s *shopsvc.Service, userID string, r *shopsvc.Refusal, detail string) handlers.HandleResult {
	lang := requestLanguage(ctx)
	if lang == "" && userID != "" {
		if p, err := s.Player(ctx, userID); err == nil {
			lang = p.Language
		}
	}
	return handlers.RefuseToHome(r.Text(lang), detail+" : "+r.Detail.String())
}

// bundleID returns K72eC4nz[0].j10diyl9 of BundlePurchaseRequest::createBody (JsonNode::addParam,
// an integer), as a string or a number; 0 if missing.
func bundleID(body string) int64 {
	var req struct {
		Bundles []map[string]json.RawMessage `json:"K72eC4nz"`
	}
	if json.Unmarshal([]byte(body), &req) != nil || len(req.Bundles) == 0 {
		return 0
	}
	raw := strings.TrimSpace(string(req.Bundles[0]["j10diyl9"]))
	raw = strings.Trim(raw, `"`)
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// BundlePurchase handles the purchase of a native bundle. The client has already checked what
// it can show ("sold out", "expired", "Insufficient Gems"); the service redoes everything in a
// transaction (shop.BuyNative: replay by client_id, version carried by the id).
//   - Success, or resend of a completed purchase: team_info (header gems and gifts) and the
//     up-to-date blocks; the client shows "Bundle Purchase Successful" and the Presents button.
//   - Rejected (sold out in the meantime, limit reached on another device, gems spent
//     elsewhere, offer changed or closed…): the service's text in the player's language, and
//     return to the home screen (RefuseToHome); HomeInfo sends the up-to-date list there.
func BundlePurchase(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	// The tag of THIS request (the context, not the shared session: review 127, 3-9).
	tag := handlers.RequestTag(ctx)
	s := service
	if s == nil {
		return handlers.Error("Shop is closed"), nil
	}
	id := bundleID(body)
	detail := "bundle " + strconv.FormatInt(id, 10)
	who, invalid, err := identity(ctx, "BundlePurchase", body)
	switch {
	case err != nil:
		return handlers.HandleResult{}, err
	case invalid != nil:
		return refusal(ctx, s, "", invalid, detail), nil
	}
	if _, err := s.BuyNative(ctx, who.UserID, id, tag); err != nil {
		if r := shopsvc.AsRefusal(err); r != nil {
			return refusal(ctx, s, who.UserID, r, detail), nil
		}
		return handlers.HandleResult{}, err
	}
	team, err := gme.GetTeamInfo(ctx, handlers.TheDb(), who)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	info, err := team.NonEmpty()
	if err != nil {
		return handlers.HandleResult{}, err
	}
	blocks, err := s.NativeBlocks(ctx, who.UserID, requestLanguage(ctx))
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.Success(packets.TeamInfoWithBundles(&info, &blocks)), nil
}

// BundleCategoryRefresh returns the up-to-date blocks (sent by ShopTopScene::updateEvent when
// the end of a category has passed on the phone's clock; it then reloads the menu). With no
// native offer open: "{}" (the client then keeps its list, which no empty block erases).
func BundleCategoryRefresh(ctx context.Context, session *handlers.Session, body string) (handlers.HandleResult, error) {
	s := service
	if s == nil {
		return handlers.Error("Shop is closed"), nil
	}
	who, invalid, err := identity(ctx, "BundleCategoryRefresh", body)
	switch {
	case err != nil:
		return handlers.HandleResult{}, err
	case invalid != nil:
		return refusal(ctx, s, "", invalid, "BundleCategoryRefresh"), nil
	}
	blocks, err := s.NativeBlocks(ctx, who.UserID, requestLanguage(ctx))
	if err != nil {
		return handlers.HandleResult{}, err
	}
	out, _ := packets.InjectBundleBlocks("{}", &blocks)
	return handlers.Success(out), nil
}
