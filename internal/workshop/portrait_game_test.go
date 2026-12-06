package workshop

// Batch UN2: the framing rule measured on the game's units. For each unit, the square from
// which the game took its portrait is found in the artwork (normalized correlation, at several
// scales, like outils/illus.py regle); the workshop's rule is validated against it, as well as
// the strip taken from the square against the game's squad crop (1W9CxaFK).
//
//	BF_UNITANIM_DATA=/src/data/game/assets/content [BF_PORTRAIT_N=200] [BF_PORTRAIT_OUT=/out] \
//	  go test ./internal/workshop/ -run TestPortraitRuleGame -v
//
// Skips without the game data (data/, outside git).

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/storage"
)

func iou(a, b Crop) float64 {
	x0, y0 := max(a.X, b.X), max(a.Y, b.Y)
	x1, y1 := min(a.X+a.W, b.X+b.W), min(a.Y+a.H, b.Y+b.H)
	if x1 <= x0 || y1 <= y0 {
		return 0
	}
	in := float64((x1 - x0) * (y1 - y0))
	return in / (float64(a.W*a.H+b.W*b.H) - in)
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// drawRect draws a frame of color c in img (debug).
func drawRect(img *image.NRGBA, r Crop, c color.NRGBA, scale float64) {
	x0, y0 := int(float64(r.X)*scale), int(float64(r.Y)*scale)
	x1, y1 := int(float64(r.X+r.W)*scale), int(float64(r.Y+r.H)*scale)
	for t := 0; t < 2; t++ {
		for x := x0; x <= x1; x++ {
			img.SetNRGBA(x, y0+t, c)
			img.SetNRGBA(x, y1-t, c)
		}
		for y := y0; y <= y1; y++ {
			img.SetNRGBA(x0+t, y, c)
			img.SetNRGBA(x1-t, y, c)
		}
	}
}

// colorStats collects the colors of the middle of the portrait square (the face) and of the rest
// of the character, by hue (10°), saturation and value (tenths).
func colorStats(g *grid, truth Crop, hist map[[3]int][2]float64) {
	k := float64(g.k)
	cx, cy, s := (float64(truth.X)+float64(truth.W)/2)/k, (float64(truth.Y)+float64(truth.H)/2)/k, float64(truth.W)/k
	for y := 0; y < g.h; y++ {
		for x := 0; x < g.w; x++ {
			i := y*g.w + x
			if g.a[i] < 200 {
				continue
			}
			r, gg, b := float64(g.rgb[i*3])/255, float64(g.rgb[i*3+1])/255, float64(g.rgb[i*3+2])/255
			mx, mn := math.Max(r, math.Max(gg, b)), math.Min(r, math.Min(gg, b))
			h := 0.0
			switch {
			case mx == mn:
			case mx == r:
				h = math.Mod((gg-b)/(mx-mn)*60+360, 360)
			case mx == gg:
				h = (b-r)/(mx-mn)*60 + 120
			default:
				h = (r-gg)/(mx-mn)*60 + 240
			}
			sat := 0.0
			if mx > 0 {
				sat = (mx - mn) / mx
			}
			key := [3]int{int(h / 10), int(sat * 10), int(mx * 10)}
			dx, dy := math.Abs(float64(x)+0.5-cx), math.Abs(float64(y)+0.5-cy)
			v := hist[key]
			switch {
			case dx < s*0.2 && dy < s*0.2:
				v[0]++
			case dx > s*0.6 || dy > s*0.6:
				v[1]++
			default:
				continue
			}
			hist[key] = v
		}
	}
}

func TestPortraitRuleGame(t *testing.T) {
	root := os.Getenv("BF_UNITANIM_DATA")
	if root == "" {
		t.Skip("BF_UNITANIM_DATA (the game's content/) missing")
	}
	mstPath := filepath.Join(root, "..", "..", "mst-json", "unit_mst.json")
	raw, err := os.ReadFile(mstPath)
	if err != nil {
		t.Skip("unit_mst.json missing: ", err)
	}
	var doc map[string][]map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	units := map[string]map[string]any{}
	for _, rows := range doc {
		for _, r := range rows {
			units[fmt.Sprint(r[colUnitID])] = r
		}
	}
	var ids []int
	for id := range units {
		n, err := strconv.Atoi(id)
		if err != nil || n >= 100000 || n%10 < 4 {
			continue
		}
		ids = append(ids, n)
	}
	sort.Ints(ids)
	want := 200
	if v, err := strconv.Atoi(os.Getenv("BF_PORTRAIT_N")); err == nil && v > 0 {
		want = v
	}
	step := max(1, len(ids)/want)
	out := os.Getenv("BF_PORTRAIT_OUT")
	var tsv strings.Builder
	tsv.WriteString("id\tscore\tface\tiou_rule\tiou_face\tcentre_rule\tcentre_face\tface_s/S\tface_dx\tface_dy\tstrip_w/S\tstrip_dx\tstrip_top\tiou_strip\n")
	var iouRule, iouFace, cenRule, cenFace, ratioS, ratioDX, ratioDY, bW, bDX, bTop, iouBand, iouBand109, logFace, logFig []float64
	defer func() {
		sd := func(v []float64) float64 {
			m := 0.0
			for _, x := range v {
				m += x
			}
			m /= math.Max(1, float64(len(v)))
			s := 0.0
			for _, x := range v {
				s += (x - m) * (x - m)
			}
			return math.Sqrt(s / math.Max(1, float64(len(v))))
		}
		mix := make([]float64, len(logFace))
		for i := range mix {
			mix[i] = (logFace[i] + logFig[i]) / 2
		}
		t.Logf("right faces %d: standard deviation of the log of the side, relative to the face %.3f, to the character %.3f", len(logFace), sd(logFace), sd(logFig))
		t.Logf("geometric mean of both: %.3f", sd(mix))
	}()
	measured, found := 0, 0
	hist := map[[3]int][2]float64{}
	defer func() {
		if len(hist) == 0 {
			return
		}
		type bin struct {
			k     [3]int
			f, o  float64
			ratio float64
		}
		var totF, totO float64
		for _, v := range hist {
			totF += v[0]
			totO += v[1]
		}
		var bins []bin
		for k, v := range hist {
			if v[0] < 30 {
				continue
			}
			bins = append(bins, bin{k, v[0], v[1], (v[0] / totF) / ((v[1] + 1) / totO)})
		}
		sort.Slice(bins, func(i, j int) bool { return bins[i].ratio > bins[j].ratio })
		for _, b := range bins[:min(60, len(bins))] {
			t.Logf("hue %3d° sat %.2f val %.2f: face %5.0f other %6.0f ratio %.1f", b.k[0]*10, float64(b.k[1])/10, float64(b.k[2])/10, b.f, b.o, b.ratio)
		}
	}()
	offset, _ := strconv.Atoi(os.Getenv("BF_PORTRAIT_OFFSET"))
	for i := offset; i < len(ids) && measured < want; i += step {
		id := strconv.Itoa(ids[i])
		fb, err1 := storage.ReadFile(filepath.Join(root, "unit", "img", "unit_ills_full_"+id+".png"))
		bb, err2 := storage.ReadFile(filepath.Join(root, "unit", "img", "unit_ills_battle_"+id+".png"))
		if err1 != nil || err2 != nil {
			continue
		}
		full, err := decodeNRGBA(fb)
		if err != nil {
			continue
		}
		battle, err := decodeNRGBA(bb)
		if err != nil || battle.Rect.Dx() != PortraitSide || battle.Rect.Dy() != PortraitSide {
			continue
		}
		W, H := full.Rect.Dx(), full.Rect.Dy()
		g := newGrid(full)
		fig, ok := g.figure(W, H)
		if !ok {
			continue
		}
		fh := fig.y1 - fig.y0
		m := findPortrait(grayOf(full), W, H, grayOf(battle), fh)
		measured++
		if m.score < 0.8 {
			fmt.Fprintf(&tsv, "%s\t%.3f\n", id, m.score)
			continue
		}
		truth := Crop{int(math.Round(m.x)), int(math.Round(m.y)), int(math.Round(m.s)), int(math.Round(m.s))}
		// The rule alone (the study's measurement), then the proposal (face, otherwise the rule).
		rs := ruleSide * fh
		rule := Crop{int(math.Round(fig.mx + ruleCX*fh - rs/2)), int(math.Round(fig.y0 + ruleCY*fh - rs/2)), int(math.Round(rs)), int(math.Round(rs))}
		p, _ := proposeOn(full)
		tcx, tcy := m.x+m.s/2, m.y+m.s/2
		cen := func(c Crop) float64 {
			return math.Hypot(float64(c.X)+float64(c.W)/2-tcx, float64(c.Y)+float64(c.H)/2-tcy) / m.s
		}
		iouRule = append(iouRule, iou(rule, truth))
		iouFace = append(iouFace, iou(p.Square, truth))
		cenRule = append(cenRule, cen(rule))
		cenFace = append(cenFace, cen(p.Square))
		line := fmt.Sprintf("%s\t%.3f\t%v\t%.3f\t%.3f\t%.3f\t%.3f", id, m.score, p.Face, iou(rule, truth), iou(p.Square, truth), cen(rule), cen(p.Square))
		face, okFace := g.findFace(fig)
		if okFace {
			found++
			if math.Hypot(face.cx-tcx, face.cy-tcy)/m.s < 0.25 { // a correct face: enough to tune the size
				ratioS = append(ratioS, m.s/face.size)
				ratioDX = append(ratioDX, (tcx-face.cx)/face.size)
				ratioDY = append(ratioDY, (tcy-face.cy)/face.size)
				logFace = append(logFace, math.Log(m.s/face.size))
				logFig = append(logFig, math.Log(m.s/fh))
			}
			line += fmt.Sprintf("\t%.3f\t%.3f\t%.3f", m.s/face.size, (tcx-face.cx)/face.size, (tcy-face.cy)/face.size)
		} else {
			line += "\t\t\t"
		}
		// The game's squad crop, relative to the portrait square.
		if band, ok := ParseBand(fmt.Sprint(units[id][colFrameHome])); ok {
			bW = append(bW, float64(band.W)/m.s)
			bDX = append(bDX, (float64(band.X)+float64(band.W)/2-tcx)/m.s)
			bTop = append(bTop, (m.y-float64(band.Y))/m.s)
			iouBand = append(iouBand, iou(p.Band, band))
			if fr, ok, _ := illustrationFrames(fb, map[string]string{colFrameHome: "1,1,1,1"}); ok {
				if b109, ok := ParseBand(fr[colFrameHome]); ok {
					iouBand109 = append(iouBand109, iou(b109, band))
				}
			}
			line += fmt.Sprintf("\t%.3f\t%.3f\t%.3f\t%.3f", float64(band.W)/m.s, (float64(band.X)+float64(band.W)/2-tcx)/m.s, (m.y-float64(band.Y))/m.s, iou(p.Band, band))
		}
		tsv.WriteString(line + fmt.Sprintf("\t%.3f\t%.3f\t%.3f", m.s/fh, (tcx-fig.mx)/fh, (tcy-fig.y0)/fh) + "\n")
		if os.Getenv("BF_PORTRAIT_HIST") != "" {
			colorStats(g, truth, hist)
		}
		if out != "" {
			sc := math.Min(1, 400/float64(max(W, H)))
			dbg := resampleCrop(full, Crop{0, 0, W, H}, int(float64(W)*sc), int(float64(H)*sc))
			for j := 0; j < len(dbg.Pix); j += 4 {
				if dbg.Pix[j+3] < 255 {
					a := int(dbg.Pix[j+3])
					for c := 0; c < 3; c++ {
						dbg.Pix[j+c] = uint8((int(dbg.Pix[j+c])*a + 200*(255-a)) / 255)
					}
					dbg.Pix[j+3] = 255
				}
			}
			drawRect(dbg, truth, color.NRGBA{0, 200, 0, 255}, sc)
			drawRect(dbg, rule, color.NRGBA{0, 0, 255, 255}, sc)
			drawRect(dbg, p.Square, color.NRGBA{255, 0, 255, 255}, sc)
			if okFace {
				drawRect(dbg, Crop{int(face.cx - face.size/2), int(face.cy - face.size/2), int(face.size), int(face.size)}, color.NRGBA{255, 160, 0, 255}, sc)
			}
			_ = os.WriteFile(filepath.Join(out, "eval_"+id+".png"), encodePNG(dbg), 0o644)
		}
	}
	frac := func(v []float64, ok func(float64) bool) float64 {
		n := 0
		for _, x := range v {
			if ok(x) {
				n++
			}
		}
		return float64(n) / math.Max(1, float64(len(v)))
	}
	t.Logf("units measured %d, kept %d (correlation ≥ 0.8), face found %d", measured, len(iouRule), found)
	t.Logf("rule alone: median IoU %.2f, IoU ≥ 0.5 %.0f %%, centre within 0.25 side %.0f %%",
		median(iouRule), 100*frac(iouRule, func(x float64) bool { return x >= 0.5 }), 100*frac(cenRule, func(x float64) bool { return x < 0.25 }))
	t.Logf("proposal: median IoU %.2f, IoU ≥ 0.5 %.0f %%, centre within 0.25 side %.0f %%",
		median(iouFace), 100*frac(iouFace, func(x float64) bool { return x >= 0.5 }), 100*frac(cenFace, func(x float64) bool { return x < 0.25 }))
	t.Logf("face → square: side %.3f, dx %.3f, dy %.3f (medians)", median(ratioS), median(ratioDX), median(ratioDY))
	t.Logf("square → strip: width %.3f, dx %.3f, top %.3f (medians); IoU of the proposed strip: median %.2f, ≥ 0.5 %.0f %%",
		median(bW), median(bDX), median(bTop), median(iouBand), 100*frac(iouBand, func(x float64) bool { return x >= 0.5 }))
	t.Logf("batch 109 strip (the torso): median IoU %.2f, ≥ 0.5 %.0f %%", median(iouBand109), 100*frac(iouBand109, func(x float64) bool { return x >= 0.5 }))
	if out != "" {
		_ = os.WriteFile(filepath.Join(out, "portrait_regle.tsv"), []byte(tsv.String()), 0o644)
	}
}

// TestElementFramesGame: the element frames taken from the game's thumbnails (as at startup),
// written to BF_PORTRAIT_OUT to look at them. Skips without the game data.
func TestElementFramesGame(t *testing.T) {
	root := os.Getenv("BF_UNITANIM_DATA")
	if root == "" {
		t.Skip("BF_UNITANIM_DATA (the game's content/) missing")
	}
	raw, err := os.ReadFile(filepath.Join(root, "..", "..", "mst-json", "unit_mst.json"))
	if err != nil {
		t.Skip("unit_mst.json missing: ", err)
	}
	var doc map[string][]map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	byElem := map[string][]int{}
	for _, rows := range doc {
		for _, r := range rows {
			if n, err := strconv.Atoi(fmt.Sprint(r[colUnitID])); err == nil && n > 0 && n < 100000 {
				e := fmt.Sprint(r[colUnitElement])
				byElem[e] = append(byElem[e], n)
			}
		}
	}
	for e := 1; e <= 6; e++ {
		ids := byElem[strconv.Itoa(e)]
		sort.Ints(ids)
		var stack []*image.NRGBA
		for _, id := range ids {
			if len(stack) >= frameSamples {
				break
			}
			b, err := storage.ReadFile(filepath.Join(root, "unit", "img", "unit_ills_thum_"+strconv.Itoa(id)+".png"))
			if err != nil {
				continue
			}
			img, err := decodeNRGBA(b)
			if err != nil || img.Rect.Dx() != ThumbSide || img.Rect.Dy() != ThumbSide {
				continue
			}
			stack = append(stack, img)
		}
		fr := frameOfThumbs(stack)
		if fr == nil {
			t.Fatalf("element %d: no frame (%d thumbnails)", e, len(stack))
		}
		n, o := 0, 0
		for i := 3; i < len(fr.ring.Pix); i += 4 {
			if fr.ring.Pix[i] != 0 {
				n++
			}
			if fr.outside[i/4] {
				o++
			}
		}
		t.Logf("element %d: %d thumbnails, %d frame pixels, %d outside", e, len(stack), n, o)
		if out := os.Getenv("BF_PORTRAIT_OUT"); out != "" {
			th := cropScaled(stack[0], Crop{0, 0, ThumbSide, ThumbSide}, ThumbSide)
			overFrame(th, fr)
			_ = os.WriteFile(filepath.Join(out, fmt.Sprintf("cadre_%d.png", e)), encodePNG(th), 0o644)
		}
	}
}
