"""How to obtain the units added by a units batch (X9, X10): a summon gate and Bazaar offers.

Reads the batch of units in service (server/client_units.json: "units" published to the client, "archive"
added records) and writes two batches importable by the admin (Overlay › Import), with no new
server-side code: everything goes through files the overlay can already override.

  batch-1-gate.json   bf-web-export envelope: server/mst/gacha_mst.json (the gate's row: name,
                      price), server/mst/gacha_category_mst.json (its tile on the rail),
                      server/archive/gacha.json (its weighted pool, its visuals, its texts);
  batch-2-bazaar.json bf-web-export envelope: server/archive/event_exchange.json (the EU offers of the
                      permanent Bazaar, paid in Rift Token).

The pool: every added unit can be obtained from the gate, directly or by evolving a unit
that comes out of it. It holds the lowest form of each evolution line and every form evolution does not reach
(evolution left out of the client by the units batch, or starting from a unit outside the batch).
The rates: one share per rarity (GRID), split equally between the units of that rarity.

Usage (tools container, from the repository root; output directory created on the host first,
script through standard input: a Docker Desktop mount can be stale):
  mkdir -p data/game/layers/obtain-YYYY-MM-DD
  docker run --rm -i -v "$PWD/data:/repo/data" -w /repo bf-tools:phase0 python3 -I - \\
      --units data/game/layers/units-YYYY-MM-DD/batch-2-units.json \\
      --out data/game/layers/obtain-YYYY-MM-DD < scripts/obtain.py
It also writes MANIFEST.json (English keys). Before 2026-12-06 the batches were named
lot-1-portail.json and lot-2-bazar.json, the manifest MANIFESTE.json with French keys.
"""
import argparse
import collections
import hashlib
import json
import sys
from pathlib import Path

# The gate. Free id in gacha_mst (outside 20161 to 20213, ids of Race Pick and Unit Pick), free tile
# (outside 21 to 23, 101 to 199, 9101 to 9104, 9111, 9112, which the server fills itself).
GATE = 30000
TILE = 30
# After tile 3 (the tutorial's Rare gate, at a fixed place on the screen) and the week's featured
# tiles, before the veterans (90).
TILE_ORDER = 50
TEMPLATE = '11960'  # "Rare Summon: All Star", the permanent rare gate of the rail (tile 1)
NAME = 'Rare Summon: New Heroes'
GEMS = 5
IMG_TILE = 'top_banner_new_heroes_2026.png'      # 600 × 440, like the other featured tiles
IMG_BACKGROUND = 'gacha_rare_bg_img_new_heroes_2026c.png'  # 640 × 632, like the backgrounds of the rare gates

# Share of each rarity in a pull, in percent (sum 100). Template: the rare gate in service
# (11960: 3★ 56.8%, 4★ 36.3%, 5★ 6.9%): the low rarities make up most of it, the highest
# stays rare. The pool has only 3 units 3★: their share is brought down to 10% (3.3% each), otherwise
# each would come out one time in five. To be adjusted in the admin (Gates › the gate).
GRID = {3: 10.0, 4: 45.0, 5: 30.0, 6: 9.0, 7: 5.0, 8: 1.0}
UNIT_WEIGHT = 10_000_000  # target total weight; each weight stays ≤ 1,000,000

# The Bazaar: the permanent Bazaar (event_exchange.json), token 8 "Rift Token", which the Frontier
# Rift pays and which already sells two 7★ units at 5,000 (limit 1). Price per rarity on that model.
TOKEN = 8
PRICE = {3: 300, 4: 600, 5: 1200, 6: 2500, 7: 5000, 8: 8000}
LIMIT = 1

RARITY_NAMES = {3: '3★', 4: '4★', 5: '5★', 6: '6★', 7: '7★', 8: 'Omni'}


def load(p):
    with open(p, encoding='utf-8') as f:
        return json.load(f)


def pct(x, digits):
    """_pct of scripts/gate_info.py (catalog.pyPct): two decimals below 1%."""
    if x < 1:
        digits = 2
    return f'{x:.{digits}f}%'


def rates_text(pool, rarity):
    """catalog.RatesText: the rates text of detail_msg, recomputed from the weights."""
    groups = collections.OrderedDict()
    total = 0
    for p in pool:
        r = rarity[p['unit_id']]
        groups.setdefault(r, []).append(p['weight'])
        total += p['weight']
    order = sorted(groups, reverse=True)
    lines = []
    for r in order:
        parts = [100.0 * w / total for w in groups[r]]
        sum_ = sum(parts)
        txt = f'<color=255:0:0>{r}★</color> {pct(sum_, 1)}'
        if len(order) > 3:
            txt += f' ({len(parts)})'
        elif len(parts) == 1:
            txt += f': 1 unit, {pct(parts[0], 2)}'
        else:
            lo, hi = min(parts), max(parts)
            each = pct(parts[0], 2) if lo == hi else f'{pct(lo, 2)}-{pct(hi, 2)}'
            txt += f': {len(parts)} units, {each} each'
        lines.append(txt)
    by = 2 if len(lines) > 3 else 1
    blocks = ['  '.join(lines[i:i + by]) for i in range(0, len(lines), by)]
    return '<center>[<color=255:255:0>Rates</color>]<br>' + '<br>'.join(blocks) + '<center>'


def envelope(files):
    return {'format': 'bf-web-export', 'version': 1, 'exported_at': '2026-11-13T12:00:00Z',
            'server_commit': 'obtain.py', 'domain': 'tout', 'files': files, 'records': {}}


def written(path, obj):
    text = json.dumps(obj, ensure_ascii=False, indent=1) + '\n'
    path.write_text(text, encoding='utf-8')
    return hashlib.sha256(text.encode('utf-8')).hexdigest()


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument('--units', type=Path, required=True, help='the batch of units in service (server/client_units.json)')
    ap.add_argument('--manifest', type=Path, help='its MANIFEST.json (evolutions left out); default: next to the batch (MANIFESTE.json for a batch built before 2026-12-06)')
    ap.add_argument('--mst', type=Path, default=Path('data/game/mst-json'))
    ap.add_argument('--archive', type=Path, default=Path('data/sources/bf-private-server-data/archive'))
    ap.add_argument('--out', type=Path, required=True)
    a = ap.parse_args()

    batch = load(a.units)
    man = load(a.manifest or next((p for p in (a.units.parent / 'MANIFEST.json', a.units.parent / 'MANIFESTE.json')
                                   if p.is_file()), a.units.parent / 'MANIFEST.json'))
    base = {u['id']: u for u in load(a.archive / 'unit.json')}
    sheets = {u['id']: u for u in batch['archive']}
    added = set(sheets) | {int(u) for u in batch['units']}
    sheet = {u: (sheets.get(u) or base.get(u)) for u in added}
    missing = sorted(u for u, f in sheet.items() if f is None)
    if missing:
        sys.exit(f'units of the batch without a record (neither in the batch nor in the archive): {missing}')
    rarity = {u: f['rarity'] for u, f in sheet.items()}
    name = {u: f['name'] for u, f in sheet.items()}

    # Evolutions the client can do: those of the server (image and batch), minus those the units
    # batch left out of the client.
    # The units batch's evolutions left out: English keys, or French ones before 2026-12-06.
    left = {(e['from'], e['to']) for e in man.get('evolutions_left', [])} | \
        {(e['de'], e['vers']) for e in man.get('evolutions_laissees', [])}
    evo = load(a.mst / 'unit_evo_mst.json')['yY3Mvp51'] + batch['rows'].get('unit_evo_mst.json', [])
    evolutions = set()
    for r in evo:
        b, t = int(r['pn16CNah']), int(r['74VFwuTd'])
        if (b, t) not in left:
            evolutions.add((b, t))
    reached_at = {}
    for b, t in sorted(evolutions):
        if b in added and t in added:
            reached_at.setdefault(t, b)
    unit_pool = sorted(u for u in added if u not in reached_at)
    off_grid = sorted({rarity[u] for u in unit_pool} - set(GRID))
    if off_grid:
        sys.exit(f'rarities of the pool without a share in GRID: {off_grid}')
    if abs(sum(GRID[r] for r in {rarity[u] for u in unit_pool}) - 100.0) > 1e-9:
        sys.exit('the shares of the rarities present do not add up to 100%')
    # Every added unit must lead back, through evolutions, to a unit of the pool.
    def root(u):
        seen = set()
        while u in reached_at and u not in seen:
            seen.add(u)
            u = reached_at[u]
        return u
    for u in added:
        if root(u) not in unit_pool:
            sys.exit(f'unit {u}: no unit of the pool leads to it')

    by_rarity = collections.Counter(rarity[u] for u in unit_pool)
    pool = []
    for u in unit_pool:
        r = rarity[u]
        weight = round(UNIT_WEIGHT * GRID[r] / 100.0 / by_rarity[r])
        if not 1 <= weight <= 1_000_000:
            sys.exit(f'weight out of bounds for {u}: {weight}')
        pool.append({'unit_id': u, 'weight': weight, 'name': name[u]})
    total = sum(p['weight'] for p in pool)

    # gacha_mst row: that of the permanent rare gate, rewritten.
    lines = load(a.mst / 'gacha_mst.json')['5Y4GJeo3']
    ids = {r['7Ffmi96v'] for r in lines}
    if str(GATE) in ids:
        sys.exit(f'gate {GATE} already exists in gacha_mst')
    template = next(r for r in lines if r['7Ffmi96v'] == TEMPLATE)
    legend = (f'<center>[<color=255:255:0>{NAME}</color>]<br>Every unit new to this world, from '
               f'<color=255:0:0>3★</color> to <color=255:0:0>Omni</color>: <color=0:255:0>{len(unit_pool)} units</color>, '
               f'their evolutions included! <color=255:255:0>5 gems</color> per Summon.<center>')
    detail = rates_text(pool, rarity)
    line = dict(template)
    line.update({'7Ffmi96v': str(GATE), '4N27mkt1': NAME, 'qA7M9EjP': '2026-11-13 08:00:00',
                  'SzV0Nps7': '2030-12-31 23:59:59', 'J3stQ7jd': '0', '03UGMHxF': str(GEMS),
                  '4tswNoV9': '0', '1Dg0vUX3': IMG_BACKGROUND, 'W9ABuJj2': 'gacha_rare_summons_btn1.png',
                  'uKYf13AH': 'gacha_rare_door.png', '3sdHQb69': legend,
                  'W2c9g0Je': '<center>Every new unit of this world, <color=255:0:0>3★</color> to '
                              '<color=255:0:0>Omni</color>!<br>Enjoy <color=255:255:0>SUMMON</color> for '
                              '<color=255:255:0>5 gems</color>!<center>'})
    tiles = load(a.mst / 'gacha_category_mst.json')['IBs49NiH']
    if any(t['vx9uyQVQ'] == str(TILE) for t in tiles):
        sys.exit(f'tile {TILE} already exists')
    tile = dict(tiles[0])
    tile.update({'vx9uyQVQ': str(TILE), 'In7lGGLn': IMG_TILE, '2r4EoNt4': TILE_ORDER,
                  '3rCmq58M': str(GATE), 'qA7M9EjP': 0, 'SzV0Nps7': 2147483647})
    record = {'id': GATE, 'priority': 1, 'background': IMG_BACKGROUND, 'caption_msg': legend,
                      'detail_msg': detail, 'pool': pool}
    gate = envelope({
        'server/mst/gacha_mst.json': {'format': 1, 'table': 'gacha_mst.json', 'rows': [line]},
        'server/mst/gacha_category_mst.json': {'format': 1, 'table': 'gacha_category_mst.json', 'rows': [tile]},
        'server/archive/gacha.json': {'format': 1, 'file': 'gacha.json', 'records': [record]},
    })

    # The Bazaar: the EU units (7xxxxx series) of the pool.
    existing = {o['id'] for o in load(a.archive / 'event_exchange.json')}
    offers = []
    for u in unit_pool:
        if not 700000 <= u < 800000:
            continue
        oid = f'{TOKEN}-6-{u}'
        if oid in existing:
            sys.exit(f'offer {oid} already in the permanent Bazaar')
        offers.append({'id': oid, 'token_id': TOKEN, 'name': name[u], 'price': PRICE[rarity[u]],
                       'limit': LIMIT, 'reward_type': 6, 'target_id': u, 'quantity': 1})
    bazaar = envelope({'server/archive/event_exchange.json': {'format': 1, 'file': 'event_exchange.json',
                                                              'records': offers}})
    # Rollback: the same paths, empty (Overlay: delete the files, or import
    # these if other records were added to them since: see REPORT.md).
    a.out.mkdir(parents=True, exist_ok=True)
    sha_p = written(a.out / 'batch-1-gate.json', gate)
    sha_b = written(a.out / 'batch-2-bazaar.json', bazaar)

    unit_line = lambda u: {'id': u, 'name': name[u], 'rarity': rarity[u],
                           'eu': 700000 <= u < 800000, 'weight': next((p['weight'] for p in pool if p['unit_id'] == u), 0)}
    manifest = {
        'batch': a.out.name, 'script': 'scripts/obtain.py',
        'source': {'units': str(a.units), 'sha256': hashlib.sha256(a.units.read_bytes()).hexdigest()},
        'gate': {'id': GATE, 'tile': TILE, 'tile_order': TILE_ORDER, 'name': NAME, 'gems': GEMS,
                 'images': [IMG_TILE, IMG_BACKGROUND], 'grid': {str(k): v for k, v in GRID.items()},
                 'total_weight': total, 'pool': [unit_line(u) for u in unit_pool]},
        'by_evolution': [{'id': u, 'name': name[u], 'rarity': rarity[u], 'from': reached_at[u], 'root': root(u)}
                         for u in sorted(reached_at)],
        'bazaar': {'token': TOKEN, 'limit': LIMIT, 'price': {str(k): v for k, v in PRICE.items()},
                   'offers': offers},
        'files': {'batch-1-gate.json': sha_p, 'batch-2-bazaar.json': sha_b},
    }
    written(a.out / 'MANIFEST.json', manifest)

    print(f'added units: {len(added)}; pool: {len(unit_pool)}; reached by evolution: {len(reached_at)}')
    print('pool by rarity: ' + ', '.join(f'{RARITY_NAMES[r]} {n}' for r, n in sorted(by_rarity.items())))
    for r in sorted(by_rarity):
        part = 100.0 * sum(p['weight'] for p in pool if rarity[p['unit_id']] == r) / total
        print(f'  {RARITY_NAMES[r]}: {part:.3f}% ({by_rarity[r]} units, {part / by_rarity[r]:.3f}% each)')
    print(f'Bazaar offers: {len(offers)}; by rarity: ' +
          ', '.join(f'{RARITY_NAMES[r]} {n}' for r, n in sorted(collections.Counter(rarity[o["target_id"]] for o in offers).items())))
    print(f'batch-1-gate.json {sha_p}\nbatch-2-bazaar.json {sha_b}')


if __name__ == '__main__':
    main()
