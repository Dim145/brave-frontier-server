package unitsprite

// The scores of the attacks made from pose sheets (batch IG7): for each kind of attack, which
// pose and which effects are shown before, on and after the template's hits. The prompts of the
// sheets (internal/webadmin/imagegen) ask the eight poses and the eight effects in the order the
// scores play them.

import (
	"image"
	"math"

	"bfserver/internal/unitanim"
)

// Kinds of attack.
const (
	AttackStrike = "strike"
	AttackShot   = "shot"
	AttackSpell  = "spell"
)

// AttackKinds are the kinds of attack, in the page's order.
var AttackKinds = []string{AttackStrike, AttackShot, AttackSpell}

// The effects of a sheet, in the order of its cells. Their use depends on the kind of attack:
// the swing of a strike is the flash of a shot and the magic circle of a spell.
const (
	fxFirst  = iota // the first swing, starting / a flash, starting / a circle, faint
	fxSecond        // the swing at its fullest / the flash / the circle, full
	fxThird         // the swing breaking up / the projectile / what falls on the target
	fxBurst         // a burst on the target
	fxBall          // a charge, a ball
	fxPop           // the ball exploding
	fxWave          // a low wave on the ground
	fxSpark         // small sparks
)

// place is where an effect goes.
type place int

const (
	atFront  place = iota // in front of the pose, at the height of the chest
	atRise                // in front of the pose, higher
	atGround              // in front of the pose, on the ground
	atHand                // where the weapon points
	atMiddle              // between the hand and the target
	atTarget              // on the enemy
	atAbove               // over the enemy
	atFloor               // under the enemy
	atFeet                // under the unit
)

// stayDistance is how far the enemy is, in pixels, from a unit that attacks from its place. The
// animation cannot know which enemy is aimed at, so this is a usual distance: in the fight
// measured (first quest), 146 and 174 from the leader's place, 113 to 242 from the others. The
// effect the game itself plays on the enemy (eyUo6a8c of unit_mst) is always in place.
const stayDistance = 150

// point returns the center of an effect placed at pl: front is the edge of the pose on the
// enemy's side, tall the height of the unit; stays: Timing.Stays.
func (pl place) point(front, tall int, stays bool, p PoseParams) image.Point {
	T := float64(tall)
	target := math.Min(float64(front)-0.45*T, -(0.6*T + 55))
	if stays {
		target = math.Min(target, -stayDistance)
	}
	x, y := float64(front), -0.55*T
	ground := false
	switch pl {
	case atRise:
		y = -0.72 * T
	case atGround:
		x, y, ground = float64(front)-0.05*T, -0.17*T, true
	case atHand:
		y = -0.5 * T
	case atMiddle:
		x, y = (float64(front)+target)/2, -0.5*T
	case atTarget:
		x, y = target, -0.5*T
	case atAbove:
		x, y = target, -0.95*T
	case atFloor:
		x, y, ground = target, -0.17*T, true
	case atFeet:
		return image.Pt(0, -int(math.Round(0.06*T)))
	}
	x -= float64(p.Reach) * T / 100
	if !ground {
		y -= float64(p.Lift) * T / 100
	}
	return image.Pt(int(math.Round(x)), int(math.Round(y)))
}

// mark is an effect shown with a pose.
type mark struct {
	effect  int
	at      place
	opacity int
	flip    int
}

// cue is a moment of an attack: a pose of the sheet (-1: back at rest), its usual duration in
// sixtieths, its effects (the first one is on top).
type cue struct {
	pose, ticks int
	marks       []mark
}

// score is a kind of attack. The hits come in one group or two, split at the first long
// silence: before the first, lead then open (open ends on the hit); from the first hit, first, then
// firstLoop while the hits last; before the second group, turn (it ends on the hit); from it,
// second, then secondLoop; then tail and end. An attack with a single group of hits skips turn
// and what follows it.
type score struct {
	lead, open, first, firstLoop, turn, second, secondLoop, tail, end []cue
	// moves: how far each pose goes toward the enemy, as a share of the setting "advance".
	moves [attackPoses]float64
	// sizes: the width of the cell of each effect once reduced, as a share of the height of the unit
	// plus 82 pixels (the effects of a small unit are larger for its size: the pilots).
	sizes [attackPoses]float64
}

var scores = map[string]*score{
	AttackStrike: {
		lead: []cue{{0, 6, nil}, {1, 9, nil}, {2, 11, nil}},
		open: []cue{{3, 4, []mark{{fxFirst, atFront, 100, 0}}}},
		first: []cue{{3, 6, []mark{{fxSecond, atFront, 100, 0}}},
			{4, 6, []mark{{fxThird, atFront, 90, 0}, {fxWave, atGround, 100, 0}}}},
		firstLoop: []cue{{4, 6, []mark{{fxWave, atGround, 100, 0}, {fxSpark, atFront, 80, 0}}},
			{4, 6, []mark{{fxWave, atGround, 60, 0}}}},
		turn: []cue{{5, 6, nil}, {5, 4, []mark{{fxFirst, atRise, 100, unitanim.FlipV}}},
			{5, 6, []mark{{fxSecond, atRise, 100, unitanim.FlipV}}}, {5, 5, []mark{{fxThird, atRise, 80, unitanim.FlipV}}},
			{6, 5, []mark{{fxBall, atTarget, 60, 0}}}, {6, 5, []mark{{fxBall, atTarget, 85, 0}}}, {6, 5, []mark{{fxBall, atTarget, 100, 0}}}},
		second: []cue{{6, 5, []mark{{fxBurst, atTarget, 100, 0}, {fxBall, atTarget, 100, 0}}},
			{6, 6, []mark{{fxPop, atTarget, 100, 0}, {fxBurst, atTarget, 80, 0}}},
			{6, 6, []mark{{fxPop, atTarget, 55, 0}, {fxWave, atFloor, 100, 0}}}},
		secondLoop: []cue{{6, 6, []mark{{fxBurst, atTarget, 90, 0}, {fxWave, atFloor, 100, 0}}},
			{6, 7, []mark{{fxPop, atTarget, 70, 0}, {fxWave, atFloor, 75, 0}}}},
		tail:  []cue{{6, 7, []mark{{fxSpark, atTarget, 75, 0}, {fxWave, atFloor, 50, 0}}}},
		end:   []cue{{4, 8, nil}, {0, 8, nil}, {7, 9, nil}},
		moves: [attackPoses]float64{0, -0.25, -0.1, 0.9, 1.1, 0.7, 1.6, 0},
		sizes: [attackPoses]float64{0.90, 0.95, 0.95, 0.84, 0.50, 0.78, 0.80, 0.50},
	},
	AttackShot: {
		lead: []cue{{0, 6, nil}, {1, 9, nil}, {2, 6, []mark{{fxFirst, atHand, 50, 0}}}, {2, 6, []mark{{fxFirst, atHand, 100, 0}}}},
		open: []cue{{3, 3, []mark{{fxSecond, atHand, 100, 0}}}, {3, 3, []mark{{fxThird, atMiddle, 100, 0}, {fxSecond, atHand, 60, 0}}}},
		first: []cue{{4, 5, []mark{{fxBurst, atTarget, 100, 0}, {fxThird, atTarget, 60, 0}}},
			{4, 6, []mark{{fxBurst, atTarget, 70, 0}, {fxSpark, atTarget, 100, 0}}}},
		firstLoop: []cue{{4, 6, []mark{{fxBurst, atTarget, 90, 0}}}, {4, 5, []mark{{fxSpark, atTarget, 80, 0}}}},
		turn: []cue{{5, 9, nil}, {5, 5, []mark{{fxFirst, atHand, 60, 0}}}, {5, 6, []mark{{fxFirst, atHand, 100, 0}}},
			{6, 3, []mark{{fxBall, atHand, 100, 0}, {fxSecond, atHand, 100, 0}}}, {6, 3, []mark{{fxBall, atMiddle, 100, 0}, {fxSecond, atHand, 50, 0}}}},
		second: []cue{{6, 6, []mark{{fxPop, atTarget, 100, 0}, {fxBall, atTarget, 80, 0}}},
			{6, 6, []mark{{fxPop, atTarget, 80, 0}, {fxWave, atFloor, 100, 0}}}},
		secondLoop: []cue{{6, 6, []mark{{fxBurst, atTarget, 90, 0}, {fxWave, atFloor, 100, 0}}},
			{6, 6, []mark{{fxPop, atTarget, 70, 0}, {fxWave, atFloor, 75, 0}}}},
		tail:  []cue{{6, 7, []mark{{fxSpark, atTarget, 75, 0}, {fxWave, atFloor, 50, 0}}}},
		end:   []cue{{0, 8, nil}, {7, 9, nil}},
		moves: [attackPoses]float64{0, -0.1, -0.15, -0.4, -0.25, -0.1, -0.45, 0},
		sizes: [attackPoses]float64{0.50, 0.60, 0.70, 0.84, 0.75, 0.90, 0.80, 0.50},
	},
	AttackSpell: {
		lead: []cue{{0, 6, nil}, {1, 8, []mark{{fxFirst, atFeet, 60, 0}}}, {2, 8, []mark{{fxSecond, atFeet, 75, 0}}},
			{2, 8, []mark{{fxSecond, atFeet, 100, 0}}}},
		open: []cue{{3, 4, []mark{{fxThird, atAbove, 100, 0}, {fxSecond, atFeet, 80, 0}}}},
		first: []cue{{3, 6, []mark{{fxBurst, atTarget, 100, 0}, {fxThird, atTarget, 80, 0}, {fxSecond, atFeet, 60, 0}}},
			{4, 6, []mark{{fxBurst, atTarget, 75, 0}, {fxWave, atFloor, 100, 0}}}},
		firstLoop: []cue{{4, 6, []mark{{fxBurst, atTarget, 90, 0}, {fxWave, atFloor, 90, 0}}},
			{4, 6, []mark{{fxSpark, atTarget, 100, 0}, {fxWave, atFloor, 60, 0}}}},
		turn: []cue{{5, 8, []mark{{fxFirst, atFeet, 80, 0}}}, {5, 7, []mark{{fxSecond, atFeet, 100, 0}}},
			{6, 5, []mark{{fxBall, atHand, 60, 0}}}, {6, 5, []mark{{fxBall, atHand, 100, 0}}}, {6, 4, []mark{{fxBall, atMiddle, 100, 0}}}},
		second: []cue{{6, 6, []mark{{fxPop, atTarget, 100, 0}, {fxBall, atTarget, 100, 0}}},
			{6, 6, []mark{{fxPop, atTarget, 80, 0}, {fxWave, atFloor, 100, 0}}}},
		secondLoop: []cue{{6, 6, []mark{{fxBurst, atTarget, 90, 0}, {fxWave, atFloor, 100, 0}}},
			{6, 6, []mark{{fxPop, atTarget, 80, 0}, {fxThird, atTarget, 70, 0}}}},
		tail:  []cue{{6, 7, []mark{{fxSpark, atTarget, 80, 0}, {fxWave, atFloor, 50, 0}}}},
		end:   []cue{{0, 8, nil}, {7, 9, nil}},
		moves: [attackPoses]float64{0, 0, 0, 0.3, 0.3, 0, 0.5, 0},
		sizes: [attackPoses]float64{0.75, 0.80, 0.90, 0.84, 0.50, 0.90, 0.80, 0.50},
	},
}

// beat is a cue played for a number of sixtieths.
type beat struct {
	cue   *cue
	ticks int
}

// atRest is the unit back at rest, until the template's attack ends.
var atRest = cue{pose: -1}

// Rules of the split of the hits: two groups when a silence lasts splitGap, or when the hits
// spread over splitSpan.
const (
	splitGap  = 12
	splitSpan = 24
	// afterHit: what is still shown after the last hit of an attack with one group.
	afterHit = 22
	// minRest: the unit back at rest at the end of an attack.
	minRest = 8
)

// play returns the score timed on t, and the instants of the first hit of each group.
func (sc *score) play(t Timing) ([]beat, []int) {
	hits, end := t.score()
	longest := 0
	for i := 1; i < len(hits); i++ {
		longest = max(longest, hits[i]-hits[i-1])
	}
	cut, gapTicks := len(hits), 0
	for i := 1; i < len(hits) && gapTicks == 0; i++ { // the first silence nearly as long as the longest
		if g := hits[i] - hits[i-1]; g*4 >= longest*3 {
			cut, gapTicks = i, g
		}
	}
	if gapTicks < splitGap && hits[len(hits)-1]-hits[0] < splitSpan {
		cut = len(hits)
	}
	var out []beat
	now := 0
	add := func(c *cue, d int) {
		if d > 0 {
			out = append(out, beat{c, d})
			now += d
		}
	}
	// until plays the cues so that they end at to: shortened from the first ones, or their first
	// one held.
	until := func(cues []cue, to int) {
		for _, b := range fit(cues, to-now) {
			add(b.cue, b.ticks)
		}
	}
	// last plays the cues, then the loop, cut at to.
	last := func(cues, loop []cue, to int) {
		for i := 0; now < to; i++ {
			c := &loop[0]
			if i < len(cues) {
				c = &cues[i]
			} else {
				c = &loop[(i-len(cues))%len(loop)]
			}
			add(c, min(c.ticks, to-now))
		}
	}
	first, firstEnd := hits[0], hits[cut-1]
	until(sc.lead, first-length(sc.open))
	until(sc.open, first)
	impacts := []int{first}
	if cut == len(hits) {
		last(sc.first, sc.firstLoop, firstEnd+afterHit)
	} else {
		second := hits[cut]
		last(sc.first, sc.firstLoop, firstEnd+min(max(2, gapTicks*3/10), 14))
		until(sc.turn, second)
		impacts = append(impacts, second)
		last(sc.second, sc.secondLoop, hits[len(hits)-1]+10)
		until(sc.tail, now+length(sc.tail))
	}
	// Back in place before the template's end, cut short if the hits leave little time.
	until(sc.end, now+max(6, min(length(sc.end), end-now-minRest)))
	add(&atRest, max(minRest, end-now))
	return out, impacts
}

// length returns the usual duration of cues.
func length(cues []cue) int {
	n := 0
	for _, c := range cues {
		n += c.ticks
	}
	return n
}

// fit returns the cues over total sixtieths exactly: too short, the first ones go (at least two
// sixtieths each); a little long, they stretch; longer, the first one is held.
func fit(cues []cue, total int) []beat {
	if total <= 0 {
		return nil
	}
	for len(cues) > 1 && total < 2*len(cues) {
		cues = cues[1:]
	}
	usual := length(cues)
	for len(cues) > 1 && usual-cues[0].ticks >= total { // the last cues are enough
		usual -= cues[0].ticks
		cues = cues[1:]
	}
	spread := min(total, usual*3/2)
	out := make([]beat, len(cues))
	done, seen := 0, 0
	for i := range cues {
		seen += cues[i].ticks
		at := seen * spread / usual
		out[i] = beat{&cues[i], at - done}
		done = at
	}
	out[0].ticks += total - spread
	return out
}
