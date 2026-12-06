package overlay

// The visible effects of a change (plan § 4.0.2, "Preview of the differences"): when the
// server applies it, and for rotations, the coming weeks that change. The domain editors
// (batches W6 to W10) add others (missions that close, gates that leave the rail…).

import (
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/cache"
	"bfserver/internal/forge"
	"bfserver/internal/gme"
	"bfserver/internal/gme/events"
	"bfserver/internal/gme/summon"
	"bfserver/internal/i18n"
)

// effectWeeks is the number of coming weeks compared for a rotation.
const effectWeeks = 8

// effects returns the effects of the change of spec, from state cur to state next.
func (s *Service) effects(spec Spec, cur, next *env) []i18n.Msg {
	var out []i18n.Msg
	if spec.Kind.Apply == ApplyHot {
		out = append(out, tr.M("Applied live: the server reloads this file %s.", spec.Kind.Reload))
	} else {
		out = append(out, tr.N("Applied at the next startup of the server (it is read at startup)."))
	}
	switch spec.Path {
	case "server/archive/summon_rotation.json":
		out = append(out, s.summonEffects(cur, next)...)
	case "server/archive/event_rotation.json":
		out = append(out, s.eventEffects(cur, next)...)
	}
	for _, f := range domainEffects {
		out = append(out, f(s, spec, cur, next)...)
	}
	return out
}

// domainEffects holds the domain-specific effects, added by their files
// (internal/overlay/<domain>.go, through init()): gates that leave the rail, rates…
var domainEffects []func(s *Service, spec Spec, cur, next *env) []i18n.Msg

// rotationText returns the rotation in service in state e: the override if it is taken,
// otherwise the image's file.
func (s *Service) rotationText(e *env, p, image string) []byte {
	spec, _ := Lookup(p)
	if e.verdict(spec).Status == VerdictOK {
		return e.readOpt(p)
	}
	return s.archiveBase(image)
}

// weekLabel returns the Monday of a game week in the server's time zone ("23 Nov", "23/11").
func weekLabel(start int64) i18n.DayMonth {
	return i18n.DayMonth(gme.GameTime(start))
}

func gateNames() map[uint32]string {
	out := map[uint32]string{}
	if c := cache.Instance(); c != nil {
		for _, g := range c.InitializeResp().Gachas {
			out[uint32(g.ID)] = g.Name
		}
	}
	return out
}

func (s *Service) summonEffects(cur, next *env) []i18n.Msg {
	week := gme.GameWeekAt(s.now().Unix())
	before, ok1 := summon.OverlayRotationSchedule(s.rotationText(cur, "server/archive/summon_rotation.json", "summon_rotation.json"), week, effectWeeks)
	after, ok2 := summon.OverlayRotationSchedule(s.rotationText(next, "server/archive/summon_rotation.json", "summon_rotation.json"), week, effectWeeks)
	if !ok1 || !ok2 {
		return nil
	}
	names := gateNames()
	gates := func(list []uint32) string {
		parts := make([]string, 0, len(list))
		for _, g := range list {
			label := strconv.FormatUint(uint64(g), 10)
			if n := names[g]; n != "" {
				label += " " + n
			}
			parts = append(parts, label)
		}
		return strings.Join(parts, ", ")
	}
	var out []i18n.Msg
	for i := range before {
		if !slices.Equal(before[i].Gates, after[i].Gates) {
			out = append(out, tr.M("Week of Monday %s: %s → %s", weekLabel(before[i].Start),
				gates(before[i].Gates), gates(after[i].Gates)))
		}
	}
	if len(out) == 0 {
		out = append(out, tr.M("The featured gates of the next %d weeks do not change.", effectWeeks))
	}
	return out
}

func (s *Service) eventEffects(cur, next *env) []i18n.Msg {
	week := gme.GameWeekAt(s.now().Unix())
	before, ok1 := events.OverlayEventSchedule(s.rotationText(cur, "server/archive/event_rotation.json", "event_rotation.json"), week, effectWeeks)
	after, ok2 := events.OverlayEventSchedule(s.rotationText(next, "server/archive/event_rotation.json", "event_rotation.json"), week, effectWeeks)
	if !ok1 || !ok2 {
		return nil
	}
	name := func(w events.OverlayEventWeek) i18n.Msg {
		if w.Name == "" {
			return tr.N("none")
		}
		return Raw(w.Name)
	}
	var out []i18n.Msg
	for i := range before {
		if before[i].Name != after[i].Name || before[i].Token != after[i].Token {
			out = append(out, tr.M("Week of Monday %s: %s → %s", weekLabel(before[i].Start), name(before[i]), name(after[i])))
		}
	}
	if len(out) == 0 {
		out = append(out, tr.M("The featured event of the next %d weeks does not change.", effectWeeks))
	}
	return out
}

// sha returns the SHA-256 fingerprint in lowercase hexadecimal (forgeStatus.php).
func sha(b []byte) string { return forge.Sha256Hex(b) }

// SHA returns the fingerprint of a content, as the service computes it (optimistic concurrency).
func SHA(b []byte) string { return sha(b) }
