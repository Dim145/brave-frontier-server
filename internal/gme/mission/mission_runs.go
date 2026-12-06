// Package mission ports the gme/common modules of batch L3 (missions, campaigns,
// permits, Frontier Gate, keys): one Go file per C++ file, same function names in
// CamelCase, SQL copied word for word.
//
//	mission_runs.go  MissionRuns.hpp  battle numbers (user_mission_runs)
//
// mission_runs.go was ported early by batch L7 (raids), whose RaidMissionBattleStart
// draws its battle numbers from it; batch L3 completes the package (Mission.cpp,
// MissionBreak.hpp…). The handlers are in internal/gme/handlers/mission.
//
// Conventions of internal/gme: a C++ exception becomes a returned error, the getters
// of internal/db panic like as<T>(), a returned std::optional<T> becomes (T, bool).
package mission

// Port of gme/common/MissionRuns.hpp: the battle numbers.
//
// MissionNumInfo.serial_id (Kz7qfSs5.k9cxD7Ba) is the client's BATTLE token, not a
// mission id: MissionNumResponse::readParam stores it through
// MissionInfo::setMissionSerialID, and every reader treats it as opaque
// (MissionEndRequest, MissionContinueRequest and the raid requests send it back;
// MissionScene::initBattle seeds the battle's random generator with it; the start
// scenes tag the saved battle files with it). The mission itself travels separately
// (UserState::getLastMissionID).
//
// The server used to serve the mission id there: every run of a mission had the same
// number, and the same draws. Each MissionStart now issues its own number from
// user_mission_runs, numbered above any mission id (the migration
// 29092026_MissionRunSerials seeds sqlite_sequence at 1,000,000,000). A number below
// the floor is an old number (the mission id itself): a battle in progress during the
// update still finds its mission.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// KMissionRunSerialFloor is kMissionRunSerialFloor, the first battle number issued by
// user_mission_runs; below it, the number is the mission id (mission_mst goes up to
// 100016023).
const KMissionRunSerialFloor uint32 = 1_000_000_000

// MissionForSerial is missionForSerial(database, identity, serial): the mission that a
// MissionEnd or MissionContinue number designates: the mission id; the number itself
// below the floor; false for a number never issued to this player (std::nullopt).
func MissionForSerial(ctx context.Context, database db.Database, identity gme.UserIdentity, serial uint32) (uint32, bool, error) {
	if serial < KMissionRunSerialFloor {
		return serial, true, nil
	}
	rows, err := database.Exec(ctx,
		"SELECT mission_id FROM user_mission_runs WHERE serial = $1 AND user_id = $2;",
		int64(serial), identity.UserID)
	if err != nil {
		return 0, false, err
	}
	if rows.Empty() {
		return 0, false, nil
	}
	return rows.At(0).Uint32("mission_id"), true, nil
}

// IssueMissionSerial is issueMissionSerial(database, identity, missionId): issues the
// number of the battle that a MissionStart is about to open. Registering it as an OPEN
// battle is up to the caller, once the start has succeeded; a start that fails
// afterwards leaves an unused row that is never settled.
func IssueMissionSerial(ctx context.Context, database db.Database, identity gme.UserIdentity, missionID uint32) (uint32, error) {
	// duration_cast<seconds>(system_clock::now().time_since_epoch()).count()
	now := gme.UnixNow()
	rows, err := database.Exec(ctx,
		"INSERT INTO user_mission_runs (user_id, mission_id, started_at) VALUES ($1, $2, $3)"+
			" RETURNING serial;",
		identity.UserID, int64(missionID), now)
	if err != nil {
		return 0, err
	}
	return rows.At(0).Uint32("serial"), nil
}
