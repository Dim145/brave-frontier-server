package workshop

// Icons named by a form field (items, tickets): the name of a file under a content directory
// (content/item/, content/summon_ticket_v2/). A game file at that path (the template's icon) or
// one already published by the workshop is reused as is; a new name requires a file, uploaded or
// copied from the template's icon. The slot carries the file name: an icon renamed after
// publication is another file (a published file is never replaced).

import (
	"strings"

	"bfserver/internal/i18n"
)

// maxIconName is the length of an icon name.
const maxIconName = 100

// iconNameProblem says why name is not an icon name (zero Msg: it is): ASCII letters and digits,
// "_", "-", ".", no directory, ending in ".png".
func iconNameProblem(name string) i18n.Msg { return fileNameProblem(name, ".png") }

// fileNameProblem is iconNameProblem for a file with extension ext (".png", ".jpg": the battle
// background of a dungeon, batch AT7b).
func fileNameProblem(name, ext string) i18n.Msg {
	if name == "" {
		return tr.N("The file name is required.")
	}
	if len(name) > maxIconName {
		return tr.N("The file name is 100 characters at most.")
	}
	for i, c := range name {
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.'
		if !ok || (i == 0 && c == '.') {
			return tr.N("The file name has only letters and digits without accents, \"_\", \"-\" and \".\", without a directory.")
		}
	}
	if !strings.HasSuffix(name, ext) || name == ext {
		return tr.M("The file name ends with \"%s\".", ext)
	}
	return i18n.Msg{}
}

// iconProblem says why icon content/<dir><name> cannot be used (zero Msg: it can). A game file with
// this name elsewhere in the content is rejected: the server also serves by name, the phone may
// have kept it.
func (e *Env) iconProblem(dir, name string) i18n.Msg { return e.fileProblem(dir, name, ".png") }

// fileProblem is iconProblem for a file with extension ext (batch AT7b).
func (e *Env) fileProblem(dir, name, ext string) i18n.Msg {
	if why := fileNameProblem(name, ext); !why.IsZero() {
		return why
	}
	rel := dir + name
	if e.GameFile(rel) {
		return i18n.Msg{}
	}
	if _, published, err := e.s.published(rel); err == nil && published {
		return i18n.Msg{}
	}
	if e.s.cfg.GameHasName != nil && e.s.cfg.GameHasName(name) && !e.s.workshopHasName(name) {
		return tr.M("A game file is already called %s, elsewhere than under content/%s: the server also serves by name, choose another name.", name, dir)
	}
	return i18n.Msg{}
}

// iconSlot returns the slot of icon content/<dir><name>; modelIcon: the template's icon, offered
// for copy when it is a game file. Nil without a name.
func (e *Env) iconSlot(dir string, label i18n.Msg, name, modelIcon string) []Slot {
	return e.fileSlot("icon-", dir, label, name, modelIcon, SlotPNG, 0, 0)
}

// fileSlot is iconSlot for a file of type typ (SlotPNG, SlotJPG), the slot named <prefix><name>,
// with required dimensions w × h (0: free) (batch AT7b: the banner and the background of a
// dungeon, the plate of an area).
func (e *Env) fileSlot(prefix, dir string, label i18n.Msg, name, model, typ string, w, h int) []Slot {
	ext := ".png"
	if typ == SlotJPG {
		ext = ".jpg"
	}
	if !fileNameProblem(name, ext).IsZero() {
		return nil
	}
	sl := Slot{Name: prefix + name, Label: label, Path: dir + name, Type: typ, Required: true, W: w, H: h}
	if model != "" && fileNameProblem(model, ext).IsZero() && e.GameFile(dir+model) {
		sl.Model = dir + model
	}
	return []Slot{sl}
}
