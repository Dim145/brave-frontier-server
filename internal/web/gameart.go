package web

// Game images used in the page skin, read at run time from the content (BF_ASSETS_DIRS, disk
// or bucket), never embedded. A missing image is not replaced: internal/content would return
// a generated image, awkward in a page. The rendering then stays entirely CSS. The present
// ones are announced by classes on <html> ("art art-base2…") and served under
// /static/art/<key>.<ext>.

import (
	"log/slog"
	"net/http"
	"path"
	"sort"
	"strings"

	"bfserver/internal/storage"
)

// ArtFinder says where to find a content file (internal/content.Store).
type ArtFinder interface {
	// Find returns the real path of content/<rel> in the roots, false if it is missing.
	Find(rel string) (string, bool)
}

// artInventory lists the skin images (key -> file under content/).
var artInventory = []struct{ key, rel string }{
	{"base2", "common/base2.jpg"},             // background, summoning circle
	{"plate", "common/handle_name_frame.png"}, // title plate (9-slice border)
	{"elements", "common/attribute_mark.png"}, // element marks (sheet of 6)
	// Public site redesign (direction D): scenery and ornaments of the page sheets.
	{"stage", "dungeon/dungeon_battle_80055.jpg"}, // battle backdrop (home hero)
	{"circle", "gacha/magic_circle_s.png"},        // summoning circle, small
	{"circle-n", "gacha/magic_circle_n.png"},      // summoning circle, normal
	{"door", "gacha/gacha_normal_door.png"},       // summon door
	{"door-rare", "gacha/gacha_rare_door.png"},    // rare summon door
	{"gem", "common/gem_thum.png"},                // gem (prices)
	{"star", "common/star_rare.png"},              // rarity star
}

// Art holds the skin images that are present.
type Art struct {
	paths map[string]string // key -> real path
	// Images of the admin shell (adminart.go), never announced by Class.
	strips    map[string]*strip // "place-home" -> scenery strip
	portraits map[string]string // "guide-lin-happy" -> real path
}

// NewArt lists, at startup, the skin images present in the content.
func NewArt(f ArtFinder, log *slog.Logger) *Art {
	a := &Art{paths: map[string]string{}}
	if f == nil {
		return a
	}
	var missing []string
	for _, it := range artInventory {
		if p, ok := f.Find(it.rel); ok {
			a.paths[it.key] = p
		} else {
			missing = append(missing, it.rel)
		}
	}
	a.findAdminArt(f)
	if log != nil {
		if len(missing) > 0 {
			log.Info("web: skin images missing from the content, CSS rendering in their place", "missing", missing)
		} else {
			log.Debug("web: all skin images are present")
		}
	}
	return a
}

// Has reports whether the image is present.
func (a *Art) Has(key string) bool {
	if a == nil {
		return false
	}
	_, ok := a.paths[key]
	return ok
}

// Class returns the classes to set on <html> ("art art-base2 art-plate…"), "" without images.
func (a *Art) Class() string {
	if a == nil || len(a.paths) == 0 {
		return ""
	}
	keys := make([]string, 0, len(a.paths))
	for k := range a.paths {
		keys = append(keys, "art-"+k)
	}
	sort.Strings(keys)
	return "art " + strings.Join(keys, " ")
}

// serveable reports whether "base2.jpg" names a present image, with the right extension.
func (a *Art) serveable(name string) bool {
	if key, strip := strings.CutSuffix(name, ".jpg"); strip && a != nil && a.strips[key] != nil {
		return true
	}
	_, ok := a.lookup(name)
	return ok
}

func (a *Art) lookup(name string) (string, bool) {
	if a == nil {
		return "", false
	}
	ext := path.Ext(name)
	key := strings.TrimSuffix(name, ext)
	p, ok := a.paths[key]
	if !ok {
		p, ok = a.portraits[key]
	}
	if !ok || !strings.EqualFold(path.Ext(p), ext) {
		return "", false
	}
	return p, true
}

// serve serves /static/art/<key>.<ext>.
func (a *Art) serve(w http.ResponseWriter, r *http.Request, name string) {
	if a.serveStrip(w, r, name) {
		return
	}
	p, ok := a.lookup(name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f, err := storage.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentType(name))
	h.Set("Cache-Control", "public, max-age=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}
