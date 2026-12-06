package overlay

// server/guild_raid.json as seen by the admin (extension X18, batch R3: docs/guild-raids.md
// § 6): the guild raid data (research center, guardians, raids). The server reads it at
// startup when the mode is on (BF_GUILD_RAID, guildraid.LoadContent), and "Reload" in the
// Guild raids module puts it back in service without a restart (guildraid.ReloadContent). The
// dry-run verdict is that of their reader (guildraid.ParseContent); the state compares the
// file with the data in service, not with a digest taken at startup, since "Reload" changes
// them along the way.
//
// Before this file, the path was not in the registry: kind "not read", treated as read at
// startup with no digest taken, hence "added since startup" at every restart.

import (
	"reflect"

	"bfserver/internal/gme/guildraid"
)

// PathGuildRaid: the guild raid data; KindGuildRaid: their kind.
const (
	PathGuildRaid = guildraid.ContentPath
	KindGuildRaid = "guild_raid"
)

// guildRaidVerdict returns what the server would do with the file (at startup, or on "Reload").
func (e *env) guildRaidVerdict(data []byte) Verdict {
	c, err := guildraid.ParseContent(data)
	if err != nil {
		return refused(err.Error())
	}
	return accepted(guildraid.Summary(c))
}

// guildRaidState sets the state of the file, compared with the data in service.
func (s *Service) guildRaidState(f *FileState) {
	switch {
	case !f.Present:
		f.State, f.Detail = StateAbsent, tr.N("No data: the guild raid research center stays empty.")
		return
	case !guildraid.Enabled():
		f.State = StateUnread
		f.Detail = tr.N("Read only when guild raids are on (BF_GUILD_RAID=true): nothing is applied today.")
		return
	case f.Verdict.Refused():
		f.State = StateRefused
		f.Detail = tr.M("Rejected: %s The previous data stay in service.", f.Verdict.Error)
		return
	}
	cur := guildraid.CurrentContent()
	if cur != nil {
		if b, present, err := s.readFile(f.Spec.Path); err == nil && present {
			if c, err := guildraid.ParseContent(b); err == nil && reflect.DeepEqual(c, cur) {
				f.State, f.Detail = StateApplied, tr.M("In service: %s.", guildraid.Summary(cur))
				return
			}
		}
	}
	// Different from the data in service (or none): "Reload" or a restart takes it.
	f.Pending = true
	f.State = StatePending
	f.Detail = tr.N("Changed since it went into service: \"Reload\" in Guild raids, or a restart, puts it in service.")
}
