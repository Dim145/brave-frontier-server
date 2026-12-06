package search

// Batch 135: the "images" kind of the picker (data-pick="images:<dossier>"): the files of a
// content directory (images only), the search, browsing page by page, the exact name
// (preview), a rejected directory; in the workshop, its published files and those of the
// open entry as well; none of this in the palette or the search page.

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func imagesEnv(t *testing.T, workshopErr error) *env {
	return newEnvWith(t, false, func(cfg *Config) {
		cfg.ContentDir = func(dir string) []string {
			switch dir {
			case "gacha":
				return []string{"Banner_Fire.png", "btn_gate.png", "gWaitRed.txt", "tile_10.jpg", "tile_11.png", "tile_12.png"}
			case "item":
				return []string{"item_thum_1.png", "item_thum_900001_aaaaaaaa.png"}
			}
			return nil
		}
		cfg.Workshop = func(_ context.Context, dir string, draft int64) ([]WorkshopImage, error) {
			if workshopErr != nil {
				return nil, workshopErr
			}
			if dir != "item" {
				return nil, nil
			}
			out := []WorkshopImage{
				{Name: "item_thum_900001_aaaaaaaa.png", Thumb: "/workshop/1/file/icone-item_thum_900001_aaaaaaaa.png", Note: "published by the workshop"},
				{Name: "item_thum_900002_bbbbbbbb.png", Thumb: "/workshop/2/file/icone-item_thum_900002_bbbbbbbb.png", Note: "published by the workshop"},
			}
			if draft == 3 {
				out = append(out, WorkshopImage{Name: "item_thum_900003_cccccccc.png", Thumb: "/workshop/3/file/x", Note: "uploaded, pending \"Publish\""})
			}
			return out, nil
		}
	})
}

func names(items []Item) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func TestSearchImages(t *testing.T) {
	b := imagesEnv(t, nil).owner()
	// The whole directory, images only, in list order; the name is the id and the label;
	// the thumbnail goes through /content/.
	got := b.items("/search/images?folder=gacha")
	if strings.Join(names(got), ",") != "Banner_Fire.png,btn_gate.png,tile_10.jpg,tile_11.png,tile_12.png" ||
		got[0].Label != "Banner_Fire.png" || got[0].Thumb != "/content/gacha/Banner_Fire.png" || got[0].Sub != "" {
		t.Errorf("browse: %+v", got)
	}
	// The search (words, ignoring case and "_"); a numeric query searches in the name.
	if got := b.items("/search/images?folder=gacha&q=tile+1"); strings.Join(names(got), ",") != "tile_10.jpg,tile_11.png,tile_12.png" {
		t.Errorf("search: %v", names(got))
	}
	if got := b.items("/search/images?folder=gacha&q=12"); strings.Join(names(got), ",") != "tile_12.png" {
		t.Errorf("search for a number: %v", names(got))
	}
	if got := b.items("/search/images?folder=gacha&q=fire"); len(got) != 1 || got[0].ID != "Banner_Fire.png" {
		t.Errorf("case: %v", names(got))
	}
	// Pages.
	page, more := b.itemsMore("/search/images?folder=gacha&limit=2")
	if strings.Join(names(page), ",") != "Banner_Fire.png,btn_gate.png" || !more {
		t.Errorf("page 1: %v %v", names(page), more)
	}
	page, more = b.itemsMore("/search/images?folder=gacha&limit=2&page=3")
	if strings.Join(names(page), ",") != "tile_12.png" || more {
		t.Errorf("page 3: %v %v", names(page), more)
	}
	// The exact name (preview of a field), case-insensitive as a fallback; a missing file:
	// nothing; a long name passes.
	if got := b.items("/search/images?folder=gacha&id=tile_11.png"); len(got) != 1 || got[0].ID != "tile_11.png" {
		t.Errorf("exact name: %+v", got)
	}
	if got := b.items("/search/images?folder=gacha&id=banner_fire.png"); len(got) != 1 || got[0].ID != "Banner_Fire.png" {
		t.Errorf("case-insensitive: %+v", got)
	}
	if got := b.items("/search/images?folder=gacha&id=absent.png"); len(got) != 0 {
		t.Errorf("missing: %+v", got)
	}
	if got := b.items("/search/images?folder=gacha&id=gWaitRed.txt"); len(got) != 0 {
		t.Errorf("a file that is not an image: %+v", got)
	}
	if got := b.items("/search/images?folder=gacha&id=" + strings.Repeat("a", 60) + ".png"); len(got) != 0 {
		t.Errorf("long name: %+v", got)
	}
	// An unknown directory: nothing; an invalid directory: 400.
	if got := b.items("/search/images?folder=inconnu"); len(got) != 0 {
		t.Errorf("unknown folder: %+v", got)
	}
	for _, d := range []string{"", "..", "gacha/../item", "a%20b", "gacha/.", strings.Repeat("a", 101)} {
		if code, body, _ := b.get("/search/images?folder="+d, "application/json"); code != 400 || strings.TrimSpace(body) != "[]" {
			t.Errorf("folder %q: %d %s", d, code, body)
		}
	}
	// Outside the workshop: the content index alone.
	if got := b.items("/search/images?folder=item"); strings.Join(names(got), ",") != "item_thum_1.png,item_thum_900001_aaaaaaaa.png" {
		t.Errorf("outside the workshop: %v", names(got))
	}
	// In the workshop (new entry: workshop=0): its published files as well, in their place in
	// the order; a file already served keeps its /content/ thumbnail and gains the note.
	got = b.items("/search/images?folder=item&workshop=0")
	if strings.Join(names(got), ",") != "item_thum_1.png,item_thum_900001_aaaaaaaa.png,item_thum_900002_bbbbbbbb.png" ||
		got[1].Thumb != "/content/item/item_thum_900001_aaaaaaaa.png" || got[1].Sub != "published by the workshop" ||
		got[2].Thumb != "/workshop/2/file/icone-item_thum_900002_bbbbbbbb.png" {
		t.Errorf("workshop, new content: %+v", got)
	}
	// The open entry: its pending files too; the preview of its icon.
	if got := b.items("/search/images?folder=item&workshop=3&id=item_thum_900003_cccccccc.png"); len(got) != 1 ||
		!strings.Contains(got[0].Sub, "pending") || got[0].Thumb != "/workshop/3/file/x" {
		t.Errorf("workshop, open content: %+v", got)
	}
	if got := b.items("/search/images?folder=item&workshop=2&q=900003"); len(got) != 0 {
		t.Errorf("the file pending for another content: %+v", got)
	}
	// Neither the palette nor the search page searches in the images.
	_, body, _ := b.get("/search?q=tile&format=json", "")
	if strings.Contains(body, "tile_1") {
		t.Errorf("palette: %s", body)
	}
	if _, page, _ := b.get("/search?q=tile", ""); strings.Contains(page, "tile_1") || strings.Contains(page, `value="images"`) {
		t.Error("search page: images present")
	}
}

// TestSearchImagesWorkshopDown checks that an unreadable workshop does not prevent the
// content list.
func TestSearchImagesWorkshopDown(t *testing.T) {
	b := imagesEnv(t, errors.New("database closed")).owner()
	if got := b.items("/search/images?folder=item&workshop=0"); len(got) != 2 {
		t.Errorf("workshop down: %v", names(got))
	}
	// Without a content list: nothing, without error.
	b = newEnv(t, false).owner()
	if got := b.items("/search/images?folder=gacha"); len(got) != 0 {
		t.Errorf("without content: %+v", got)
	}
}
