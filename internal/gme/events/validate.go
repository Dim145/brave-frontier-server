package events

// Dry-run validation of the event overrides (Go extension, batch W3 of the web
// interface, docs/web/overlay.md): the verdict of this package's loaders on given
// bytes, without touching the calendar, the rotation, the Bazaar in service or the
// forge's report.
//
//   - login_campaign.json: loadForgeCalendar;
//   - event_rotation.json and event_exchange.json, validated together as at startup
//     (LoadEventRotation then LoadExchangeArchive): the Bazaar offers are checked
//     against those of the rotation, and a catalogue that does not load discards the
//     exchange override, then the rotation override.

import (
	"io"
	"log/slog"
	"slices"
	"strings"

	"bfserver/internal/archive"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
)

// ValidateLoginCampaignOverlay returns why server/archive/login_campaign.json would be
// rejected at startup (the image's calendar is then served), "" if it would be taken.
func ValidateLoginCampaignOverlay(b []byte) string {
	var days []LoginCampaignDayRow
	r := forge.NewGlzReader(b, kStrictOpts)
	if err := r.Read(func(r *forge.GlzReader) { readCalendar(r, &days) }); err != nil {
		return "The file does not read: " + forge.PlainReadError(err, b)
	}
	if problem, bad := forgeCalendarProblem(days); bad {
		return problem
	}
	return ""
}

// EventFiles holds the event files startup would read.
type EventFiles struct {
	// ArchiveDir is the resolved archive_root (event_rotation.json and event_exchange.json
	// of the image).
	ArchiveDir string
	// Rotation, Exchange: server/archive/event_rotation.json and event_exchange.json of
	// the overlay; nil with no file.
	Rotation []byte
	Exchange []byte
}

// EventVerdict is what startup would do with these files.
type EventVerdict struct {
	// Rotation, Exchange: the forgeStatus.php reports (empty Sha256 and Applied false
	// with no overlay file).
	Rotation forge.ArchiveStatus
	Exchange forge.ArchiveStatus
	// BootError: startup would stop (an error in the image's files); "" otherwise. The
	// overlay files never stop it.
	BootError string
	// Catalog is the Bazaar served (exchange offers then those of the rotation).
	Catalog []ExchangeOffer
}

// eventRotationKeys are the keys the rotation override must carry.
var eventRotationKeys = []string{"first_week", "grace_seconds", "pool"}

// dryIndexRotation is indexRotation on file, writing nothing: the Bazaar offers of
// each event (the event's token), or the data error.
func dryIndexRotation(file *eventRotationFile) ([]ExchangeOffer, error) {
	if _, ok := gme.GameWeekOfDate(file.firstWeek); !ok {
		return nil, failRotation("first_week \"" + file.firstWeek + "\" is not a YYYY-MM-DD Monday")
	}
	dungeonOf := map[int32]int32{}
	for dungeon, missions := range theCache().MissionsByDungeon().All() {
		for _, mission := range missions {
			if _, seen := dungeonOf[mission]; !seen {
				dungeonOf[mission] = dungeon
			}
		}
	}
	eventOfToken := map[int32]bool{}
	payouts := map[uint32]bool{}
	var offers []ExchangeOffer
	for index := range file.pool {
		event := &file.pool[index]
		token := itoa(event.token)
		if !IsKnownEventToken(token) {
			return nil, failRotation("token " + token + " is not in event_token_mst")
		}
		if eventOfToken[event.token] {
			return nil, failRotation("token " + token + " belongs to two events")
		}
		eventOfToken[event.token] = true
		for _, payout := range event.payouts {
			mission := itoa(payout.Mission)
			if payout.Amount <= 0 || (payout.Mode != "each" && payout.Mode != "daily" && payout.Mode != "run") {
				return nil, failRotation("mission " + mission + " needs a positive amount and mode each, daily or run")
			}
			if _, ok := dungeonOf[int32(payout.Mission)]; !ok {
				return nil, failRotation("mission " + mission + " is not in mission_mst")
			}
			if payouts[payout.Mission] {
				return nil, failRotation("mission " + mission + " pays twice")
			}
			payouts[payout.Mission] = true
		}
		for _, offer := range event.offers {
			offer.TokenID = event.token
			offers = append(offers, offer)
		}
	}
	return offers, nil
}

// dryBaseRotation is loadBaseRotation writing nothing: a read error means no event (no
// offer), a data error stops startup.
func dryBaseRotation(archiveDir string) (offers []ExchangeOffer, bootError string) {
	file, err := loadRotationFile(archiveDir)
	if err != nil {
		return nil, ""
	}
	offers, err = dryIndexRotation(&file)
	if err != nil {
		return nil, exceptionWhat(err)
	}
	return offers, ""
}

// dryCatalog is tryCatalog writing nothing.
func dryCatalog(offers, rotation []ExchangeOffer) ([]ExchangeOffer, *string) {
	all := append(slices.Clone(offers), rotation...)
	ids := map[string]bool{}
	for i := range all {
		offer := &all[i]
		if offer.ID == "" || ids[offer.ID] {
			why := "Invalid event exchange offer: " + offer.ID
			return nil, &why
		}
		ids[offer.ID] = true
		if offer.TokenID <= 0 || !validReward(offer) {
			why := "Invalid event exchange offer: " + offer.ID
			return nil, &why
		}
	}
	return all, nil
}

// dryOfferProblem is forgeOfferProblem, against the given rotation offers (the one in
// service is never read nor modified: game requests read it).
func dryOfferProblem(rotation []ExchangeOffer) func(*ExchangeOffer) *string {
	return func(offer *ExchangeOffer) *string {
		if problem := forgeOfferProblemWithout(offer); problem != nil {
			return problem
		}
		for _, featured := range rotation {
			if featured.ID == offer.ID {
				why := "Offer " + offer.ID + ": the id is already used by a featured event's Bazaar (event_rotation.json)."
				return &why
			}
		}
		return nil
	}
}

// forgeOfferProblemWithout is forgeOfferProblem without its last check (the id already
// taken by a rotation offer), which dryOfferProblem makes against the given rotation.
func forgeOfferProblemWithout(offer *ExchangeOffer) *string {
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
		found := false
		for _, s := range skills {
			if int32(s.ID) == offer.ExtraSkill {
				found = true
				break
			}
		}
		if !found {
			return why(who + ": Elgif skill " + itoa(offer.ExtraSkill) + " is not in extra_passive_skill_mst.")
		}
	}
	return nil
}

// parseForgeOffer is the read of an override record (LoadExchangeArchive).
func parseForgeOffer(text string, out *ExchangeOffer) *string {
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
}

func toForgeStatus(s archive.ArchiveStatus) forge.ArchiveStatus {
	out := forge.ArchiveStatus{Sha256: s.Sha256, Mode: s.Mode, Applied: s.Applied,
		RecordsReplaced: int32(s.RecordsReplaced), RecordsAdded: int32(s.RecordsAdded),
		RecordsDeleted: int32(s.RecordsDeleted)}
	for _, r := range s.Rejected {
		out.Rejected = append(out.Rejected, forge.RejectedRecord{ID: r.ID, Reason: r.Reason})
	}
	return out
}

// ValidateEventFiles returns the startup verdict on the event rotation and the Bazaar
// (LoadEventRotation then LoadExchangeArchive), writing nothing.
func ValidateEventFiles(in EventFiles) EventVerdict {
	var v EventVerdict
	var rotation []ExchangeOffer
	fromForge := false
	if in.Rotation != nil {
		fo, why := forge.ParseFileOverlay(in.Rotation)
		if why != "" {
			v.Rotation = forge.ArchiveStatus{Mode: "file", Error: why}
		} else {
			var file eventRotationFile
			if missing, has := forge.MissingTopKey(fo.Bytes, eventRotationKeys); has {
				why = missing
			} else if err := forge.NewGlzReader(fo.Bytes, kReadJSONOpts).Read(file.read); err != nil {
				why = "The file does not read: " + forge.PlainReadError(err, fo.Bytes)
			} else if offers, err := dryIndexRotation(&file); err != nil {
				why = exceptionWhat(err)
			} else {
				rotation, fromForge = offers, true
			}
			v.Rotation = forge.ArchiveStatus{Sha256: fo.Sha256, Mode: "file", Applied: why == "", Error: why}
		}
	}
	if !fromForge {
		var bootErr string
		if rotation, bootErr = dryBaseRotation(in.ArchiveDir); bootErr != "" {
			v.BootError = bootErr
			return v
		}
	}

	base, err := loadExchangeOffers(in.ArchiveDir)
	if err != nil {
		v.BootError = exceptionWhat(err)
		return v
	}
	merged := base
	forgeExchange := false
	if in.Exchange != nil {
		rf, why := forge.ParseRecordsOverlay("event_exchange.json", in.Exchange, true)
		if why != "" {
			v.Exchange = forge.ArchiveStatus{Sha256: rf.Sha256, Mode: "records", Error: why}
		} else {
			h := forge.ArchiveHooks()
			var status archive.ArchiveStatus
			h.ReadRecordsOverlay = func(string, bool) (archive.RecordsFile, bool) { return rf, true }
			h.SetArchiveStatus = func(_ string, s archive.ArchiveStatus) { status = s }
			merged = archive.MergeRecords(&h, quietLog, "event_exchange.json", base,
				func(o *ExchangeOffer) string { return o.ID }, parseForgeOffer, dryOfferProblem(rotation), true)
			v.Exchange = toForgeStatus(status)
			forgeExchange = status.Applied
		}
	}
	pick := func() []ExchangeOffer {
		if forgeExchange {
			return merged
		}
		return base
	}
	blame := func(why string) {
		v.Exchange.Applied = false
		v.Exchange.RecordsReplaced, v.Exchange.RecordsAdded, v.Exchange.RecordsDeleted = 0, 0, 0
		v.Exchange.Error = "With these offers the Bazaar does not load (" + why + "); the game's own offers are served."
	}
	catalog, why := dryCatalog(pick(), rotation)
	if why != nil && forgeExchange {
		if c, baseWhy := dryCatalog(base, rotation); baseWhy == nil {
			blame(*why)
			catalog, why = c, nil
		}
	}
	if why != nil && fromForge {
		v.Rotation.Applied = false
		v.Rotation.Error = "Its Bazaar offers are invalid or clash with the Bazaar (" + *why + "); the game's own rotation is served."
		var bootErr string
		if rotation, bootErr = dryBaseRotation(in.ArchiveDir); bootErr != "" {
			v.BootError = bootErr
			return v
		}
		catalog, why = dryCatalog(pick(), rotation)
		if why != nil && forgeExchange {
			if c, baseWhy := dryCatalog(base, rotation); baseWhy == nil {
				blame(*why)
				catalog, why = c, nil
			}
		}
	}
	if why != nil {
		v.BootError = *why
		return v
	}
	v.Catalog = catalog
	return v
}

// OverlayEventWeek is the event featured in a game week.
type OverlayEventWeek struct {
	Week  int64
	Start int64 // Monday 08:00 UTC
	Name  string
	Token int32
}

// OverlayEventSchedule returns the featured events of weeks from to from+weeks-1
// according to a written rotation (featuredIndex); false if it cannot be read. Before
// first_week, no event (empty Name).
func OverlayEventSchedule(b []byte, from int64, weeks int) ([]OverlayEventWeek, bool) {
	var file eventRotationFile
	if err := forge.NewGlzReader(b, kReadJSONOpts).Read(file.read); err != nil {
		return nil, false
	}
	first, ok := gme.GameWeekOfDate(file.firstWeek)
	if !ok {
		return nil, false
	}
	out := make([]OverlayEventWeek, 0, weeks)
	for w := from; w < from+int64(weeks); w++ {
		row := OverlayEventWeek{Week: w, Start: gme.GameWeekStart(w)}
		if len(file.pool) > 0 && w >= first {
			e := file.pool[(w-first)%int64(len(file.pool))]
			row.Name, row.Token = strings.TrimSpace(e.name), e.token
		}
		out = append(out, row)
	}
	return out, true
}

// LoginCampaignDayCount returns the number of days of a written calendar, false if it
// cannot be read (strict read of the override).
func LoginCampaignDayCount(b []byte) (int, bool) {
	var days []LoginCampaignDayRow
	r := forge.NewGlzReader(b, kStrictOpts)
	if err := r.Read(func(r *forge.GlzReader) { readCalendar(r, &days) }); err != nil {
		return 0, false
	}
	return len(days), true
}

var quietLog = slog.New(slog.NewTextHandler(io.Discard, nil))
