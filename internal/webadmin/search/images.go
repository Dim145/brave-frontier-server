package search

// Content images (batch 135, docs/web/catalog.md § "Image picker"): the "images" kind of
// the pickers (data-pick="images:<dossier>"). The files of a content/ directory as the game
// serves them (Config.ContentDir: all the content roots, from the index built at startup,
// without reading the disk or the bucket); in the workshop (parameter workshop=<id of the open
// entry, 0 for a new one>), also the files the workshop has published (even since startup)
// and those pending for the open entry.
//
//	GET /search/images?folder=gacha&q=&page=&limit=   a page (JSON, always)
//	GET /search/images?folder=gacha&id=x.png           the exact image (preview of a field)
//
// An image is designated by its file name (the JSON id); its thumbnail goes through the
// admin's route for game images (/content/…, "view" permission).

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/webadmin"
)

// WorkshopImage is a workshop file that the image picker offers.
type WorkshopImage struct {
	Name string // the file name
	// Thumb is the address of its preview in the admin (/workshop/<id>/file/<slot>):
	// a file published since startup, or pending, is not served by /content/.
	Thumb string
	Note  string // what is said under the name ("published by the workshop"…)
}

// folderRe matches a content/ directory (segments without ".." checked separately).
var folderRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+(/[A-Za-z0-9_.-]+)*$`)

const maxFolder = 100

// isImage reports whether a file is offered by the picker (the game uses PNGs and JPEGs).
func isImage(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return true
	}
	return false
}

// imageDir returns the requested directory (?folder=), false if it is invalid.
func imageDir(r *http.Request) (string, bool) {
	dir := strings.Trim(r.URL.Query().Get("folder"), "/")
	if dir == "" || len(dir) > maxFolder || !folderRe.MatchString(dir) {
		return "", false
	}
	for _, seg := range strings.Split(dir, "/") {
		if seg == "." || seg == ".." {
			return "", false
		}
	}
	return dir, true
}

// images serves the JSON of the image picker.
func (m *module) images(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	dir, ok := imageDir(r)
	if !ok {
		writeJSON(w, http.StatusBadRequest, []Item{})
		return
	}
	draft := int64(-1)
	if n, err := strconv.ParseInt(r.URL.Query().Get("workshop"), 10, 64); err == nil && n >= 0 {
		draft = n
	}
	items, more := m.searchImages(r.Context(), c, dir, draft, parseReq(r, jsonLimit, reqLang(c)))
	if more {
		w.Header().Set("X-Plus", "1")
	}
	writeJSON(w, http.StatusOK, items)
}

type imageEntry struct{ name, thumb, note string }

// searchImages returns the requested page of the images of content/<dir> (draft ≥ 0: those
// of the workshop as well).
func (m *module) searchImages(ctx context.Context, c *webadmin.Ctx, dir string, draft int64, rq req) ([]Item, bool) {
	var entries []imageEntry
	at := map[string]int{}
	if m.cfg.ContentDir != nil {
		for _, name := range m.cfg.ContentDir(dir) {
			if isImage(name) {
				at[name] = len(entries)
				entries = append(entries, imageEntry{name: name, thumb: "/content/" + dir + "/" + url.PathEscape(name)})
			}
		}
	}
	if draft >= 0 && m.cfg.Workshop != nil {
		extra, err := m.cfg.Workshop(ctx, dir, draft)
		if err != nil {
			m.log.Warn("search: workshop files unreadable", "dir", dir, "error", err, "request", c.RequestID)
		}
		added := false
		for _, a := range extra {
			if !isImage(a.Name) {
				continue
			}
			if i, ok := at[a.Name]; ok {
				entries[i].note = a.Note // already served by /content/ (published before startup)
				continue
			}
			at[a.Name] = len(entries)
			entries = append(entries, imageEntry{name: a.Name, thumb: a.Thumb, note: a.Note})
			added = true
		}
		if added {
			sort.SliceStable(entries, func(i, j int) bool { return entries[i].name < entries[j].name })
		}
	}
	item := func(e imageEntry) Item {
		return Item{ID: e.name, Label: e.name, Sub: e.note, Info: e.note, Thumb: e.thumb}
	}
	if rq.ID != "" {
		// The exact name; failing that, ignoring case (the file server also finds a file by
		// its lowercase name).
		var folded *imageEntry
		for i, e := range entries {
			if e.name == rq.ID {
				return []Item{item(e)}, false
			}
			if folded == nil && strings.EqualFold(e.name, rq.ID) {
				folded = &entries[i]
			}
		}
		if folded != nil {
			return []Item{item(*folded)}, false
		}
		return []Item{}, false
	}
	cands := make([]cand, 0, len(entries))
	for i, e := range entries {
		cands = append(cands, cand{id: -1, name: e.name, index: i})
	}
	places, more := choose(rq, cands)
	out := make([]Item, 0, len(places))
	for _, i := range places {
		out = append(out, item(entries[i]))
	}
	return out, more
}
