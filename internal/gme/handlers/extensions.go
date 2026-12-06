package handlers

// Go extension: the game requests that the C++ server does not register and that an extension
// serves (docs/intended-deviations.md). They live outside the C++ table (registry_table.go, which must
// remain the one of GmeControllerHandlers.cpp) and are served only once registered by
// RegisterExtension (at startup, when the extension's switch allows it), and when their
// condition says so, request by request. Otherwise, they follow the C++ path byte for byte:
// id missing from the table, ReturnToGame and "This feature isn't available on this server
// yet. Returning to Home.", same logs and same dump ("unsupported").
//
// X15 (shop, batch B4, docs/web/shop.md § 7): BundlePurchase and BundleCategoryRefresh,
// the native bundles of the Shop menu, registered by internal/gme/handlers/shop (BF_SHOP) and
// served only when a native offer is on sale (otherwise: the C++ byte for byte).

import (
	"context"
	"fmt"
	"sync/atomic"

	"bfserver/internal/packets"
)

// extensionRegistry lists the extension requests, (id, name, AES key) like the C++ table;
// the pairs come from internal/protocol (analysis/global_requests.tsv).
var extensionRegistry = [...]Entry{
	{"D3gyT3b3", "BundlePurchase", "a8pE3x39"},        // X15, BundlePurchaseRequest
	{"swarOb4u", "BundleCategoryRefresh", "GeJa9uTe"}, // X15, BundleCategoryRefreshRequest
	{"jVRl14IS", "SGChatLogInfoList", "sxdFrtRW"},     // X18, SGChatLogInfoListRequest (guild raids)
	{"8b6DKiqz", "GuilldBattleMove", "b8akzyk1"},      // X18, GuilldBattleMoveRequest (moving on the map)
	{"5710Dkla", "GRGuardianDetail", "f89a2kd7"},      // X18, GRGuardianDetail (guardian HP after a disconnection)
}

var (
	extByID    = map[string]int{}       // id -> index in extensionRegistry
	extByName  = map[string]int{}       // name -> index
	extensions = map[string]extension{} // registered, by name (under regMu)
)

// init checks against registry itself (the C++ table's indexes by hash and by name are
// filled in another init, whose order is not guaranteed here).
func init() {
	for i, e := range extensionRegistry {
		for _, c := range registry {
			if hash(c.ID) == hash(e.ID) || c.Name == e.Name {
				panic(fmt.Sprintf("handlers: extension %s (%s) overlaps the C++ request %s (%s)", e.ID, e.Name, c.ID, c.Name))
			}
		}
		extByID[e.ID] = i
		extByName[e.Name] = i
	}
}

// extension is a registered extension request: its handler, and the condition that makes it
// served at the moment (nil: always).
type extension struct {
	fn   Func
	open func() bool
}

// RegisterExtension registers an extension request (by its name); a nil fn removes it. open
// says, on each request, whether it is served at that moment (nil: always): false, it follows
// the C++ path, as if it were not registered. A name that is not an extension panics.
func RegisterExtension(name string, fn Func, open func() bool) {
	if _, ok := extByName[name]; !ok {
		panic("handlers.RegisterExtension: unknown extension: " + name)
	}
	regMu.Lock()
	defer regMu.Unlock()
	if fn == nil {
		delete(extensions, name)
		return
	}
	extensions[name] = extension{fn: fn, open: open}
}

// ExtensionEntries returns the extension requests, open or not.
func ExtensionEntries() []Entry { return append([]Entry(nil), extensionRegistry[:]...) }

// OpenExtensions returns the names of the registered extension requests (served or not at
// that moment, depending on their condition).
func OpenExtensions() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	var out []string
	for _, e := range extensionRegistry {
		if _, ok := extensions[e.Name]; ok {
			out = append(out, e.Name)
		}
	}
	return out
}

// extensionHandler returns the registered extension request, served at that moment, that
// carries exactly this id (no dispatch by hash: that is a quirk of the C++ switch, which
// nothing requires reproducing here). The condition is evaluated outside the lock.
func extensionHandler(cmd string) (Entry, Func, bool) {
	i, ok := extByID[cmd]
	if !ok {
		return Entry{}, nil, false
	}
	regMu.RLock()
	ext, ok := extensions[extensionRegistry[i].Name]
	regMu.RUnlock()
	if !ok || (ext.open != nil && !ext.open()) {
		return Entry{}, nil, false
	}
	return extensionRegistry[i], ext.fn, true
}

// NativeBundlesFunc returns the native bundle blocks of a player (X15, batch B4); empty blocks
// when they have no open native offer.
type NativeBundlesFunc func(ctx context.Context, userID string) (packets.BundleBlocks, error)

var nativeBundles atomic.Pointer[NativeBundlesFunc]

// SetNativeBundles sets the source of the native bundle blocks that UserInfo and HomeInfo add
// to their response; nil (default, BF_SHOP disabled): no block.
func SetNativeBundles(fn NativeBundlesFunc) {
	if fn == nil {
		nativeBundles.Store(nil)
		return
	}
	nativeBundles.Store(&fn)
}

// InjectNativeBundles returns body (a UserInfo or HomeInfo response) with the player's native
// bundle blocks at the end, when they have some. Without a source (BF_SHOP disabled), without
// an open native offer, or if the shop does not answer (the error is logged: login and the
// home screen do not depend on it), body as is.
func InjectNativeBundles(ctx context.Context, userID, body string) string {
	p := nativeBundles.Load()
	if p == nil {
		return body
	}
	blocks, err := (*p)(ctx, userID)
	if err != nil {
		Logger().Error("Shop: native bundles unavailable", "player", userID, "error", err)
		return body
	}
	if blocks.Empty() {
		return body
	}
	out, ok := packets.InjectBundleBlocks(body, &blocks)
	if !ok {
		Logger().Error("Shop: native bundles not injected (response is not an object)", "player", userID)
		return body
	}
	Logger().Info("Shop: native bundles sent", "player", userID, "categories", len(blocks.Categories),
		"bundles", len(blocks.Packs))
	return out
}
