package workshop

import (
	"bytes"
	"errors"
	"image/png"
	"testing"
)

// TestAltCrop (lots AA4 and AA5) checks the framing of an alternate artwork: none before its
// file; then its dimensions and the rule's proposal; the previews of a square being tried
// (nothing saved), the thumbnail with the game unit's element frame; an unreadable square; the
// ordinary framing refused on a game unit's alternate artwork; frozen once the generated
// portrait and thumbnails are published.
func TestAltCrop(t *testing.T) {
	f := altKindFixture(t)
	form, err := f.s.NewForm(ctx, altArtKindID, "10017")
	if err != nil {
		t.Fatal(err)
	}
	d, err := f.s.Create(ctx, f.actor, altArtKindID, form)
	if err != nil {
		t.Fatal(fieldErrors(err), err)
	}
	if _, ok := f.s.AltCrop(ctx, d); ok {
		t.Fatal("framing before the alternate artwork")
	}
	if _, err := f.s.AltCropImage(ctx, d.ID, PreviewPortrait, "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("preview before the alternate artwork: %v", err)
	}
	if _, err := f.s.Deposit(ctx, f.actor, d.ID, "alt-full", figurePNG(t, 600, 800, 150, 100, 450, 780), "upload"); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	cp, ok := f.s.AltCrop(ctx, d)
	if !ok || cp.W != 600 || cp.H != 800 || !cp.Proposed || cp.Frozen || cp.Proposal.Square.SquareText() != d.Form.Get("alt_square") {
		t.Fatalf("framing: %+v %v (square %q)", cp, ok, d.Form.Get("alt_square"))
	}
	if _, ok := f.s.UnitCrop(ctx, d); ok {
		t.Fatal("ordinary framing on a game unit's alternate artwork")
	}
	if _, err := f.s.UnitCropImage(ctx, d.ID, PreviewPortrait, "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ordinary preview on a game unit's alternate artwork: %v", err)
	}

	for what, side := range map[string]int{PreviewPortrait: PortraitSide, PreviewThumb: ThumbSide} {
		b, err := f.s.AltCropImage(ctx, d.ID, what, "200,100,200", "")
		if err != nil {
			t.Fatal(err)
		}
		if c, err := png.DecodeConfig(bytes.NewReader(b)); err != nil || c.Width != side || c.Height != side {
			t.Fatalf("preview %s: %v %v", what, c, err)
		}
	}
	var fe *FileError
	if _, err := f.s.AltCropImage(ctx, d.ID, PreviewThumb, "1,2", ""); !errors.As(err, &fe) {
		t.Fatalf("unreadable square: %v", err)
	}
	if _, err := f.s.AltCropImage(ctx, d.ID, "idle", "", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown preview: %v", err)
	}
	if d2, _ := f.s.Get(ctx, d.ID); d2.Revision != d.Revision {
		t.Fatal("the preview saved")
	}

	if _, err := f.db.Exec(ctx, "UPDATE admin_workshop_files SET published_at = 1 WHERE draft_id = $1;", d.ID); err != nil {
		t.Fatal(err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	if cp, _ := f.s.AltCrop(ctx, d); !cp.Frozen {
		t.Fatal("published alternate square not frozen")
	}
}
