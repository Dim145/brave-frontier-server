package admincore

// Batch AA2: a player's alternate artworks (give, remove, list) and the artwork a unit shows
// (EditUnit.AltArt), on the tables and the archive of the oracle; skips without data.

import (
	"testing"

	"bfserver/internal/archive"
	"bfserver/internal/audit"
	"bfserver/internal/gme"
)

func TestAltArts(t *testing.T) {
	s, d := newService(t)
	c := withOracle(t)
	plain, _ := pickUnits(t, c)
	var species int64
	all := archive.UnitArchiverInstance().All()
	for _, id := range AltArtSpecies() {
		if rec, ok := all[uint32(id)]; ok && len(rec.Stats) > 0 {
			species = id
			break
		}
	}
	if species == 0 {
		t.Skip("no unit with an alternate artwork in the oracle's archive")
	}
	uid := give(t, s, "P1", UnitGift{UnitID: species})
	other := give(t, s, "P1", UnitGift{UnitID: species})
	on, off := true, false

	// Not unlocked: the unit cannot show it.
	refusedEdit(t, s, d, uid, UnitEdit{AltArt: &on}, "alt_art_locked")

	// Give: rejected for a species without one and for one already unlocked.
	if err := s.GiveAltArt(ctx, admin, "P1", plain, "test"); AsError(err) == nil || AsError(err).Code != "no_alt_art" {
		t.Fatalf("GiveAltArt(%d) without an artwork: %v", plain, err)
	}
	if r := lastAudit(t, d, "players.altart.give"); r.Result != audit.ResultRefused {
		t.Errorf("refusal not audited: %+v", r)
	}
	if err := s.GiveAltArt(ctx, admin, "P1", species, "test"); err != nil {
		t.Fatalf("GiveAltArt: %v", err)
	}
	if r := lastAudit(t, d, "players.altart.give"); r.Result != audit.ResultOK {
		t.Errorf("give not audited: %+v", r)
	}
	if err := s.GiveAltArt(ctx, admin, "P1", species, ""); AsError(err) == nil || AsError(err).Code != "alt_art_owned" {
		t.Fatalf("second GiveAltArt: %v", err)
	}
	if !unit(t, s, "P1", uid).AltArt {
		t.Fatal("PlayerUnit.AltArt false after the unlock")
	}

	// The unit shows it, then the list counts it.
	if _, after, err := s.EditUnit(ctx, admin, "P1", uid, UnitEdit{AltArt: &on}); err != nil || after.ImgType != gme.UnitImgTypeAlt {
		t.Fatalf("EditUnit(alternate): %v %+v", err, after.ImgType)
	}
	if got := unit(t, s, "P1", uid).ImgType; got != gme.UnitImgTypeAlt {
		t.Fatalf("unit_img_type %d", got)
	}
	arts, err := s.PlayerAltArts(ctx, "P1")
	if err != nil || len(arts) != 1 || arts[0].UnitID != species || !arts[0].Known || arts[0].Owned != 2 || arts[0].Shown != 1 {
		t.Fatalf("PlayerAltArts: %v %+v", err, arts)
	}
	if _, after, err := s.EditUnit(ctx, admin, "P1", other, UnitEdit{AltArt: &on}); err != nil || after.ImgType != gme.UnitImgTypeAlt {
		t.Fatalf("EditUnit(other): %v", err)
	}
	if _, after, err := s.EditUnit(ctx, admin, "P1", other, UnitEdit{AltArt: &off}); err != nil || after.ImgType != 0 {
		t.Fatalf("EditUnit(ordinary): %v", err)
	}

	// Remove: the unit goes back to the ordinary artwork; a second removal is rejected.
	out, err := s.RemoveAltArt(ctx, admin, "P1", species, "test")
	if err != nil || out.Units != 1 {
		t.Fatalf("RemoveAltArt: %v %+v", err, out)
	}
	if u := unit(t, s, "P1", uid); u.ImgType != 0 || u.AltArt {
		t.Fatalf("after removal: img %d, unlocked %v", u.ImgType, u.AltArt)
	}
	if arts, _ := s.PlayerAltArts(ctx, "P1"); len(arts) != 0 {
		t.Fatalf("still listed: %+v", arts)
	}
	if _, err := s.RemoveAltArt(ctx, admin, "P1", species, ""); AsError(err) == nil || AsError(err).Code != "alt_art_missing" {
		t.Fatalf("second RemoveAltArt: %v", err)
	}
	if r := lastAudit(t, d, "players.altart.remove"); r.Result != audit.ResultRefused {
		t.Errorf("refusal not audited: %+v", r)
	}
	if _, err := s.PlayerAltArts(ctx, "NOPE"); AsError(err) == nil {
		t.Fatal("PlayerAltArts of an unknown player")
	}
}
