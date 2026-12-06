package campaign

// Port of gme/handlers/CampaignReceipt.cpp: CampaignReceipt (5Imq3wC0), the Serial
// Code screen (the body carries only the typed code). NO Grand Mission claim
// (ticket #166): CampaignEnd alone pays those rewards. The recognised codes: SANDBOX
// (twice) and AUTOSELL; every code gets a Retry rejection with the text.

import (
	"context"

	"bfserver/internal/gme"
	"bfserver/internal/gme/handlers"
	"bfserver/internal/gme/inventory"
	"bfserver/internal/packets"
)

func init() { handlers.Register("CampaignReceipt", CampaignReceipt) }

const (
	kCodeInvalid      = "This serial code is not valid."
	kSandboxExplained = "SANDBOX MODE opens every area, quest, trial and summon banner. In multiplayer (helpers, Arena," +
		" Colosseum, raids and rankings) you will only meet other Sandbox players. This cannot be undone." +
		" Enter SANDBOX again within 10 minutes to confirm."
	kSandboxOn = "Sandbox mode is on: everything is unlocked, and multiplayer is Sandbox-only." +
		" Return to the title screen to load it."
	kSandboxAlreadyOn = "Sandbox mode is already on for this account."
	kAutoSellOn       = "Auto-sell is ON: after each stage, the 1-3 star units it dropped (not materials) are sold for Zel." +
		" Enter AUTOSELL again to turn it off."
	kAutoSellOff = "Auto-sell is OFF: stage drops stay in your unit box."
)

// normalizedCode ports normalizedCode(typed): the code without whitespace
// (std::isspace) and in upper case (std::toupper, "C" locale).
func normalizedCode(typed string) string {
	code := make([]byte, 0, len(typed))
	for i := 0; i < len(typed); i++ {
		c := typed[i]
		switch c {
		case ' ', '\t', '\n', '\v', '\f', '\r':
			continue
		}
		if c >= 'a' && c <= 'z' {
			c -= 'a' - 'A'
		}
		code = append(code, c)
	}
	return string(code)
}

// redeemSerialCode ports redeemSerialCode(identity, code). SANDBOX twice: the first
// arms sandbox_asked_at and explains, the second within kConfirmSeconds sets sandbox_at.
func redeemSerialCode(ctx context.Context, identity gme.UserIdentity, code string) (handlers.HandleResult, error) {
	userID := identity.UserID
	if code == inventory.AutoSellSerialCode {
		on, err := inventory.AutoSell.Toggle(ctx, theDb(), userID)
		if err != nil {
			return handlers.HandleResult{}, err
		}
		state, msg := "off", kAutoSellOff
		if on {
			state, msg = "on", kAutoSellOn
		}
		logInfo("AutoSell: " + userID + " turned auto-sell " + state)
		return handlers.RefuseToRetry(msg, "CampaignReceipt: "+userID+" toggled auto-sell"), nil
	}
	if code != gme.SandboxSerialCode {
		return handlers.RefuseToRetry(kCodeInvalid, "CampaignReceipt: unknown serial code from "+userID), nil
	}

	rows, err := theDb().Exec(ctx,
		"SELECT sandbox_at, sandbox_asked_at FROM user_info WHERE id = $1;", userID)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if rows.Empty() {
		return handlers.RefuseToRetry(kCodeInvalid, "CampaignReceipt: no user_info row for "+userID), nil
	}
	if rows.At(0).Int64("sandbox_at") > 0 {
		return handlers.RefuseToRetry(kSandboxAlreadyOn, "CampaignReceipt: "+userID+" is already in Sandbox mode"), nil
	}

	now := gme.UnixNow()
	asked := rows.At(0).Int64("sandbox_asked_at")
	if asked > 0 && now-asked <= gme.SandboxConfirmSeconds {
		if _, err := theDb().Exec(ctx,
			"UPDATE user_info SET sandbox_at = $1, sandbox_asked_at = 0 WHERE id = $2 AND sandbox_at = 0;",
			now, userID); err != nil {
			return handlers.HandleResult{}, err
		}
		logInfo("Sandbox: " + userID + " switched to Sandbox mode")
		return handlers.RefuseToRetry(kSandboxOn, "CampaignReceipt: "+userID+" confirmed Sandbox mode"), nil
	}
	if _, err := theDb().Exec(ctx,
		"UPDATE user_info SET sandbox_asked_at = $1 WHERE id = $2;", now, userID); err != nil {
		return handlers.HandleResult{}, err
	}
	logInfo("Sandbox: " + userID + " asked for Sandbox mode; confirmation open for " +
		itoa(gme.SandboxConfirmSeconds) + " s")
	return handlers.RefuseToRetry(kSandboxExplained, "CampaignReceipt: "+userID+" asked for Sandbox mode"), nil
}

// CampaignReceipt ports HANDLEF(CampaignReceipt).
func CampaignReceipt(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error) {
	logInfo("CampaignReceipt: " + handlers.Redacted(json)) // Intended deviation (E1): token masked.

	var req packets.CampaignReceiptReq
	_ = handlers.ReadRequest("CampaignReceipt", json, &req)

	identity, err := userIdentity(ctx, req.LoginInfo)
	if err != nil {
		return handlers.HandleResult{}, err
	}

	// A typed code: the only thing the real client sends.
	if code := normalizedCode(gme.NewRaidRequest(json).Text("4MCxgS5p", "pCIRMw04")); code != "" {
		return redeemSerialCode(ctx, identity, code)
	}

	// Without a code: nothing is paid, whatever mission is named.
	if req.MissionId != "" {
		logWarn("CampaignReceipt: " + identity.UserID + " named Grand Mission '" + req.MissionId +
			"' without a serial code; nothing paid (CampaignEnd pays Grand Mission rewards)")
	}

	var resp packets.CampaignReceiptResp
	teamInfo, err := gme.GetTeamInfo(ctx, theDb(), identity)
	if err != nil {
		return handlers.HandleResult{}, err
	}
	if resp.TeamInfo, err = teamInfo.NonEmpty(); err != nil {
		return handlers.HandleResult{}, err
	}
	return handlers.SuccessPacket(&resp), nil
}
