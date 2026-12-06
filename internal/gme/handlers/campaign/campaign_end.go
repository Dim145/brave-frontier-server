package campaign

// Port of gme/handlers/CampaignEnd.cpp: CampaignEnd (jF9Kkro4), a Grand Quest run is
// over (status 2 cleared, 3 lost or abandoned). A success pays the zel and karma
// picked up during the battles and every F_GRAND_MISSION_REWARD_MST row earned
// (type 4 on first clear, 1 by completion, 2 by a flag); the init_flag 1 rows pay
// only once (get_reward). A run pays only once: this one closes it.

import (
	"context"

	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	gmemission "bfserver/internal/gme/mission"
	"bfserver/internal/packets"
	"bfserver/internal/util"
)

func init() { handlers.Register("CampaignEnd", CampaignEnd) }

const kMaxZelKarma int64 = 99_999_999

// splitCsv ports splitCsv(csv): the non-empty pieces (std::getline on ','), as a
// set.
func splitCsv(csv string) *util.SortedSet[string] {
	out := &util.SortedSet[string]{}
	start := 0
	for start < len(csv) {
		end := start
		for end < len(csv) && csv[end] != ',' {
			end++
		}
		if item := csv[start:end]; item != "" {
			out.Insert(item)
		}
		start = end + 1
	}
	return out
}

// joinCsv ports joinCsv(items), in numeric order (length, then text).
func joinCsv(items *util.SortedSet[string]) string {
	sorted := append([]string(nil), items.Values()...)
	util.Sort(sorted, func(a, b string) bool {
		if len(a) != len(b) {
			return len(a) < len(b)
		}
		return a < b
	})
	out := ""
	for _, item := range sorted {
		if out != "" {
			out += ","
		}
		out += item
	}
	return out
}

// CampaignEnd ports HANDLEF(CampaignEnd).
func CampaignEnd(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignEnd: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.CampaignEndReq
	_ = handlers.ReadRequest("CampaignEnd", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	status := int32(3)
	if len(req.Num) > 0 {
		status = int32(req.Num[0].MissionStatus)
	}
	flags := &util.SortedSet[string]{}
	if len(req.Event) > 0 {
		flags = splitCsv(req.Event[0].MissionFlg)
	}

	var resp packets.CampaignEndResp
	err = inTransaction(ctx, func(transaction *db.Tx) error {
		if err := gmemission.EnsureCampaignState(ctx, transaction, identity); err != nil {
			return err
		}
		state, err := transaction.Exec(ctx,
			"SELECT active_mission_id, run_zel, run_karma, run_open, eqp_items FROM user_campaign_state WHERE user_id = $1;",
			identity.UserID)
		if err != nil {
			return err
		}

		missionID := ""
		if len(req.Mission) > 0 {
			missionID = req.Mission[0].MissionID
		}
		if missionID == "" {
			missionID = state.At(0).String("active_mission_id")
		}
		runZel := state.At(0).Int64("run_zel")
		runKarma := state.At(0).Int64("run_karma")
		runOpen := state.At(0).Int32("run_open") != 0

		// The run is over whatever happens: closed, the item list kept as it comes
		// back. Intended deviation (E2): without growing (capToStored).
		eqp := capToStored(state.At(0).String("eqp_items"), gmemission.ToCampaignItems(req.EqpItems))
		if _, err := transaction.Exec(ctx,
			"UPDATE user_campaign_state SET active_mission_id = '', active_battle_seed = 0,"+
				" run_zel = 0, run_karma = 0, run_open = 0, eqp_items = $1 WHERE user_id = $2;",
			gmemission.CampaignItemsJSON(eqp), identity.UserID); err != nil {
			return err
		}

		// Where each squad finished (kept: an abandoned mission resumes there).
		if req.DeckPos != nil {
			if err := gmemission.StoreCampaignDeckPos(ctx, transaction, identity, *req.DeckPos); err != nil {
				return err
			}
		}

		missionRows, err := transaction.Exec(ctx,
			"SELECT state, clear_count, rewards_got FROM user_campaign_missions"+
				" WHERE user_id = $1 AND mission_id = $2;",
			identity.UserID, missionID)
		if err != nil {
			return err
		}

		switch {
		case status != 2:
			logInfo("CampaignEnd: mission " + missionID + " ended with status " + itoa(status) +
				" — no rewards")
		case !gmemission.IsGrandMission(missionID):
			logWarn("CampaignEnd: '" + missionID + "' is not a Grand Mission — no rewards")
		case !runOpen:
			logWarn("CampaignEnd: mission " + missionID + " — this run was already paid")
		default:
			// No row: never played, first clear.
			mission, err := util.Stoi(missionID)
			if err != nil {
				return err
			}
			firstClear := missionRows.Empty() || missionRows.At(0).Int32("clear_count") == 0
			gotText := ""
			if !missionRows.Empty() {
				gotText = missionRows.At(0).String("rewards_got")
			}
			got := splitCsv(gotText)

			c := theCache()
			percent := int32(0)
			for _, flag := range c.GrandMissionFlgMst() {
				if int32(flag.MissionID) == mission && flags.Contains(itoa(int32(flag.ID))) {
					percent += int32(flag.Percents)
				}
			}
			percent = min(percent, 100)

			var bonusZel, bonusKarma, bonusGems int64
			presents := 0
			for _, reward := range c.GrandMissionRewardMst() {
				if int32(reward.MissionID) != mission {
					continue
				}
				rewardID := itoa(int32(reward.ID))
				once := reward.InitFlag == 1
				if once && got.Contains(rewardID) {
					continue
				}

				earned := false
				switch reward.RewardType {
				case 4: // first clear
					earned = firstClear
				case 1: // completion threshold
					threshold := int32(101)
					if v, err := util.Stoi(reward.Conditions); err == nil {
						threshold = v
					}
					earned = percent >= threshold
				case 2: // flag
					earned = reward.Conditions != "" && flags.Contains(reward.Conditions)
				default:
					logWarn("CampaignEnd: reward " + rewardID + " has unknown reward_type " +
						itoa(int32(reward.RewardType)))
				}
				if !earned {
					continue
				}

				if once {
					got.Insert(rewardID)
				}

				switch reward.PresentType {
				case 3:
					bonusZel += int64(reward.TargetCnt)
				case 11:
					bonusKarma += int64(reward.TargetCnt)
				case 8:
					bonusGems += int64(reward.TargetCnt)
				default:
					message := reward.Message
					if message == "" {
						message = "Grand Quest reward"
					}
					if err := gme.AddUserPresent(ctx, transaction, identity, int32(reward.PresentType),
						itoa(int32(reward.TargetID)), max(int32(reward.TargetCnt), 1), 0, message, 0); err != nil {
						return err
					}
					presents++
				}

				entry := packets.CampaignRewardBonusEntry{
					RewardID:    rewardID,
					PresentType: reward.PresentType,
					TargetID:    itoa(int32(reward.TargetID)),
					TargetCnt:   reward.TargetCnt,
					TargetParam: reward.TargetParam,
					RewardType:  reward.RewardType,
				}
				if resp.Bonuses == nil {
					resp.Bonuses = &[]packets.CampaignRewardBonusEntry{}
				}
				*resp.Bonuses = append(*resp.Bonuses, entry)
			}

			// $N in order of first appearance. Intended deviation (review 127, 3-7): the
			// gems capped like the other gains (E14); the C++ server wrote gems = gems + n.
			if _, err := transaction.Exec(ctx,
				"UPDATE user_info SET zel = MAX(zel, MIN(zel + $1, $2)), karma = MAX(karma, MIN(karma + $3, $4)),"+
					" gems = MAX(gems, MIN(gems + $5, $6)) WHERE id = $7;",
				runZel+bonusZel, kMaxZelKarma, runKarma+bonusKarma, kMaxZelKarma, bonusGems, int64(9_999),
				identity.UserID); err != nil {
				return err
			}

			now := gme.UnixNow()
			// Upsert: a mission's first clear has no row yet.
			if _, err := transaction.Exec(ctx,
				"INSERT INTO user_campaign_missions"+
					" (user_id, mission_id, state, clear_count, attain_percent, last_cleared_at, rewards_got)"+
					" VALUES ($1, $2, 2, 1, $3, $4, $5)"+
					" ON CONFLICT(user_id, mission_id) DO UPDATE SET state = 2,"+
					" clear_count = clear_count + 1, attain_percent = MAX(attain_percent, $3),"+
					" last_cleared_at = $4, rewards_got = $5;",
				identity.UserID, missionID, percent, now, joinCsv(got)); err != nil {
				return err
			}

			resp.Reward.Zel = packets.I32Str(int32(runZel))
			resp.Reward.Karma = packets.I32Str(int32(runKarma))

			first := ""
			if firstClear {
				first = " (first clear)"
			}
			bonuses := 0
			if resp.Bonuses != nil {
				bonuses = len(*resp.Bonuses)
			}
			logInfo("CampaignEnd: cleared " + missionID + " at " + itoa(percent) + "%" + first +
				" — " + itoa(runZel) + " zel + " + itoa(runKarma) + " karma from battles; " +
				itoa(bonuses) + " bonus(es): " + itoa(bonusZel) + " zel, " + itoa(bonusKarma) +
				" karma, " + itoa(bonusGems) + " gem(s), " + itoa(presents) + " to the present box")
		}

		if resp.Missions, err = gmemission.LoadCampaignMissions(ctx, transaction, identity); err != nil {
			return err
		}
		teamInfo, err := gme.GetTeamInfo(ctx, transaction, identity)
		if err != nil {
			return err
		}
		resp.TeamInfo, err = teamInfo.NonEmpty()
		return err
	})
	if err != nil {
		return handlers.HandleResult{}, err
	}

	return handlers.SuccessPacket(&resp), nil
}
