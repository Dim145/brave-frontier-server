package workshop

// Batch 135: the icon sent with the form (item, ticket): checked like an upload, named after
// the id and its content, saved with the draft in the same transaction; a rejection saves
// nothing; two different uploads give two names; a published file is never replaced; the list
// of workshop images (image picker).

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (f *fixture) uploadFiles() []string {
	f.t.Helper()
	entries, _ := os.ReadDir(filepath.Join(f.root, "workshop", "uploads"))
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func inputField(err error, field string) string {
	var in *InputError
	if !errors.As(err, &in) {
		return ""
	}
	for _, e := range in.Errors {
		if e.Field == field {
			return en(e.Msg)
		}
	}
	return ""
}

func TestUploadInForm(t *testing.T) {
	f := kindFixture(t)
	form, err := f.s.NewForm(ctx, "item", "20000")
	if err != nil || form.Get("id") != "900001" || form.Get("icon") != "item_thum_1.png" {
		t.Fatalf("new form: %v %v", form, err)
	}

	// An invalid PNG: rejected, nothing is saved (no draft, no file, no pending store entry).
	for _, bad := range [][]byte{[]byte("not an image"), {}, append([]byte(nil), pngMagic...)} {
		_, err := f.s.CreateWithIcon(ctx, f.actor, "item", form, bad)
		if msg := inputField(err, "icon_file"); !strings.HasPrefix(msg, "Icon sent rejected") {
			t.Fatalf("invalid PNG: %v", err)
		}
	}
	// An error in another field: nothing either, even with a valid PNG.
	badForm := form.Clone()
	badForm["rarity"] = "9"
	if _, err := f.s.CreateWithIcon(ctx, f.actor, "item", badForm, pngOf(t, 98, 98, 1)); inputField(err, "rarity") == "" {
		t.Fatalf("field rejected: %v", err)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_workshop_drafts;") + f.count("SELECT COUNT(*) AS n FROM admin_workshop_files;"); n != 0 ||
		len(f.uploadFiles()) != 0 {
		t.Fatalf("a refusal saved: %d rows, depot %v", n, f.uploadFiles())
	}

	// Creation with the icon: the name comes from the id and the content, the field takes it,
	// the file enters the slot; different dimensions are only a warning.
	icon1 := pngOf(t, 64, 64, 1)
	name1 := "item_thum_900001_" + shaHex(icon1)[:8] + ".png"
	d, err := f.s.CreateWithIcon(ctx, f.actor, "item", form, icon1)
	if err != nil {
		t.Fatal(err)
	}
	if d.Form.Get("icon") != name1 || len(d.Files) != 1 || d.Files[0].Slot != "icon-"+name1 || d.Files[0].Path != "item/"+name1 ||
		d.Files[0].SHA != shaHex(icon1) || d.Files[0].Width != 64 || d.Files[0].Source != "upload" {
		t.Fatalf("creation: %+v %+v %s %s", d.Form, d.Files, d.Verdict, d.VerdictText)
	}
	if got := f.uploadFiles(); len(got) != 1 || got[0] != shaHex(icon1) {
		t.Fatalf("upload: %v", got)
	}
	// (The validation of the item needs the client tables, missing here: boot_test.go.)
	j, err := f.s.Judge(ctx, d)
	if err != nil || len(j.Files) != 1 || !j.Files[0].DimsDiffer || j.Files[0].ModelW != 98 || j.Files[0].State != FileToWrite {
		t.Fatalf("dimensions: %+v %v", j.Files, err)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_audit_log WHERE action = 'workshop.file.upload' AND target_id = $1;", "content/item/"+name1); n != 1 {
		t.Fatalf("file audit: %d", n)
	}

	// The same file, the same form: nothing changes.
	same, err := f.s.SaveWithIcon(ctx, f.actor, d.ID, d.Revision, d.Form, icon1)
	if err != nil || same.Revision != d.Revision || len(same.Files) != 1 {
		t.Fatalf("same upload: %+v %v", same, err)
	}

	// Edit with another file: another name, the old pending file goes away.
	icon2 := pngOf(t, 98, 98, 2)
	name2 := "item_thum_900001_" + shaHex(icon2)[:8] + ".png"
	edit := d.Form.Clone()
	edit["name"] = "Atelier Cure"
	d2, err := f.s.SaveWithIcon(ctx, f.actor, d.ID, d.Revision, edit, icon2)
	if err != nil {
		t.Fatal(err)
	}
	if name2 == name1 || d2.Form.Get("icon") != name2 || d2.Form.Get("name") != "Atelier Cure" || d2.Revision != d.Revision+1 ||
		len(d2.Files) != 1 || d2.Files[0].Path != "item/"+name2 {
		t.Fatalf("change: %+v %+v", d2.Form, d2.Files)
	}
	if got := f.uploadFiles(); len(got) != 1 || got[0] != shaHex(icon2) {
		t.Fatalf("upload after change: %v", got)
	}

	// A file alone, on the same form: it replaces the pending file.
	icon3 := pngOf(t, 98, 98, 3)
	d3, err := f.s.SaveWithIcon(ctx, f.actor, d.ID, d2.Revision, d2.Form, icon3)
	if err != nil || d3.Form.Get("icon") != "item_thum_900001_"+shaHex(icon3)[:8]+".png" || len(d3.Files) != 1 || d3.Files[0].SHA != shaHex(icon3) {
		t.Fatalf("file alone: %+v %+v %v", d3.Form, d3.Files, err)
	}

	// A rejection on edit saves nothing.
	if _, err := f.s.SaveWithIcon(ctx, f.actor, d.ID, d3.Revision, edit, []byte("x")); inputField(err, "icon_file") == "" {
		t.Fatalf("change rejected: %v", err)
	}
	if now, _ := f.s.Get(ctx, d.ID); now.Revision != d3.Revision || !now.Form.Equal(d3.Form) || len(now.Files) != 1 || now.Files[0].SHA != shaHex(icon3) {
		t.Fatalf("after the refusal: %+v %+v", now.Form, now.Files)
	}

	// The list of workshop images: pending, for the open content only.
	if imgs, err := f.s.Images(ctx, "item", 0); err != nil || len(imgs) != 0 {
		t.Fatalf("images, new content: %+v %v", imgs, err)
	}
	if imgs, _ := f.s.Images(ctx, "/item/", d.ID); len(imgs) != 1 || imgs[0].Name != d3.Form.Get("icon") || imgs[0].Published ||
		imgs[0].Slot != "icon-"+d3.Form.Get("icon") || imgs[0].DraftID != d.ID {
		t.Fatalf("images, open content: %+v", imgs)
	}
}

// TestUploadTicketAndToken checks that the ticket names its icon ticket_<id>_<hash>.png
// under content/summon_ticket_v2/; the token (five files with names derived from the id)
// receives nothing with its form.
func TestUploadTicketAndToken(t *testing.T) {
	f := kindFixture(t)
	form, err := f.s.NewForm(ctx, "ticket", "")
	if err != nil {
		t.Fatal(err)
	}
	form["name"] = "Atelier Ticket"
	icon := pngOf(t, 98, 98, 9)
	d, err := f.s.CreateWithIcon(ctx, f.actor, "ticket", form, icon)
	want := "ticket_9000_" + shaHex(icon)[:8] + ".png"
	if err != nil || d.Form.Get("icon") != want || len(d.Files) != 1 || d.Files[0].Path != "summon_ticket_v2/"+want || d.Verdict != VerdictReady {
		t.Fatalf("ticket: %+v %+v %v", d, d.Files, err)
	}

	// Published: a new upload takes another name; the published file stays, and the list of
	// workshop images offers it to all contents.
	p, err := f.s.Plan(ctx)
	if err != nil || p.Blocked() {
		t.Fatalf("plan: %+v %v", p, err)
	}
	if _, err := f.s.Publish(ctx, f.actor, p.Key); err != nil {
		t.Fatal(err)
	}
	published := filepath.Join(ContentRoot(f.root), "content", "summon_ticket_v2", want)
	if b, err := os.ReadFile(published); err != nil || shaHex(b) != shaHex(icon) {
		t.Fatalf("published icon: %v", err)
	}
	d, _ = f.s.Get(ctx, d.ID)
	icon2 := pngOf(t, 98, 98, 10)
	d2, err := f.s.SaveWithIcon(ctx, f.actor, d.ID, d.Revision, d.Form, icon2)
	if err != nil || d2.Form.Get("icon") == want || d2.State() != StateModified || len(d2.Files) != 2 {
		t.Fatalf("upload after publication: %+v %+v %v", d2, d2.Files, err)
	}
	if b, err := os.ReadFile(published); err != nil || shaHex(b) != shaHex(icon) {
		t.Fatalf("the published file changed: %v", err)
	}
	imgs, err := f.s.Images(ctx, "summon_ticket_v2", 0)
	if err != nil || len(imgs) != 1 || imgs[0].Name != want || !imgs[0].Published || imgs[0].DraftID != d.ID {
		t.Fatalf("images, new content: %+v %v", imgs, err)
	}
	if imgs, _ := f.s.Images(ctx, "summon_ticket_v2", d.ID); len(imgs) != 2 || imgs[1].Name != d2.Form.Get("icon") || imgs[1].Published {
		t.Fatalf("images, open content: %+v", imgs)
	}

	tok, err := f.s.NewForm(ctx, "token", "8112")
	if err != nil {
		t.Fatal(err)
	}
	tok["name"] = "Jeton"
	if _, err := f.s.CreateWithIcon(ctx, f.actor, "token", tok, icon); err == nil || !strings.Contains(enErr(err), "receives no file") {
		t.Fatalf("token: %v", err)
	}
	if n := f.count("SELECT COUNT(*) AS n FROM admin_workshop_drafts WHERE kind = 'token';"); n != 0 {
		t.Fatalf("token saved: %d", n)
	}
	if _, ok := UploadField(tokenKind{}); ok {
		t.Fatal("the token has an upload field")
	}
}
