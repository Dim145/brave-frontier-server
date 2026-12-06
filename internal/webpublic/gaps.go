package webpublic

// Automatic section of the bounties (bounty.go): what the server itself knows of its gaps.
// Three reports, all held in memory by the server: none reads the database or the disk, and
// they are only redone when the page or a list is rendered (once per minute and per language
// at most, the rest comes out of the render cache).
//
//   - the files the game requested and the server does not have (internal/content, the
//     report the admin shows under /operations/missing-files);
//   - the missions of the game table that have no battle (neither archived nor handmade);
//   - the named units missing an image (thumbnail, artwork, battle sprite).
//
// The first report comes from requests: anyone can request a path on the game port. The site
// therefore publishes only what has the shape of a game file (restricted character set,
// bounded depth and length, an extension), in bounded number, and only as plain text: never
// a link, never in the HTML of the page.

import (
	"bytes"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Gaps is what the server knows of its gaps, reported by cmd/bfserver.
type Gaps struct {
	// Misses: the requested and missing files: path (under /content or /mst) and number of
	// requests (content.Store.Misses); nil: report unknown.
	Misses map[string]int
	// Missions: the number of missions in the game table; NoBattle: those that have no
	// battle, in table order.
	Missions int
	NoBattle []GapMission
	// Units: the number of named units; ArtKnown: the content is indexed, NoArt gives
	// those missing an image, in table order.
	Units    int
	ArtKnown bool
	NoArt    []GapUnit
}

// GapMission is a mission without a battle.
type GapMission struct {
	ID   int32
	Name string
}

// GapUnit is a unit missing an image; each true field is a missing file.
type GapUnit struct {
	ID     int32
	Name   string
	Thumb  bool // thumbnail (unit_ills_thum)
	Full   bool // artwork (unit_ills_full)
	Sprite bool // battle sprite (unit_anime and unit_cgg)
}

// Bounds of the published lists.
const (
	maxGapFiles = 2000
	maxGapRows  = 5000
)

// Lists of the automatic section, served under /bounty/lists/<name>.txt. A bounty id has a
// number after its hyphen: these names cannot be one.
const (
	listFiles    = "auto-files"
	listMissions = "auto-missions"
	listUnits    = "auto-units"
)

// autoList reports whether name is a list of the automatic section.
func autoList(name string) bool {
	return name == listFiles || name == listMissions || name == listUnits
}

// missRe matches a path that has the shape of a game file: under /content or /mst, six
// directories at most, segments of letters, digits, "_", "-" and "." that do not start with
// a dot, an extension of 1 to 5 letters or digits.
var missRe = regexp.MustCompile(`^/(content|mst)(/[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}){1,6}\.[A-Za-z0-9]{1,5}$`)

// gapFile is a requested and missing file.
type gapFile struct {
	path  string
	count int
}

// cleanMisses returns the requested and missing files the site can publish, by path, and the
// number of requests they total. Beyond maxGapFiles, the most requested are kept; capped says
// so.
func cleanMisses(misses map[string]int) (files []gapFile, requests int, capped bool) {
	for p, n := range misses {
		if n <= 0 || len(p) > 200 || strings.Contains(p, "..") || !missRe.MatchString(p) {
			continue
		}
		files = append(files, gapFile{p, n})
	}
	if len(files) > maxGapFiles {
		sort.Slice(files, func(i, j int) bool {
			if files[i].count != files[j].count {
				return files[i].count > files[j].count
			}
			return files[i].path < files[j].path
		})
		files, capped = files[:maxGapFiles], true
	}
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })
	for _, f := range files {
		requests += f.count
	}
	return files, requests, capped
}

// gapSet holds the gaps of a world, ready to show.
type gapSet struct {
	known    bool // Config.Gaps is set
	raw      Gaps
	files    []gapFile
	requests int
	capped   bool
	noThumb  int
	noFull   int
	noSprite int
}

// gapsNow returns the gaps, reported once per world and only if the page asks for them.
func (w *world) gapsNow(s *Site) *gapSet {
	w.gapsOnce.Do(func() {
		g := &gapSet{}
		if s.cfg.Gaps != nil {
			g.known, g.raw = true, s.cfg.Gaps()
			g.files, g.requests, g.capped = cleanMisses(g.raw.Misses)
			for _, u := range g.raw.NoArt {
				if u.Thumb {
					g.noThumb++
				}
				if u.Full {
					g.noFull++
				}
				if u.Sprite {
					g.noSprite++
				}
			}
		}
		w.gaps = g
	})
	return w.gaps
}

// tabSafe puts a game name on a list line: no tab and no line break.
var tabSafe = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")

// list returns a list of the automatic section, as plain text; false: nothing to list.
func (g *gapSet) list(name string) ([]byte, bool) {
	var b bytes.Buffer
	switch name {
	case listFiles:
		if len(g.files) == 0 {
			return nil, false
		}
		b.WriteString("# files the game asked for and this server does not have (path under the game's content root)\n")
		for _, f := range g.files {
			b.WriteString(f.path)
			b.WriteByte('\n')
		}
	case listMissions:
		if len(g.raw.NoBattle) == 0 {
			return nil, false
		}
		b.WriteString("# missions of the game's table without a battle on this server: mission id, name\n")
		for i, m := range g.raw.NoBattle {
			if i == maxGapRows {
				break
			}
			b.WriteString(strconv.Itoa(int(m.ID)))
			b.WriteByte('\t')
			b.WriteString(tabSafe.Replace(m.Name))
			b.WriteByte('\n')
		}
	case listUnits:
		if len(g.raw.NoArt) == 0 {
			return nil, false
		}
		b.WriteString("# units with a missing image on this server: unit id, name, missing files (thumb, full, sprite)\n")
		for i, u := range g.raw.NoArt {
			if i == maxGapRows {
				break
			}
			var missing []string
			if u.Thumb {
				missing = append(missing, "thumb")
			}
			if u.Full {
				missing = append(missing, "full")
			}
			if u.Sprite {
				missing = append(missing, "sprite")
			}
			b.WriteString(strconv.Itoa(int(u.ID)))
			b.WriteByte('\t')
			b.WriteString(tabSafe.Replace(u.Name))
			b.WriteByte('\t')
			b.WriteString(strings.Join(missing, ","))
			b.WriteByte('\n')
		}
	default:
		return nil, false
	}
	return b.Bytes(), true
}

// bountyAutoTile is a report of the automatic section.
type bountyAutoTile struct {
	Icon  string
	Label string
	Value string
	Hint  string
	Href  string // its list as text; "": nothing to list
	Link  string
}

type bountyAutoView struct {
	Tiles []bountyAutoTile
}

// bountyAuto returns the automatic section; nil: the server reports nothing.
func (c *pageCtx) bountyAuto() *bountyAutoView {
	g := c.w.gapsNow(c.s)
	if !g.known {
		return nil
	}
	v := &bountyAutoView{}
	href := func(name string, n int) string {
		if n == 0 {
			return ""
		}
		return "/bounty/lists/" + name + ".txt"
	}
	if g.raw.Misses != nil {
		t := bountyAutoTile{Icon: "image", Label: c.t("bounty.auto.files"), Value: c.num(len(g.files)),
			Hint: c.t("bounty.auto.files.none"), Href: href(listFiles, len(g.files)), Link: c.t("bounty.auto.list")}
		if len(g.files) > 0 {
			t.Hint = c.t("bounty.auto.files.hint", c.num(g.requests))
		}
		if g.capped {
			t.Value = c.t("bounty.auto.over", c.num(maxGapFiles))
		}
		v.Tiles = append(v.Tiles, t)
	}
	if g.raw.Missions > 0 {
		v.Tiles = append(v.Tiles, bountyAutoTile{Icon: "swords", Label: c.t("bounty.auto.missions"), Value: c.num(len(g.raw.NoBattle)),
			Hint: c.t("bounty.auto.missions.hint", c.num(g.raw.Missions)), Href: href(listMissions, len(g.raw.NoBattle)), Link: c.t("bounty.auto.list")})
	}
	if g.raw.ArtKnown && g.raw.Units > 0 {
		v.Tiles = append(v.Tiles, bountyAutoTile{Icon: "users", Label: c.t("bounty.auto.units"), Value: c.num(len(g.raw.NoArt)),
			Hint: c.t("bounty.auto.units.hint", c.num(g.raw.Units), c.num(g.noThumb), c.num(g.noFull), c.num(g.noSprite)),
			Href: href(listUnits, len(g.raw.NoArt)), Link: c.t("bounty.auto.list")})
	}
	if len(v.Tiles) == 0 {
		return nil
	}
	return v
}
