package main

// Batch 135: the image picker on each image field of the admin
// (data-pick="images:<dossier>", docs/web/catalog.md § "Image picker"), in the templates and
// in the rendered pages; the directory of each is the one the field's code reads (summon:
// gachaArt and ticketIcon; shop: native banners and icons; news: banner_info_mst; events:
// contentImage).

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"bfserver/internal/workshop"
)

// imageField is a listed image field: its template, its name attribute, the kind of picker,
// and the form of the inserted value ("": the name; "folder"; "root").
type imageField struct{ file, name, pick, path string }

var imageFields = []imageField{
	{"summon/templates/new.html", "new_tile_image", "images:gacha", ""},
	{"summon/templates/new.html", "rotation_image", "images:gacha", ""},
	{"summon/templates/_fields.html", "{{.Field}}", "images:gacha", ""}, // button, background, door, banner
	{"summon/templates/tiles.html", "tile_image", "images:gacha", ""},
	{"summon/templates/tiles.html", "new_image", "images:gacha", ""},
	{"summon/templates/order.html", "art", "images:gacha", ""},
	{"summon/templates/order.html", "add_image", "images:gacha", ""},
	{"summon/templates/order.html", "default_art", "images:gacha", ""},
	{"summon/templates/rotation.html", "image", "images:gacha", ""},
	{"summon/templates/tickets.html", "image", "images:summon_ticket_v2", ""},
	{"shop/templates/_parts.html", "image", "images:bundleshop", "folder"},
	{"shop/templates/form.html", "image", "images:bundle", "folder"},
	{"shop/templates/form.html", "icon", "images:bundle", ""},
	{"news/templates/links.html", "link_image", "images:banner", ""},
	{"news/templates/links.html", "new_image", "images:banner", ""},
	{"events/templates/campaign.html", "image", "images:logincampaign", "root"},
	{"events/templates/campaign.html", "icon", "images:logincampaign", "root"},
}

var inputTagRe = regexp.MustCompile(`<input\b[^>]*>`)

func TestAdminImageFieldsInTemplates(t *testing.T) {
	read := func(f string) string {
		b, err := os.ReadFile("../../internal/webadmin/" + f)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, f := range imageFields {
		var tags []string
		for _, tag := range inputTagRe.FindAllString(read(f.file), -1) {
			if strings.Contains(tag, ` name="`+f.name+`"`) && !strings.Contains(tag, `type="hidden"`) && !strings.Contains(tag, `type="checkbox"`) {
				tags = append(tags, tag)
			}
		}
		if len(tags) != 1 {
			t.Errorf("%s: %d field(s) %q", f.file, len(tags), f.name)
			continue
		}
		tag := tags[0]
		if !strings.Contains(tag, ` data-pick="`+f.pick+`"`) {
			t.Errorf("%s, %s: no data-pick=%q", f.file, f.name, f.pick)
		}
		switch {
		case f.path == "" && strings.Contains(tag, "data-pick-path"):
			t.Errorf("%s, %s: unexpected data-pick-path", f.file, f.name)
		case f.path != "" && !strings.Contains(tag, ` data-pick-path="`+f.path+`"`):
			t.Errorf("%s, %s: no data-pick-path=%q", f.file, f.name, f.path)
		}
	}
	// A field that offers a list of images (datalist) also carries the picker: an image field
	// added later without it shows up here.
	listed := regexp.MustCompile(` list="(images|icons)-`)
	for _, f := range []string{"summon/templates/_fields.html", "summon/templates/new.html", "summon/templates/tiles.html", "summon/templates/rotation.html", "summon/templates/order.html",
		"shop/templates/_parts.html", "shop/templates/form.html", "news/templates/links.html"} {
		for _, tag := range inputTagRe.FindAllString(read(f), -1) {
			if listed.MatchString(tag) && !strings.Contains(tag, `data-pick="images:`) {
				t.Errorf("%s: image-list field without a picker: %s", f, tag)
			}
		}
	}
	// The workshop: the icon fields (objet, ticket) and the place image fields (batch AT7b: plate
	// of an area, banner and background of a dungeon) name their directory, and only they receive
	// a file with the form.
	want := map[string][2]string{"item": {"item", "icon"}, "ticket": {"summon_ticket_v2", "icon"}, "zone": {"dungeon", "plate"},
		"dungeon": {"dungeon", "banner"}}
	for _, k := range workshop.DefaultKinds() {
		fd, ok := workshop.UploadField(k)
		if w := want[k.Info().ID]; ok != (w[0] != "") || (ok && (fd.Images != w[0] || fd.Name != w[1])) {
			t.Errorf("workshop, %s: upload field %+v (%v)", k.Info().ID, fd, ok)
		}
	}
}

// TestAdminImageFieldsRendered checks that the pages rendered by the full admin (crawl,
// overlay disabled) carry the image picker of their fields. The pages that need the overlay
// check it in the tests of their module (summon, news, events, shop) and of the workshop.
func TestAdminImageFieldsRendered(t *testing.T) {
	a := startCrawlAdmin(t, "")
	a.login()
	res, body := a.do("GET", a.p("/shop/new"), nil)
	for _, w := range []string{`data-pick="images:bundle" data-pick-path="folder"`, `name="icon"`} {
		if res.StatusCode != 200 || !strings.Contains(body, w) {
			t.Errorf("/shop/new (%d): %q missing", res.StatusCode, w)
		}
	}
}
