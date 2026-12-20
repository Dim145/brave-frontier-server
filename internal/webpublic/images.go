package webpublic

// Game images (unit thumbnails and artworks): read at run time from the content
// (BF_ASSETS_DIRS, disk or bucket), never embedded or versioned. The site serves them itself,
// under /img/unit/, without the session cookie that /content/ sets on the game port. A page
// only cites an image if the file exists: otherwise it keeps its CSS-drawn fallback (medallion
// in the element's tint, door without figures).

import (
	"encoding/binary"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"bfserver/internal/storage"
	"bfserver/internal/web"
)

// imageTTL is how long the presence of a file is taken for granted.
const imageTTL = 10 * time.Minute

// maxImageMemo is the size of the presence table (reset beyond it).
const maxImageMemo = 50000

// thumbSize is the side of a game unit thumbnail, in pixels.
const thumbSize = 102

type imageInfo struct {
	ok   bool
	w, h int
	sig  string // identity of the file (with the dimensions): a downscaled image is valid only for it
	at   time.Time
}

// images tracks the presence of the content images, checked on demand.
type images struct {
	finder web.ArtFinder
	mu     sync.Mutex
	memo   map[string]imageInfo
}

func newImages(f web.ArtFinder) *images { return &images{finder: f, memo: map[string]imageInfo{}} }

func thumbRel(id int32) string { return "unit/img/unit_ills_thum_" + strconv.Itoa(int(id)) + ".png" }
func fullRel(id int32) string  { return "unit/img/unit_ills_full_" + strconv.Itoa(int(id)) + ".png" }

// altThumbRel and altFullRel are the alternate artwork of a unit (docs/web/public-site.md
// § "Alternate artwork"): the client appends "_2" to the names.
func altThumbRel(id int32) string {
	return "unit/img/unit_ills_thum_" + strconv.Itoa(int(id)) + "_2.png"
}
func altFullRel(id int32) string {
	return "unit/img/unit_ills_full_" + strconv.Itoa(int(id)) + "_2.png"
}

// thumbSrc, fullSrc, altThumbSrc and altFullSrc return the addresses served by the site.
func thumbSrc(id int32) string    { return "/img/unit/" + strconv.Itoa(int(id)) + ".png" }
func fullSrc(id int32) string     { return "/img/unit/" + strconv.Itoa(int(id)) + "-full.png" }
func altThumbSrc(id int32) string { return "/img/unit/" + strconv.Itoa(int(id)) + "-alt.png" }
func altFullSrc(id int32) string  { return "/img/unit/" + strconv.Itoa(int(id)) + "-full-alt.png" }

// info reports whether the file rel is in the content; size: also read its dimensions (PNG).
func (im *images) info(rel string, size bool, now time.Time) imageInfo {
	if im == nil || im.finder == nil {
		return imageInfo{}
	}
	im.mu.Lock()
	if v, ok := im.memo[rel]; ok && !now.Before(v.at) && now.Sub(v.at) < imageTTL && (!size || !v.ok || v.w > 0) {
		im.mu.Unlock()
		return v
	}
	im.mu.Unlock()
	v := imageInfo{at: now}
	if p, ok := im.finder.Find(rel); ok {
		v.ok = true
		if size {
			v.w, v.h, v.sig = pngHead(p)
		}
	}
	im.mu.Lock()
	if len(im.memo) >= maxImageMemo {
		im.memo = map[string]imageInfo{}
	}
	im.memo[rel] = v
	im.mu.Unlock()
	return v
}

// hasThumb reports whether the unit has its thumbnail.
func (im *images) hasThumb(id int32, now time.Time) bool { return im.info(thumbRel(id), false, now).ok }

// full returns the unit's full-length artwork and its dimensions (0 if they cannot be read).
func (im *images) full(id int32, now time.Time) (w, h int, ok bool) {
	v := im.info(fullRel(id), true, now)
	return v.w, v.h, v.ok
}

// altFull returns the unit's alternate full-length artwork and its dimensions.
func (im *images) altFull(id int32, now time.Time) (w, h int, ok bool) {
	v := im.info(altFullRel(id), true, now)
	return v.w, v.h, v.ok
}

// pngHead returns the dimensions of a PNG, read from its header (IHDR), and the identity of
// the file (path, size, time, storage tag); 0, 0 if the file is not one.
func pngHead(p string) (int, int, string) {
	f, err := storage.Open(p)
	if err != nil {
		return 0, 0, ""
	}
	defer f.Close()
	var head [24]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		return 0, 0, ""
	}
	if string(head[:8]) != "\x89PNG\r\n\x1a\n" || string(head[12:16]) != "IHDR" {
		return 0, 0, ""
	}
	w, h := binary.BigEndian.Uint32(head[16:20]), binary.BigEndian.Uint32(head[20:24])
	if w == 0 || h == 0 || w > 16384 || h > 16384 {
		return 0, 0, ""
	}
	sig := p
	if st, err := f.Stat(); err == nil {
		sig += "\x00" + strconv.FormatInt(st.Size(), 10) + "\x00" + strconv.FormatInt(st.ModTime().UnixNano(), 10) + "\x00" + storage.ETag(st)
	}
	return int(w), int(h), sig
}

// serve serves /img/unit/<id>.png, <id>-full.png, <id>-alt.png and <id>-full-alt.png. 404 without a body if the file
// is missing (the page then does not cite it).
func (im *images) serve(w http.ResponseWriter, r *http.Request, rel string) {
	im.serveFile(w, r, rel, imageCache)
}

// imageCache is the cache policy of the unit images.
const imageCache = "public, max-age=86400"

// serveFile serves the file rel with the cache policy cache.
func (im *images) serveFile(w http.ResponseWriter, r *http.Request, rel, cache string) {
	h := w.Header()
	notFound := func() {
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Cache-Control", "public, max-age=60")
		w.WriteHeader(http.StatusNotFound)
	}
	if im == nil || im.finder == nil {
		notFound()
		return
	}
	p, ok := im.finder.Find(rel)
	if !ok {
		notFound()
		return
	}
	f, err := storage.Open(p)
	if err != nil {
		notFound()
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		notFound()
		return
	}
	h.Set("Content-Type", "image/png")
	h.Set("Cache-Control", cache)
	http.ServeContent(w, r, "", st.ModTime(), f)
}
