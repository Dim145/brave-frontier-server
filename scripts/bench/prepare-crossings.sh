#!/usr/bin/env bash
# Crossings: the paths between batches that no batch scenario could play, because a stub cut
# them at the time:
#   - GuildTrade (batch L8) -> loading the guild and its roster (batch L5): outside a guild, then
#     in a founded guild (purchase, members and stock), then not enough tokens;
#   - SlotAction (batch L4) -> Journal progress (batch L2): "Brave Slots" progress of the
#     Journal, read again by SummonerJournalInfo.
# 1. a new account on the oracle (new-account.json, oracle against oracle, side A);
# 2. 2 M zel and 500 guild tokens by SQL in the oracle database;
# 3. oracle database copied into the Go server;
# 4. the scenario (written here, identity in clear) on both sides, -rules l5.rules.json.
#   prepare-crossings.sh [--no-run]
set -euo pipefail
source "$(dirname "$0")/lib.sh"
OUT="${BENCH_PASS:?}/crossings"
mkdir -p "$OUT"
bench_prep "$OUT/setup" "$SC/new-account.json"
read -r USER GUMI TOKEN <<<"$(ident "$OUT/setup" a)"
echo "account: $USER"
docker exec -i "$BENCH_ORACLE" python3 - "$USER" <<'PY'
import sqlite3, sys
c = sqlite3.connect('/src/deploy/gme.sqlite', timeout=30)
c.execute("UPDATE user_info SET zel = 2000000, guild_tokens = 500 WHERE id = ?", (sys.argv[1],))
c.commit()
c.close()
PY
oracle_to_go
python3 - "$OUT/crossings.run.json" "$USER" "$GUMI" "$TOKEN" "IG$(date +%H%M%S)" <<'PY'
import json, sys
path, user, gumi, token, guild = sys.argv[1:6]
LOGIN = [{"h7eY3sAK": user, "iN7buP2h": gumi, "iN7buP1i": token, "nrg19RGe": "0",
          "iN7buP0j": "bfdiff_android17", "DFY3k6qp": "2", "j2lk52Be": "2"}]
SIG = [{"Kn51uR4Y": "5EdKHavF"}]
def game(request, groups=None, note=""):
    body = {"IKqx1Cn9": LOGIN, "6FrKacq7": SIG}
    body.update(groups or {})
    return {"request": request, "body": body, "note": note}
trade = lambda n: {"ah82D1iq": [{"Yxo3bEic": "13903", "H6k1LIxC": str(n)}]}
steps = [
    {"kind": "login", "note": "throwaway account: the identity of the requests is the prepared account's"},
    game("GetUserInfo", note="GetUserInfo: modules L2/L6/L7 called directly; Brave Slots medals seeded"),
    game("GuildTrade", trade(1), "outside a guild (loading the guild): back to the home screen"),
    game("GuildCreate", {"IkdSufj5": [{"sD73jd20": "0", "s35idar9": guild, "qp37xTDh": "", "dDKCN293": "1"}]},
         "founding the guild (2 M zel)"),
    game("GuildTrade", trade(1), "in the guild: purchase (50 tokens), stock and members (guild roster)"),
    game("GuildTrade", trade(20), "20 x 50 tokens: not enough guild tokens"),
    game("SummonerJournalInfo", note="Journal before the Slots"),
    game("SlotAction", {"kLz5ujP2": [{"zS45RFGb": "1", "d04gRmkE": "2"}]}, "two draws"),
    game("SummonerJournalInfo", note="Brave Slots progress (Journal, batch L2): +2"),
]
normalize = [
    {"path": "s8r5M6wI", "mode": "ignore", "requests": ["SlotAction"], "why": "Brave Slots prizes, drawn at random"},
    {"path": "6C0kzwM5.wgV86x1q", "mode": "ignore", "requests": ["SlotAction"], "why": "medal balance: depends on the draw"},
    {"path": "fEi17cnx.Najhr8m6", "mode": "ignore", "requests": ["SlotAction"], "why": "zel: possible prize of the Slots"},
    {"path": "fEi17cnx.03UGMHxF", "mode": "ignore", "requests": ["SlotAction"], "why": "gems: possible prize of the Slots"},
    {"path": "qC2tJs4E", "mode": "drop", "requests": ["SlotAction"], "why": "present if the Slots give a unit"},
    {"path": "GV81ctzR", "mode": "drop", "requests": ["SlotAction"], "why": "present if the Slots give a unit"},
    {"path": "9wjrh74P", "mode": "drop", "requests": ["SlotAction"], "why": "present if the Slots give an item"},
    {"path": "VSRPkdId", "mode": "drop", "requests": ["SlotAction"], "why": "present if the Slots give an item"},
    {"path": "bd5Rj6pN", "mode": "drop", "requests": ["SlotAction"], "why": "present if the Slots give an item"},
    {"path": "fEi17cnx.Px1X7fcd", "mode": "ignore", "requests": ["SlotAction"], "why": "unit places: a unit won at the Slots adds one"},
    {"path": "fEi17cnx.Px1X7fcd", "mode": "ignore", "after": ["SlotAction"], "why": "unit places: depend on the Slots"},
]
json.dump({"name": "crossings: paths between batches (GuildTrade -> guilds, Slots -> Journal)",
           "description": "Written by the bench, prepare-crossings.sh.",
           "normalize": normalize, "steps": steps}, open(path, "w"), ensure_ascii=False, indent=1)
PY
fill "$OUT/crossings.run.json" "$OUT/crossings.run.json"
[ "${1:-}" = "--no-run" ] && exit 0
bench_run crossings "$OUT" "$OUT/crossings.run.json" -rules "$SC/l5.rules.json"
