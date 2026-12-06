"""Unit archive records: from unit_mst to the archive/unit.json format, and the batch of units from the layers.

The server only gives a unit that has its record in the unit archive (archive/unit.json, 2,260
records). The tables (unit_mst) carry 362 more, most of which have their files (animation,
artwork) in our content layers. This script:

  1. PROVES ITSELF ON WHAT EXISTS: it rebuilds each archive record from its unit_mst row and says,
     field by field, what it does not reproduce and why;
  2. sorts the units missing from the archive: files present (layers or dump), rows referenced by
     unit_mst present in the server tables, experience curve, SP enhancements of an Omni;
  3. writes the batch: a server/client_units.json file (extensions X9 and X10: `units`, the units to
     make known to the client; `rows`, the extra rows; `archive`, the records), a manifest
     (unit, source, digest) and a report; then RELOADS the written file. Since 2026-11-13, `rows`
     also carries the texts of the published units (unit_comment_mst) and those of their evolutions that the
     client can follow (unit_evo_mst: base, target and materials known to it or to the batch).

`--with <file>` takes the units and rows of an already-made client_units.json (the batch of
750257, the Omnis of scripts/units_sp.py): their units enter the batch with their rows.

The community repositories and the layers are data: this script reads them, it executes nothing from them.

Usage (tools container, from the repository root; output directory created on the host first, script
through standard input: a Docker Desktop mount may be stale):
  mkdir -p data/game/layers/units-YYYY-MM-DD
  docker run --rm -i -v "$PWD/data:/repo/data" -w /repo bf-tools:phase0 python3 -I - \
      --out data/game/layers/units-YYYY-MM-DD --layer data/game/layers/bflegacy-YYYY-MM-DD \
      --with data/game/layers/units-YYYY-MM-DD/omni/batch-1-unit-750257.json < scripts/units_archive.py
--layer is required (one per layer, in serving order): the batch only keeps the units
all of whose files are served by these layers or by the dump.
The batch is written under --name (default batch-2-units.json; lot-2-unites.json before 2026-12-06),
with MANIFEST.json (English keys since 2026-12-06) and REPORT.md.
"""
import argparse
import base64
import collections
import hashlib
import json
import re
import sys
from pathlib import Path

from Crypto.Cipher import AES
from Crypto.Util.Padding import unpad

# Columns of unit_mst (internal/packets/mst_unit_gen.go).
C = {'id': 'pn16CNah', 'name': 'utP1c0CD', 'rarity': '7ofj5xa1', 'element': 'iNy0ZU5M', 'bb': 'nj9Lw7mV',
     'sbb': 'iEFZ6H19', 'ubb': 'cb0P4mp1', 'ls': 'oS3kTZ2W', 'es': 'cP83zNsv', 'effect_frame': 'eyUo6a8c',
     'damage_frame': '6Aou5M9r', 'drop_check_count': 'n9h7p02P', 'move_speed': 'J2hPXGo5',
     'attack_move_type': 'mv4o39Uz', 'back_move_type': 'h2L1YI90', 'skill_move_type': 'XE7Yi5c3',
     'after_image': 'D4Y5bWK7', 'cursor_disp_pos': 'Lkh6gYkT', 'cgg': 'QqfI9mM4', 'exp': '5UvTp7q1',
     'kind': 'xP9oi5Z2', 'cost': 'gvT2ds0Q', 'max_lv': 'EI1DF8Yt', 'sell': 'eKtE6k0n',
     'hp': 'UZ1Bj7w2', 'atk': 'i9Tn7kYr', 'def': 'q78KoWsg', 'rec': '92ij6UGB'}
FIELDS = ['id', 'name', 'rarity', 'element', 'effect_frame', 'damage_frame', 'drop_check_count', 'move_speed',
          'attack_move_type', 'back_move_type', 'after_image', 'skill_move_type', 'cursor_disp_pos', 'stats',
          'bb_id', 'sbb_id']
# Materials of an evolution (unit_evo_mst): five unit columns.
EVO_MATERIALS = ['85X6JHQA', 'wh3YRU08', '7MxucW2J', 'j7fTS3ca', 'Hb8yfmv7']
# Client tables read here: (file key, AES key), the constants of internal/forge/client_units.go.
CLIENT = {'unit_mst.json': ('2r9cNSdt', '7nL1WTUb'), 'skill_mst.json': ('wkCyV73D', 'JA03wvHG'),
          'leader_skill_mst.json': ('4dE8UKcw', 'HGYZ1Ag5'), 'unit_comment_mst.json': ('2npmC9Nw', 'Apc5eIw6'),
          'unit_evo_mst.json': ('Ef6oG0mz', 'R9IryC5v'), 'item_mst.json': ('83JWTCGy', 'houmK14R')}
# The nine material slots of an evolution: kind (1 unit, 2 item), id (internal/forge/client_units.go).
EVO_KINDS = ['Xyt6rhx2', '0tna4Idu', '6GwnugW3', 'hdF8ND2H', 'nB7pFdR0', 'IZUvR489', 'bNRUuatB', '2BFgYLjg', '18Oz7z8k']
EVO_SLOTS = ['85X6JHQA', 'wh3YRU08', '7MxucW2J', 'j7fTS3ca', 'Hb8yfmv7', 'Voht18AP', '3g8brFoq', 'agp4CKEV', 'eKPWNoLn']


def sheet(r: dict) -> dict:
    """The archive record of a unit_mst row. The rules found on the 2,260 existing records:
    bb_id and sbb_id are the table's id, empty for "0"; after_image is always 1 and
    cursor_disp_pos always "0,0" in the archive (not the table's value); a single row of
    stats, those of level 1; the animation markers without line breaks (710217 has one)."""
    no_blank = lambda s: re.sub(r'[\r\n]', '', s)
    ident = lambda s: '' if s in ('', '0') else s
    return {
        'id': int(r[C['id']]), 'name': r[C['name']], 'rarity': int(r[C['rarity']]), 'element': int(r[C['element']]),
        'effect_frame': no_blank(r[C['effect_frame']]), 'damage_frame': no_blank(r[C['damage_frame']]),
        'drop_check_count': int(r[C['drop_check_count']]), 'move_speed': int(r[C['move_speed']]),
        'attack_move_type': int(r[C['attack_move_type']]), 'back_move_type': int(r[C['back_move_type']]),
        'after_image': 1, 'skill_move_type': int(r[C['skill_move_type']]), 'cursor_disp_pos': '0,0',
        'stats': [{k: int(r[C[k]]) for k in ('hp', 'atk', 'def', 'rec')}],
        'bb_id': ident(r[C['bb']]), 'sbb_id': ident(r[C['sbb']]),
    }


def table(mst: Path, file: str) -> list:
    doc = json.loads((mst / file).read_text(encoding='utf-8'))
    (lines,) = doc.values()
    return lines


def table_client(root: Path, file: str) -> list:
    """A client table: the Ver<N>_<key>[_i].dat parts of the dump, decrypted (scripts/mst_decode.py)."""
    file_key, aes_key = CLIENT[file]
    parts = sorted((root / 'mst').glob(f'Ver*_{file_key}*.dat'),
                     key=lambda p: [int(x) for x in re.findall(r'\d+', p.stem.replace(file_key, ''))])
    if not parts:
        raise SystemExit(f'client table not found: {root}/mst/Ver*_{file_key}*.dat')
    lines = []
    for p in parts:
        raw = base64.b64decode(p.read_bytes())
        lines += json.loads(unpad(AES.new(aes_key.encode().ljust(16, b'\0'), AES.MODE_ECB).decrypt(raw), 16))
    return lines


def prove(archive: list, unit_rows: dict) -> tuple:
    """Rebuilds the archive records. Returns (identical per field, deviations per field with their reason)."""
    equal, gaps = collections.Counter(), collections.defaultdict(list)
    for a in archive:
        r = unit_rows.get(str(a['id']))
        if r is None:
            gaps['id'].append((a['id'], 'missing from unit_mst'))
            continue
        f = sheet(r)
        for field in FIELDS:
            if f[field] == a[field]:
                equal[field] += 1
            elif field == 'stats' and f['stats'][0] == a['stats'][0] and len(a['stats']) == 2:
                gaps[field].append((a['id'], 'two-row record: the maximum level in addition (starter units)'))
            elif field == 'name':
                gaps[field].append((a['id'], f'name edited in the archive « {a["name"]} », table « {f["name"]} »'))
            else:
                gaps[field].append((a['id'], f'archive {a[field]!r}, table {f[field]!r}'))
    return equal, gaps


def unit_files(r: dict, cgs: dict) -> list:
    """The files the client requests for a unit: sprite sheet, frame layout, animations, artwork."""
    uid = r[C['id']]
    anims = [x.split(':', 1)[1] for x in cgs.get(uid, {}).get('Kn51uR4Y', '').split('|') if ':' in x]
    return [r[C['cgg']]] + sorted(set(anims)) + [f'unit_anime_{uid}.png', f'unit_ills_battle_{uid}.png',
                                                 f'unit_ills_full_{uid}.png', f'unit_ills_thum_{uid}.png']


# --es and --texts files are written by hand; before 2026-12-06 their keys and origins were French.
INPUT_KEYS = {'ligne': 'row', 'origine': 'origin', 'nom': 'name', 'cle': 'key', 'colonne': 'column', 'unite': 'unit',
              'avant': 'before', 'apres': 'after'}
INPUT_ORIGINS = {'officiel': 'official', 'traduit': 'translated'}


def english_input(e: dict) -> dict:
    e = {INPUT_KEYS.get(k, k): v for k, v in e.items()}
    if 'origin' in e:
        e['origin'] = INPUT_ORIGINS.get(e['origin'], e['origin'])
    return e


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument('--mst', type=Path, default=Path('data/game/mst-json'))
    ap.add_argument('--archive', type=Path, default=Path('data/sources/bf-private-server-data/archive/unit.json'))
    ap.add_argument('--dump', type=Path, default=Path('data/game/assets'))
    ap.add_argument('--layer', type=Path, action='append', required=True,
                    help='a content layer (directory with MANIFEST.tsv, or MANIFESTE.tsv before 2026-12-06), in serving order; at least one, none by default')
    ap.add_argument('--eu', type=Path, default=Path('data/sources/bfmt-data/eu/unit'))
    ap.add_argument('--with', dest='with_', type=Path, action='append', default=[],
                    help='an already-made client_units.json: its units and rows enter the batch')
    ap.add_argument('--except', dest='except_', action='append', default=[], help='unit excluded from the batch, "id:reason" (test in the client)')
    ap.add_argument('--no-texts', action='store_true', help='do not take the skill texts from the EU records')
    ap.add_argument('--out', type=Path)
    ap.add_argument('--name', default='batch-2-units.json')
    ap.add_argument('--es', type=Path, action='append', default=[],
                    help='rebuilt extra skills: {"<unit>": {"es_id", "origin", "detail", "row"}}')
    ap.add_argument('--texts', type=Path, action='append', default=[],
                    help='English texts: [{"table", "key", "column", "unit", "before", "after", "origin", "source"}]')
    ap.add_argument('--known', action='store_true',
                    help='also take the units the client already knows, files in the dump (records only)')
    args = ap.parse_args()
    layers = args.layer

    unit_lines = table(args.mst, 'unit_mst.json')
    unit_rows = {r[C['id']]: r for r in unit_lines}
    archive = json.loads(args.archive.read_text(encoding='utf-8'))
    in_archive = {str(a['id']) for a in archive}

    # 1. The proof on what exists.
    equal, gaps = prove(archive, unit_rows)
    print(f'Proof on the archive ({len(archive)} records):')
    for field in FIELDS:
        reasons = collections.Counter(re.sub(r'« .* »|archive .*', '…', why) for _, why in gaps[field])
        continuation = '' if not gaps[field] else '; deviations: ' + ', '.join(f'{n} × {w}' for w, n in reasons.items()) + \
            ' (' + ', '.join(str(i) for i, _ in gaps[field][:6]) + ('…' if len(gaps[field]) > 6 else '') + ')'
        print(f'  {field:17} {equal[field]:5} identical{continuation}')
    if not args.out:
        return 0

    # 2. Sorting the units missing from the archive.
    cgs = {r[C['id']]: r for r in table(args.mst, 'unit_cgs_mst.json')}
    comp = {r['nj9Lw7mV'] for r in table(args.mst, 'skill_mst.json')}
    skill_lvl = {r['nj9Lw7mV'] for r in table(args.mst, 'skill_level_mst.json')}
    leader = {r['oS3kTZ2W'] for r in table(args.mst, 'leader_skill_mst.json')}
    supp = {r['cP83zNsv'] for r in table(args.mst, 'extra_passive_skill_mst.json')}
    curves = {r['5UvTp7q1'] for r in table(args.mst, 'unit_exp_pattern_mst.json')}
    sp = collections.Counter(r[C['id']] for r in table(args.mst, 'unit_fe_skill_mst.json'))
    evos = table(args.mst, 'unit_evo_mst.json')
    client = {r[C['id']] for r in table_client(args.dump, 'unit_mst.json')}

    source = {}  # file name -> layer (the first one that has it), or "dump"
    for c in layers:
        man = c / 'MANIFEST.tsv' if (c / 'MANIFEST.tsv').is_file() else c / 'MANIFESTE.tsv'  # the latter: before 2026-12-06
        for line in man.read_text(encoding='utf-8').split('\n')[1:]:
            if line:
                path, _, digest = line.split('\t')[:3]
                source.setdefault(path.rsplit('/', 1)[1], (c.name, path, digest))
    for d in ('cgg', 'cgs', 'img'):
        directory = args.dump / 'content' / 'unit' / d
        if directory.is_dir():
            for p in directory.iterdir():
                source.setdefault(p.name, ('dump', f'content/unit/{d}/{p.name}', ''))

    with_units, with_rows = [], collections.OrderedDict()
    for f in args.with_:
        doc = json.loads(f.read_text(encoding='utf-8'))
        if doc.get('format') != 1 or 'archive' in doc:
            raise SystemExit(f'{f}: a client_units.json without archive records was expected')
        with_units += [u for u in doc['units'] if u not in with_units]
        for t, lines in (doc.get('rows') or {}).items():
            with_rows.setdefault(t, []).extend(lines)
    sp_with = collections.Counter(r[C['id']] for r in with_rows.get('unit_fe_skill_mst.json', []))
    except_ = dict(s.split(':', 1) for s in args.except_)
    # Units missing from the server's unit_mst (units added by --with; extension X9 of
    # 2026-11-14): their unit_mst row and their unit_cgs_mst row come from --with. They are sorted like the
    # others, against these rows.
    added = []
    for r in with_rows.get('unit_mst.json', []):
        if r[C['id']] not in unit_rows:
            if r[C['id']] not in with_units:
                raise SystemExit(f'--with: the unit_mst row of {r[C["id"]]} adds a unit that its file does not name')
            unit_rows[r[C['id']]] = r
            added.append(r[C['id']])
    for r in with_rows.get('unit_cgs_mst.json', []):
        if r[C['id']] in added:
            cgs[r[C['id']]] = r

    taken, set_aside_ones = [], []
    candidates = [u for u in unit_rows if u not in in_archive] + [u for u in with_units if u in in_archive]
    for uid in candidates:
        r = unit_rows[uid]
        if uid in except_:
            set_aside_ones.append((uid, r[C['name']], 'excluded after a test in the client: ' + except_[uid]))
            continue
        missing = [f for f in unit_files(r, cgs) if f not in source]
        if missing:
            set_aside_ones.append((uid, r[C['name']], f'{len(missing)} file(s) missing from the layers and the dump: ' + ', '.join(missing[:3])
                             + ('…' if len(missing) > 3 else '')))
            continue
        if args.known and uid in client and all(source[f][0] == 'dump' for f in unit_files(r, cgs)) \
                and r[C['name']].startswith('MST_'):
            set_aside_ones.append((uid, r[C['name']], 'known to the client, files in the dump, but without a name: the client table '
                             'carries the key "' + r[C['name']] + '", which it would display as is'))
            continue
        if all(source[f][0] == 'dump' for f in unit_files(r, cgs)) and not (args.known and uid in client):
            set_aside_ones.append((uid, r[C['name']], 'outside this batch: its files are in the dump, none in the layers '
                             '(unit ' + ('known' if uid in client else 'unknown') + ' to the client)'))
            continue
        why = []
        if uid not in cgs:
            why.append('no unit_cgs_mst row')
        for col, what, la in (('bb', 'Brave Burst', comp & skill_lvl), ('sbb', 'SBB', comp & skill_lvl),
                              ('ubb', 'UBB', comp & skill_lvl), ('ls', 'leader skill', leader), ('es', 'extra skill', supp)):
            if r[C[col]] not in ('', '0') and r[C[col]] not in la:
                why.append(f'{what} {r[C[col]]} missing from the server tables')
        if r[C['exp']] not in curves:
            why.append(f'experience curve {r[C["exp"]]} missing')
        if r[C['rarity']] == '8' and not sp[uid] and not sp_with[uid]:
            why.append('Omni (rarity 8) without SP enhancement rows: to rebuild with scripts/units_sp.py')
        if why:
            set_aside_ones.append((uid, r[C['name']], '; '.join(why)))
            continue
        taken.append(uid)

    batch = set(taken)
    giftable = in_archive | batch
    # Evolutions: a missing target or material is reported.
    evo_ok, evo_ko = [], []
    for e in evos:
        de, to = e[C['id']], e['74VFwuTd']
        if de not in batch and to not in batch:
            continue
        materials = [e[m] for m in EVO_MATERIALS if e.get(m, '0') not in ('', '0')]
        missing = ([f'target {to}'] if to not in giftable else []) + ([f'source {de}'] if de not in giftable else []) + \
            [f'material {m}' for m in materials if m not in giftable]
        (evo_ko if missing else evo_ok).append((de, to, materials, missing))

    # The records, and what the client must learn.
    sheets = [sheet(unit_rows[u]) for u in taken if u not in in_archive]
    units = [u for u in taken if u not in client]
    for u in with_units:
        if u not in units and u in batch:
            raise SystemExit(f'{u}: named by --with, but the client already knows it')
    rows = collections.OrderedDict((t, [r for r in lines]) for t, lines in with_rows.items())
    for t, lines in rows.items():
        for r in lines:
            if C['id'] in r and r[C['id']] not in batch:
                raise SystemExit(f'--with: a row of {t} belongs to {r[C["id"]]}, which is not in the batch')

    # Skill texts: for an EU unit, the description in the tables is only a dictionary
    # key ("MST_SKILLS_<id>_DESCRIPTION") that the Global client displays as is. The row is
    # taken as is, the description replaced by the text of the EU record (like scripts/units_sp.py
    # for 750257). Only for a row the client does not have: X9 only adds new rows.
    texts, no_text = [], []
    if not args.no_texts:
        text_tables = {'leader_skill_mst.json': ('oS3kTZ2W', [('ls', 'leader skill')]),
                        'skill_mst.json': ('nj9Lw7mV', [('bb', 'bb'), ('sbb', 'sbb'), ('ubb', 'ubb')])}
        already = {(t, r[col]) for t, (col, _) in text_tables.items() for r in rows.get(t, [])}
        for t, (col, fields) in text_tables.items():
            server = {r[col]: r for r in table(args.mst, t)}
            at_client = {r[col] for r in table_client(args.dump, t)}
            for u in units:
                if u in with_units:
                    continue  # its rows come from --with
                path = args.eu / f'{u}.json'
                try:
                    eu = json.loads(path.read_text(encoding='utf-8')) if path.is_file() else None
                except ValueError:
                    eu = None
                for c, sheet_key in fields:
                    ident = unit_rows[u][C[c]]
                    line = server.get(ident)
                    if ident in ('', '0') or line is None or not line.get('qp37xTDh', '').startswith('MST_'):
                        continue
                    src = (eu or {}).get(sheet_key) or {}
                    if ident in at_client or (t, ident) in already or src.get('id') != ident or not src.get('desc'):
                        no_text.append((u, t, ident))
                        continue
                    already.add((t, ident))
                    rows.setdefault(t, []).append({**line, 'qp37xTDh': src['desc']})
                    texts.append((u, t, ident))

    # Tables published to the client since 2026-11-13 (X9): the unit's texts (unit_comment_mst; without
    # its row, the client crashes at the end of a fusion) and its evolutions (unit_evo_mst; without them, it does not
    # offer them). An evolution is only published if the client knows its base, its target and its
    # materials (units of its table or of the batch, items of its table): towards an unknown unit, it would crash.
    # The rows are the server's, taken as is.
    known = {r[C['id']] for r in table_client(args.dump, 'unit_mst.json')} | set(units)
    items = {r['kixHbe54'] for r in table_client(args.dump, 'item_mst.json')}
    evo_published, evo_left = [], []
    for t, keys, lines in (('unit_comment_mst.json', (C['id'],), table(args.mst, 'unit_comment_mst.json')),
                            ('unit_evo_mst.json', (C['id'], '74VFwuTd'), evos)):
        at_client = {tuple(r[k] for k in keys) for r in table_client(args.dump, t)}
        already = {tuple(r[k] for k in keys) for r in rows.get(t, [])}
        for line in lines:
            key = tuple(line[k] for k in keys)
            if not set(key) & set(units) or key in at_client or key in already:
                continue
            if t == 'unit_evo_mst.json':
                missing = [f'unit {u}' for u in key if u not in known]
                for s, p in zip(EVO_KINDS, EVO_SLOTS):
                    m = line.get(p, '0')
                    if m in ('', '0'):
                        continue
                    if line.get(s) == '1' and m not in known:
                        missing.append(f'material unit {m}')
                    elif line.get(s) == '2' and m not in items:
                        missing.append(f'material item {m}')
                    elif line.get(s) not in ('1', '2'):
                        missing.append(f'material kind {line.get(s)!r}')
                if missing:
                    evo_left.append((key[0], key[1], missing))
                    continue
                evo_published.append(key)
            already.add(key)
            rows.setdefault(t, []).append(line)
    # Rebuilt extra skills (2026-11-13): the server's unit row, its extra
    # skill set (the only column that a unit_mst row of the file may change, extension X9), and the
    # skill's row if it is new.
    es_notes = []
    for f in args.es:
        for uid, e in json.loads(f.read_text(encoding='utf-8')).items():
            e = english_input(e)
            if uid not in units:
                raise SystemExit(f'--es: {uid} is not a unit published by this batch')
            if unit_rows[uid][C['es']] not in ('', '0'):
                raise SystemExit(f'--es: {uid} already has an extra skill ({unit_rows[uid][C["es"]]})')
            rows.setdefault('unit_mst.json', []).append({**unit_rows[uid], C['es']: e['es_id']})
            if e.get('row'):
                if e['row'].get('cP83zNsv') != e['es_id']:
                    raise SystemExit(f'--es: {uid}: the new row does not carry the id {e["es_id"]}')
                rows.setdefault('extra_passive_skill_mst.json', []).append(e['row'])
            es_notes.append((uid, e))

    # English texts (2026-11-13): name and description of the skills of the batch's units. A row already in
    # the batch is changed; otherwise the server's row is taken, only its texts changed. A row the client
    # already has gets its texts replaced (extension X9: only these columns may differ from its row).
    text_keys = {'skill_mst.json': 'nj9Lw7mV', 'leader_skill_mst.json': 'oS3kTZ2W', 'extra_passive_skill_mst.json': 'cP83zNsv'}
    notes_texts, server_text = [], {}
    for f in args.texts:
        for t in map(english_input, json.loads(f.read_text(encoding='utf-8'))):
            if t['unit'] not in batch:
                continue
            col = text_keys[t['table']]
            line = next((r for r in rows.get(t['table'], []) if r[col] == t['key']), None)
            if line is None:
                if t['table'] not in server_text:
                    server_text[t['table']] = {r[col]: r for r in table(args.mst, t['table'])}
                line = dict(server_text[t['table']][t['key']])
                rows.setdefault(t['table'], []).append(line)
            if line[t['column']] != t['before']:
                if line[t['column']] == t['after']:
                    continue  # shared row, already changed
                raise SystemExit(f'--texts: {t["table"]} {t["key"]} {t["column"]}: "{line[t["column"]]}" instead of "{t["before"]}"')
            line[t['column']] = t['after']
            notes_texts.append(t)

    no_comment = [u for u in units if u not in {r[C['id']] for r in rows.get('unit_comment_mst.json', [])}]
    if no_comment:
        raise SystemExit('no unit_comment_mst row for ' + ', '.join(no_comment) + ': the client would crash on fusion')

    doc = collections.OrderedDict([('format', 1), ('units', units)])
    if rows:
        doc['rows'] = rows
    doc['archive'] = sheets
    text = json.dumps(doc, ensure_ascii=False, indent=1) + '\n'
    args.out.mkdir(parents=True, exist_ok=True)
    (args.out / args.name).write_text(text, encoding='utf-8')

    # Reload: the written file gives back the records, each one recomputed from unit_mst.
    reread_one = json.loads((args.out / args.name).read_text(encoding='utf-8'))
    for f in reread_one['archive']:
        if f != sheet(unit_rows[str(f['id'])]) or str(f['id']) in in_archive:
            raise SystemExit(f'reload: record {f["id"]} is not the one from unit_mst')
        if str(f['id']) not in client and str(f['id']) not in reread_one['units']:
            raise SystemExit(f'reload: {f["id"]} would be givable without being known to the client')

    def line_end(unit_name: str) -> str:
        layer, path, _ = source[unit_name]
        root = args.dump if layer == 'dump' else next(c for c in layers if c.name == layer)
        return 'CRLF' if b'\r\n' in (root / path).read_bytes() else 'LF'

    units_manifest = []
    for u in taken:
        r = unit_rows[u]
        fs = unit_files(r, cgs)
        f = sheet(r)
        units_manifest.append(collections.OrderedDict([
            ('unit', int(u)), ('name', r[C['name']]), ('rarity', int(r[C['rarity']])), ('element', int(r[C['element']])),
            ('series', 'added' if u in added else 'EU' if len(u) == 6 and u[0] in '78' else 'Global'),
            ('source', sorted({source[x][0] for x in fs})),
            ('cgg_line_end', line_end(r[C['cgg']])),
            ('known_to_client', u in client), ('record_added', u not in in_archive),
            ('record_sha256', hashlib.sha256(json.dumps(f, ensure_ascii=False, sort_keys=True).encode()).hexdigest()),
            ('files', {x: source[x][2] for x in fs if source[x][2]}),
        ]))
    manifest = collections.OrderedDict([
        ('batch', args.name), ('target', 'server/client_units.json'), ('extensions', ['X9', 'X10']),
        ('sha256', hashlib.sha256(text.encode()).hexdigest()), ('bytes', len(text.encode())),
        ('batch_units', len(taken)), ('records_added', len(sheets)), ('published_to_client', len(units)),
        ('rows', {t: len(r) for t, r in rows.items()}), ('with', [str(f) for f in args.with_]),
        ('texts_taken', len(texts)), ('texts_left', [{'unit': int(u), 'table': t, 'id': i} for u, t, i in no_text]),
        ('evolutions_published', [f'{de}>{to}' for de, to in evo_published]),
        ('evolutions_left', [{'from': int(de), 'to': int(to), 'missing': m} for de, to, m in evo_left]),
        ('extra_skills', [{'unit': int(u), 'es_id': e['es_id'], 'origin': e['origin'],
                           'new_row': bool(e.get('row'))} for u, e in es_notes]),
        ('english_texts', dict(collections.Counter(t['origin'] for t in notes_texts))),
        ('known_added', [int(u) for u in taken if u in client]),
        ('converter', 'scripts/units_archive.py'),
        ('archive_proof', {c: equal[c] for c in FIELDS}),
        ('units', units_manifest),
        ('set_aside', [{'unit': int(u), 'name': n, 'reason': w} for u, n, w in set_aside_ones]),
    ])
    (args.out / 'MANIFEST.json').write_text(json.dumps(manifest, ensure_ascii=False, indent=1) + '\n', encoding='utf-8')

    series = collections.Counter(m['series'] for m in units_manifest)
    lf = collections.Counter((m['source'][0] if len(m['source']) == 1 else '+'.join(m['source']), m['cgg_line_end'])
                             for m in units_manifest)
    r = [f'# Batch "units from the layers": {len(taken)} units made playable\n',
         f'File: `{args.name}` ({len(text.encode())} bytes, target `server/client_units.json`, extensions X9 and X10). '
         'Produced by `scripts/units_archive.py`.\n',
         f'- **{len(taken)} units** in the batch: {series["Global"]} from the Global series, {series["EU"]} EU; '
         f'{len(sheets)} records added to the unit archive (`archive`).',
         f'- **{len(units)} published to the client** (`units`); the {len(taken) - len(units)} others, its table already has them.',
         f'- Extra rows (`rows`): ' + (', '.join(f'{len(v)} in `{t}`' for t, v in rows.items()) or 'none') + '.',
         f'- Files: ' + ', '.join(f'{n} unit(s) {s} in {e}' for (s, e), n in sorted(lf.items())) + '.',
         f'- Skill texts: {len(texts)} description(s) taken from the EU records (the table only carries a dictionary '
         f'key, which the client displays as is); {len(no_text)} left as is, for lack of a '
         'matching EU record (list in `MANIFEST.json`).',
         '\n## The converter, proven on the archive\n',
         f'The {len(archive)} records of `archive/unit.json` rebuilt from `unit_mst`:\n',
         '| Field | Identical | What differs, and why |', '|---|---|---|']
    for field in FIELDS:
        reasons = collections.Counter(re.sub(r'« .* »|archive .*', '…', why) for _, why in gaps[field])
        detail = '; '.join(f'{n} × {w}' for w, n in reasons.items())
        if gaps[field]:
            detail += ' (' + ', '.join(str(i) for i, _ in gaps[field][:8]) + ('…' if len(gaps[field]) > 8 else '') + ')'
        r.append(f'| `{field}` | {equal[field]} | {detail} |')
    r += ['\nRules found: `bb_id` and `sbb_id` are the table\'s id, empty for "0"; `after_image` is 1 and '
          '`cursor_disp_pos` "0,0" in the whole archive (750257 aside), not the table\'s value; one row of '
          'stats, those of level 1 (18 records of starter units have a second one, which only the balancing reads).',
          '\n## Evolutions\n',
          f'{len(evo_ok)} evolution(s) touch a unit of the batch and have their source, their target and their materials givable; '
          f'{len(evo_ko)} have something missing:\n']
    for de, to, _, missing in evo_ko:
        r.append(f'- {de} → {to}: ' + ', '.join(missing) + ' missing from the archive and the batch: the server rejects this evolution.')
    r += [f'\n### Client side (`unit_evo_mst.json` in `rows`, table `F_UNIT_EVO_MST`)\n',
          f'{len(evo_published)} evolution(s) published to the client: its base, its target and its materials are known to it (its '
          f'table or the batch). {len(evo_left)} left out: the client would crash on a unit it does not know.\n']
    for de, to, missing in evo_left:
        r.append(f'- {de} → {to}: ' + ', '.join(missing) + ' unknown to the client.')
    r.append(f'\nUnit texts (`unit_comment_mst.json`, table `F_UNIT_COMMENT_MST`): '
             f'{len(rows.get("unit_comment_mst.json", []))} row(s), one per published unit; without it, the client crashes at the '
             'end of a fusion (`UnitCommentMst::getCommentMix`).')
    r.append(f'\n## Excluded units ({len(set_aside_ones)})\n')
    r += ['| Unit | Name | Reason |', '|---|---|---|'] + [f'| {u} | {n} | {w} |' for u, n, w in set_aside_ones]
    r += ['\n## Units of the batch\n', '| Unit | Name | ★ | Series | Files | Line ending | Client |', '|---|---|---|---|---|---|---|']
    for m in units_manifest:
        r.append(f'| {m["unit"]} | {m["name"]} | {m["rarity"]} | {m["series"]} | {", ".join(m["source"])} | {m["cgg_line_end"]} | '
                 + ('known' if m['known_to_client'] else 'published') + ' |')
    r += [f'\n## Rebuilt extra skills ({len(es_notes)})\n']
    for u, e in es_notes:
        r.append(f'- **{u}**: skill {e["es_id"]} "{e.get("name", "")}" ({e["origin"]}); server `unit_mst` row taken, '
                 f'only `cP83zNsv` set; ' + ('new row in `extra_passive_skill_mst`' if e.get('row') else 'existing row')
                 + f'. {e.get("detail", "")}')
    by_origin = collections.Counter(t['origin'] for t in notes_texts)
    r += [f'\n## English texts ({len(notes_texts)} fields)\n',
          f'{by_origin.get("official", 0)} field(s) from an official text, {by_origin.get("translated", 0)} translated. A row that '
          'the client already has gets only its texts replaced (extension X9).\n',
          '| Unit | Table | Row | Column | Before | After | Origin |', '|---|---|---|---|---|---|---|']
    r += [f'| {t["unit"]} | `{t["table"]}` | {t["key"]} | `{t["column"]}` | {t["before"]} | {t["after"]} | {t["origin"]} |'
          for t in notes_texts]
    known_taken = [u for u in taken if u in client]
    r += [f'\n## Units the client already knows ({len(known_taken)} added, records only)\n',
          ', '.join(f'{u} "{unit_rows[u][C["name"]]}"' for u in known_taken) or 'none', '']
    r += ['\n## Rolling back\n',
          '1. Remove these units from the players who own them (Players › units): a unit the client no longer knows '
          'makes its game crash when the unit list opens.',
          '2. Overlay › file `server/client_units.json`: "Versions" to restore the previous version (the batch of '
          '750257 alone), or "Delete…"; then restart.',
          '3. The client then takes back the previous tables at its next login.']
    (args.out / 'REPORT.md').write_text('\n'.join(r) + '\n', encoding='utf-8')

    print(f'Outside the archive: {len([u for u in unit_rows if u not in in_archive])}; in the batch: {len(taken)} '
          f'({series["Global"]} Global, {series["EU"]} EU), records added: {len(sheets)}, published to the client: {len(units)}, '
          f'excluded: {len(set_aside_ones)}')
    print('Excluded by reason: ' + ' ; '.join(f'{n} × {w}' for w, n in collections.Counter(
        re.sub(r'\d+ file\(s\) missing.*', 'missing files', re.sub(r' \d+ missing', ' missing', w)) for _, _, w in set_aside_ones).most_common()))
    print(f'Of the batch, the client already knows: {len(taken) - len(units)}; outside the archive, known to the client: '
          f'{len([u for u in client if u not in in_archive])}')
    print(f'Evolutions: {len(evo_ok)} complete, {len(evo_ko)} with something missing')
    print(f'Client: {len(rows.get("unit_comment_mst.json", []))} text row(s), {len(evo_published)} evolution(s) '
          f'published, {len(evo_left)} left out')
    print(f'Extra skills: {len(es_notes)}; English texts: {len(notes_texts)} field(s) '
          f'{dict(collections.Counter(t["origin"] for t in notes_texts))}; known to the client, added: '
          f'{len([u for u in taken if u in client])}')
    print(f'Texts: {len(texts)} description(s) taken from the EU records, {len(no_text)} left')
    print(f'{args.out / args.name}: {len(text.encode())} bytes, sha256 {manifest["sha256"]}')
    return 0


if __name__ == '__main__':
    sys.exit(main())
