package shop

// The native channel (batch B4, docs/web/shop.md § 7): the bundles of the Shop menu of
// the Global client, paid in gems or free, without a patch. Compatible addition to the
// batch B1 API: NativeBundleID, ParseNativeBundleID, NativeIcon, NativeImageName,
// Service.NativeBlocks, Service.BuyNative; nothing else changes.
//
// The offer version lives in the bundle id (j10diyl9 = offer × 1000 + version mod 1000):
// the client sends back only this id (BundlePurchaseRequest), and the player saw the price
// and content of this version ("Do you want to buy this bundle for %d Gems?"). Reloading
// the version at purchase time would make them pay a price or receive content they did not
// see; a changed version is rejected (offer_changed) and returning to the home screen sends
// them the up-to-date list.

import (
	"context"
	"math"
	"strconv"
	"strings"

	"bfserver/internal/admincore"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// NativeVersions: a bundle id carries the version modulo this number.
const NativeVersions = 1000

// MaxNativeOfferID is the largest offer that fits in a bundle id (a client int32,
// CommonUtils::StrToInt).
const MaxNativeOfferID = (math.MaxInt32 - (NativeVersions - 1)) / NativeVersions

// NativeHorizon is the end sent for an "always" offer and for every category (one year
// after the response). A category's end is never that of its offers:
// ShopTopScene::updateEvent would send BundleCategoryRefresh every two seconds as long as it
// is past by the phone's clock, and an empty list is not cleared on the client (its parser
// only clears at the first key of the first object). Each bundle carries its own end
// (u3bDi9sT, SzV0Nps7): the client shows it as expired, and the purchase is rejected
// outside the period.
const NativeHorizon = 365 * 24 * 3600

// DefaultNativeIcon is the icon of a bundle without an icon: a file of /bundle/ in the game
// content, which the client uses itself (BundlePurchaseInfoScene).
const DefaultNativeIcon = "chest_thum.png"

// UnlimitedNativeRemaining is the "purchases left" of an offer with neither limit nor stock.
const UnlimitedNativeRemaining = 999

// NativeBundleID returns the bundle id of an offer at a version (0 if the offer does not
// fit in an int32).
func NativeBundleID(offerID, version int64) int64 {
	if offerID <= 0 || offerID > MaxNativeOfferID {
		return 0
	}
	v := version % NativeVersions
	if v < 0 {
		v += NativeVersions
	}
	return offerID*NativeVersions + v
}

// ParseNativeBundleID returns the offer and its version modulo NativeVersions; false for an
// id that is not one.
func ParseNativeBundleID(id int64) (offerID, versionMod int64, ok bool) {
	if id < NativeVersions || id > math.MaxInt32 {
		return 0, 0, false
	}
	return id / NativeVersions, id % NativeVersions, true
}

// NativeImageName returns a native image as the client looks for it: the file NAME only.
// The client stores the game files flat, by name (files/ of the package: banner_EvoMat.png,
// chest_thum.png…), and CommonUtils::getTextureForResource looks for this name; a path
// ("/bundleshop/…") is not found there, and the image stays empty (seen on the emulator on
// 2026-11-14). The admin may enter the content path ("bundleshop/banner_EvoMat.png",
// checkable in the dump): only the name is sent.
func NativeImageName(image string) string {
	image = strings.TrimSpace(image)
	if i := strings.LastIndexByte(image, '/'); i >= 0 {
		image = image[i+1:]
	}
	return image
}

// NativeIcon returns a bundle's icon as the client requests it: a file name
// (BundlePurchaseScene::downloadFiles requests it under "/bundle/"); "bundle/x.png" gives
// "x.png"; empty: DefaultNativeIcon.
func NativeIcon(icon string) string {
	if icon = NativeImageName(icon); icon == "" {
		return DefaultNativeIcon
	}
	return icon
}

// nativeClock is the up-to-date client's clock (time module, a private study § 3)
// minus Unix time: the offset of the server's time zone east of UTC, read at launch by
// getServerTimeZone.php. Replaceable by tests.
var nativeClock = func() int64 {
	_, off := gme.ZoneAbbrev(gme.UnixNow())
	return int64(off)
}

// nativeDate returns a bundle's date ("2006-01-02 15:04:05") as the client reads it back.
// BundlePacksInfo::getTimeLeft computes mktime(date) − client clock, mktime in the phone's
// time. The up-to-date client sets its clock to the server's wall time (time + server time
// zone offset): the date is therefore sent in Paris time, shifted by this offset, and the
// countdown is right on a phone set to Paris time (off by the time difference elsewhere).
//
// Limit (intended deviation E44, 2026-11-21): a client without the time module keeps the
// clock of the original game, time − 8 h (ServerTimeInfo::onNetworkRequestComplete,
// 0x1cd72b0, SERVER_TIME − 0x7080); its countdown counts 8 h + offset too many (8 h with
// TZ=UTC, 9 h in winter in Paris). The server does not tell clients apart. Before
// 2026-11-21, the date was sent 8 h earlier (seen on the emulator on 2026-11-14: without
// this shift, "365D 07H" instead of "364D 23H" for the old client).
func nativeDate(unix int64) string {
	return ParisTime(unix + nativeClock()).Format("2006-01-02 15:04:05")
}

// NativeBlocks returns the three native bundle blocks for a player (7itHlDro, K72eC4nz,
// yT8fs6jL), from Catalog(…, ChannelNative): the open native offers, by active category.
// lang: the language of names and descriptions ("fr": the offer's French if it exists);
// empty: the player's (X14). No open offer: empty blocks, which the responses do not write
// (identical to the C++). An unknown player also gives empty blocks.
func (s *Service) NativeBlocks(ctx context.Context, userID, lang string) (packets.BundleBlocks, error) {
	var out packets.BundleBlocks
	cat, err := s.Catalog(ctx, userID, ChannelNative)
	if AsRefusal(err) != nil {
		return out, nil
	}
	if err != nil || cat.Empty() {
		return out, err
	}
	if lang == "" {
		lang = cat.Player.Language
	}
	now := cat.Now
	for _, sec := range cat.Sections {
		var ids []string
		start := now
		for i := range sec.Offers {
			v := &sec.Offers[i]
			id := NativeBundleID(v.ID, v.Version)
			if id == 0 {
				continue
			}
			ids = append(ids, strconv.FormatInt(id, 10))
			begin, end := now, now+NativeHorizon
			if !v.Always {
				begin, end = v.Period.Start, v.Period.End
			}
			start = min(start, begin)
			left := v.Left
			if left == Unlimited || left > UnlimitedNativeRemaining {
				left = UnlimitedNativeRemaining
			}
			out.Packs = append(out.Packs, packets.BundlePack{
				ID: id, Name: v.Title(lang), Desc: v.Text(lang), Order: v.SortOrder,
				Start: nativeDate(begin), End: nativeDate(end),
				Cost: gemsIn(v.Cost), Image: NativeImageName(v.Image), Icon: NativeIcon(v.Icon),
				TimeLeft:  min(max(end-now, 1), math.MaxInt32),
				Remaining: max(left, 0),
			})
			for _, l := range v.Rewards {
				k, ok := admincore.FindGiftKind(l.Type)
				if !ok || !NativeRewardType(l.Type) {
					continue
				}
				item, _ := atoi(l.ID)
				param := ""
				if l.Param != 0 {
					param = strconv.FormatInt(int64(l.Param), 10)
				}
				out.Items = append(out.Items, packets.BundlePackItem{BundleID: id, Type: int64(k.Code), ItemID: item,
					Qty: l.Count, Param: param})
			}
		}
		if len(ids) == 0 {
			continue
		}
		out.Categories = append(out.Categories, packets.BundleCategory{
			ID: strconv.FormatInt(sec.Category.ID, 10), Image: NativeImageName(sec.Category.Image),
			Order: sec.Category.SortOrder, BundleIDs: strings.Join(ids, ","),
			Start: start, End: now + NativeHorizon,
		})
	}
	return out, nil
}

// NativeOpen reports whether a native offer is on sale at this instant, for at least one
// player: active, sold on the native channel, in an active category, within one of its
// periods (or "always"); the minimum level and Sandbox mode, specific to each player, do
// not count. False: the native channel has nothing to serve, and its two requests follow
// the C++ path (identical by construction, docs/web/shop.md § 7). It runs Catalog's
// queries, no others.
func (s *Service) NativeOpen(ctx context.Context) (open bool, err error) {
	defer db.Recover(&err)
	offers, err := loadOffers(ctx, s.db, true)
	if err != nil || len(offers) == 0 {
		return false, err
	}
	cats, err := loadCategories(ctx, s.db)
	if err != nil {
		return false, err
	}
	active := map[int64]bool{}
	for _, c := range cats {
		active[c.ID] = c.State == CategoryActive
	}
	now := s.unixNow()
	for i := range offers {
		o := &offers[i]
		if !o.HasChannel(ChannelNative) || o.CategoryID == 0 || !active[o.CategoryID] {
			continue
		}
		if _, ok := o.OpenPeriod(now); ok {
			return true, nil
		}
	}
	return false, nil
}

// BuyNative buys a native bundle (BundlePurchase): the offer and its version from the
// bundle id, quantity 1, native channel, replay token NativeRequestKey(requestTag) (the
// request's client_id: the same on resend). Replay comes first: a resend returns the
// original purchase even if the offer has changed since. A version that no longer matches:
// offer_changed. An empty RequestTag: bad_request.
func (s *Service) BuyNative(ctx context.Context, userID string, bundleID int64, requestTag string) (Purchase, error) {
	if requestTag == "" {
		err := refuse(RefuseBadRequest, tr.N("native request without client_id"))
		s.log.Info("Shop: user "+userID+" refused for bundle "+itoa(bundleID), "rejection", err.Error())
		return Purchase{}, err
	}
	offerID, versionMod, ok := ParseNativeBundleID(bundleID)
	// Version 0: no offer version (they start at 1); Buy then returns the original purchase of
	// a resend, otherwise the offer's rejection (unknown, closed or changed).
	version := int64(0)
	if ok {
		o, err := s.Offer(ctx, offerID)
		switch {
		case err == nil && o.Version%NativeVersions == versionMod:
			version = o.Version
		case err != nil && err != ErrNoOffer:
			return Purchase{}, err
		}
	}
	return s.Buy(ctx, BuyRequest{UserID: userID, OfferID: offerID, Version: version, Quantity: 1,
		Channel: ChannelNative, RequestKey: NativeRequestKey(requestTag)})
}
