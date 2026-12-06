"""Decrypts a client MST table (file Ver<version>_<clé_fichier>[_<n>].dat) to JSON.

Format: Base64 of an AES-128-ECB (PKCS#7) over a JSON array of rows with obfuscated keys;
the AES key is the table's own 8-character key, padded with zeros to 16 bytes.
A table split into several parts (_1, _2…) is concatenated in order.

Usage (in the tools container):
  python3 -I scripts/mst_decode.py --key 6de7rGsP --wrap F_RAID_BOSS_PARTS_MST \
      --out data/game/mst-json/raid_boss_parts_mst.json data/game/assets/mst/Ver78_w8Phatd4.dat
"""
import argparse
import base64
import json
import sys
from pathlib import Path

from Crypto.Cipher import AES
from Crypto.Util.Padding import unpad


def decode(path: Path, key: str) -> list:
    raw = base64.b64decode(path.read_bytes())
    plain = unpad(AES.new(key.encode()[:16].ljust(16, b'\0'), AES.MODE_ECB).decrypt(raw), 16)
    rows = json.loads(plain)
    if not isinstance(rows, list):
        raise SystemExit(f'{path}: a JSON array was expected')
    return rows


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument('--key', required=True, help='AES key of the table (8 characters)')
    ap.add_argument('--wrap', help='enclosing key of the produced JSON, e.g. F_RAID_BOSS_PARTS_MST')
    ap.add_argument('--rows', type=int, help='expected number of rows (check)')
    ap.add_argument('--out', type=Path, required=True)
    ap.add_argument('parts', type=Path, nargs='+', help='.dat file(s) in part order')
    args = ap.parse_args()

    rows = [row for part in args.parts for row in decode(part, args.key)]
    if args.rows is not None and len(rows) != args.rows:
        raise SystemExit(f'{len(rows)} rows decoded, {args.rows} expected')
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps({args.wrap: rows} if args.wrap else rows, ensure_ascii=False, indent=1))
    print(f'{args.out}: {len(rows)} rows')
    return 0


if __name__ == '__main__':
    sys.exit(main())
