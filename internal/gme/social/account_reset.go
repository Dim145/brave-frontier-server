package social

// Port of gme/common/AccountReset.hpp and AccountReset.cpp: the player resets their own
// account from the game (ticket #53). The client has no button for this: the friend search
// carries it, because FriendIdSearchFriendRequestScene shows a refuseToRetry rejection in a
// dialog and returns to the input (FRIENDS_SPEC §1.4).
//
//  1. Search KResetStartCode: the dialog names the account and gives a six-digit code,
//     valid for KResetCodeLifeSec.
//  2. Search that code: a row enters account_reset_queue.
//  3. An external tool pops the queue and resets the account itself.
//
// Nothing here touches the save, apart from the queue row.

import (
	"context"
	"strconv"
	"sync"

	"bfserver/internal/db"
	"bfserver/internal/gme"
)

// KResetStartCode is kResetStartCode, what the player searches to start (real friend ids
// have nine digits, from 100000000).
const KResetStartCode = "000000"

// KResetCodeLifeSec is kResetCodeLifeSec, how long a confirmation code stays valid.
const KResetCodeLifeSec int64 = 600

// pendingCode is PendingCode, the pending code of a profile.
type pendingCode struct {
	code      string
	expiresAt int64
}

// One code per profile, in memory: after a restart, searching 000000 again is enough
// (g_mutex, g_pending).
var (
	resetMu      sync.Mutex
	resetPending = map[string]pendingCode{}
)

// resetNow is now() from AccountReset.cpp, GameClock::nowSeconds().
func resetNow() int64 { return int64(gme.GameClock.NowSeconds()) }

// drawCode is drawCode(), six digits from std::random_device, never a leading 0 (so never
// KResetStartCode).
func drawCode() string {
	return strconv.FormatUint(uint64(100000+gme.RandomDevice()%900000), 10)
}

// codeCheck is enum class CodeCheck, what became of the search for a code.
type codeCheck int

const (
	codeNone codeCheck = iota
	codeMatch
	codeWrong
	codeExpired
)

// takeCode is takeCode(userId, digits).
func takeCode(userID, digits string) codeCheck {
	resetMu.Lock()
	defer resetMu.Unlock()
	t := resetNow()
	p, ok := resetPending[userID]
	if !ok {
		return codeNone
	}
	if p.expiresAt <= t {
		delete(resetPending, userID)
		if len(digits) == 6 {
			return codeExpired
		}
		return codeNone
	}
	if p.code == digits {
		delete(resetPending, userID)
		return codeMatch
	}
	if len(digits) == 6 {
		return codeWrong
	}
	return codeNone
}

// issueCode is issueCode(userId), a new code for this profile; the expired codes of all
// profiles are forgotten along the way.
func issueCode(userID string) string {
	resetMu.Lock()
	defer resetMu.Unlock()
	t := resetNow()
	for id, p := range resetPending {
		if p.expiresAt <= t {
			delete(resetPending, id)
		}
	}
	code := drawCode()
	resetPending[userID] = pendingCode{code: code, expiresAt: t + KResetCodeLifeSec}
	return code
}

// shownName is shownName(name), the name as the dialog can show it: the client reads < and
// > as markup. Control bytes removed, 32 bytes at most.
//
// Identical to the C++: the cut at 32 bytes can split a UTF-8 character.
func shownName(name string) string {
	out := make([]byte, 0, len(name))
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 0x20 && c != 0x7f && c != '<' && c != '>' {
			out = append(out, c)
		}
	}
	if len(out) > 32 {
		out = out[:32]
	}
	return string(out)
}

// resetQueued is resetQueued(database, userId): a reset is already waiting.
func resetQueued(ctx context.Context, database db.Database, userID string) (bool, error) {
	row, err := database.Exec(ctx,
		"SELECT 1 FROM account_reset_queue WHERE user_id = $1 AND state = 'queued' LIMIT 1;", userID)
	if err != nil {
		return false, err
	}
	return !row.Empty(), nil
}

// kOnItsWay is kOnItsWay, the response when the reset is already queued.
const kOnItsWay = "Your reset is on its way. Close the game now and start it again in a few minutes: " +
	"you begin at the tutorial."

// AccountResetSearch is accountResetSearch(database, identity, digits), the reset's
// response to a friend search for digits (text already reduced to 1-12 digits): the text
// of a refuseToRetry dialog, or false when the search is an ordinary one.
func AccountResetSearch(ctx context.Context, database db.Database, identity gme.UserIdentity, digits string) (string, bool, error) {
	if digits == KResetStartCode {
		queued, err := resetQueued(ctx, database, identity.UserID)
		if err != nil {
			return "", false, err
		}
		if queued {
			return kOnItsWay, true, nil
		}
		card, ok, err := gme.LoadPlayerCard(ctx, database, identity.UserID)
		if err != nil {
			return "", false, err
		}
		if !ok {
			return "", false, nil
		}
		code := issueCode(identity.UserID)
		name := shownName(card.HandleName)
		logInfo("AccountReset: " + identity.UserID + " asked for a reset code")
		if name == "" {
			name = "your account"
		}
		return "Reset " + name + " (Lv " + itoa(card.Level) + ", ID " + card.FriendID + ")? " +
			"Everything on this account is deleted for good: units, items, Gems and progress. " +
			"You start again at the tutorial. To confirm, search " + code + " within 10 minutes.", true, nil
	}

	switch takeCode(identity.UserID, digits) {
	case codeNone:
		return "", false, nil
	case codeWrong:
		return "That is not your reset code. To get a new one, search " + KResetStartCode + ".", true, nil
	case codeExpired:
		return "That reset code has run out. To get a new one, search " + KResetStartCode + ".", true, nil
	case codeMatch:
	}

	queued, err := resetQueued(ctx, database, identity.UserID)
	if err != nil {
		return "", false, err
	}
	if !queued {
		if _, err := database.Exec(ctx,
			"INSERT INTO account_reset_queue(user_id, gumi_user_id, requested_at, state) "+
				"VALUES ($1, $2, $3, 'queued');",
			identity.UserID, identity.GumiUserID, resetNow()); err != nil {
			return "", false, err
		}
	}
	logInfo("AccountReset: " + identity.UserID + " (login " + identity.GumiUserID + ") confirmed a reset; queued")
	return "Reset confirmed. Close the game now. In about 2 minutes, start it again: " +
		"you begin at the tutorial.", true, nil
}
