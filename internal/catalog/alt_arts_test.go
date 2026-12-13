package catalog

import (
	"slices"
	"testing"
	"time"

	"bfserver/internal/packets"
)

// Batch AA1: the alternate artworks in the catalog: the flag of a unit (its alternate frames),
// the ways to unlock one (the Merit Shop on sale, the achievements), the list's filter.
func TestAltArts(t *testing.T) {
	src, _ := unitSources()
	for i := range src.Units {
		switch src.Units[i].ID {
		case 40017:
			src.Units[i].ExtHomeImgPos = "0:0"
		case 10017:
			src.Units[i].ExtSkillCutinImgPos = "1:2"
		}
	}
	src.Trades = []packets.AchievementTradeMst{
		{ID: 99700031, Name: "Alternate Art: Vargas", Price: 5000, RewardInfo: "15:10017:1:0:0",
			StartDate: "2010-01-01 00:00:00", EndDate: "2011-12-31 23:59:59"}, // closed
		{ID: 99700036, Name: "Alternate Art: Eze", Price: 10000, RewardInfo: "15:40017:1:0:0",
			StartDate: "2020-01-01 00:00:00", EndDate: "2037-12-31 23:59:59"},
		{ID: 80100392, Name: "Imp Key", Price: 4000, RewardInfo: "9:80100:1"},
	}
	src.Achievements = []packets.AchievementSubjectMst{
		{ID: 99900011, Name: "\"Strategy Zone Battle No. X2\" Cleared in 30 Turns", RewardInfo: "15:10017:1:0:0"},
		{ID: 1000, Name: "Other", RewardInfo: "3:0:50000:0:0"},
	}
	s := Build(src)
	now := monday.Add(time.Hour)

	var flagged []int32
	for _, u := range s.Units() {
		if u.AltArt {
			flagged = append(flagged, u.ID)
		}
	}
	slices.Sort(flagged)
	if !slices.Equal(flagged, []int32{10017, 40017}) {
		t.Fatalf("units with an alternate artwork: %v", flagged)
	}
	if u, _ := s.Unit(40017); u.AltThumb() != "unit/img/unit_ills_thum_40017_2.png" || u.AltIllustration() != "unit/img/unit_ills_full_40017_2.png" {
		t.Errorf("files: %s %s", u.AltThumb(), u.AltIllustration())
	}

	if got := s.AltArtOffers(40017, now.Unix()); len(got) != 1 || got[0].Kind != AltArtMerit || got[0].Price != 10000 || got[0].ID != 99700036 {
		t.Errorf("Eze: %+v", got)
	}
	// The closed offer is left out; the achievement stays.
	if got := s.AltArtOffers(10017, now.Unix()); len(got) != 1 || got[0].Kind != AltArtAchievement || got[0].ID != 99900011 {
		t.Errorf("Vargas: %+v", got)
	}
	if got := s.AltArtOffers(30017, now.Unix()); len(got) != 0 {
		t.Errorf("Lance: %+v", got)
	}
	if got := s.AltArtOffers(10017, time.Date(2011, 6, 1, 0, 0, 0, 0, time.UTC).Unix()); len(got) != 2 || got[0].Kind != AltArtMerit {
		t.Errorf("Vargas in 2011: %+v", got)
	}

	res := s.FacetUnits(UnitFilter{AltArt: true}, now)
	var ids []int32
	for _, u := range res.Units {
		ids = append(ids, u.ID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []int32{10017, 40017}) || res.Counts.AltArt != 2 {
		t.Errorf("filter: %v, count %d", ids, res.Counts.AltArt)
	}
	if c := s.FacetUnits(UnitFilter{Elements: []string{"fire"}}, now).Counts; c.AltArt != 1 {
		t.Errorf("count among the fire units: %d", c.AltArt)
	}
}
