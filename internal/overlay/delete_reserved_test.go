package overlay

import "testing"

// TestDeleteReservedFiles: the overlay refuses to delete the files of the workshop and of the
// themes (UPL-3); an unknown stray file can still be removed.
func TestDeleteReservedFiles(t *testing.T) {
	files := map[string]string{
		WorkshopDir + "/contenu/content/unit/img/unit_anime_1.png": "png",
		WorkshopDir + "/depot/abc":                                 "x",
		"themes/depot/abc":                                         "y",
		"stray/file.txt":                                           "z",
	}
	f := newFixture(t, files)
	for p := range files {
		_, _, err := f.s.Write(ctx, f.actor, OriginAdmin, "", []Change{{Path: p, Delete: true, AnyBase: true}})
		_, still := f.read(p)
		if p == "stray/file.txt" {
			if err != nil || still {
				t.Errorf("%s: %v, still there: %v", p, err, still)
			}
			continue
		}
		if err == nil || !still {
			t.Errorf("%s: deleted (err %v, still there: %v)", p, err, still)
		}
	}
}
