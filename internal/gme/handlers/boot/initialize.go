package boot

// Port of gme/handlers/Initialize.cpp: Initialize (aV9g2LsK), the first encrypted request of
// a session, after GuestLogin. It receives the GumiLive id and decides whether the client
// resumes an existing player or enters the tutorial.

import (
	"context"

	"bfserver/internal/gme"
	gmeboot "bfserver/internal/gme/boot"
	ev "bfserver/internal/gme/events"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
	"bfserver/internal/push"
	"bfserver/internal/util"
)

func init() { handlers.Register("Initialize", Initialize) }

// Initialize is HANDLEF(Initialize).
func Initialize(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	var req packets.InitializeReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		fmte := err.Error()
		logDebug("Gme Initialize Error during JSON read: " + fmte)
		return handlers.Error("Deserialization error", fmte), nil
	}

	// The cached response, copied, then completed.
	resp := util.DeepCopy(*theCache().InitializeResp())
	// Extension X30: with a Frontier Hunter rotation, the week's event opens in this copy.
	theCache().OpenChallenge(resp.Challenge, theCache().ChallengeForWeek(gme.GameWeekAt(int64(gme.GameClock.NowSeconds()))))

	// The operator's announcements (NewsPosts.hpp), in the language this request announces
	// (X40): it may come before the player exists.
	lang := gme.AnnouncedLanguage(req.LoginInfo.CurrentLanguage, handlers.RequestLanguage(ctx))
	gmeboot.ApplyNewsNotice(&resp.NoticeInfo, lang)

	// Transfer id and password: only TransferCodeIssue sets them.
	resp.LoginInfo.AccountID = ""
	resp.LoginInfo.Password = ""
	// New player until proven otherwise: the client enters the tutorial when these
	// values are empty.
	resp.LoginInfo.HandleName = ""
	resp.LoginInfo.UserID = ""

	// The client's user_id is not required: after a failed transfer past Confirm OK, the
	// keychain holds the target's id while the device stays linked to its own gumi user
	// (see getUserIdentity).
	d := handlers.TheDb()
	res, err := gme.GetUserIdentity(ctx, d, req.LoginInfo, true, true)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	identity := res.Data

	// Without a player for this GumiLive id, empty user_id: tutorial. Otherwise, the
	// stored information.
	if identity.UserID != "" {
		login, err := gme.GetLoginInfo(ctx, d, identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		if resp.LoginInfo, err = login.NonEmpty(); err != nil {
			return handlers.HandleResult{}, err
		}
		// Go extension (accounts, step 3): the "Secure your account?" reminder.
		if err := applyAccountReminder(ctx, d, identity.UserID, &resp.LoginInfo); err != nil {
			return handlers.HandleResult{}, err
		}
		// Go extension (guild raids): the Pusher key of the patched client.
		applyGuildRaidKey(req.LoginInfo, &resp.LoginInfo)
		// Go extension (multilingual, batch B4, X14): the game language, kept for the in-game
		// pages. Nothing changes in the response.
		if lang != "" {
			changed, err := gme.RecordPlayerLanguage(ctx, d, identity.UserID, lang)
			if err != nil {
				return handlers.HandleResult{}, err
			}
			if changed {
				logInfo("Initialize: language of " + identity.UserID + " is now " + lang + " (h7LYasNK=" +
					quoteShort(req.LoginInfo.CurrentLanguage) + ", Accept-Language=" + quoteShort(handlers.RequestLanguage(ctx)) + ")")
			}
		}
		// Go extension (push notifications, BF_PUSH): the UnifiedPush registration that the
		// patched client adds (dzhBs92A), under the session verified above. Nothing changes in
		// the response; an error is logged, never returned.
		push.RegisterFromInitialize(ctx, d, identity.UserID, json)
		// The rank 50 selector: here and in UpdateInfo, it arrives in the session.
		if _, err := summon.GrantStarterSelectorIfDue(ctx, d, identity); err != nil {
			return handlers.HandleResult{}, err
		}
	}

	resp.SignalKey.Key = "C7vnXA5T"

	// The MST version channel (KeC10fuL). ⚠ MERGE, NEVER REPLACE: the copy already carries
	// the 169 reference rows (version_info_mst.json); a prepared table replaces its row or is
	// added.
	{
		staged := gmeboot.MstVersions()
		for _, row := range staged {
			found := false
			for i := range resp.Mst {
				if resp.Mst[i].ID == row.ID {
					resp.Mst[i] = row
					found = true
					break
				}
			}
			if !found {
				resp.Mst = append(resp.Mst, row)
			}
		}
		logInfo("Initialize: MST versions = " + itoa(len(resp.Mst)) +
			" row(s) (" + itoa(len(staged)) + " from staged downloads)")
	}

	resp.ChallengeArenaUserInfo.UserID = "n9ZMPC0t" // rank name?
	resp.ChallengeArenaUserInfo.Unkstr2 = "F"       // ranking?
	resp.ChallengeArenaUserInfo.LeagueID = 1

	resp.SummonerJournal.UserID = identity.UserID
	// ⚠ THE REWARDS TILE DOES NOT EXIST AS LONG AS THIS IS 0
	// (RewardsTopScene::loadMenuList).
	resp.SummonerJournal.JournalFlag = 1
	resp.SummonerJournal.Points = 0

	// The daily wheel. ⚠ user_current_count IS "spins ALREADY TAKEN today" and decides
	// whether the HOME SCREEN opens the wheel by itself. Without a player (tutorial), the day
	// is given as already spun: the only value that traps nobody.
	resp.DailyLoginRewards.ID = packets.I32Str(summon.DailySpinAnchor(1))
	resp.DailyLoginRewards.CurrentDay = 1
	resp.DailyLoginRewards.UserCurrentCount = packets.I32Str(summon.KDailySpinLimit)
	resp.DailyLoginRewards.UserSpinLimitCount = packets.I32Str(summon.KDailySpinLimit)
	resp.DailyLoginRewards.NextRewardID = packets.I32Str(summon.DailySpinAnchor(2))
	{
		label := summon.GetDailySpinGemLabel(1)
		resp.DailyLoginRewards.RemainingDaysTillGuaranteedReward = label.Counter
		resp.DailyLoginRewards.Message = label.Message
	}

	if identity.UserID != "" {
		// The day's Brave Medals (their day turns at 00:00 UTC, the wheel's at
		// 08:00 UTC).
		if _, err := summon.GrantDailyBraveMedals(ctx, d, identity); err != nil {
			return handlers.HandleResult{}, err
		}

		// DAILY TASKS: the same builder as the rewards screen.
		if err := ev.FillDailyTaskTables(ctx, d, identity, &resp.DailyTasks, &resp.DailyTaskPrizes); err != nil {
			return handlers.HandleResult{}, err
		}
		// Go extension (batch 104, X14): in the language of the request; in English, nothing
		// changes.
		handlers.LocalizeDailyTaskTables(ctx, resp.DailyTasks, resp.DailyTaskPrizes)

		spin, err := summon.LoadDailySpin(ctx, d, identity)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		// ⚠ These two are BATCH ids, not day numbers: "last batch / wheel ahead of
		// you".
		wheel := summon.GetDailySpinWheel(spin)
		resp.DailyLoginRewards.ID = packets.I32Str(wheel.ID)
		resp.DailyLoginRewards.NextRewardID = packets.I32Str(wheel.NextRewardID)
		resp.DailyLoginRewards.CurrentDay = packets.I32Str(spin.SpinDay)
		resp.DailyLoginRewards.UserCurrentCount = packets.I32Str(spin.SpinsUsed)
		// Distance to the next guaranteed Gem, BOTH HALVES EMPTY when none is
		// left.
		label := summon.GetDailySpinGemLabel(spin.SpinDay)
		resp.DailyLoginRewards.RemainingDaysTillGuaranteedReward = label.Counter
		resp.DailyLoginRewards.Message = label.Message
	}

	return handlers.SuccessPacket(&resp), nil
}
