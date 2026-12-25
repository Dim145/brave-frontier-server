// Package spritetest draws the pose sheets the tests use (batch IG7): a small character with a
// head, a body, two legs and a weapon, in the layouts asked of the image models. No game data, no
// AI: plain shapes.
package spritetest

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
)

// The sizes of the sheets.
const (
	IdleW, IdleH       = 768, 512
	AttackW, AttackH   = 1024, 512
	EffectsW, EffectsH = 1024, 512
	cell               = 256
	// Tall is the height of the resting pose in the sheets.
	Tall = 160
)

var (
	skin  = color.NRGBA{240, 200, 170, 255}
	coat  = color.NRGBA{60, 90, 200, 255}
	boots = color.NRGBA{90, 60, 30, 255}
	steel = color.NRGBA{200, 205, 215, 255}
)

func fill(img *image.NRGBA, x0, y0, x1, y1 int, c color.NRGBA) {
	draw.Draw(img, image.Rect(x0, y0, x1, y1), image.NewUniform(c), image.Point{}, draw.Src)
}

// figure draws the character facing left: x is the middle of its feet, y the ground; rise lifts
// its upper body, reach is the length of its weapon in front of it, lift the height of the
// weapon over its hands.
func figure(img *image.NRGBA, x, y, rise, reach, lift int) {
	fill(img, x-24, y-50, x-8, y, boots)
	fill(img, x+8, y-50, x+24, y, boots)
	fill(img, x-26, y-105-rise, x+26, y-45, coat)
	fill(img, x-22, y-Tall-rise, x+18, y-100-rise, skin)
	fill(img, x-reach, y-80-lift, x-20, y-70-lift, steel)
}

func encode(img image.Image) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return b.Bytes()
}

// Idle returns an idle sheet: n breathing poses (two to four), then two run poses.
func Idle(n int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, IdleW, IdleH))
	for k := range n {
		row := 0
		x := cell/2 + k*cell
		if k == 3 {
			row, x = 1, 100
		}
		figure(img, x, row*cell+230, []int{0, 6, 12, 6}[k], 60, 0)
	}
	figure(img, 360, cell+230, 0, 50, -10)
	figure(img, 620, cell+226, 0, 50, -10)
	return encode(img)
}

// Attack returns an attack sheet of n poses (eight are expected).
func Attack(n int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, AttackW, AttackH))
	for k := range n {
		figure(img, k%4*cell+cell/2+10, k/4*cell+232, 0, []int{60, 40, 30, 100, 110, 70, 115, 60}[k], []int{0, 30, 60, 0, -20, 50, 10, 0}[k])
	}
	return encode(img)
}

// Effects returns an effects sheet: eight glowing discs on black (rim: the light of the
// background, 0 for black).
func Effects(rim uint8) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, EffectsW, EffectsH))
	draw.Draw(img, img.Rect, image.NewUniform(color.NRGBA{rim, rim, rim, 255}), image.Point{}, draw.Src)
	for k := range 8 {
		cx, cy, r := k%4*cell+cell/2, k/4*cell+cell/2, 40+8*k
		for y := -r; y <= r; y++ {
			for x := -r; x <= r; x++ {
				if d := x*x + y*y; d < r*r {
					v := uint8(255 - 200*d/(r*r))
					img.SetNRGBA(cx+x, cy+y, color.NRGBA{v / 2, v, 255 - v/4, 255})
				}
			}
		}
	}
	return encode(img)
}
