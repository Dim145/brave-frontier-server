package events

// Port of gme/common/Exchange.hpp and Exchange.cpp: the event Bazaar (archive
// event_exchange.json, plus the Bazaars of featured events, event_rotation.json) and
// the guild point exchange (GuildPointExchangeMst).

import (
	"context"
	"slices"

	"bfserver/internal/archive"
	"bfserver/internal/db"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

// ExchangeOffer is struct ExchangeOffer, a Bazaar offer. Read by glaze reflection: the
// JSON keys are the names of the C++ members.
type ExchangeOffer struct {
	ID         string // id
	TokenID    int32  // token_id
	Name       string // name
	Price      int32  // price
	Limit      int32  // limit
	RewardType int32  // reward_type
	TargetID   int32  // target_id
	Quantity   int32  // quantity (1 by default)
	Source     string // source
	// ExtraSkill is extra_skill, the skill of an Elgif (extra_passive_skill_mst); such a
	// unit goes to the Presents box.
	ExtraSkill int32
}

// NewExchangeOffer returns ExchangeOffer{} (quantity is 1).
func NewExchangeOffer() ExchangeOffer { return ExchangeOffer{Quantity: 1} }

// eventOffers is the catalogue loaded by LoadExchangeArchive.
var eventOffers []ExchangeOffer

// validReward is validReward(offer), an offer that can be paid.
func validReward(offer *ExchangeOffer) bool {
	if offer.Price <= 0 || offer.Limit <= 0 || offer.Quantity <= 0 {
		return false
	}
	if offer.RewardType == 6 {
		_, ok := archive.UnitArchiverInstance().Lookup(uint32(offer.TargetID))
		return ok
	}
	if offer.RewardType != 4 && offer.RewardType != 5 && offer.RewardType != 7 {
		return false
	}
	for _, item := range theCache().ItemMst() {
		if int32(item.ID) == offer.TargetID {
			return true
		}
	}
	return false
}

// readExchangeOffer is the reflected glz::object of ExchangeOffer (no optional
// member).
func readExchangeOffer(o *ExchangeOffer, r *forge.GlzReader) {
	r.Object([]forge.GlzField{
		{Key: "id", Required: true, Read: func(r *forge.GlzReader) { r.String(&o.ID) }},
		{Key: "token_id", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.TokenID) }},
		{Key: "name", Required: true, Read: func(r *forge.GlzReader) { r.String(&o.Name) }},
		{Key: "price", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.Price) }},
		{Key: "limit", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.Limit) }},
		{Key: "reward_type", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.RewardType) }},
		{Key: "target_id", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.TargetID) }},
		{Key: "quantity", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.Quantity) }},
		{Key: "source", Required: true, Read: func(r *forge.GlzReader) { r.String(&o.Source) }},
		{Key: "extra_skill", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.ExtraSkill) }},
	})
}

// forgeOffer is struct ForgeOffer, an offer as the forge writes it: every field of the
// image's offers is required (a typo must not become a 0), source and the Elgif skill
// are optional.
type forgeOffer struct {
	id, name                                              string
	tokenID, price, limit, rewardType, targetID, quantity int32
	source                                                *string
	extraSkill                                            *int32
}

func (o *forgeOffer) fields() []forge.GlzField {
	return []forge.GlzField{
		{Key: "id", Required: true, Read: func(r *forge.GlzReader) { r.String(&o.id) }},
		{Key: "token_id", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.tokenID) }},
		{Key: "name", Required: true, Read: func(r *forge.GlzReader) { r.String(&o.name) }},
		{Key: "price", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.price) }},
		{Key: "limit", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.limit) }},
		{Key: "reward_type", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.rewardType) }},
		{Key: "target_id", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.targetID) }},
		{Key: "quantity", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&o.quantity) }},
		{Key: "source", Required: false, Read: func(r *forge.GlzReader) { r.OptString(&o.source) }},
		{Key: "extra_skill", Required: false, Read: func(r *forge.GlzReader) { r.OptInt32(&o.extraSkill) }},
	}
}

// forgeOfferProblem returns why the forge's offer cannot be sold, or nil (the startup
// check below, offer by offer, in plain words).
func forgeOfferProblem(offer *ExchangeOffer) *string {
	who := "Offer " + offer.ID
	why := func(s string) *string { return &s }
	if offer.ID == "" || len(offer.ID) > 64 {
		return why("An offer id must be 1 to 64 characters.")
	}
	if offer.TokenID <= 0 || !IsKnownEventToken(itoa(offer.TokenID)) {
		return why(who + " is paid with token " + itoa(offer.TokenID) + ", which is not an event token the game knows.")
	}
	if offer.Price <= 0 || offer.Limit <= 0 || offer.Quantity <= 0 {
		return why(who + ": the price, the limit and the quantity must each be at least 1.")
	}
	if offer.RewardType != 4 && offer.RewardType != 5 && offer.RewardType != 6 && offer.RewardType != 7 {
		return why(who + ": the reward type must be 4 (item), 5 (material), 6 (unit) or 7 (sphere).")
	}
	if !validReward(offer) {
		if offer.RewardType == 6 {
			return why(who + " gives unit " + itoa(offer.TargetID) + ", which is not in the unit archive.")
		}
		return why(who + " gives item " + itoa(offer.TargetID) + ", which is not in the item table.")
	}
	if offer.ExtraSkill != 0 {
		if offer.RewardType != 6 {
			return why(who + ": only a unit offer can carry an Elgif skill.")
		}
		skills := theCache().InitializeResp().ExtraPassiveSkills
		if !slices.ContainsFunc(skills, func(s packets.ExtraPassiveSkillMst) bool { return int32(s.ID) == offer.ExtraSkill }) {
			return why(who + ": Elgif skill " + itoa(offer.ExtraSkill) + " is not in extra_passive_skill_mst.")
		}
	}
	for _, featured := range RotationOffers() {
		if featured.ID == offer.ID {
			return why(who + ": the id is already used by a featured event's Bazaar (event_rotation.json).")
		}
	}
	return nil
}

// tryCatalog returns the catalogue with the Bazaars of featured events, if every offer
// passes the startup check; otherwise why.
func tryCatalog(offers []ExchangeOffer) *string {
	// The Bazaars of featured events (event_rotation.json): a single catalogue, so
	// that the id and reward checks cover them too.
	all := append(slices.Clone(offers), RotationOffers()...)
	ids := map[string]bool{}
	for i := range all {
		offer := &all[i]
		if offer.ID == "" || ids[offer.ID] {
			why := "Invalid event exchange offer: " + offer.ID
			return &why
		}
		ids[offer.ID] = true
		if offer.TokenID <= 0 || !validReward(offer) {
			why := "Invalid event exchange offer: " + offer.ID
			return &why
		}
	}
	eventOffers = all
	return nil
}

// blameForgeExchange: the forge's event_exchange.json, accepted record by record,
// still prevents the catalogue from loading.
func blameForgeExchange(why string) {
	status, _ := forge.GetArchiveStatus("event_exchange.json")
	status.Applied = false
	status.RecordsReplaced, status.RecordsAdded, status.RecordsDeleted = 0, 0, 0
	status.Error = "With these offers the Bazaar does not load (" + why + "); the game's own offers are served."
	logError("forge: archive event_exchange.json REJECTED: " + status.Error)
	forge.SetArchiveStatus("event_exchange.json", status)
}

// loadExchangeOffers is LoadJson<std::vector<ExchangeOffer>>(root, "event_exchange.json")
// (glz::read_file_json: unknown key rejected, missing key left at its default value).
func loadExchangeOffers(root string) ([]ExchangeOffer, error) {
	path := util.JoinRoot(root, "event_exchange.json")
	data, err := util.LoadJSONBytes(path)
	if err != nil {
		return nil, err
	}
	var offers []ExchangeOffer
	r := forge.NewGlzReader(data, kReadJSONOpts)
	if err := r.Read(func(r *forge.GlzReader) {
		readVector(r, &offers, NewExchangeOffer, readExchangeOffer)
	}); err != nil {
		return nil, &util.LoadError{Path: path, Err: err}
	}
	return offers, nil
}

// readVector is glaze's read of a std::vector<T>: the elements already present are
// re-read in place (repeated key), new ones start from newElem, then the slice is cut
// to the length read.
func readVector[T any](r *forge.GlzReader, dst *[]T, newElem func() T, read func(*T, *forge.GlzReader)) {
	old := *dst
	out := old[:0:0]
	r.Array(func(i int) {
		if i < len(old) {
			out = append(out, old[i])
		} else {
			out = append(out, newElem())
		}
		read(&out[len(out)-1], r)
	})
	*dst = out
}

// LoadExchangeArchive is loadExchangeArchive(root), the Bazaar catalogue. A bad offer
// in the image's files stops startup (error returned), as always; the forge's files
// never do: each one that makes the catalogue fail is reported and discarded, the
// exchange override first, then the rotation. To be called right after
// LoadEventRotation.
func LoadExchangeArchive(root string) error {
	base, err := loadExchangeOffers(root)
	if err != nil {
		return err
	}
	merged := forge.MergeRecords("event_exchange.json", base,
		func(o *ExchangeOffer) string { return o.ID },
		func(text string, out *ExchangeOffer) *string {
			var offer forgeOffer
			if why := forge.ReadStrictFields(text, offer.fields()); why != nil {
				return why
			}
			*out = ExchangeOffer{ID: offer.id, TokenID: offer.tokenID, Name: offer.name,
				Price: offer.price, Limit: offer.limit, RewardType: offer.rewardType,
				TargetID: offer.targetID, Quantity: offer.quantity}
			if offer.source != nil {
				out.Source = *offer.source
			}
			if offer.extraSkill != nil {
				out.ExtraSkill = *offer.extraSkill
			}
			return nil
		},
		forgeOfferProblem, true)
	status, ok := forge.GetArchiveStatus("event_exchange.json")
	forgeExchange := ok && status.Applied

	pick := func() []ExchangeOffer {
		if forgeExchange {
			return merged
		}
		return base
	}
	why := tryCatalog(pick())
	if why != nil && forgeExchange {
		if tryCatalog(base) == nil {
			blameForgeExchange(*why)
			why = nil
		}
	}
	if why != nil && EventRotationFromForge() {
		if err := FallBackToBaseEventRotation(root, "Its Bazaar offers are invalid or clash with the Bazaar ("+*why+
			"); the game's own rotation is served."); err != nil {
			return err
		}
		why = tryCatalog(pick())
		if why != nil && forgeExchange && tryCatalog(base) == nil {
			blameForgeExchange(*why)
			why = nil
		}
	}
	if why != nil {
		return runtimeError(*why)
	}
	logInfo("Event exchange: " + itoa(len(eventOffers)) + " offers")
	return nil
}

// EventExchangeCatalog is eventExchangeCatalog(), every Bazaar offer (those of featured
// events included). Do not modify.
func EventExchangeCatalog() []ExchangeOffer { return eventOffers }

// GuildExchangeOffer is guildExchangeOffer(id), the guild exchange offer
// (GuildPointExchangeMst); false if it is missing or cannot be paid.
func GuildExchangeOffer(id int32) (ExchangeOffer, bool) {
	for _, row := range theCache().GuildPointExchangeMst() {
		if int32(row.ID) != id || len(row.RewardInfo) < 3 {
			continue
		}
		offer := NewExchangeOffer()
		offer.ID = itoa(id)
		offer.Name = row.Name
		offer.Price = int32(row.Price)
		offer.Limit = int32(row.LimitCount)
		var ok bool
		if offer.RewardType, ok = stoi(row.RewardInfo[0]); !ok {
			return ExchangeOffer{}, false
		}
		if offer.TargetID, ok = stoi(row.RewardInfo[1]); !ok {
			return ExchangeOffer{}, false
		}
		if offer.Quantity, ok = stoi(row.RewardInfo[2]); !ok {
			return ExchangeOffer{}, false
		}
		if validReward(&offer) {
			return offer, true
		}
		return ExchangeOffer{}, false
	}
	return ExchangeOffer{}, false
}

// LoadGuildExchangeStock is loadGuildExchangeStock(database, identity), the guild
// exchange stock (nMe3ai17): one row per payable offer, with what the player has bought
// of it.
func LoadGuildExchangeStock(ctx context.Context, database db.Database, identity gme.UserIdentity) ([]packets.GuildExchangeStock, error) {
	counts := map[string]int32{}
	rows, err := database.Exec(ctx,
		"SELECT offer_id, count FROM user_exchange_purchases WHERE user_id=$1 AND shop='guild';", identity.UserID)
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Rows() {
		counts[row.String("offer_id")] = row.Int32("count")
	}
	result := []packets.GuildExchangeStock{}
	for _, offer := range theCache().GuildPointExchangeMst() {
		if _, ok := GuildExchangeOffer(int32(offer.ID)); ok {
			result = append(result, packets.GuildExchangeStock{ID: offer.ID,
				Count: packets.I32Str(counts[itoa(int32(offer.ID))]), TimeLeft: -1, Flag: 0})
		}
	}
	return result, nil
}

// LoadEventExchangeOffers is loadEventExchangeOffers(database, identity, token), a
// token's Bazaar (c2Sls4DD). A featured event's Bazaar counts each run under its own
// shop (stock of that run); a closed Bazaar lists nothing.
func LoadEventExchangeOffers(ctx context.Context, database db.Database, identity gme.UserIdentity, token int32) ([]packets.EventExchangeOffer, error) {
	shop, ok := EventShopFor(token, gme.UnixNow())
	if !ok {
		return []packets.EventExchangeOffer{}, nil
	}
	counts := map[string]int32{}
	rows, err := database.Exec(ctx,
		"SELECT offer_id, count FROM user_exchange_purchases WHERE user_id=$1 AND shop=$2;", identity.UserID, shop)
	if err != nil {
		return nil, err
	}
	for _, row := range rows.Rows() {
		counts[row.String("offer_id")] = row.Int32("count")
	}
	result := []packets.EventExchangeOffer{}
	for _, offer := range eventOffers {
		if offer.TokenID != token {
			continue
		}
		var row packets.EventExchangeOffer
		row.ID = offer.ID
		row.Name = offer.Name
		row.Order = packets.I32Str(len(result) + 1)
		row.Price = packets.I32Str(offer.Price)
		row.Remaining = packets.I32Str(max(0, offer.Limit-counts[offer.ID]))
		row.Reward = exchangeRewardString(offer)
		result = append(result, row)
	}
	return result, nil
}

// exchangeRewardString returns the reward of a Bazaar offer (qBAb07rh),
// "type:target:quantity:0:0" like the C++ (Exchange.cpp). Intended deviation E25: an Elgif
// (a unit that carries a skill) adds its skill as a sixth field ("6:50792:1:0:0:8850008",
// the form of RepeatClear.hpp). Without it, the client, which reads the skill in the sixth
// field, restarts at the beginning of the list ("6") and shows the raw key
// MST_EXTRAPASSIVESKILL_6_NAME.
func exchangeRewardString(offer ExchangeOffer) string {
	s := itoa(offer.RewardType) + ":" + itoa(offer.TargetID) + ":" + itoa(offer.Quantity) + ":0:0"
	if offer.RewardType == 6 && offer.ExtraSkill > 0 {
		s += ":" + itoa(offer.ExtraSkill)
	}
	return s
}

// PurchaseExchange is purchaseExchange(database, identity, offer, count, guild,
// granted), a purchase at the Bazaar (guild false) or at the guild exchange. Returns the
// rejection in plain words, "" if the purchase is made. The caller holds the transaction
// and rolls it back on a rejection or an error.
func PurchaseExchange(ctx context.Context, database db.Database, identity gme.UserIdentity, offer ExchangeOffer, count int32, guild bool, granted *gme.GrantedRewards) (string, error) {
	if count <= 0 || count > offer.Limit || !validReward(&offer) {
		return "Invalid purchase quantity or reward", nil
	}
	quantity := int64(count) * int64(offer.Quantity)
	if quantity > 100000 {
		return "Purchase quantity too large", nil
	}
	cost := int64(count) * int64(offer.Price)
	shop := "guild"
	if !guild {
		var open bool
		if shop, open = EventShopFor(offer.TokenID, gme.UnixNow()); !open {
			return "This Bazaar has closed for the week", nil
		}
	}
	bought, err := database.Exec(ctx,
		"INSERT INTO user_exchange_purchases(user_id,shop,offer_id,count) VALUES($1,$2,$3,$4)"+
			" ON CONFLICT(user_id,shop,offer_id) DO UPDATE SET count=count+$4"+
			" WHERE count+$4 <= $5 RETURNING count;",
		identity.UserID, shop, offer.ID, count, offer.Limit)
	if err != nil {
		return "", err
	}
	if bought.Empty() {
		return "Purchase limit reached", nil
	}
	if guild {
		paid, err := database.Exec(ctx,
			"UPDATE user_info SET guild_tokens=guild_tokens-$1 WHERE id=$2 AND guild_tokens >= $1 RETURNING guild_tokens;",
			cost, identity.UserID)
		if err != nil {
			return "", err
		}
		if paid.Empty() {
			return "Not enough Guild Tokens", nil
		}
	} else {
		paid, err := database.Exec(ctx,
			"UPDATE user_event_tokens SET count=count-$1 WHERE user_id=$2 AND token_id=$3 AND count >= $1 RETURNING count;",
			cost, identity.UserID, itoa(offer.TokenID))
		if err != nil {
			return "", err
		}
		if paid.Empty() {
			return "Not enough event tokens", nil
		}
	}
	switch {
	case offer.RewardType == 6 && offer.ExtraSkill > 0:
		// An Elgif carries its skill on the unit row, which only the Presents box
		// writes (PresentReceipt, like the first-clear Elgifs).
		if err := gme.AddUserPresent(ctx, database, identity, 6, itoa(offer.TargetID),
			int32(quantity), 0, "", offer.ExtraSkill); err != nil {
			return "", err
		}
	case offer.RewardType == 6:
		for i := int64(0); i < quantity; i++ {
			unit, ok := gme.FromArchivedUnit(uint32(offer.TargetID), archive.UnitArchiverInstance().GetRandomType())
			if !ok {
				return "Missing unit archive", nil
			}
			res, err := gme.AddUserUnit(ctx, database, identity, unit, true)
			if err != nil {
				return "", err
			}
			added, err := res.NonEmpty()
			if err != nil {
				return "", err
			}
			granted.UserUnitIDs = append(granted.UserUnitIDs, uint32(added.UserUnitID))
		}
	default:
		res, err := gme.AddUserItem(ctx, database, identity, uint32(offer.TargetID), uint32(quantity))
		if err != nil {
			return "", err
		}
		if _, err := res.NonEmpty(); err != nil {
			return "", err
		}
		granted.Items = true
	}
	return "", nil
}
