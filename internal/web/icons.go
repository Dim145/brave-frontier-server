package web

// Icons: a subset of Lucide (ISC license, static/icons/LICENSE.txt), stored as symbols in
// static/icons/sprite.svg and copied into the page by the icon function: no extra request,
// nothing to allow in the content policy, and the preview of the in-game pages (frame without
// scripts) shows them too.

import (
	"fmt"
	"html/template"
	"io/fs"
	"regexp"
)

var symbolRe = regexp.MustCompile(`(?s)<symbol id="([a-z0-9-]+)" viewBox="0 0 24 24">(.*?)</symbol>`)

// loadIcons reads the symbols of the sprite.
func loadIcons(fsys fs.FS) (map[string]template.HTML, error) {
	data, err := fs.ReadFile(fsys, "icons/sprite.svg")
	if err != nil {
		return nil, fmt.Errorf("web: icons: %w", err)
	}
	out := map[string]template.HTML{}
	for _, m := range symbolRe.FindAllSubmatch(data, -1) {
		out[string(m[1])] = template.HTML(m[2])
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("web: icons: no symbol in icons/sprite.svg")
	}
	return out, nil
}

// icon returns the icon name as inline SVG, decorative (aria-hidden); the text that goes with
// it carries the meaning. Nothing for an unknown name.
func (e *Engine) icon(name string) template.HTML {
	inner, ok := e.icons[name]
	if !ok {
		e.log.Warn("web: unknown icon", "name", name)
		return ""
	}
	return `<svg class="icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" ` +
		`stroke-linecap="round" stroke-linejoin="round" aria-hidden="true" focusable="false">` + inner + `</svg>`
}

// IconNames returns the available icons (tests, gallery).
func (e *Engine) IconNames() []string {
	out := make([]string, 0, len(e.icons))
	for k := range e.icons {
		out = append(out, k)
	}
	return out
}
