package shop

// The offer model (docs/web/shop.md § 3) and its validation, checked on save and on
// every purchase.

import (
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/admincore"
	"bfserver/internal/archive"
	"bfserver/internal/i18n"
)

// Line is a "what you get" (Rewards) or "cost" (Cost) line of an offer. In a purchase
// (Purchase), the lines are the totals, quantity included.
type Line struct {
	Type  string `json:"type"`            // see RewardTypes and CostTypes
	ID    string `json:"id,omitempty"`    // unit, item, key, event token… depending on the type
	Count int64  `json:"count"`           // quantity, or slots for an expansion
	Param int32  `json:"param,omitempty"` // extra skill of a received unit (unit_extra_skill)
}

// Expansions: contents applied directly within the ShopUse caps, without going through
// the Presents box (Count: the slots added).
const (
	ExpandUnitBox = "unit_box" // unit slots (user_info.max_unit_count)
	ExpandItemBox = "item_box" // item slots (user_info.max_warehouse_count)
	ExpandFriends = "friend"   // friend slots (user_info.max_friend_count)
)

// expansionMax is the maximum number of slots per expansion line.
var expansionMax = map[string]int64{ExpandUnitBox: 1000, ExpandItemBox: 1000, ExpandFriends: 100}

// IsExpansion reports whether the type is an expansion.
func IsExpansion(t string) bool {
	_, ok := expansionMax[t]
	return ok
}

// ExpansionMax returns the most slots a line of this expansion can give; 0: not an expansion.
func ExpansionMax(t string) int64 { return expansionMax[t] }

// Cost types.
const (
	CostGems        = "gems"
	CostZel         = "zel"
	CostKarma       = "karma"
	CostItem        = "item"         // ID: item from item_mst, taken from item storage
	CostUnit        = "unit"         // ID: unit (MST); the player chooses which ones (page only)
	CostGuildTokens = "guild_tokens" // guild tokens (user_info.guild_tokens)
	CostEventToken  = "event_token"  // ID: the event token (user_event_tokens)
)

// CostKind is a cost type, its bounds and its name.
type CostKind struct {
	Name    string
	Label   i18n.Msg
	NeedsID bool
	Max     int64
}

// CostKinds lists the cost types, in interface order.
var CostKinds = []CostKind{
	{CostGems, tr.N("gems"), false, admincore.MaxGems},
	{CostZel, tr.N("zel"), false, admincore.MaxZel},
	{CostKarma, tr.N("karma"), false, admincore.MaxKarma},
	{CostItem, tr.N("item"), true, 9999},
	{CostUnit, tr.N("unit"), true, 10},
	{CostGuildTokens, tr.N("guild tokens"), false, 99999},
	{CostEventToken, tr.N("event token"), true, 99999},
}

// FindCostKind finds a cost type by its name.
func FindCostKind(name string) (CostKind, bool) {
	for _, k := range CostKinds {
		if k.Name == name {
			return k, true
		}
	}
	return CostKind{}, false
}

// RewardTypes returns the content types, in interface order: those of gifts
// (admincore.GiftKinds), then expansions.
func RewardTypes() []string {
	var out []string
	for _, k := range admincore.GiftKinds {
		out = append(out, k.Name)
	}
	return append(out, ExpandUnitBox, ExpandItemBox, ExpandFriends)
}

// nativeRewardCodes lists the present_type values the native bundle list can display
// (BundlePurchaseInfoScene::getBundleItemName, § 1.4) among those of gifts.
var nativeRewardCodes = []int32{3, 4, 5, 6, 7, 8, 9, 8000, 8001, 8005}

// NativeRewardType reports whether the native client can display this content.
func NativeRewardType(t string) bool {
	k, ok := admincore.FindGiftKind(t)
	return ok && slices.Contains(nativeRewardCodes, k.Code)
}

// Period is a sale window [Start, End), in Unix seconds.
type Period struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

// Contains reports whether now is in the window.
func (p Period) Contains(now int64) bool { return p.Start <= now && now < p.End }

// Bounds of an offer.
const (
	MaxRewardLines         = 12
	MaxCostLines           = 6
	MaxPerPurchase         = 10  // maximum quantity per purchase (page)
	MaxPresentsPerPurchase = 100 // gifts created by a purchase, at maximum quantity
	MaxPeriods             = 50
	MaxTitle               = 80
	MaxText                = 1000
	MaxImage               = 200
	MaxPlayerLimit         = 100000
	MaxStock               = 1000000000
	MaxMinLevel            = 9999
	MaxSortOrder           = 1000000
)

// OfferInput is what the admin enters for an offer.
type OfferInput struct {
	CategoryID     int64  // 0: no category (page only)
	Channels       string // ChannelPage (default), ChannelNative, ChannelBoth
	TitleEN        string // required; the native name (23L78yG5)
	TitleFR        string // empty: the English one
	TextEN, TextFR string // the description (b5z9dFdk for native)
	Image          string // page: uploaded image or empty (thumbnail inferred); native: a file the client can load (required)
	Icon           string // native: the icon (u5W8kvoT)
	Rewards        []Line // 1 to MaxRewardLines
	Cost           []Line // 0 to MaxCostLines; none: free
	PlayerLimit    int64  // purchases per player and per window; 0: no limit
	LimitReset     string // ResetPeriod by default
	MaxPerPurchase int64  // maximum quantity per purchase on the page; 0: 1; always 1 for native
	GlobalStock    int64  // purchases across all players; 0: no stock
	MinLevel       int64  // minimum level; 0: none
	Sandbox        bool   // true: players in Sandbox mode can buy too (excluded by default)
	Always         bool   // "always" checked: no period
	Periods        []Period
	SortOrder      int64 // sort order within the category
}

// Offer is an offer as read.
type Offer struct {
	ID int64
	OfferInput
	State     string
	Sold      int64 // sales, in quantity units (refunds deducted)
	Version   int64 // +1 on each change of the content
	CreatedBy string
	CreatedAt int64
	UpdatedAt int64
}

// HasChannel reports whether the offer sells on this channel.
func (o *Offer) HasChannel(ch string) bool {
	return o.Channels == ChannelBoth || o.Channels == ch
}

// Title returns the title in the language ("fr": the French one if it exists), otherwise
// the English one.
func (o *Offer) Title(lang string) string {
	if lang == "fr" && o.TitleFR != "" {
		return o.TitleFR
	}
	return o.TitleEN
}

// Text returns the description in the language, otherwise the English one.
func (o *Offer) Text(lang string) string {
	if lang == "fr" && o.TextFR != "" {
		return o.TextFR
	}
	return o.TextEN
}

// StateLabel returns the name of a state.
func StateLabel(state string) i18n.Msg {
	switch state {
	case StateDraft:
		return tr.N("draft")
	case StateActive:
		return tr.N("active")
	case StatePaused:
		return tr.N("paused")
	case StateArchived:
		return tr.N("archived")
	}
	return i18n.Msg{Domain: tr, ID: state} // not a msgid: shown as it is
}

// Category is a category (section of the page, category of the Shop menu for native).
type Category struct {
	ID        int64
	TitleEN   string
	TitleFR   string
	Image     string // native: image of the category (In7lGGLn)
	SortOrder int64
	State     string
	CreatedAt int64
	UpdatedAt int64
}

// Title returns the title in the language, otherwise the English one.
func (c *Category) Title(lang string) string {
	if lang == "fr" && c.TitleFR != "" {
		return c.TitleFR
	}
	return c.TitleEN
}

// CategoryInput is what the admin enters for a category.
type CategoryInput struct {
	TitleEN, TitleFR string
	Image            string
	SortOrder        int64
}

// FieldProblem is an input error, tied to its field.
type FieldProblem struct {
	Field string // title_en, title_fr, text_en, text_fr, channels, image, icon, category, reward-<n>, cost-<n>, player_limit, limit_reset, max_per_purchase, global_stock, min_level, periods, period-<n>, sort_order
	Msg   i18n.Msg
}

// cleanText returns the text without control characters (line breaks kept if multiline),
// with leading and trailing spaces removed.
func cleanText(s string, multiline bool) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' && multiline {
			return r
		}
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, strings.ReplaceAll(s, "\r\n", "\n"))
	return strings.TrimSpace(s)
}

// validFileName reports whether s is a file name or a simple relative path (letters,
// digits, "_", "-", ".", "/"), without "..".
func validFileName(s string) bool {
	if s == "" || len(s) > MaxImage || strings.Contains(s, "..") || strings.HasPrefix(s, "/") {
		return false
	}
	for _, c := range s {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.' || c == '/'
		if !ok {
			return false
		}
	}
	return true
}

// CheckRewardLine returns a validated "what you get" line (gift types and bounds, unit in
// the archive and known to the client, item from item_mst; expansions).
func CheckRewardLine(l Line) (Line, error) {
	l.Type, l.ID = strings.TrimSpace(l.Type), strings.TrimSpace(l.ID)
	if max, ok := expansionMax[l.Type]; ok {
		switch {
		case l.ID != "" || l.Param != 0:
			return l, invalid("bad_id", tr.N("an expansion has neither \"id\" nor parameter"))
		case l.Count < 1 || l.Count > max:
			return l, invalid("out_of_bounds", tr.M("slots: between 1 and %d for %s", max, l.Type))
		}
		return l, nil
	}
	n := l.Count
	if _, err := admincore.CheckGift(admincore.GiftRequest{Type: l.Type, ID: l.ID, Count: &n, ExtraSkill: l.Param}); err != nil {
		return l, err
	}
	return l, nil
}

// CheckCostLine returns a validated "cost" line.
func CheckCostLine(l Line) (Line, error) {
	l.Type, l.ID = strings.TrimSpace(l.Type), strings.TrimSpace(l.ID)
	k, ok := FindCostKind(l.Type)
	if !ok {
		names := make([]string, 0, len(CostKinds))
		for _, c := range CostKinds {
			names = append(names, c.Name)
		}
		return l, invalid("bad_type", tr.M("unknown cost type %q; types: [%s]", l.Type, strings.Join(names, " ")))
	}
	switch {
	case l.Count < 1 || l.Count > k.Max:
		return l, invalid("out_of_bounds", tr.M("quantity: between 1 and %d for %s", k.Max, k.Name))
	case l.Param != 0:
		return l, invalid("bad_param", tr.N("a cost has no parameter"))
	case !k.NeedsID && l.ID != "":
		return l, invalid("bad_id", tr.M("the cost %s has no \"id\"", k.Name))
	case k.NeedsID:
		n, ok := atoi(l.ID)
		if !ok || n <= 0 || n > 2147483647 {
			return l, invalid("bad_id", tr.M("numeric \"id\" required for the cost %s", k.Name))
		}
		l.ID = itoa(n)
	}
	switch l.Type {
	case CostItem:
		if err := admincore.CheckGiftTarget(admincore.GiftKind{Code: 4}, l.ID); err != nil {
			return l, err
		}
	case CostUnit:
		n, _ := atoi(l.ID)
		if arch := archive.UnitArchiverInstance(); arch != nil && len(arch.All()) > 0 && !arch.Contains(uint32(n)) {
			return l, invalid("unknown_unit", tr.M("unit %s missing from the archive", l.ID))
		}
	}
	return l, nil
}

// gemsIn returns the gems in a list of lines (content or cost).
func gemsIn(lines []Line) int64 {
	var n int64
	for _, l := range lines {
		if l.Type == "gems" {
			n += l.Count
		}
	}
	return n
}

// presentCount returns the gifts these content lines create for a quantity q (one unit per
// gift, the others in bundles capped at their type's bound).
func presentCount(rewards []Line, q int64) int64 {
	var n int64
	for _, l := range rewards {
		k, ok := admincore.FindGiftKind(l.Type)
		if !ok {
			continue
		}
		n += chunks(l.Count*q, chunkSize(k))
	}
	return n
}

func chunkSize(k admincore.GiftKind) int64 {
	if k.Code == 6 {
		return 1
	}
	return k.Max
}

func chunks(total, size int64) int64 {
	if total <= 0 || size <= 0 {
		return 0
	}
	return (total + size - 1) / size
}

// CheckOfferInput returns the normalized input and its errors, field by field, without the
// database (the category is checked by Service.CheckOffer). No error: the offer can be
// saved. The same rules are repeated on every purchase.
func CheckOfferInput(in OfferInput) (OfferInput, []FieldProblem) {
	var problems []FieldProblem
	bad := func(field string, msg i18n.Msg) { problems = append(problems, FieldProblem{field, msg}) }
	out := in
	out.TitleEN, out.TitleFR = cleanText(in.TitleEN, false), cleanText(in.TitleFR, false)
	out.TextEN, out.TextFR = cleanText(in.TextEN, true), cleanText(in.TextFR, true)
	switch n := len([]rune(out.TitleEN)); {
	case n == 0:
		bad("title_en", errNoTitle)
	case n > MaxTitle:
		bad("title_en", errTitleLength())
	}
	if len([]rune(out.TitleFR)) > MaxTitle {
		bad("title_fr", errTitleLength())
	}
	if len([]rune(out.TextEN)) > MaxText {
		bad("text_en", errTextLength())
	}
	if len([]rune(out.TextFR)) > MaxText {
		bad("text_fr", errTextLength())
	}
	out.Channels = strings.TrimSpace(in.Channels)
	if out.Channels == "" {
		out.Channels = ChannelPage
	}
	native := out.Channels == ChannelNative || out.Channels == ChannelBoth
	if out.Channels != ChannelPage && !native {
		bad("channels", tr.N("Channels: page, native or page+native."))
	}
	out.Image, out.Icon = strings.TrimSpace(in.Image), strings.TrimSpace(in.Icon)
	if out.Image != "" && !validFileName(out.Image) {
		bad("image", tr.M("Image: a simple file name (letters, digits, \"_\", \"-\", \".\", \"/\"), %d characters at most.", MaxImage))
	}
	if out.Icon != "" && !validFileName(out.Icon) {
		bad("icon", tr.M("Icon: a simple file name, %d characters at most.", MaxImage))
	}
	if native && out.Image == "" {
		bad("image", tr.N("A native offer has an image the client can load."))
	}
	if in.CategoryID < 0 {
		bad("category", tr.N("Invalid category."))
	}

	// Content.
	out.Rewards = nil
	for i, l := range in.Rewards {
		if strings.TrimSpace(l.Type) == "" && strings.TrimSpace(l.ID) == "" && l.Count == 0 {
			continue // empty line
		}
		field := "reward-" + strconv.Itoa(i)
		l, err := CheckRewardLine(l)
		if err != nil {
			bad(field, tr.M("Content %d: %s.", i+1, err))
		} else if native && !NativeRewardType(l.Type) {
			bad(field, tr.M("Content %d: the native client cannot display \"%s\"; sell it on the page only.", i+1, l.Type))
		}
		out.Rewards = append(out.Rewards, l)
	}
	switch {
	case len(out.Rewards) == 0:
		bad("reward-0", tr.N("Add at least one content."))
	case len(out.Rewards) > MaxRewardLines:
		bad("reward-0", tr.M("An offer carries %d contents at most.", MaxRewardLines))
	}

	// Cost.
	out.Cost = nil
	seen := map[string]bool{}
	for i, l := range in.Cost {
		if strings.TrimSpace(l.Type) == "" && strings.TrimSpace(l.ID) == "" && l.Count == 0 {
			continue
		}
		field := "cost-" + strconv.Itoa(i)
		l, err := CheckCostLine(l)
		switch {
		case err != nil:
			bad(field, tr.M("Cost %d: %s.", i+1, err))
		case seen[l.Type+":"+l.ID]:
			bad(field, tr.M("Cost %d: duplicate line.", i+1))
		case native && l.Type != CostGems:
			bad(field, tr.M("Cost %d: a native offer is paid in gems only (or nothing).", i+1))
		}
		seen[l.Type+":"+l.ID] = true
		out.Cost = append(out.Cost, l)
	}
	if len(out.Cost) > MaxCostLines {
		bad("cost-0", tr.M("An offer costs %d lines at most.", MaxCostLines))
	}

	// Limits.
	out.LimitReset = strings.TrimSpace(in.LimitReset)
	if out.LimitReset == "" {
		out.LimitReset = ResetPeriod
	}
	if !slices.Contains([]string{ResetNever, ResetPeriod, ResetDaily, ResetWeekly}, out.LimitReset) {
		bad("limit_reset", tr.N("Renewal: never, period, daily or weekly."))
	}
	if in.PlayerLimit < 0 || in.PlayerLimit > MaxPlayerLimit {
		bad("player_limit", tr.M("Limit per player: between 1 and %d, or empty.", MaxPlayerLimit))
	}
	out.MaxPerPurchase = in.MaxPerPurchase
	if out.MaxPerPurchase == 0 {
		out.MaxPerPurchase = 1
	}
	if out.MaxPerPurchase < 1 || out.MaxPerPurchase > MaxPerPurchase {
		bad("max_per_purchase", tr.M("Quantity per purchase: between 1 and %d.", MaxPerPurchase))
	}
	if in.PlayerLimit > 0 && out.MaxPerPurchase > in.PlayerLimit {
		bad("max_per_purchase", tr.N("The quantity per purchase exceeds the limit per player."))
	}
	if in.GlobalStock < 0 || in.GlobalStock > MaxStock {
		bad("global_stock", tr.M("Stock: between 1 and %d, or empty.", MaxStock))
	}
	if in.MinLevel < 0 || in.MinLevel > MaxMinLevel {
		bad("min_level", tr.M("Minimum level: between 1 and %d, or empty.", MaxMinLevel))
	}
	if in.SortOrder < -MaxSortOrder || in.SortOrder > MaxSortOrder {
		bad("sort_order", errSortOrder())
	}

	// Cross rules.
	q := max(out.MaxPerPurchase, 1)
	if g := gemsIn(out.Rewards); g > 0 && g*q > admincore.MaxGems {
		bad("reward-0", tr.M("The gems received (%d × %d) exceed %d: the offer could never sell.", g, q, admincore.MaxGems))
	}
	if n := presentCount(out.Rewards, q); n > MaxPresentsPerPurchase {
		bad("reward-0", tr.M("The offer would create %d gifts at the maximum quantity (%d at most).", n, MaxPresentsPerPurchase))
	}
	// Decision 10 (§ 12): gems in exchange for zel or karma require a per-player limit.
	if gemsIn(out.Rewards) > 0 && in.PlayerLimit == 0 && slices.ContainsFunc(out.Cost, func(l Line) bool {
		return l.Type == CostZel || l.Type == CostKarma
	}) {
		bad("player_limit", tr.N("Gems for zel or karma: a limit per player is required."))
	}

	// Periods.
	out.Periods = slices.Clone(in.Periods)
	slices.SortFunc(out.Periods, func(a, b Period) int { return cmpInt64(a.Start, b.Start) })
	if len(out.Periods) > MaxPeriods {
		bad("periods", tr.M("An offer has %d periods at most.", MaxPeriods))
	}
	if in.Always && len(out.Periods) > 0 {
		bad("periods", tr.N("\"Always\" and periods: choose one or the other."))
	}
	for i, p := range out.Periods {
		switch {
		case p.Start < 0 || p.End <= p.Start:
			bad("period-"+strconv.Itoa(i), tr.M("Period %d: the end must follow the start.", i+1))
		case i > 0 && p.Start < out.Periods[i-1].End:
			bad("period-"+strconv.Itoa(i), tr.M("Period %d: it overlaps the previous one.", i+1))
		}
	}
	return out, problems
}

// sellable returns the rules added for selling (activation): a period or "always".
func sellable(in OfferInput) []FieldProblem {
	if !in.Always && len(in.Periods) == 0 {
		return []FieldProblem{{"periods", tr.N("Add a period, or tick \"always\".")}}
	}
	return nil
}

// Rejections shared by the offers and the categories.
var errNoTitle = tr.N("Give a title in English.")

func errTitleLength() i18n.Msg { return tr.M("The title is %d characters at most.", MaxTitle) }

func errTextLength() i18n.Msg { return tr.M("The text is %d characters at most.", MaxText) }

func errSortOrder() i18n.Msg {
	return tr.M("Order: between -%d and %d.", MaxSortOrder, MaxSortOrder)
}

func cmpInt64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func atoi(s string) (int64, bool) {
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}
