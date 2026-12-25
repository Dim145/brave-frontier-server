package server

// Port of controller/AccountController.cpp: the GumiLive guest login
// (/accounts/guest/login/), which picks the account from the device and gives a fresh session
// token, and the two side calls of the Android client.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/db"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/packets"
	"bfserver/internal/server/account"
	"bfserver/internal/util"
)

// usableDeviceID: an empty or short id, or one made of zeros and dashes (advertising id
// under limited tracking), does not identify a device.
func usableDeviceID(value string) bool {
	return len(value) >= 8 && strings.Trim(value, "0-") != ""
}

// deriveDeviceKey returns the stable device key, SHA-256 of the first usable id with its
// kind: android_id (JSON of the "identifiers" parameter), device_id, altvid, vid.
// err: exception raised while reading android_id (object or array value).
func deriveDeviceKey(params map[string]string) (key string, ok bool, err error) {
	androidID := ""
	if identifiers := params["identifiers"]; identifiers != "" {
		androidID, err = jsonAndroidID(identifiers)
		if err != nil {
			return "", false, err
		}
	}
	candidates := [...][2]string{
		{"android_id", androidID},
		{"device_id", params["device_id"]},
		{"altvid", params["altvid"]},
		{"vid", params["vid"]},
	}
	for _, c := range candidates {
		if usableDeviceID(c[1]) {
			return account.Sha256Hex(c[0] + ":" + c[1]), true, nil
		}
	}
	return "", false, nil
}

// jsonAndroidID is Json::parseFromStream then json.get("android_id", "").asString().
//
// Approximation of jsoncpp: standard JSON (jsoncpp also tolerates comments), trailing text
// ignored (failIfExtra false), last occurrence of a duplicate key. A root that is not an
// object, or unreadable JSON, gives ""; asString() converts numbers and booleans, null gives
// "", object and array raise Json::LogicError.
func jsonAndroidID(identifiers string) (string, error) {
	dec := json.NewDecoder(strings.NewReader(identifiers))
	dec.UseNumber()
	var root map[string]json.RawMessage
	if err := dec.Decode(&root); err != nil {
		return "", nil
	}
	raw, ok := root["android_id"]
	if !ok {
		return "", nil
	}
	var v any
	vd := json.NewDecoder(strings.NewReader(string(raw)))
	vd.UseNumber()
	if err := vd.Decode(&v); err != nil {
		return "", nil
	}
	switch x := v.(type) {
	case nil:
		return "", nil
	case string:
		return x, nil
	case bool:
		if x {
			return "true", nil
		}
		return "false", nil
	case json.Number:
		// Integer if there is no '.', no 'e' and no sign after the first character, and
		// if it fits in 64 bits; otherwise real, written like valueToString(double):
		// "%.17g", with ".0" added to a number without '.' or 'e'.
		n := x.String()
		if !strings.ContainsAny(n, ".eE+") && !strings.Contains(n[1:], "-") {
			if i, err := strconv.ParseInt(n, 10, 64); err == nil {
				return strconv.FormatInt(i, 10), nil
			}
			if u, err := strconv.ParseUint(n, 10, 64); err == nil {
				return strconv.FormatUint(u, 10), nil
			}
		}
		f, err := x.Float64()
		if err != nil {
			return "", nil
		}
		out := fmt.Sprintf("%.17g", f)
		if !strings.ContainsAny(out, ".e") {
			out += ".0"
		}
		return out, nil
	}
	return "", errors.New("Type is not convertible to string")
}

// deriveDeviceHint returns the second way of recognising a device, SHA-256 of the
// advertising id and of altvid, if both are usable.
func deriveDeviceHint(params map[string]string) (string, bool) {
	vid, altvid := params["vid"], params["altvid"]
	if !usableDeviceID(vid) || !usableDeviceID(altvid) {
		return "", false
	}
	return account.Sha256Hex("vid+altvid:" + vid + ":" + altvid), true
}

// rebindByDeviceHint returns the account this device played before its key changed, moved
// to the new key; nothing if the hint does not designate exactly one account with a player.
func (s *Server) rebindByDeviceHint(ctx context.Context, deviceKey, hint string) (string, bool, error) {
	found, err := s.d.DB.Exec(ctx,
		"SELECT g.id AS id FROM gumi_live_users g"+
			" WHERE g.device_hint=$1 AND g.device_hint_key=g.device_key AND g.unbound_at=0"+
			" AND EXISTS (SELECT 1 FROM user_info u WHERE u.gumi_user_id=g.id) LIMIT 2;", hint)
	if err != nil {
		return "", false, err
	}
	if found.Len() != 1 {
		if !found.Empty() {
			s.log.Warn("AccountController: new device key, but its advertising id and altvid match several accounts; new login")
		}
		return "", false, nil
	}
	id := found.At(0).String("id")
	moved, err := s.d.DB.Exec(ctx,
		"UPDATE gumi_live_users SET device_key=$1 WHERE id=$2 AND device_hint=$3;", deviceKey, id, hint)
	if err != nil {
		return "", false, err
	}
	if moved.AffectedRows() != 1 {
		return "", false, nil
	}
	s.log.Info("AccountController: gumi user " + id + " kept its account on a new device key (same advertising id and altvid)")
	return id, true, nil
}

// kTakeWriteLock is gme::kTakeWriteLock (gme/common/Transactions.hpp).
const takeWriteLock = "UPDATE migration_status SET hash = hash WHERE 0;"

// claimHashes returns the digests under which a sessionless transfer may have reserved this
// device, in the order they are tried. "vid" (advertising id) is the C++ one. Go extension
// (accounts, docs/accounts.md § 2.6): "altvid", the installation id that the --accounts
// patched client sends in Transfer (Ma5GnU0H), then the Android id, which the client sends in
// Transfer in place of the advertising id when Google Play services did not answer.
func claimHashes(params map[string]string) ([]string, error) {
	androidID, err := jsonAndroidID(params["identifiers"])
	if err != nil {
		return nil, err
	}
	var hashes []string
	for _, id := range [...]string{params["vid"], params["altvid"], androidID} {
		if usableDeviceID(id) {
			hashes = append(hashes, account.Sha256Hex("vid:"+id))
		}
	}
	return hashes, nil
}

// applyTransferClaim binds the device to the account that a sessionless transfer reserved
// for it (by one of claimHashes), if the device has nothing to lose. The latest transfer
// wins, and its rows, which share their target and their date, go together: a reservation
// serves once, whatever ids it was made on.
func (s *Server) applyTransferClaim(ctx context.Context, params map[string]string, deviceKey string) error {
	hashes, err := claimHashes(params)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	target, claimedAt := "", int64(0)
	for _, hash := range hashes {
		claim, err := s.d.DB.Exec(ctx,
			"SELECT to_gumi_user_id, created_at FROM transfer_device_claims WHERE vid_hash=$1 AND expires_at>$2;",
			hash, now)
		if err != nil {
			return err
		}
		if claim.Empty() {
			continue
		}
		if at := claim.At(0).Int64("created_at"); target == "" || at > claimedAt {
			target, claimedAt = claim.At(0).String("to_gumi_user_id"), at
		}
	}
	if target == "" {
		return nil
	}
	const deleteClaim = "DELETE FROM transfer_device_claims WHERE to_gumi_user_id=$1 AND created_at=$2;"

	current, err := s.d.DB.Exec(ctx,
		"SELECT g.id AS id FROM gumi_live_users g JOIN user_info u ON u.gumi_user_id=g.id"+
			" WHERE g.device_key=$1 AND g.id<>$2 LIMIT 1;", deviceKey, target)
	if err != nil {
		return err
	}
	if !current.Empty() {
		if _, err := s.d.DB.Exec(ctx, deleteClaim, target, claimedAt); err != nil {
			return err
		}
		s.log.Warn("AccountController: transfer claim for gumi user " + target +
			" dropped: this device already plays account of gumi user " + current.At(0).String("id"))
		return nil
	}

	// gme::newTransaction: the transaction takes the write lock with its first query.
	tx, err := s.d.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Release()
	if _, err := tx.Exec(ctx, takeWriteLock); err != nil {
		return err
	}
	// The order matters: the unique index on device_key forbids two rows with the key,
	// even for an instant. Only a row without a player can match here.
	err = func() error {
		if _, err := tx.Exec(ctx,
			"UPDATE gumi_live_users SET device_key=NULL, token_hash=NULL, unbound_at=$1"+
				" WHERE device_key=$2 AND id<>$3"+
				" AND NOT EXISTS (SELECT 1 FROM user_info WHERE user_info.gumi_user_id=gumi_live_users.id);",
			now, deviceKey, target); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			"UPDATE gumi_live_users SET device_key=$1, unbound_at=0 WHERE id=$2;", deviceKey, target); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, deleteClaim, target, claimedAt)
		return err
	}()
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return errors.New("could not commit the transfer claim")
	}
	s.log.Info("AccountController: transfer claim bound this device to gumi user " + target)
	return nil
}

// findOrCreateGumiUser returns the GumiLive user of the device, created at its first login.
// A backup from before per-device accounts (a single row without a key) is adopted by the
// first device; a new key with a known hint keeps its account.
func (s *Server) findOrCreateGumiUser(ctx context.Context, deviceKey, hint string, hasHint bool) (string, error) {
	existing, err := db.DatabaseInterface.Read(ctx, s.d.DB, "gumi_live_users",
		db.Data("id"), db.Lookup("device_key", deviceKey))
	if err != nil {
		return "", err
	}
	if existing.Affected > 0 {
		return db.Front[string](existing, "id")
	}

	if hasHint {
		id, ok, err := s.rebindByDeviceHint(ctx, deviceKey, hint)
		if err != nil {
			return "", err
		}
		if ok {
			return id, nil
		}
	}

	// unbound_at marks a row whose key a transfer took: that account belongs to the
	// one who left, never to a newcomer.
	//
	// Fix with no visible effect (O1): two rows are enough to know whether the table
	// has exactly one. The C++ server reread the WHOLE table for each new device, under
	// the single connection: with N accounts, each guest login of an unknown device
	// cost O(N), and a loop of creations O(N²).
	all, err := s.d.DB.Exec(ctx, "SELECT id, device_key, unbound_at FROM gumi_live_users LIMIT 2;")
	if err != nil {
		return "", err
	}
	if all.Len() == 1 && all.At(0).IsNull("device_key") && all.At(0).Int64("unbound_at") == 0 {
		legacyID := all.At(0).String("id")
		updated, err := db.DatabaseInterface.Update(ctx, s.d.DB, "gumi_live_users",
			db.Data("device_key", deviceKey), db.Lookup("id", legacyID))
		if err != nil {
			return "", err
		}
		if _, err := updated.NonEmpty(); err != nil {
			return "", err
		}
		s.log.Info("AccountController: device adopted legacy gumi user " + legacyID)
		return legacyID, nil
	}

	now := time.Now().Unix()
	for attempt := 0; attempt < 5; attempt++ {
		id := account.SecureRandomID(8)
		inserted, err := db.DatabaseInterface.Insert(ctx, s.d.DB, "gumi_live_users",
			db.Data("id", id),
			db.Data("device_key", deviceKey),
			db.Data("created_at", now),
			db.Data("last_login_at", now))
		if err != nil {
			return "", err
		}
		if inserted.Affected > 0 {
			s.log.Info("AccountController: new gumi user " + id)
			return id, nil
		}
	}
	return "", errors.New("could not allocate a gumi user id")
}

// login is the try block of HandleGuest; it returns the GumiLive id and the token.
func (s *Server) login(ctx context.Context, params map[string]string) (gumiUserID, token string, err error) {
	// A panic from an internal/db getter stands for the C++ exception.
	defer db.Recover(&err)

	// First call of the login: the client sends device ids but no GumiLive id; the
	// device decides the account, and each login gives a new token that the game
	// requests must present. Only the digests of the id and of the token are kept.
	deviceKey, ok, err := deriveDeviceKey(params)
	if err != nil {
		return "", "", err
	}
	if !ok {
		s.log.Warn("AccountController: guest login without a usable device identifier")
		return "", "", errors.New("no device identifier")
	}
	if err := s.applyTransferClaim(ctx, params, deviceKey); err != nil {
		return "", "", err
	}
	hint, hasHint := deriveDeviceHint(params)
	gumiUserID, err = s.findOrCreateGumiUser(ctx, deviceKey, hint, hasHint)
	if err != nil {
		return "", "", err
	}
	token = account.SecureRandomHex(16)
	now := time.Now().Unix()
	// The hint is kept with the key that brought it (see rebindByDeviceHint).
	updated, err := s.d.DB.Exec(ctx,
		"UPDATE gumi_live_users SET token_hash=$1, last_login_at=$2,"+
			" device_hint=NULLIF($3, ''), device_hint_key=$4 WHERE id=$5;",
		account.Sha256Hex(token), now, hint, deviceKey, gumiUserID)
	if err != nil {
		return "", "", err
	}
	if updated.AffectedRows() != 1 {
		return "", "", errors.New("the gumi user row is gone")
	}
	return gumiUserID, token, nil
}

// handleGuest is AccountController::HandleGuest (GET /accounts/guest/login/). An error is
// logged and returns {"status":"error",…,"status_no":"1"}; never an HTTP error.
func (s *Server) handleGuest(rc *reqCtx) {
	s.deviceLogin(rc, "guestLogin")
}

// handleFacebookLogin is GET /accounts/facebook/login/, a Go extension (accounts,
// docs/accounts.md § 2.6, docs/intended-deviations.md X5). The C++ server has no such route (404).
// The client goes there instead of the guest login when its keychain has a player id but no
// recorded login type: a fresh install after "Confirm OK" on the transfer screen, whether
// Transfer succeeds or not. Without a response, the game stayed stuck on "0(404)0" until its
// data was cleared. There is no Facebook here: facebook_access_info (empty) is ignored, and
// the device is recognised as by the guest login, transfer reservation included. The
// response has the same shape, which the client reads the same way
// (onGumiLiveTokenRequestFacebookUserJsonObtained).
func (s *Server) handleFacebookLogin(rc *reqCtx) {
	s.deviceLogin(rc, "facebookLogin")
}

// deviceLogin is the body of HandleGuest, shared by the two login routes.
func (s *Server) deviceLogin(rc *reqCtx, dumpName string) {
	log := handlers.TryOpenHTTPDumpLog(dumpName)
	defer log.Close()
	// Intended deviation (E21): the device ids, which are enough to log in, do not go
	// into the dump in clear.
	log.RequestMasked(rc.r, rc.body, "identifiers", "device_id", "vid", "altvid", "facebook_access_info").Str("\n")
	params := parseParameters(rc.query, rc.r.Header.Get("Content-Type"), rc.body)

	login := packets.GuestLogin{Status: packets.StatusEnumError, StatusNumber: 1}
	gumiUserID, token, err := s.login(context.WithoutCancel(rc.r.Context()), params)
	if err != nil {
		var dbErr *db.Error
		if errors.As(err, &dbErr) {
			s.log.Error("AccountController: login failed " + dbErr.Msg)
		} else {
			s.log.Error("AccountController: login failed " + err.Error())
		}
	} else {
		login.UserID = gumiUserID
		login.Token = token
		login.Status = packets.StatusEnumSuccess
		login.StatusNumber = 0
	}

	output := packets.Marshal(&login)
	resp := newResponse()
	resp.setContentType(ctJSON)
	resp.body = output
	// The fresh token does not go into the dump; only its digest is kept.
	log.Str(util.RedactJSONStrings(string(output), []string{"token"}))
	rc.send(resp)
}

// jsonStatus is {"status":"<status>"} in JSON.
func jsonStatus(status string) *response {
	resp := newResponse()
	resp.setContentType(ctJSON)
	resp.body = []byte(`{"status":"` + status + `"}`)
	return resp
}

// deviceSecretParams are the parameters that the client also sends to game_user/update and
// to guest/get, and that a dump does not keep (review 127, 2-08, complement to E21): the
// device ids are enough to log into the account, forever, and token is the session token.
var deviceSecretParams = [...]string{"identifiers", "device_id", "vid", "altvid", "token"}

// handleGameUserUpdate is AccountController::HandleGameUserUpdate. The Android client
// reports the user to GumiLive after Initialize; it only expects "successful".
func (s *Server) handleGameUserUpdate(rc *reqCtx) {
	log := handlers.TryOpenHTTPDumpLog("gameUserUpdate")
	log.RequestMasked(rc.r, rc.body, deviceSecretParams[:]...).Str("\n")
	_ = log.Close()
	rc.send(jsonStatus("successful"))
}

// handleGuestGet is AccountController::HandleGuestGet. "not exist" sends the Android client
// back to the ordinary guest login.
func (s *Server) handleGuestGet(rc *reqCtx) {
	log := handlers.TryOpenHTTPDumpLog("guestGet")
	log.RequestMasked(rc.r, rc.body, deviceSecretParams[:]...).Str("\n")
	_ = log.Close()
	rc.send(jsonStatus("not exist"))
}
