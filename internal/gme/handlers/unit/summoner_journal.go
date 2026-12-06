package unit

// Port of gme/handlers/SummonerJournal.cpp: the Summoner's Journal (tile 0 of the rewards
// menu).
//
//	32Gwida0 / 66B2pDki  SummonerJournalInfo              identity only: the whole Journal
//	2y48D13d / 7nm3Dqe9  SummonerJournalTaskRewards       da38tRai[].23DaiBpe: mission ids
//	                                                       ("Receive all": comma-separated list)
//	3a83iY3r / 98Tw0ubW  SummonerJournalMilestoneRewards  identity only: every milestone reached
//
// All three respond with the whole Journal (gme::buildSummonerJournal, in
// internal/gme/inventory).
//
// Ported here by batch L2, which also holds its module, and not with the events.

import (
	"context"

	"bfserver/internal/gme/handlers"
	ginventory "bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
)

func init() {
	handlers.Register("SummonerJournalInfo", SummonerJournalInfo)
	handlers.Register("SummonerJournalTaskRewards", SummonerJournalTaskRewards)
	handlers.Register("SummonerJournalMilestoneRewards", SummonerJournalMilestoneRewards)
}

// SummonerJournalInfo is HANDLEF(SummonerJournalInfo).
func SummonerJournalInfo(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("SummonerJournalInfo: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.SummonerJournalInfoReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	resp, err := ginventory.BuildSummonerJournal(ctx, handlers.TheDb(), identity, nil)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

// kMaxJournalClaims is the number of distinct ids validated per request (the journal has 45
// missions). Intended deviation (E10).
const kMaxJournalClaims = 256

// SummonerJournalTaskRewards is HANDLEF(SummonerJournalTaskRewards). "Receive all" sends ONE
// entry whose task_id is a comma-separated list; each id is claimed, then the milestones
// reached, and only the milestones paid are announced.
func SummonerJournalTaskRewards(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("SummonerJournalTaskRewards: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.SummonerJournalTaskRewardsReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	d := handlers.TheDb()
	claimed, requested := uint32(0), uint32(0)
	// Intended deviation (E10): each mission is validated only once per request, and at most
	// kMaxJournalClaims distinct ids (the journal has 45). The C++ validated every piece of
	// "1,1,1,…", about thirty queries each (deriveProgress): 1 MiB made millions of them. A
	// mission already claimed did not pay twice anyway.
	judged := map[string]bool{}
	for _, entry := range req.Entries {
		current := ""
		claimOne := func() error {
			if current == "" || judged[current] || len(judged) >= kMaxJournalClaims {
				current = ""
				return nil
			}
			judged[current] = true
			requested++
			ok, err := ginventory.ClaimJournalTask(ctx, d, identity, current)
			if err != nil {
				return err
			}
			if ok {
				claimed++
			}
			current = ""
			return nil
		}

		for i := 0; i < len(entry.TaskID); i++ {
			switch ch := entry.TaskID[i]; ch {
			case ',':
				if err := claimOne(); err != nil {
					return handlers.HandleResult{}, err
				}
			case ' ':
			default:
				current += string(ch)
			}
		}
		if err := claimOne(); err != nil {
			return handlers.HandleResult{}, err
		}
	}
	logInfo("SummonerJournalTaskRewards: claimed " + utoa(claimed) +
		" of " + utoa(requested) + " requested")

	// A claimed mission can cross a milestone: milestones are settled here too.
	var paidMilestones []string
	if claimed > 0 {
		if paidMilestones, err = ginventory.ClaimJournalMilestones(ctx, d, identity); err != nil {
			return handlers.HandleResult{}, err
		}
	}

	resp, err := ginventory.BuildSummonerJournal(ctx, d, identity, paidMilestones)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}

// SummonerJournalMilestoneRewards is HANDLEF(SummonerJournalMilestoneRewards).
func SummonerJournalMilestoneRewards(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("SummonerJournalMilestoneRewards: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.SummonerJournalInfoReq
	if err := packets.Unmarshal([]byte(json), &req); err != nil {
		return handlers.Error("Deserialization error", err.Error()), nil
	}

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// The request names no milestone: everything earned is claimed.
	d := handlers.TheDb()
	paid, err := ginventory.ClaimJournalMilestones(ctx, d, identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("SummonerJournalMilestoneRewards: paid " + itoa(len(paid)) + " milestone(s)")

	// r3D28bqW is an announcement queue: only the milestones paid here.
	resp, err := ginventory.BuildSummonerJournal(ctx, d, identity, paid)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}
