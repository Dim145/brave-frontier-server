package themes

// Previews for the graphic designer (batch T3): the frame layout of the footer sprite sheet, read
// from the game's footer/footer_btn.plist, and the composed home screen (background, squad frame,
// footer buttons) on a 640 × 1136 screen. An approximation: the emulator is the truth.

import (
	"bytes"
	"encoding/xml"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png" // decoding of the PNGs of the game and of the themes
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	core "bfserver/internal/themes"
)

// footerPlist is the frame layout of the footer sprite sheet (TexturePacker, format 2).
const footerPlist = "footer/footer_btn.plist"

// plistFrame is a button of the sprite sheet.
type plistFrame struct {
	Name string
	// X, Y, W, H are its position on the sheet; W and H are those of the upright button
	// (rotated a quarter turn clockwise on the sheet if Rotated).
	X, Y, W, H int
	Rotated    bool
	// OffX, OffY are the position of the trimmed image in the whole button (sourceColorRect).
	OffX, OffY int
	// SrcW, SrcH are the whole button (sourceSize).
	SrcW, SrcH int
	// Home is one of the six footer buttons of the home screen.
	Home bool
}

// SheetW, SheetH are the button's position on the sprite sheet.
func (f plistFrame) SheetW() int {
	if f.Rotated {
		return f.H
	}
	return f.W
}

func (f plistFrame) SheetH() int {
	if f.Rotated {
		return f.W
	}
	return f.H
}

// homeButtons are the footer buttons of the home screen, from left to right (Home, Unit, Town,
// Shop, Summon, Social), from the emulator capture (study § 7, themes-t0-14).
var homeButtons = []string{"btn_home_01.png", "btn_unit_01.png", "btn_village_01.png", "btn_shop_01.png", "btn_Summon_01.png", "btn_friend_01.png"}

// footerFrames returns the game's frame layout, by name.
func (m *module) footerFrames(s *core.Service) ([]plistFrame, error) {
	data, err := s.ReadGameFile(footerPlist)
	if err != nil {
		return nil, tr.Errorf("file missing")
	}
	return parsePlist(data)
}

// pnode is an element of the plist.
type pnode struct {
	name string
	text strings.Builder
	kids []*pnode
}

var numRe = regexp.MustCompile(`-?\d+`)

// nums returns the numbers of a string "{{111,752},{107,104}}".
func nums(s string, n int) ([]int, bool) {
	ms := numRe.FindAllString(s, -1)
	if len(ms) != n {
		return nil, false
	}
	out := make([]int, n)
	for i, m := range ms {
		v, err := strconv.Atoi(m)
		if err != nil {
			return nil, false
		}
		out[i] = v
	}
	return out, true
}

// dictPairs returns the key, value pairs of a <dict>.
func dictPairs(d *pnode) map[string]*pnode {
	out := map[string]*pnode{}
	for i := 0; i+1 < len(d.kids); i += 2 {
		if d.kids[i].name == "key" {
			out[strings.TrimSpace(d.kids[i].text.String())] = d.kids[i+1]
		}
	}
	return out
}

// parsePlist returns the buttons of a TexturePacker plist (format 2), by name.
func parsePlist(data []byte) ([]plistFrame, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	root := &pnode{}
	stack := []*pnode{root}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, tr.Errorf("unreadable XML")
		}
		top := stack[len(stack)-1]
		switch t := tok.(type) {
		case xml.StartElement:
			n := &pnode{name: t.Name.Local}
			top.kids = append(top.kids, n)
			stack = append(stack, n)
			if len(stack) > 16 {
				return nil, tr.Errorf("nested too deep")
			}
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			top.text.Write(t)
		}
	}
	if len(root.kids) != 1 || root.kids[0].name != "plist" || len(root.kids[0].kids) != 1 || root.kids[0].kids[0].name != "dict" {
		return nil, tr.Errorf("not a plist")
	}
	frames, ok := dictPairs(root.kids[0].kids[0])["frames"]
	if !ok || frames.name != "dict" {
		return nil, tr.Errorf("no \"frames\"")
	}
	home := map[string]bool{}
	for _, n := range homeButtons {
		home[n] = true
	}
	var out []plistFrame
	for name, d := range dictPairs(frames) {
		if d.name != "dict" {
			continue
		}
		kv := dictPairs(d)
		f := plistFrame{Name: name, Home: home[name]}
		fr, ok := kv["frame"]
		if !ok {
			continue
		}
		v, ok := nums(fr.text.String(), 4)
		if !ok || v[2] <= 0 || v[3] <= 0 {
			continue
		}
		f.X, f.Y, f.W, f.H = v[0], v[1], v[2], v[3]
		f.SrcW, f.SrcH = f.W, f.H
		if r, ok := kv["rotated"]; ok {
			f.Rotated = r.name == "true"
		}
		if sc, ok := kv["sourceColorRect"]; ok {
			if v, ok := nums(sc.text.String(), 4); ok {
				f.OffX, f.OffY = v[0], v[1]
			}
		}
		if ss, ok := kv["sourceSize"]; ok {
			if v, ok := nums(ss.text.String(), 2); ok && v[0] > 0 && v[1] > 0 {
				f.SrcW, f.SrcH = v[0], v[1]
			}
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, tr.Errorf("no button")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Approximate layout of the home screen on the 640 × 1136 screen, measured on the emulator
// capture (study § 7, themes-t0-14): the counters header down to y = 150, the squad frame
// centred around y = 335, the footer on the last 108 pixels, six buttons 640/6 wide.
const (
	screenW = 640
	screenH = 1136
	headerH = 150
	frameCY = 335
	footerH = 108
)

// composeHome returns the composed home screen as JPEG. A missing or unreadable file leaves its
// place empty (night background).
func composeHome(background, frame, sheet []byte, frames []plistFrame) ([]byte, error) {
	dst := image.NewRGBA(image.Rect(0, 0, screenW, screenH))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.RGBA{10, 14, 30, 255}), image.Point{}, draw.Src)
	if img, ok := decode(background); ok {
		draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Src)
	}
	// The header (name, level, currencies) and the footer strip are not themed: darkened, in
	// their place.
	shade(dst, image.Rect(0, 0, screenW, headerH), 160)
	if img, ok := decode(frame); ok {
		b := img.Bounds()
		x, y := (screenW-b.Dx())/2, frameCY-b.Dy()/2
		draw.Draw(dst, image.Rect(x, y, x+b.Dx(), y+b.Dy()), img, b.Min, draw.Over)
	}
	shade(dst, image.Rect(0, screenH-footerH, screenW, screenH), 200)
	if img, ok := decode(sheet); ok {
		byName := map[string]plistFrame{}
		for _, f := range frames {
			byName[f.Name] = f
		}
		cell := float64(screenW) / float64(len(homeButtons))
		for i, name := range homeButtons {
			f, ok := byName[name]
			if !ok {
				continue
			}
			sub := cropFrame(img, f)
			if sub == nil {
				continue
			}
			x := int(float64(i)*cell+(cell-float64(f.SrcW))/2) + f.OffX
			y := screenH - f.SrcH + f.OffY
			b := sub.Bounds()
			draw.Draw(dst, image.Rect(x, y, x+b.Dx(), y+b.Dy()), sub, b.Min, draw.Over)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decode(b []byte) (image.Image, bool) {
	if len(b) == 0 {
		return nil, false
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	return img, err == nil
}

// shade darkens r with a black veil of opacity alpha (0 to 255).
func shade(dst draw.Image, r image.Rectangle, alpha uint8) {
	draw.Draw(dst, r, image.NewUniform(color.NRGBA{0, 0, 0, alpha}), image.Point{}, draw.Over)
}

// cropFrame returns button f of the sprite sheet, upright (nil: outside the sheet).
func cropFrame(sheet image.Image, f plistFrame) image.Image {
	r := image.Rect(f.X, f.Y, f.X+f.SheetW(), f.Y+f.SheetH()).Add(sheet.Bounds().Min)
	if !r.In(sheet.Bounds()) {
		return nil
	}
	out := image.NewNRGBA(image.Rect(0, 0, f.W, f.H))
	if !f.Rotated {
		draw.Draw(out, out.Bounds(), sheet, r.Min, draw.Src)
		return out
	}
	// Rotated a quarter turn clockwise on the sheet: turn it back a quarter turn the other
	// way.
	sw := f.SheetW()
	for oy := 0; oy < f.H; oy++ {
		for ox := 0; ox < f.W; ox++ {
			out.Set(ox, oy, sheet.At(r.Min.X+sw-1-oy, r.Min.Y+ox))
		}
	}
	return out
}
