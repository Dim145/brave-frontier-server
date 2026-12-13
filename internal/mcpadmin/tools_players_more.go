package mcpadmin

// Player tools, continued (batch 131b): level and EXP, energy, counters; login calendar
// cell; one unit (read, modification, two-step deletion); a player's challenges (raid,
// Frontier Gate), raid class and dawn, reset of the Frontier Gate and closing of a raid
// room, in two steps. The functions of internal/admincore, those of the "Players", "Sign
// in" and "Challenges" modules; the rights of these writes are those of the admin
// (joueurs.ecrire).

import (
	"context"
	"strconv"

	"bfserver/internal/admincore"
	"bfserver/internal/mcpkeys"
)

type levelInput struct {
	Player string `json:"player" jsonschema:"player id, Friend ID, username or gumi id"`
	Level  *int64 `json:"level,omitempty" jsonschema:"new level (with exp: the EXP within this level); exclusive with add_exp"`
	Exp    *int64 `json:"exp,omitempty" jsonschema:"EXP within the level set (default 0)"`
	Add    *int64 `json:"add_exp,omitempty" jsonschema:"EXP to add (the level rises as in the game); exclusive with level"`
	Reason string `json:"reason" jsonschema:"reason, written to the audit log"`
}

type countersInput struct {
	Player           string     `json:"player" jsonschema:"player id, Friend ID, username or gumi id"`
	Honor            *changeArg `json:"honor,omitempty" jsonschema:"honor points (friend points)"`
	Tickets          *changeArg `json:"summon_tickets,omitempty" jsonschema:"summon tickets"`
	ColosseumTickets *changeArg `json:"colosseum_tickets,omitempty" jsonschema:"Colosseum tickets"`
	UnitSlots        *changeArg `json:"unit_slots,omitempty" jsonschema:"unit slots bought (without the 400 base ones)"`
	WarehouseSlots   *changeArg `json:"item_storage_slots,omitempty" jsonschema:"item storage slots"`
	Reason           string     `json:"reason" jsonschema:"reason, written to the audit log"`
}

type loginCellInput struct {
	Player  string `json:"player" jsonschema:"player id, Friend ID, username or gumi id"`
	Case    int64  `json:"cell" jsonschema:"the last cell paid, from 0 to the number of days of the calendar in service"`
	Counted bool   `json:"counted,omitempty" jsonschema:"true: the cell counts for today (the next reward on the next game day); false: at the next login"`
	Reason  string `json:"reason" jsonschema:"reason, written to the audit log"`
}

type unitRef struct {
	Player string `json:"player" jsonschema:"player id, Friend ID, username or gumi id"`
	Unit   int64  `json:"unit" jsonschema:"instance id of the unit (UserUnitID, tool player_units)"`
}

type unitEditInput struct {
	Player   string    `json:"player" jsonschema:"player id, Friend ID, username or gumi id"`
	Unit     int64     `json:"unit" jsonschema:"instance id of the unit (UserUnitID)"`
	Level    *int64    `json:"level,omitempty" jsonschema:"level, from 1 to the unit's maximum level"`
	Exp      *int64    `json:"exp,omitempty" jsonschema:"EXP within the level (default 0 if the level changes)"`
	Growth   bool      `json:"remove_growth,omitempty" jsonschema:"base stats = the curve alone (type growth removed)"`
	Type     *int64    `json:"type,omitempty" jsonschema:"type of the unit, 1 to 6"`
	BBLevel  *int64    `json:"bb_level,omitempty" jsonschema:"BB level"`
	SBBLevel *int64    `json:"sbb_level,omitempty" jsonschema:"SBB level (0 as long as the BB is not at its maximum)"`
	Imps     [4]*int64 `json:"imps,omitempty" jsonschema:"imps: HP, ATK, DEF, REC (null: unchanged)"`
	Omni     *int64    `json:"omni,omitempty" jsonschema:"Omni units: 0 to 3"`
	Sphere2  *bool     `json:"second_slot,omitempty" jsonschema:"second sphere slot"`
	Elgif    *int64    `json:"elgif_skill,omitempty" jsonschema:"Elgif skill (0: none)"`
	SP       *int64    `json:"sp,omitempty" jsonschema:"unspent enhancement SP"`
	MaxSP    *int64    `json:"sp_max,omitempty" jsonschema:"SP limit (sp + spent sp ≤ sp_max)"`
	Locked   *bool     `json:"locked,omitempty" jsonschema:"lock of the unit"`
	AltArt   *bool     `json:"alternate_art,omitempty" jsonschema:"true: the unit shows the alternate artwork of its species (the player must have unlocked it, tool player_alt_arts); false: the ordinary artwork"`
	Reason   string    `json:"reason" jsonschema:"reason, written to the audit log"`
}

type altArtInput struct {
	Player string `json:"player" jsonschema:"player id, Friend ID, username or gumi id"`
	Unit   int64  `json:"unit_id" jsonschema:"species id (unit_mst) whose alternate artwork is unlocked or removed"`
	Reason string `json:"reason" jsonschema:"reason, written to the audit log"`
}

type unitDeleteInput struct {
	Player       string `json:"player" jsonschema:"player id, Friend ID, username or gumi id"`
	Unit         int64  `json:"unit" jsonschema:"instance id of the unit (UserUnitID)"`
	Squads       bool   `json:"remove_from_squads,omitempty" jsonschema:"remove the unit from its squads (except as leader); otherwise a unit in use is rejected"`
	ConfirmLock  string `json:"retyped_id,omitempty" jsonschema:"the instance id typed again, required for a locked unit (like the admin)"`
	EndSession   bool   `json:"end_session,omitempty" jsonschema:"end the player's session (the client reloads its units)"`
	Reason       string `json:"reason" jsonschema:"reason, written to the audit log"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: preview only"`
}

type raidInput struct {
	Player string `json:"player" jsonschema:"player id, Friend ID, username or gumi id"`
	Class  *int64 `json:"class,omitempty" jsonschema:"raid class"`
	Aube   *int64 `json:"dawn,omitempty" jsonschema:"dawn orbs"`
	Reason string `json:"reason" jsonschema:"reason, written to the audit log"`
}

type gateResetInput struct {
	Player       string `json:"player" jsonschema:"player id, Friend ID, username or gumi id"`
	Scope        string `json:"scope" jsonschema:"run (close the open run), gate (one gate: score, rewards, run) or all"`
	Gate         int64  `json:"gate,omitempty" jsonschema:"the gate, with scope = gate"`
	Reason       string `json:"reason" jsonschema:"reason, written to the audit log"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: preview only"`
}

type roomCloseInput struct {
	Room         int64  `json:"room" jsonschema:"id of the raid room (tool challenges_state)"`
	Reason       string `json:"reason" jsonschema:"reason, written to the audit log"`
	Confirmation string `json:"confirmation,omitempty" jsonschema:"token returned by the preview; absent: preview only"`
}

// frontierResetScopes maps the values of the "scope" argument of player_frontier_gate_reset
// to those of internal/admincore (an unknown value goes through: admincore rejects it).
var frontierResetScopes = map[string]string{"run": admincore.FrontierResetRun, "gate": admincore.FrontierResetGate,
	"all": admincore.FrontierResetAll}

func frontierResetScope(v string) string {
	if s, ok := frontierResetScopes[v]; ok {
		return s
	}
	return v
}

func (h *Handler) playerMoreTools() []tool {
	core := h.cfg.Core
	if core == nil {
		return nil
	}
	return []tool{
		add(h, spec{Name: "player_level", Title: "Player's level and EXP", Scope: mcpkeys.ScopePlayersWrite,
			Desc: "Sets a player's level (and the EXP within that level), or adds EXP to them, like the admin. Energy does not change."},
			func(ctx context.Context, c *call, in levelInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				if (in.Level == nil) == (in.Add == nil) || (in.Exp != nil && in.Level == nil) {
					return nil, refusal{"exactly one of \"level\" (with \"exp\" if needed) or \"add_exp\""}
				}
				var res admincore.LevelResult
				if in.Level != nil {
					var exp int64
					if in.Exp != nil {
						exp = *in.Exp
					}
					res, err = core.SetLevel(ctx, c.coreActor(), hit.ID, *in.Level, exp, in.Reason)
				} else {
					res, err = core.AddExp(ctx, c.coreActor(), hit.ID, *in.Add, in.Reason)
				}
				if err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "player": hit.ID, "result": res}, nil
			}),
		add(h, spec{Name: "player_energy", Title: "Refill energy", Scope: mcpkeys.ScopePlayersWrite, Idempotent: true,
			Desc: "Refills a player's energy, like the admin."},
			func(ctx context.Context, c *call, in reasonInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				if err := core.RefillEnergy(ctx, c.coreActor(), hit.ID, in.Reason); err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "player": hit.ID}, nil
			}),
		add(h, spec{Name: "player_counters", Title: "Player's counters", Scope: mcpkeys.ScopePlayersWrite,
			Desc: "Changes a player's counters (honor, summon and Colosseum tickets, unit and item storage slots), by difference or by value, bounded as in the admin."},
			func(ctx context.Context, c *call, in countersInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				before, after, err := core.ChangeCounters(ctx, c.coreActor(), hit.ID, admincore.CounterChange{Honor: in.Honor.core(),
					SummonTickets: in.Tickets.core(), ColosseumTickets: in.ColosseumTickets.core(), UnitSlots: in.UnitSlots.core(),
					WarehouseSlots: in.WarehouseSlots.core(), Reason: in.Reason})
				if err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "player": hit.ID, "before": before, "after": after}, nil
			}),
		add(h, spec{Name: "player_login", Title: "Player's login cell", Scope: mcpkeys.ScopePlayersRead, Read: true, Idempotent: true,
			Desc: "The cell of a player's login calendar: last paid cell, day it advanced, calendar days."},
			func(ctx context.Context, c *call, in playerRef) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				cell, err := core.PlayerLoginCell(ctx, hit.ID)
				if err != nil {
					return nil, err
				}
				return map[string]any{"player": hit.ID, "cell": cell, "counted_today": cell.Counted(), "finished": cell.Finished()}, nil
			}),
		add(h, spec{Name: "player_login_set", Title: "Set the login cell", Scope: mcpkeys.ScopePlayersWrite, Idempotent: true,
			Desc: "Places the cell of a player's login calendar, like the admin. Nothing is paid here: the game pays the next cell when the player logs in."},
			func(ctx context.Context, c *call, in loginCellInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				before, after, err := core.SetLoginCell(ctx, c.coreActor(), hit.ID, admincore.LoginCellChange{Day: in.Case, Counted: in.Counted, Reason: in.Reason})
				if err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "player": hit.ID, "before": before, "after": after}, nil
			}),
		add(h, spec{Name: "player_unit", Title: "A player's unit", Scope: mcpkeys.ScopePlayersRead, Read: true, Idempotent: true,
			Desc: "A player's unit: level, EXP, type, stats, imps, skills, spheres, lock."},
			func(ctx context.Context, c *call, in unitRef) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				u, err := core.PlayerUnit(ctx, hit.ID, in.Unit)
				if err != nil {
					return nil, err
				}
				return map[string]any{"player": hit.ID, "unit": u}, nil
			}),
		add(h, spec{Name: "player_unit_edit", Title: "Modify a unit", Scope: mcpkeys.ScopePlayersWrite,
			Desc: "Modifies a player's unit (level, EXP, type, BB and SBB, imps, Omni, second slot, Elgif, SP, lock, artwork shown) with the admin's bounds. Returns the unit before and after."},
			func(ctx context.Context, c *call, in unitEditInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				c.target = hit.ID + " unit " + strconv.FormatInt(in.Unit, 10)
				before, after, err := core.EditUnit(ctx, c.coreActor(), hit.ID, in.Unit, admincore.UnitEdit{Level: in.Level, Exp: in.Exp,
					ResetGrowth: in.Growth, Type: in.Type, BbLvl: in.BBLevel, SbbLvl: in.SBBLevel, Imps: in.Imps, Omni: in.Omni,
					SphereExt: in.Sphere2, ElgifSkill: in.Elgif, FeSp: in.SP, FeMaxSp: in.MaxSP, Locked: in.Locked, AltArt: in.AltArt,
					Reason: in.Reason})
				if err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "player": hit.ID, "before": before, "after": after}, nil
			}),
		add(h, spec{Name: "player_alt_arts", Title: "Player's alternate artworks", Scope: mcpkeys.ScopePlayersRead, Read: true, Idempotent: true,
			Desc: "The alternate artworks a player has unlocked (one species each, as the Merit Shop sells them), with how many of their units of that species show it; and the species that have one."},
			func(ctx context.Context, c *call, in playerRef) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				arts, err := core.PlayerAltArts(ctx, hit.ID)
				if err != nil {
					return nil, err
				}
				return map[string]any{"player": hit.ID, "alt_arts": arts, "species_with_alt_art": admincore.AltArtSpecies()}, nil
			}),
		add(h, spec{Name: "player_alt_art_give", Title: "Unlock an alternate artwork", Scope: mcpkeys.ScopePlayersWrite,
			Desc: "Unlocks the alternate artwork of a species for a player, as a Merit Shop purchase does (no Merit points spent). Rejected: a species without one, one already unlocked. The player sees it after their next login, mission or summon."},
			func(ctx context.Context, c *call, in altArtInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				c.target = hit.ID + " alternate artwork " + strconv.FormatInt(in.Unit, 10)
				if err := core.GiveAltArt(ctx, c.coreActor(), hit.ID, in.Unit, in.Reason); err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "player": hit.ID, "unit_id": in.Unit}, nil
			}),
		add(h, spec{Name: "player_alt_art_remove", Title: "Remove an alternate artwork", Scope: mcpkeys.ScopePlayersWrite, Destructive: true,
			Desc: "Takes an alternate artwork away from a player: their units of that species show the ordinary artwork again. No refund of Merit points. Rejected: an artwork the player does not have."},
			func(ctx context.Context, c *call, in altArtInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				c.target = hit.ID + " alternate artwork " + strconv.FormatInt(in.Unit, 10)
				out, err := core.RemoveAltArt(ctx, c.coreActor(), hit.ID, in.Unit, in.Reason)
				if err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "player": hit.ID, "unit_id": in.Unit, "units_reset": out.Units}, nil
			}),
		add(h, spec{Name: "player_unit_delete", Title: "Delete a unit", Scope: mcpkeys.ScopePlayersWrite, Destructive: true,
			Desc: "Deletes a player's unit, like the admin (spheres returned to item storage; rejected: the last unit, a squad leader, a unit in use without remove_from_squads, a locked unit without retyped_id). " +
				"Two steps: without \"confirmation\", the targeted unit and a token; with the token and the same arguments, the deletion."},
			func(ctx context.Context, c *call, in unitDeleteInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				c.target = hit.ID + " unit " + strconv.FormatInt(in.Unit, 10)
				if in.Confirmation == "" {
					u, err := core.PlayerUnit(ctx, hit.ID, in.Unit)
					if err != nil {
						return nil, err
					}
					return c.preview(in, "deletion of unit "+strconv.FormatInt(in.Unit, 10)+" of player "+hit.ID, map[string]any{"unit": u}, hit.ID)
				}
				if err := confirmPlayer(c, in, in.Confirmation, hit.ID); err != nil {
					return nil, err
				}
				out, err := core.DeleteUnit(ctx, c.coreActor(), hit.ID, in.Unit, admincore.UnitDelete{FromSquads: in.Squads,
					Confirm: in.ConfirmLock, EndSession: in.EndSession, Reason: in.Reason})
				if err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "player": hit.ID, "report": out}, nil
			}),
		add(h, spec{Name: "player_challenges", Title: "Player's challenges", Scope: mcpkeys.ScopePlayersRead, Read: true, Idempotent: true,
			Desc: "A player's challenges: raid (class, dawn), Frontier Gate (gates, open run), Frontier Hunter, Colosseum and Arena, daily tasks."},
			func(ctx context.Context, c *call, in playerRef) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				res := map[string]any{"player": hit.ID}
				raid, err := core.PlayerRaid(ctx, hit.ID)
				section(res, "raid", raid, err)
				gate, err := core.PlayerFrontierGate(ctx, hit.ID)
				section(res, "frontier_gate", gate, err)
				hunter, err := core.PlayerHunter(ctx, hit.ID)
				section(res, "frontier_hunter", hunter, err)
				colo, arena, err := core.PlayerPvp(ctx, hit.ID)
				section(res, "pvp", map[string]any{"colosseum": colo, "arena": arena}, err)
				daily, err := core.PlayerDaily(ctx, hit.ID)
				section(res, "day", daily, err)
				return res, nil
			}),
		add(h, spec{Name: "player_raid", Title: "Raid class and dawn", Scope: mcpkeys.ScopePlayersWrite,
			Desc: "Corrects a player's raid class or dawn orbs, like the admin; rejected during an open raid run in which the player is engaged."},
			func(ctx context.Context, c *call, in raidInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				before, after, err := core.SetPlayerRaid(ctx, c.coreActor(), hit.ID, admincore.RaidChange{Class: in.Class, Aube: in.Aube, Reason: in.Reason})
				if err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "player": hit.ID, "before": before, "after": after}, nil
			}),
		add(h, spec{Name: "player_frontier_gate_reset", Title: "Reset the Frontier Gate", Scope: mcpkeys.ScopePlayersWrite, Destructive: true,
			Desc: "Resets a player's Frontier Gate: the open run, one gate (score, rewards paid, run) or everything, like the admin. " +
				"Two steps: without \"confirmation\", the current state and a token; with the token and the same arguments, the reset."},
			func(ctx context.Context, c *call, in gateResetInput) (any, error) {
				hit, err := h.player(ctx, c, in.Player)
				if err != nil {
					return nil, err
				}
				if in.Confirmation == "" {
					gate, err := core.PlayerFrontierGate(ctx, hit.ID)
					if err != nil {
						return nil, err
					}
					return c.preview(in, "Frontier Gate reset of player "+hit.ID+" ("+in.Scope+")", map[string]any{"frontier_gate": gate}, hit.ID)
				}
				if err := confirmPlayer(c, in, in.Confirmation, hit.ID); err != nil {
					return nil, err
				}
				rep, err := core.ResetFrontierGate(ctx, c.coreActor(), hit.ID, admincore.FrontierReset{Scope: frontierResetScope(in.Scope), Gate: in.Gate, Reason: in.Reason})
				if err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "player": hit.ID, "report": rep}, nil
			}),
		add(h, spec{Name: "raid_room_close", Title: "Close a raid room", Scope: mcpkeys.ScopePlayersWrite, Destructive: true,
			Desc: "Closes an abandoned raid room, like the admin (rejected during an open run). " +
				"Two steps: without \"confirmation\", the room and a token; with the token and the same arguments, the closing."},
			func(ctx context.Context, c *call, in roomCloseInput) (any, error) {
				c.target = "room " + strconv.FormatInt(in.Room, 10)
				if in.Confirmation == "" {
					room, err := core.RaidRoom(ctx, in.Room)
					if err != nil {
						return nil, err
					}
					return c.preview(in, "closing of raid room "+strconv.FormatInt(in.Room, 10), map[string]any{"room": room}, "")
				}
				if _, err := c.confirm(in, in.Confirmation); err != nil {
					return nil, err
				}
				before, err := core.CloseRaidRoom(ctx, c.coreActor(), in.Room, in.Reason)
				if err != nil {
					return nil, err
				}
				return map[string]any{"status": "done", "room_before": before}, nil
			}),
	}
}
