package cache

// Intended deviation (E57, docs/intended-deviations.md): the frame painted at the bottom right
// of a Vortex banner stays empty when the dungeon has no time limit. The server finds, once
// after startup and in the background, the Vortex dungeons whose banner has such an empty
// frame; PermitPlace marks them (mission.addNoLimit) and the client mod writes "∞" in the frame
// (client/app/src/main/cpp/plate.c). Without Options.PlateScan (BF_VORTEX_COUNTDOWN=false),
// nothing is read.

import (
	"bytes"
	"fmt"
	"image/color"
	"image/png"
	"math"
	"time"

	"bfserver/internal/storage"
)

// The frame of a 640×224 banner: the inside of the bar, without its rounded ends and edges.
const (
	kPlateWidth, kPlateHeight = 640, 224
	kPlateX0, kPlateX1        = 445, 564
	kPlateY0, kPlateY1        = 192, 206
	// kPlateMaxRoughness: the mean luminance step between neighbouring pixels of a row, at
	// most. An empty gold, silver or red bar stays under 3 (its gradient is vertical); a frame
	// with a painted label ("Evolution Units", "Epic Crusade") or art over it is above 4
	// (435 banners of the game measured on 2026-12-13).
	kPlateMaxRoughness = 3.0
)

// emptyPlate reports whether a banner image has an empty frame at the bottom right.
func emptyPlate(data []byte) bool {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return false
	}
	b := img.Bounds()
	if b.Dx() != kPlateWidth || b.Dy() != kPlateHeight {
		return false
	}
	total := 0.0
	for y := kPlateY0; y < kPlateY1; y++ {
		prev, sum := -1.0, 0.0
		for x := kPlateX0; x < kPlateX1; x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			l := 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
			if prev >= 0 {
				sum += math.Abs(l - prev)
			}
			prev = l
		}
		total += sum / float64(kPlateX1-kPlateX0-1)
	}
	return total/float64(kPlateY1-kPlateY0) <= kPlateMaxRoughness
}

// VortexEmptyPlates returns the Vortex dungeons whose frame is empty (E57), nil until the
// background scan is over or without Options.PlateScan. Read only.
func (c *ServerCache) VortexEmptyPlates() map[int32]bool {
	if p := c.vortexPlates.Load(); p != nil {
		return *p
	}
	return nil
}

// startPlateScan reads, in the background, the banner of each Vortex dungeon without a
// dungeon key; for a dungeon alone in its area, the area tile shows the same frame, so the
// area's plate must be empty too.
func (s *setup) startPlateScan() {
	c := s.c
	candidates := map[int32]bool{}
	collect := func(p *TopologyPermits) {
		for _, id := range p.Dungeons.Values() {
			candidates[id] = true
		}
		for _, id := range p.GatedDungeons.Keys() {
			candidates[id] = true
		}
	}
	collect(&c.vortexPermits)
	for day := range c.vortexDayPermits {
		collect(&c.vortexDayPermits[day])
	}
	for _, key := range c.DungeonKeyMst() {
		delete(candidates, int32(key.DungeonID))
	}
	perArea := map[int32]int{}
	banner := map[int32]string{}
	areaOf := map[int32]int32{}
	for i := range c.dungeonMst {
		d := &c.dungeonMst[i]
		perArea[int32(d.AreaID)]++
		if candidates[int32(d.DungeonID)] {
			banner[int32(d.DungeonID)] = d.RoomAsset
			areaOf[int32(d.DungeonID)] = int32(d.AreaID)
		}
	}
	plate := map[int32]string{}
	for i := range c.clientAreaMst {
		plate[int32(c.clientAreaMst[i].AreaID)] = c.clientAreaMst[i].PlateImg
	}
	log, resolve := s.log, s.resolve
	go func() {
		start := time.Now()
		verdict := map[string]bool{}
		check := func(name string) bool {
			if name == "" {
				return false
			}
			if v, ok := verdict[name]; ok {
				return v
			}
			data, err := storage.ReadFile(resolve(kBannerDir + name))
			v := err == nil && emptyPlate(data)
			verdict[name] = v
			return v
		}
		found := map[int32]bool{}
		for id, name := range banner {
			if !check(name) {
				continue
			}
			if area := areaOf[id]; perArea[area] == 1 && !check(plate[area]) {
				continue
			}
			found[id] = true
		}
		c.vortexPlates.Store(&found)
		log.Info(fmt.Sprintf("ServerCache: %d Vortex dungeon(s) of %d with an empty time frame (%d image(s) read in %s)",
			len(found), len(banner), len(verdict), time.Since(start).Round(time.Millisecond)))
	}()
}
