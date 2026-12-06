package mission

// Port of gme/common/MissionBreak.hpp: the interrupted battle that can be offered to the
// player at their next login (block 5PR2VmH1).
//
// THE SERVER ONLY HOLDS THE TRIGGER, not the battle: MissionRestartScene reloads the
// suspension data from the client's SaveData. But LoginScene never reaches that scene
// without a non-zero state in 5PR2VmH1: without this record, a resurrection paid with a
// gem would be forgotten when the client closes. The blob is stored and sent back as
// is.
//
// Three things close the record: MissionEnd (battle finished), MissionStart (a new
// battle starts) and a login where the client no longer has local data (the client
// handles it alone).

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/packets"
)

// LoadMissionBreak is loadMissionBreak(database, identity): the 5PR2VmH1 block: the open
// battle, or "nothing open" (state 0). Singleton on the client side: always one row.
func LoadMissionBreak(ctx context.Context, database db.Database, identity gme.UserIdentity) (packets.MissionBreakInfo, error) {
	info := packets.MissionBreakInfo{State: 0}

	caught, err := tryDb(func() error {
		rows, err := database.Exec(ctx,
			"SELECT mission_break_serial, mission_break_info, mission_break_state"+
				" FROM user_info WHERE id = $1;",
			identity.UserID)
		if err != nil {
			return err
		}
		if !rows.Empty() {
			info.MissionSerialID = rows.At(0).String("mission_break_serial")
			info.MissionBreakInfo = rows.At(0).String("mission_break_info")
			info.State = packets.I32Str(rows.At(0).Int32("mission_break_state"))
		}
		return nil
	})
	if err != nil {
		return packets.MissionBreakInfo{}, err
	}
	if caught != nil {
		// A login must never fail because of a resume offer: unreadable counts as
		// "nothing open".
		logWarn("loadMissionBreak: " + caught.Msg)
		info = packets.MissionBreakInfo{State: 0}
	}

	// A record that names no battle cannot be resumed.
	if info.MissionSerialID == "" || info.MissionSerialID == "0" {
		info = packets.MissionBreakInfo{State: 0}
	}
	return info, nil
}

// RecordMissionBreak is recordMissionBreak(database, identity, serial, blob, state):
// records an interrupted battle. state is the MissionStatus of the interruption (4
// continue, 6 auto continue, 5 resume); 0 would disarm the resume: rejected.
func RecordMissionBreak(ctx context.Context, database db.Database, identity gme.UserIdentity, serial, blob string, state int32) error {
	if serial == "" || serial == "0" || state == 0 {
		logWarn("recordMissionBreak: refusing an unusable record for " + identity.UserID +
			" (serial \"" + serial + "\", state " + itoa(state) + ")")
		return nil
	}

	caught, err := tryDb(func() error {
		_, err := database.Exec(ctx,
			"UPDATE user_info SET mission_break_serial = $1, mission_break_info = $2,"+
				" mission_break_state = $3 WHERE id = $4;",
			serial, blob, state, identity.UserID)
		return err
	})
	if err != nil {
		return err
	}
	if caught != nil {
		logWarn("recordMissionBreak: " + caught.Msg)
	}
	return nil
}

// ClearMissionBreak is clearMissionBreak(database, identity): closes the open record if
// there is one (end of a battle, start of the next).
func ClearMissionBreak(ctx context.Context, database db.Database, identity gme.UserIdentity) error {
	caught, err := tryDb(func() error {
		_, err := database.Exec(ctx,
			"UPDATE user_info SET mission_break_serial = '', mission_break_info = '',"+
				" mission_break_state = 0 WHERE id = $1 AND mission_break_state != 0;",
			identity.UserID)
		return err
	})
	if err != nil {
		return err
	}
	if caught != nil {
		logWarn("clearMissionBreak: " + caught.Msg)
	}
	return nil
}
