package catalog

// Alternate artworks (batch AA1, docs/web/public-site.md § "Alternate artwork"): how a
// player unlocks the alternate artwork of a species. The Merit Shop sells it
// (achievement_trade_mst, reward "15:<unit>:1:0:0"), an achievement may pay it
// (achievement_subject_mst, same reward, deviation E58).

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// Ways to unlock an alternate artwork.
const (
	AltArtMerit       = "merit"       // a Merit Shop offer
	AltArtAchievement = "achievement" // an achievement's reward
)

// AltArtOffer is a way to unlock the alternate artwork of a species.
type AltArtOffer struct {
	Kind  string // AltArtMerit, AltArtAchievement
	ID    int32  // the offer or the achievement
	Title string // its name in the tables
	Price int32  // AltArtMerit: Merit points
	// AltArtMerit: the offer's window, Unix seconds in the server's time zone (0: none).
	Start, End int64
}

// OpenAt reports whether the offer is on sale at now (an achievement always is).
func (o AltArtOffer) OpenAt(now int64) bool {
	return (o.Start == 0 || now >= o.Start) && (o.End == 0 || now <= o.End)
}

// altArtTarget returns the species of a packed reward "15:<unit>:…", 0 for another reward.
func altArtTarget(packed string) int32 {
	kind, rest, ok := strings.Cut(strings.TrimSpace(packed), ":")
	if !ok || kind != "15" {
		return 0
	}
	target, _, _ := strings.Cut(rest, ":")
	id, err := strconv.ParseInt(target, 10, 32)
	if err != nil || id <= 0 {
		return 0
	}
	return int32(id)
}

// mstTime parses a date of the tables ("2006-01-02 15:04:05") in zone; 0 if empty or bad.
func mstTime(v string, zone *time.Location) int64 {
	t, err := time.ParseInLocation(time.DateTime, strings.TrimSpace(v), zone)
	if err != nil {
		return 0
	}
	return t.Unix()
}

func (s *Snapshot) buildAltArts(src Sources) {
	s.altArts = map[int32][]AltArtOffer{}
	zone := s.live.Zone()
	for _, t := range src.Trades {
		if unit := altArtTarget(t.RewardInfo); unit != 0 {
			s.altArts[unit] = append(s.altArts[unit], AltArtOffer{Kind: AltArtMerit, ID: int32(t.ID), Title: t.Name,
				Price: int32(t.Price), Start: mstTime(t.StartDate, zone), End: mstTime(t.EndDate, zone)})
		}
	}
	for _, a := range src.Achievements {
		if unit := altArtTarget(a.RewardInfo); unit != 0 {
			s.altArts[unit] = append(s.altArts[unit], AltArtOffer{Kind: AltArtAchievement, ID: int32(a.ID), Title: a.Name})
		}
	}
	for _, offers := range s.altArts {
		slices.SortStableFunc(offers, func(a, b AltArtOffer) int {
			if a.Kind != b.Kind {
				return strings.Compare(b.Kind, a.Kind) // the Merit Shop first
			}
			return int(a.ID) - int(b.ID)
		})
	}
}

// AltArtOffers returns the ways to unlock the alternate artwork of species unit: the Merit
// Shop offers on sale at now, then the achievements that pay it.
func (s *Snapshot) AltArtOffers(unit int32, now int64) []AltArtOffer {
	var out []AltArtOffer
	for _, o := range s.altArts[unit] {
		if o.OpenAt(now) {
			out = append(out, o)
		}
	}
	return out
}
