package unitsprite

// The pose sheets drawn by AI, outside the ordinary suite: only if BF_POSES_DATA points to a
// directory of sheets, <name>-idle.png, <name>-attack.png and <name>-effects.png (optional).
//
//	BF_POSES_DATA=…/sheets BF_POSES_OUT=/out go test ./internal/unitsprite/ -run TestRealPoses -v
//	    logs the place of each pose; in BF_POSES_OUT, the sprite sheet, the frame layout and an
//	    APNG per sequence. BF_POSES_TALL: the size of each unit ("name:65,other:128");
//	    BF_POSES_HITS: the hits ("24,30,36,82,94"), BF_POSES_END: the end of the attack;
//	    BF_POSES_STAYS=1: the unit attacks from its place;
//	    BF_POSES_PARAMS: settings (PoseParams.String).
//
// The sheets and the images made are never in the repository (data/ is ignored).

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"bfserver/internal/unitanim"
)

func TestRealPoses(t *testing.T) {
	root, out := os.Getenv("BF_POSES_DATA"), os.Getenv("BF_POSES_OUT")
	if root == "" {
		t.Skip("BF_POSES_DATA is not set")
	}
	talls := map[string]int{}
	for _, item := range strings.Split(os.Getenv("BF_POSES_TALL"), ",") {
		name, v, _ := strings.Cut(item, ":")
		talls[name], _ = strconv.Atoi(v)
	}
	var timing Timing
	for _, v := range strings.Split(os.Getenv("BF_POSES_HITS"), ",") {
		if n, err := strconv.Atoi(v); err == nil {
			timing.Hits = append(timing.Hits, n)
		}
	}
	timing.End, _ = strconv.Atoi(os.Getenv("BF_POSES_END"))
	timing.Stays = os.Getenv("BF_POSES_STAYS") == "1"
	params, bad := ParsePoses(os.Getenv("BF_POSES_PARAMS"))
	if len(bad) > 0 {
		t.Fatal(bad)
	}
	files, _ := filepath.Glob(filepath.Join(root, "*-idle.png"))
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), "-idle.png")
		read := func(kind string) *Sheet {
			data, err := os.ReadFile(filepath.Join(root, name+"-"+kind+".png"))
			if err != nil {
				return nil
			}
			s, err := DecodeSheet(kind, data)
			if err != nil {
				t.Errorf("%s %s: %v", name, kind, err)
				return nil
			}
			for i, p := range s.poses {
				t.Logf("%s %s %d: %v", name, kind, i, p.box)
			}
			return s
		}
		set := PoseSet{read(SheetIdle), read(SheetAttack), read(SheetEffects)}
		if set.Idle == nil || set.Attack == nil {
			continue
		}
		a, b := set.Idle.poses[0], set.Attack.poses[0]
		ra, rb := a.reduced(float64(a.img.Rect.Dy())/matchTall), b.reduced(float64(b.img.Rect.Dy())/matchTall)
		_, same := match(ra, rb)
		flipH(rb)
		_, other := match(ra, rb)
		t.Logf("%s: the attack sheet looks like the idle one at %d, mirrored at %d", name, same, other)
		res, err := BuildPoses(set, params, timing, talls[name], []string{"idle", "move", "atk"})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		t.Logf("%s: %v, sheet %d × %d, %d bytes, hits at %v", name, res.Fig, res.W, res.H, len(res.Sheet), res.Impacts)
		frames, _ := unitanim.ParseCGG(res.CGG)
		for i, fr := range frames {
			for _, pt := range fr.Parts {
				if pt.Opacity == 100 && pt.Blend == 0 {
					t.Logf("%s frame %d: %d %d %d×%d", name, i, pt.X, pt.Y, pt.Src.Dx(), pt.Src.Dy())
				}
			}
		}
		sp, err := unitanim.New(res.Sheet, res.CGG)
		if err != nil {
			t.Fatal(err)
		}
		if out == "" {
			continue
		}
		_ = os.WriteFile(filepath.Join(out, name+"-sheet.png"), res.Sheet, 0o644)
		_ = os.WriteFile(filepath.Join(out, name+"-cgg.csv"), res.CGG, 0o644)
		_ = os.WriteFile(filepath.Join(out, name+"-model.png"), set.Idle.Model(), 0o644)
		for seq, cgs := range res.CGS {
			q, err := sp.Sequence(cgs)
			if err != nil {
				t.Fatal(err)
			}
			_ = os.WriteFile(filepath.Join(out, name+"-"+seq+".png"), q.APNG(), 0o644)
			_ = os.WriteFile(filepath.Join(out, name+"-"+seq+".csv"), cgs, 0o644)
		}
	}
}
