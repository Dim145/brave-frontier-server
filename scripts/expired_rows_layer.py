"""Builds an overlay file from rows the client's tables still hold but that have expired.

Two lots, each a table override for the admin (Overlay > Import, docs/web/overlay.md):

  daily-challenges  the canonical week of daily challenges (achievement_subject_mst,
                    ids 89008881..89008915, category 2), end date pushed to 2037. The
                    server's table has no category 2 row, so the "Challenges" tab is
                    empty without it (docs/web/challenges.md).
  merit-keys        the three dungeon key offers of the Merit Shop (achievement_trade_mst,
                    reward type 9): the latest row of each key (2022), open 2020 to 2037.
                    Needs intended deviation E51 (docs/intended-deviations.md).

Usage (in the tools container):
  python3 -I scripts/expired_rows_layer.py daily-challenges \
      --out data/game/couches/daily-challenges-YYYY-MM-DD/achievement_subject_mst.json
  python3 -I scripts/expired_rows_layer.py merit-keys \
      --out data/game/couches/merit-keys-YYYY-MM-DD/achievement_trade_mst.json
"""
import argparse
import json
import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))  # -I removes the script's directory
from mst_decode import decode  # noqa: E402

OPEN_FROM = '2020-01-01 00:00:00'
OPEN_UNTIL = '2037-12-31 23:59:59'

# Client table, AES key (scripts/mst_decode.py), server table and its row key.
LOTS = {
    'daily-challenges': ('Ver503_G7CqU3EQ', '5T6cZ7LD', 'achievement_subject_mst.json', 'M7SXoc31'),
    'merit-keys': ('Ver432_qJBsPw38', 'zGcIk58e', 'achievement_trade_mst.json', 'Mdgsh04u'),
}

FIRST_CHALLENGE, CHALLENGE_COUNT = 89008881, 35


def client_rows(mst_dir: Path, stem: str, key: str) -> list:
    single = mst_dir / f'{stem}.dat'
    parts = [single] if single.exists() else sorted(
        mst_dir.glob(f'{stem}_*.dat'), key=lambda p: int(p.stem.rsplit('_', 1)[1]))
    if not parts:
        raise SystemExit(f'{mst_dir}: no {stem}*.dat')
    return [row for part in parts for row in decode(part, key)]


def daily_challenges(rows: list) -> list:
    wanted = range(FIRST_CHALLENGE, FIRST_CHALLENGE + CHALLENGE_COUNT)
    found = {}
    for row in rows:
        try:
            subject = int(row.get('M7SXoc31', ''))
        except ValueError:
            continue
        if subject in wanted and row.get('KT71m8Ae') == '2':
            found[subject] = dict(row, SzV0Nps7=OPEN_UNTIL)
    missing = [s for s in wanted if s not in found]
    if missing:
        raise SystemExit(f'challenge rows missing from the client table: {missing}')
    return [found[s] for s in wanted]


def merit_keys(rows: list) -> list:
    latest = {}  # dungeon key id -> its latest offer (the reward's format changed in 2019)
    for row in rows:
        reward = str(row.get('qBAb07rh', '')).split(':')
        if len(reward) < 3 or reward[0] != '9':
            continue
        key = reward[1]
        if key not in latest or row['qA7M9EjP'] > latest[key]['qA7M9EjP']:
            latest[key] = row
    if len(latest) != 3:
        raise SystemExit(f'{len(latest)} dungeon key offers found, 3 expected')
    out = [dict(row, qA7M9EjP=OPEN_FROM, SzV0Nps7=OPEN_UNTIL) for row in latest.values()]
    return sorted(out, key=lambda r: int(r['Mdgsh04u']))


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument('lot', choices=sorted(LOTS))
    ap.add_argument('--mst-dir', type=Path, default=Path('data/game/assets/mst'),
                    help='client tables (.dat) of the dump')
    ap.add_argument('--out', type=Path, required=True)
    args = ap.parse_args()

    stem, key, table, column = LOTS[args.lot]
    rows = client_rows(args.mst_dir, stem, key)
    picked = daily_challenges(rows) if args.lot == 'daily-challenges' else merit_keys(rows)
    doc = {'format': 1, 'table': table, 'key': [column], 'rows': picked}
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(doc, ensure_ascii=False, indent=1) + '\n')
    print(f'{args.out}: {len(picked)} rows for {table}')
    return 0


if __name__ == '__main__':
    sys.exit(main())
