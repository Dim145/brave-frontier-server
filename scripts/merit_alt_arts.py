"""Builds the Merit Shop overlay file with the 34 alternate artworks it never sold (batch AA3).

The game has 60 units with an alternate artwork (the five alternate frames of their
unit_mst row and the unit_ills_*_<id>_2.png files). The original shop sold 25 of them
(offers 99700001..99700025); achievement 99900011 pays one more (deviation E58). This
script adds an offer for each of the other 34 (ids 99700026..99700059), with the fields
of the original offers: limit 1, open from 2020 to 2037, reward "15:<unit>:1:0:0".

Price, the original shop's rule (a private study § 7): 5,000 Merit
points for a 7-star form and for an Omni rated below 55 by the power file; 10,000 for an
Omni rated 55 or more. The original 25 follow it: every one at 5,000 is a 7-star form or
an Omni below 55, every one at 10,000 an Omni at 55 or more.

The overlay replaces the whole override of the table: the file also carries the rows of
the file given with --keep (the three dungeon key offers of E51, built by
scripts/expired_rows_layer.py merit-keys), unchanged.

The client draws the Merit Shop from its own F_ACHIEVEMENT_TRADE_MST and shows only the
offers whose id is in it: at startup the server publishes that table with the offers of this
file the client lacks (extension X37, docs/intended-deviations.md). Each new version of the
table (about 11.5 MB) is downloaded by every phone: change the file rarely.

Usage (in the tools container):
  python3 -I scripts/merit_alt_arts.py \
      --units data/game/mst-json/unit_mst.json \
      --trades data/game/mst-json/achievement_trade_mst.json \
      --keep data/game/couches/merit-keys-YYYY-MM-DD/achievement_trade_mst.json \
      --out data/game/couches/merit-alt-arts-YYYY-MM-DD/achievement_trade_mst.json
"""
import argparse
import json
import sys
from pathlib import Path

OPEN_FROM = '2020-01-01 00:00:00'
OPEN_UNTIL = '2037-12-31 23:59:59'
TABLE, KEY = 'achievement_trade_mst.json', 'Mdgsh04u'
ALT_FRAMES = ('jyj6bl9P', 'QHhOLCuk', 'S0BjxW1F', 'psOjpTAv', '9y1vaEJk')  # unit_mst Ext*ImgPos
UNIT_ID, RARITY = 'pn16CNah', '7ofj5xa1'

# (offer id, unit id, name in the shop, price). 7-star forms, then the Omni units by id.
OFFERS = [
    (99700026, 10256, 'Michele', 5000),
    (99700027, 30566, 'Quaid', 5000),
    (99700028, 50166, 'Sefia', 5000),
    (99700029, 60116, 'Alice', 5000),
    (99700030, 60666, 'Feeva', 5000),
    (99700031, 10017, 'Vargas', 5000),
    (99700032, 10257, 'Michele (Omni)', 5000),
    (99700033, 20017, 'Selena', 5000),
    (99700034, 20157, 'Elimo', 5000),
    (99700035, 30017, 'Lance', 5000),
    (99700036, 40017, 'Eze', 5000),
    (99700037, 40117, 'Behemoth', 5000),
    (99700038, 50017, 'Atro', 5000),
    (99700039, 60017, 'Magress', 5000),
    (99700040, 60257, 'DUEL-FGXVM', 5000),
    (99700041, 810278, 'Zeis', 5000),
    (99700042, 850278, 'Ceulfan', 5000),
    (99700043, 810758, 'Inoko', 10000),
    (99700044, 810828, 'Rhyne', 10000),
    (99700045, 820288, 'Ravea', 10000),
    (99700046, 820758, 'Charlie', 10000),
    (99700047, 820828, 'Kahiki', 10000),
    (99700048, 830288, 'Dessit', 10000),
    (99700049, 830528, 'Elaina', 10000),
    (99700050, 830558, 'Honoka & Hisa', 10000),
    (99700051, 830758, 'Ulagan', 10000),
    (99700052, 840278, 'Durumn', 10000),
    (99700053, 840758, 'Kassia', 10000),
    (99700054, 840828, 'Ukie', 10000),
    (99700055, 850828, 'Kelsa', 10000),
    (99700056, 860258, 'Zenia (Omni)', 10000),
    (99700057, 860288, 'Savei', 10000),
    (99700058, 860758, 'Noxa', 10000),
    (99700059, 860828, 'Kirke', 10000),
]


def table_rows(path: Path) -> list:
    """The rows of a server table (one key holding the list) or of an overlay file."""
    doc = json.loads(path.read_text())
    if isinstance(doc, dict) and 'rows' in doc:
        return doc['rows']
    if isinstance(doc, dict) and len(doc) == 1:
        return next(iter(doc.values()))
    raise SystemExit(f'{path}: neither a table nor an overlay file')


def offer(oid: int, unit: int, name: str, price: int) -> dict:
    return {KEY: str(oid), 'hQ1SJZU9': f'Alternate Art: {name}', 'qp37xTDh': '', '3EWLm0sA': str(price),
            'np4K1xtq': '', 'HSRhkf70': '', 'sqL73JYw': '0', 'a0d2suLZ': '999',
            'qBAb07rh': f'15:{unit}:1:0:0', '9Hau45Jj': '1', 'S8rdp9zk': '1',
            'qA7M9EjP': OPEN_FROM, 'SzV0Nps7': OPEN_UNTIL}


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument('--units', type=Path, required=True, help="the server's unit_mst.json")
    ap.add_argument('--trades', type=Path, required=True, help="the server's achievement_trade_mst.json")
    ap.add_argument('--keep', type=Path, help='an overlay file of the table whose rows are kept (E51)')
    ap.add_argument('--out', type=Path, required=True)
    args = ap.parse_args()

    units = {}
    for row in table_rows(args.units):
        units.setdefault(int(row[UNIT_ID]), row)
    sold = {}
    taken = set()
    for row in table_rows(args.trades):
        taken.add(int(row[KEY]))
        reward = str(row.get('qBAb07rh', '')).split(':')
        if reward[0] == '15' and len(reward) > 1:
            sold[int(reward[1])] = int(row[KEY])

    problems = []
    for oid, unit, _name, price in OFFERS:
        row = units.get(unit)
        if row is None:
            problems.append(f'{unit}: missing from unit_mst')
            continue
        if not any(str(row.get(k, '')).strip() for k in ALT_FRAMES):
            problems.append(f'{unit}: no alternate frames in unit_mst')
        if unit in sold:
            problems.append(f'{unit}: already sold by offer {sold[unit]}')
        if oid in taken:
            problems.append(f'offer {oid}: id already in the table')
        rarity = int(row.get(RARITY, 0))
        if rarity == 7 and price != 5000:
            problems.append(f'{unit}: 7-star form priced {price}')
    if len({o[0] for o in OFFERS}) != len(OFFERS) or len({o[1] for o in OFFERS}) != len(OFFERS):
        problems.append('duplicate offer or unit id in OFFERS')
    if problems:
        raise SystemExit('\n'.join(problems))

    rows = []
    if args.keep:
        kept = table_rows(args.keep)
        clash = {int(r[KEY]) for r in kept} & {o[0] for o in OFFERS}
        if clash:
            raise SystemExit(f'{args.keep}: offer id(s) {sorted(clash)} collide')
        rows.extend(kept)
    rows.extend(offer(*o) for o in OFFERS)
    rows.sort(key=lambda r: int(r[KEY]))
    doc = {'format': 1, 'table': TABLE, 'key': [KEY], 'rows': rows}
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(doc, ensure_ascii=False, indent=1) + '\n')
    print(f'{args.out}: {len(rows)} rows for {TABLE} ({len(OFFERS)} alternate artworks)')
    return 0


if __name__ == '__main__':
    sys.exit(main())
