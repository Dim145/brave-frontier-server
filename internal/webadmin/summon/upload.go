package summon

// A new tile image (POST /gates/images): a PNG of the size the summon screen expects, added under a
// name that is free. The game never sees a file replaced: a client keeps the images it has.

import (
	"bytes"
	img "image"
	_ "image/png" // the format the client reads
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"bfserver/internal/audit"
	"bfserver/internal/i18n"
	"bfserver/internal/webadmin"
)

// The sizes of the game's own tiles: 600 pixels wide, 440 high for a large one, 150 for a small one.
const (
	tileWidth     = 600
	tileMinHeight = 100
	tileMaxHeight = 440
	maxImage      = 2 << 20
)

var imageNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{2,60}$`)

// checkTile returns what is wrong with an uploaded tile image, in the reader's language ("": nothing).
func checkTile(c *webadmin.Ctx, data []byte) string {
	cfg, format, err := img.DecodeConfig(bytes.NewReader(data))
	if err != nil || format != "png" {
		return c.T("Choose a PNG image.")
	}
	// The size first: decoding allocates every pixel the header declares.
	if cfg.Width != tileWidth || cfg.Height < tileMinHeight || cfg.Height > tileMaxHeight {
		return c.T("This image is %d × %d pixels. A tile is %d pixels wide and %d to %d high.", cfg.Width, cfg.Height, tileWidth, tileMinHeight, tileMaxHeight)
	}
	if _, _, err := img.Decode(bytes.NewReader(data)); err != nil {
		return c.T("Choose a PNG image.")
	}
	return ""
}

func (m *module) uploadImage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	refuse := func(status int, field, text string) {
		t, err := m.s.SummonTable("gacha_category_mst.json")
		if err != nil {
			m.fail(w, r, c, err)
			return
		}
		m.renderTiles(w, r, c, status, m.tilesPage(r, c, t, nil, tilesView{Errors: []fieldErr{{field, text}}}), "")
	}
	if m.cfg.SaveImage == nil {
		refuse(http.StatusConflict, "upload-file", c.T("This server cannot store images."))
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		refuse(http.StatusUnprocessableEntity, "upload-file", c.T("Choose a PNG image."))
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxImage+1))
	if err != nil || len(data) > maxImage {
		refuse(http.StatusUnprocessableEntity, "upload-file", c.T("The image exceeds 2 MiB."))
		return
	}
	if msg := checkTile(c, data); msg != "" {
		refuse(http.StatusUnprocessableEntity, "upload-file", msg)
		return
	}
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(r.PostFormValue("name"))), ".png")
	if !imageNameRe.MatchString(name) {
		refuse(http.StatusUnprocessableEntity, "upload-name", c.T("The name has 3 to 61 lower-case letters, digits, - or _."))
		return
	}
	name += ".png"
	if m.imageOK(name) {
		refuse(http.StatusUnprocessableEntity, "upload-name", c.T("An image already has this name: choose another one."))
		return
	}
	if err := m.cfg.SaveImage(name, data); err != nil {
		m.fail(w, r, c, err)
		return
	}
	m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "gates.image", TargetKind: "file", TargetID: "content/gacha/" + name,
		Result: audit.ResultOK, Summary: i18n.Encode(tr.M("tile image %s added", name)), After: map[string]any{"bytes": len(data)}})
	http.Redirect(w, r, "/gates/tiles?"+url.Values{"uploaded": {name}}.Encode()+"#upload", http.StatusSeeOther)
}
