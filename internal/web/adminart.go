package web

// Game images of the admin shell: the scenery of each menu group, in the page header band, and
// the portraits of the guides. Like the skin images (gameart.go) they are read at run time from
// the content, never embedded, and a missing one is simply not cited: AdminArtURL returns "" and
// the band stays plain, the guide without portrait. They are kept out of artInventory, whose
// keys become classes of <html> in the three spaces.
//
// A scenery file is a full phone screen (640 x 960, up to 700 KB) of which the band shows a
// strip: the server cuts that strip once (about 25 KB) and keeps it in memory.

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"bfserver/internal/storage"
)

// Moods of a guide: help, after a success, before a point to check.
const (
	MoodNeutral = ""
	MoodHappy   = "happy"
	MoodWorried = "worried"
)

// adminPlaces are the scenery of the menu groups (AdminShell.Place): the file under content/ and
// the top of the strip, in hundredths of the image's height.
var adminPlaces = []struct {
	place, rel string
	top        int
}{
	{"home", "Randall/operating_room.jpg", 13},
	{"players", "Randall/randall_reception.jpg", 10},
	{"schedule", "land/landimg001.jpg", 25},
	{"talk", "Randall/Randall.jpg", 27},
	{"create", "Randall/randall_library.jpg", 32},
	{"economy", "village/mytown_base.jpg", 38},
	{"server", "Randall/trial_room.jpg", 22},
}

// adminGuides are the guides (Guide.Key): the number of their portrait files
// (event/thum_navi_chara<n>_<expression>.png) and their expressions, neutral, happy, worried.
var adminGuides = []struct {
	key    string
	chara  int
	frames [3]int
}{
	{"lin", 8, [3]int{0, 1, 4}},
	{"karl", 2, [3]int{0, 1, 3}},
	{"tilith", 1, [3]int{0, 1, 3}},
	{"elise", 13, [3]int{0, 2, 4}},
	{"noel", 12, [3]int{0, 1, 3}},
	{"seria", 30, [3]int{0, 1, 3}},
}

// stripHeight is the height of a scenery strip, for a 640-pixel-wide file.
const stripHeight = 230

// maxStripSource: a larger scenery file is not decoded.
const maxStripSource = 8 << 20

// stripRetry is the wait before an unreadable file is tried again (a bucket's passing error).
const stripRetry = time.Minute

// strip is a scenery strip, cut on first use.
type strip struct {
	path string
	top  int
	mu   sync.Mutex
	body []byte    // nil: not cut yet, or unreadable file
	at   time.Time // of the last attempt
}

// get returns the strip, nil if its file cannot be read.
func (s *strip) get() ([]byte, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.body == nil && time.Since(s.at) > stripRetry {
		s.body, s.at = cutStrip(s.path, s.top), time.Now()
	}
	return s.body, s.at
}

// findAdminArt lists the shell's images present in the content (NewArt).
func (a *Art) findAdminArt(f ArtFinder) {
	a.strips = map[string]*strip{}
	for _, p := range adminPlaces {
		if real, ok := f.Find(p.rel); ok {
			a.strips["place-"+p.place] = &strip{path: real, top: p.top}
		}
	}
	a.portraits = map[string]string{}
	for _, g := range adminGuides {
		for i, mood := range []string{"", "-" + MoodHappy, "-" + MoodWorried} {
			if real, ok := f.Find(fmt.Sprintf("event/thum_navi_chara%d_%d.png", g.chara, g.frames[i])); ok {
				a.portraits["guide-"+g.key+mood] = real
			}
		}
	}
}

// PlaceURL returns the address of the scenery strip of a menu group, "" without its file.
func (a *Art) PlaceURL(place string) string {
	if a == nil || a.strips["place-"+place] == nil {
		return ""
	}
	return "/static/art/place-" + place + ".jpg"
}

// GuideURL returns the address of a guide's portrait in a mood (the neutral one if that
// expression is missing), "" without its file.
func (a *Art) GuideURL(key, mood string) string {
	if a == nil {
		return ""
	}
	if mood != MoodNeutral {
		if _, ok := a.portraits["guide-"+key+"-"+mood]; ok {
			return "/static/art/guide-" + key + "-" + mood + ".png"
		}
	}
	if _, ok := a.portraits["guide-"+key]; ok {
		return "/static/art/guide-" + key + ".png"
	}
	return ""
}

// cutStrip decodes a scenery file and encodes its strip; nil: unreadable.
func cutStrip(path string, top int) []byte {
	f, err := storage.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxStripSource+1))
	if err != nil || len(data) > maxStripSource {
		return nil
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 2048 || cfg.Height > 2048 {
		return nil
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := img.Bounds()
	h := min(stripHeight*b.Dx()/640, b.Dy())
	y := min(b.Min.Y+b.Dy()*top/100, b.Max.Y-h)
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), h))
	draw.Draw(out, out.Bounds(), img, image.Pt(b.Min.X, y), draw.Src)
	var w bytes.Buffer
	if jpeg.Encode(&w, out, &jpeg.Options{Quality: 72}) != nil {
		return nil
	}
	return w.Bytes()
}

// serveStrip serves /static/art/place-<group>.jpg; false: not a scenery name.
func (a *Art) serveStrip(w http.ResponseWriter, r *http.Request, name string) bool {
	key, ok := strings.CutSuffix(name, ".jpg")
	if a == nil || !ok || a.strips[key] == nil {
		return false
	}
	body, at := a.strips[key].get()
	if body == nil {
		http.NotFound(w, r)
		return true
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", "public, max-age=86400")
	h.Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, at, bytes.NewReader(body))
	return true
}
