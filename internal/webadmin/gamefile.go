package webadmin

// What a page says when a file of the game is missing (overlay.ErrNoGameFile): which one, where the
// server looks for it and what to do, instead of an internal error. For the fail function of a module.

import (
	"errors"
	"net/http"

	"bfserver/internal/adminauth"
	"bfserver/internal/overlay"
)

// NoGameFile is the message of a page that cannot be shown without a file of the game.
type NoGameFile struct {
	Icon, Title, Text string
	Href, Link        string // the setting that names the folder; "" when the reader may not see it
}

// NoGameFile returns the message for err, false when err is something else.
func (c *Ctx) NoGameFile(err error) (NoGameFile, bool) {
	var e *overlay.ErrNoGameFile
	if !errors.As(err, &e) {
		return NoGameFile{}, false
	}
	v := NoGameFile{Icon: "file-json", Title: tr.T(c.lang(), "A file of the game is missing"), Text: c.Localize(e)}
	if c.Account != nil && c.Account.Can(adminauth.PermConfig) {
		v.Href, v.Link = "/system#"+e.Setting, tr.T(c.lang(), "See the setting")
	}
	return v, true
}

// NoGameFileStatus is the status of that page: 200 when it is read, 409 when something was sent, so
// that a refused write is not taken for a success.
func NoGameFileStatus(r *http.Request) int {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return http.StatusOK
	}
	return http.StatusConflict
}
