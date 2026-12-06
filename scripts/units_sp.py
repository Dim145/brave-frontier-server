"""SP enhancements of an EU unit: from the parsed sheet to the raw rows of the tables (extension X9).

The EU server is gone; its units remain in PARSED form in bfmt-data
(data/sources/bfmt-data/eu/unit/<id>.json, key "feskills"). The game tables want RAW rows
(fe_skill_mst, unit_fe_skill_mst, unit_fe_category_mst). This script rebuilds them:

  1. for the Global units, it matches the parsed form (gl/unit/*.json) against our raw rows
     (data/game/mst-json/fe_skill_mst.json): an index "parsed effects -> (kind, id, parameters)";
  2. for each EU enhancement, it takes the raw row of a Global enhancement WITH IDENTICAL
     EFFECTS ("taken as is"); otherwise it applies the rule written in CHOICES ("built",
     "substituted"), and stops if there is none: nothing is invented silently;
  3. it writes the batch (a server/client_units.json file, a manifest, a report), then RELOADS the
     written file, decodes each row again and compares it with the EU sheet.

The community repositories are data: this script reads them, it executes nothing from them.

Usage (in the tools container, from the repository root; the output directory is created on
the host first, and the script goes through standard input: a Docker Desktop mount can be
stale):
  mkdir -p data/game/layers/units-YYYY-MM-DD
  docker run --rm -i -v "$PWD/data:/repo/data" -w /repo bf-tools:phase0 \
      python3 -I - --unit 750257 --out data/game/layers/units-YYYY-MM-DD < scripts/units_sp.py
It writes batch-1-unit-<ids>.json (--name), MANIFEST.json, REPORT.md (SUMMARY.md when no unit can be
rebuilt); before 2026-12-06: lot-1-unite-<ids>.json, MANIFESTE.json, RAPPORT.md, BILAN.md.
"""
import argparse
import collections
import hashlib
import json
import re
import sys
from pathlib import Path

ELEMENTS = ['all', 'fire', 'water', 'earth', 'thunder', 'light', 'dark']
KINDS = {'passive': '1', 'add to bb': '2', 'add to sbb': '3', 'add to ubb': '4', 'add to passive': '5'}
KINDS_INV = {v: k for k, v in KINDS.items()}

# What the EU sheet does not allow taking from an identical Global enhancement. Each entry
# says what to do and why; the report copies it.
#   "proc5":     row built on the Global form of effect 5 (element, ATK, DEF, REC, critical,
#                  turns, 0), observed on the Global enhancements of the same kind;
#   "raw":       row given here, with the parsed effect it carries.
CHOICES = {
    '750257': {
        '70264': {'proc5': 'add to bb', 'why': "no Global enhancement adds +20% ATK alone to the BB; "
                  "form taken from \"Enhances BB's considerable boost to Def effect\" (0,0,20,0,0,0,0)"},
        '70266': {'proc5': 'add to bb', 'why': "no Global enhancement adds +20% REC alone to the BB; "
                  "same form as 70265"},
        '70268': {'proc5': 'add to sbb', 'values': {'atk% buff (1)': 20}, 'uncertain': True,
                  'why': "the EU sheet has no parsed effect (raw EU row \"66 / 5,1&100&0&0&0&3&0,1,2,2,0,1,0\", "
                  "a form that no Global enhancement uses and that the Global client cannot read); "
                  "built from its text, on the Global form \"Enhances SBB's Def boost effect\". "
                  "Htilit's SBB gives its boosts element by element: the effect in battle is not checked"},
        '70269': {'proc5': 'add to sbb', 'values': {'def% buff (3)': 20}, 'uncertain': True,
                  'why': "like 70268 (raw EU row \"66 / 5,1&0&100&0&0&3&0,1,2,2,0,1,0\"); the resulting row is "
                  "that of the Global enhancement 1000010021"},
        '70270': {'raw': ('1', '66', '62,6&4800&0&100&0,1,2,0,1,1,0'), 'uncertain': True,
                  'name': 'Adds Dark Barrier (4800 HP) to BB/SBB (Mana Bubble Shield)',
                  'effects': [{'passive': {'passive id': '66', 'trigger on bb': True, 'trigger on sbb': True,
                                          'triggered effect': [{'effect delay time(ms)/frame': '0.0/0',
                                                                'elemental barrier absorb dmg%': 100,
                                                                'elemental barrier def': 0,
                                                                'elemental barrier element': 'dark',
                                                                'elemental barrier hp': 4800, 'proc id': '62',
                                                                'target area': 'aoe', 'target type': 'party'}]}}],
                  'why': "the EU effect (70001 \"Mana Bubble Shield\", 25% of REC) does not exist in the Global client. "
                  "SUBSTITUTED, as the original C++ server does (scripts/gen_eu_units.py): a Dark barrier of "
                  "4,800 HP on BB/SBB, on the Global form \"62,5&4000&0&100&0,1,2,0,1,1,0\" (Light barrier of 4,000 HP)"},
    },
}


# English names of the enhancements of a JP sheet (61277 has only that one): translated here, the Japanese text
# in a comment. An enhancement of an EU sheet keeps the name from its sheet.
NAMES = {
    '6127704': "Adds huge boost to Atk relative to Rec effect to SBB",  # ＳＢＢに「回復力に応じて攻撃力を大幅にアップ」追加
    '6127706': "Adds slight damage reduction from Fire, Water types effect to SBB",  # ＳＢＢに「炎・水属性ユニットからの被ダメージを少し軽減」追加
    '6127707': "Adds slight damage reduction from Earth, Thunder types effect to SBB",  # ＳＢＢに「樹・雷属性ユニットからの被ダメージを少し軽減」追加
}


def raw_inverse(effects, index) -> tuple:
    lines = index[key(effects)]
    return sorted(lines.items(), key=lambda kv: (-kv[1], len(kv[0][2]), kv[0]))[0][0]


def no_params(o):
    """The parsed form without the "params" key (the raw data, which only the Global sheets carry)."""
    if isinstance(o, dict):
        return {k: no_params(v) for k, v in o.items() if k != 'params'}
    if isinstance(o, list):
        return [no_params(x) for x in o]
    return o


def key(effects) -> str:
    return json.dumps(no_params(effects), sort_keys=True, ensure_ascii=False)


def read_table(mst: Path, file: str, envelope: str) -> list:
    return json.loads((mst / file).read_text(encoding='utf-8'))[envelope]


def index_global(gl: Path, fe: dict):
    """parsed effects -> Counter of the Global raw rows (kind, id, parameters), and the inverse."""
    index, inverse, example = collections.defaultdict(collections.Counter), {}, {}
    for f in sorted(gl.glob('*.json')):
        try:
            sheet = json.loads(f.read_text(encoding='utf-8'))
        except (ValueError, OSError):
            continue
        for s in sheet.get('feskills') or []:
            line = fe.get(s.get('id'))
            if not line:
                continue
            raw = (line['jeR2rN3V'], line['hjAy9St3'], line['2Smu5Mtq'])
            k = key(s['skill']['effects'])
            index[k][raw] += 1
            inverse.setdefault(raw, k)
            example.setdefault(k, (s['id'], s['skill']['name']))
    return index, inverse, example


# ---- Building on the form of a Global row of the same effect (2026-11-13) ----
# An enhancement with no Global row of identical effects takes the raw row of a Global enhancement
# of the SAME FORM (same kinds of effects, same keys, same non-numeric values: element, triggers,
# target) and changes only the numbers that differ: each old number must sit at an unambiguous
# place in the raw parameters. The method is proven on the Global rows themselves (prove_form).
DELAY_KEY = 'effect delay time(ms)/frame'


def form(o):
    """The parsed form without its numbers (the animation delay counts as a number)."""
    if isinstance(o, dict):
        return {k: ('#' if k == DELAY_KEY else form(v)) for k, v in o.items() if k != 'params'}
    if isinstance(o, list):
        return [form(x) for x in o]
    if isinstance(o, (int, float)) and not isinstance(o, bool):
        return '#'
    return o


def form_key(effects) -> str:
    return json.dumps(form(effects), sort_keys=True, ensure_ascii=False)


def leaves(o, path=()):
    if isinstance(o, dict):
        for k in sorted(o):
            if k == DELAY_KEY:
                yield path + (k,), o[k]
            elif k != 'params':
                yield from leaves(o[k], path + (k,))
    elif isinstance(o, list):
        for i, x in enumerate(o):
            yield from leaves(x, path + (i,))
    else:
        yield path, o


def token(sheet_key, v) -> str:
    if sheet_key and sheet_key[-1] == DELAY_KEY:
        return str(v).split('/')[-1]
    f = float(v)
    return str(int(f)) if f.is_integer() else str(v)


def substitute(raw: tuple, effects_g, effects_eu):
    """The raw row of effects_eu built on that of effects_g (same form), or None if a number is ambiguous."""
    fg, fe = list(leaves(effects_g)), list(leaves(effects_eu))
    if [c for c, _ in fg] != [c for c, _ in fe]:
        return None
    parts = re.split(r'([,&@#:|])', raw[2])
    replaced = {}
    for (c, vg), (_, ve) in zip(fg, fe):
        if vg == ve:
            continue
        if isinstance(vg, bool) or isinstance(ve, bool) or not isinstance(vg, (int, float, str)):
            return None
        try:
            a, b = token(c, vg), token(c, ve)
        except ValueError:
            return None
        if replaced.setdefault(a, b) != b:
            return None
    if not replaced:
        return None
    for a, b in replaced.items():
        # Every leaf that carries this number must change, and the number must appear in the
        # raw parameters only as many times as there are leaves.
        n_sheets = sum(1 for c, v in fg if not isinstance(v, bool) and isinstance(v, (int, float, str))
                          and _token_or_none(c, v) == a)
        n_changing = sum(1 for (c, vg), (_, ve) in zip(fg, fe) if vg != ve and _token_or_none(c, vg) == a)
        places = [i for i, t in enumerate(parts) if i % 2 == 0 and t == a]
        if n_changing != n_sheets or len(places) != n_sheets:
            return None
    new_parts = [replaced.get(t, t) if i % 2 == 0 else t for i, t in enumerate(parts)]
    return raw[0], raw[1], ''.join(new_parts)


def _token_or_none(c, v):
    try:
        return token(c, v)
    except (ValueError, TypeError):
        return None


def forms_index(index: dict) -> dict:
    """{False: form -> [(effects, most frequent raw row, count)], True: the same, forms without triggers}."""
    out = {False: collections.defaultdict(list), True: collections.defaultdict(list)}
    for k, lines in index.items():
        raw = sorted(lines.items(), key=lambda kv: (-kv[1], len(kv[0][2]), kv[0]))[0][0]
        effects = json.loads(k)
        out[False][form_key(effects)].append((effects, raw, sum(lines.values())))
        sd = no_triggers(effects)
        if sd is not None:
            out[True][form_key(sd)].append((effects, raw, sum(lines.values())))
    return out


DECL = ('trigger on bb', 'trigger on sbb', 'trigger on ubb')


def no_triggers(effects):
    """A "passive 66" enhancement with a single triggered effect, without its three triggers (None otherwise)."""
    if len(effects) != 1 or set(effects[0]) != {'passive'} or effects[0]['passive'].get('passive id') != '66':
        return None
    p = {k: v for k, v in effects[0]['passive'].items() if k not in DECL}
    return [{'passive': p}]


def set_triggers(raw: tuple, effects):
    """The raw row of a passive 66 with one effect: effect, parameters, area, target, image, BB, SBB, UBB; the last three
    fields are the triggers."""
    fields = raw[2].split(',')
    if raw[1] != '66' or len(fields) != 8:
        return None
    p = effects[0]['passive']
    fields[5:8] = ['1' if p.get(d) else '0' for d in DECL]
    return raw[0], raw[1], ','.join(fields)


def build(effects, forms: dict, except_=None):
    """(raw row, template Global effects) built on a Global row of the same form; the closest first
    (fewest numbers changed), then the most frequent. Failing that, for a passive 66 with one effect, on a
    Global row of the same effect triggered by other Brave Bursts: the triggers are then rewritten."""
    for relaxed in (False, True):
        wanted = no_triggers(effects) if relaxed else effects
        if wanted is None:
            continue
        cands = []
        for effects_g, raw, n in forms[relaxed].get(form_key(wanted), []):
            if except_ is not None and key(effects_g) == except_:
                continue
            template = no_triggers(effects_g) if relaxed else effects_g
            gaps = sum(1 for (_, a), (_, b) in zip(leaves(template), leaves(wanted)) if a != b)
            cands.append((gaps, -n, raw, effects_g, template))
        for _, _, raw, effects_g, template in sorted(cands, key=lambda c: (c[0], c[1], c[2])):
            b = substitute(raw, template, wanted) if template != wanted else raw
            if b is not None and relaxed:
                b = set_triggers(b, effects)
            if b is not None:
                return b, effects_g
    return None, None


def prove_form(index: dict, forms: dict) -> dict:
    """The method redone on the Global rows: each Global effect rebuilt from the OTHER rows of the same
    form, compared with its real raw row."""
    summary = collections.Counter()
    for k, lines in index.items():
        effects = json.loads(k)
        raw, _ = build(effects, forms, except_=k)
        if raw is None:
            summary['no usable template'] += 1
        elif raw in lines:
            summary['identical'] += 1
        else:
            summary['different'] += 1
    return dict(summary)


def proc5(kind: str, effect: dict) -> tuple:
    """The raw row of effect 5 (stat boosts); the long form for the SBB, as in Global."""
    known = {'atk% buff (1)', 'def% buff (3)', 'rec% buff (5)', 'crit% buff (7)', 'buff turns', 'element buffed',
               'proc id'}
    if set(effect) - known or effect.get('proc id') != '5':
        raise SystemExit(f'effect 5: unexpected keys {sorted(set(effect) - known)}')
    vals = [ELEMENTS.index(effect.get('element buffed', 'all')), effect.get('atk% buff (1)', 0),
               effect.get('def% buff (3)', 0), effect.get('rec% buff (5)', 0), effect.get('crit% buff (7)', 0),
               effect.get('buff turns', 0), 0]
    if kind == 'add to sbb':
        vals += [0, 0, 0]
    return KINDS[kind], '5', ','.join(str(v) for v in vals)


def reread_proc5(raw: tuple) -> list:
    kind, pid, params = raw
    v = [int(x) for x in params.split(',')]
    if pid != '5' or len(v) not in (7, 10) or any(v[6:]):
        raise SystemExit(f'readback: line {raw} is not in the form of effect 5')
    effect = {'buff turns': v[5], 'element buffed': ELEMENTS[v[0]], 'proc id': '5'}
    for label, x in (('atk% buff (1)', v[1]), ('def% buff (3)', v[2]), ('rec% buff (5)', v[3]), ('crit% buff (7)', v[4])):
        if x:
            effect[label] = x
    return [{KINDS_INV[kind]: effect}]


# Effects the Global client cannot play ("unknown proc id" in the EU sheets): the closest known effect,
# looked for in an equivalent Global Omni when the enhancement is invented.
NEAR = {'70001': '62',   # "Mana Bubble Shield" (shield based on REC) -> elemental barrier
          '70002': '76',   # chance of a double Brave Burst -> chance of one more action in the turn
          '126': '18'}     # "additional" damage reduction -> damage reduction


def signature_sp(effects, category: str) -> tuple:
    """(kind, effect, triggered effect) of an analysed enhancement, the unknown effect replaced by NEAR."""
    ((kind, e),) = effects[0].items()
    eff = str(e.get('passive id') or e.get('proc id') or NEAR.get(str(e.get('unknown proc id')), ''))
    inner = ''
    if kind == 'passive' and eff == '66':
        t = (e.get('triggered effect') or [{}])[0]
        inner = str(t.get('proc id') or NEAR.get(str(t.get('unknown proc id')), ''))
    return KINDS.get(kind, '?'), eff, inner


def omni_global(gl: Path, fe: dict) -> list:
    """The enhancements of the Global Omnis (gl sheets, rarity 8) that have their row in fe_skill_mst."""
    out = []
    for f in sorted(gl.glob('*.json')):
        try:
            sheet = json.loads(f.read_text(encoding='utf-8'))
        except (ValueError, OSError):
            continue
        if sheet.get('rarity') != 8:
            continue
        for s in sheet.get('feskills') or []:
            line = fe.get(s.get('id'))
            if line:
                inner = line['2Smu5Mtq'].split(',')[0] if line['hjAy9St3'] == '66' else ''
                out.append({'element': sheet.get('element'), 'unite': f.stem, 'nom_unite': sheet.get('name'), 'id': s['id'],
                            'nom': s['skill']['name'], 'bp': s['skill']['bp'], 'categorie': s['category'],
                            'sig': (line['jeR2rN3V'], line['hjAy9St3'], inner)})
    return out


def inventer(sheet: dict, s: dict, omnis: list):
    """A Global enhancement of a Global Omni, the closest by kind and effect, then of the same element, then by
    cost. Returns (enhancement, score) or (None, 0)."""
    sig = signature_sp(s['skill']['effects'], s['category'])
    best, rank = None, None
    for o in omnis:
        score = 3 if o['sig'] == sig else 2 if o['sig'][:2] == sig[:2] else 1 if o['sig'][0] == sig[0] else 0
        if not score:
            continue
        r = (-score, o['element'] != sheet.get('element'), abs(o['bp'] - s['skill']['bp']), o['id'])
        if rank is None or r < rank:
            best, rank = o, r
    return best, (-rank[0] if rank else 0)


def sheet_path(uid: str, eu: Path) -> Path:
    """The unit's EU sheet; failing that, its JP sheet (61277 only has that one)."""
    p = eu / f'{uid}.json'
    if not p.is_file() and (eu.parent.parent / 'jp' / 'unit' / f'{uid}.json').is_file():
        return eu.parent.parent / 'jp' / 'unit' / f'{uid}.json'
    return p


def convert(uid: str, eu: Path, index, example, fe=None, forms=None, omnis=None) -> tuple:
    sheet = json.loads(sheet_path(uid, eu).read_text(encoding='utf-8'))
    if sheet.get('rarity') != 8 or not sheet.get('feskills'):
        raise SystemExit(f'{uid}: not an Omni unit with SP enhancements')
    choice = CHOICES.get(uid, {})
    lines, log = [], []
    renum = {}
    if sheet_path(uid, eu).parent.parent.name == 'jp' and fe:
        # JP sheet: its enhancement ids are those of the Japanese server; an id that exists
        # in our Global tables with other effects is renumbered (<unit><rank>), dependencies included.
        for k, s in enumerate(sheet['feskills'], 1):
            ex = fe.get(s['id'])
            if ex is not None and (ex['jeR2rN3V'], ex['hjAy9St3'], ex['2Smu5Mtq']) not in index.get(key(s['skill']['effects']), {}):
                new_id = f'{uid}{k:02d}'
                if new_id in fe:
                    raise SystemExit(f'{uid}: renumbering: {new_id} is already taken')
                renum[s['id']] = new_id
                s['id'] = s['skill']['id'] = new_id
        for s in sheet['feskills']:
            for old, new in renum.items():
                s['dependency'] = re.sub(rf'@{old}\b', f'@{new}', s['dependency'])
    for s in sheet['feskills']:
        sid, sk = s['id'], s['skill']
        if sid != sk['id']:
            raise SystemExit(f'{uid}: enhancement {sid}: mismatched ids')
        note = {'id': sid, 'eu_name': sk['name'], 'cost': sk['bp'], 'category': s['category'], 'uncertain': False}
        found = index.get(key(sk['effects']))
        rule = choice.get(sid)
        existing_one = (fe or {}).get(sid)
        if existing_one is not None:
            # The id is that of a Global enhancement, already in the server's and the client's
            # tables: the EU sheet reuses it. Only the unit's link is missing; the row is not rewritten.
            raw = (existing_one['jeR2rN3V'], existing_one['hjAy9St3'], existing_one['2Smu5Mtq'])
            if rule or raw not in (found or {}):
                raise SystemExit(f'{uid}: enhancement {sid} "{sk["name"]}": this id exists in '
                                 'fe_skill_mst with other effects than those of the EU sheet')
            detail = 'Global row already in fe_skill_mst (shared with other units): only the link is added'
            if existing_one['G5wFDad6'] != str(sk['bp']):
                detail += f'; **cost {existing_one["G5wFDad6"]} SP, that of the shared row, instead of {sk["bp"]}** on the EU sheet'
            note.update(origin='existing row', detail=detail, effects=sk['effects'], existing=True,
                        cost=int(existing_one['G5wFDad6']))
        elif found and not rule:
            # The most frequent; on a tie, the shortest (the variants only differ by trailing zeros).
            raw = sorted(found.items(), key=lambda kv: (-kv[1], len(kv[0][2]), kv[0]))[0][0]
            gid, g_name = example[key(sk['effects'])]
            note.update(origin='taken as is', detail=f'row of the Global enhancement {gid} "{g_name}" '
                        f'({sum(found.values())} Global row(s) with identical effects)', effects=sk['effects'])
        elif not rule and forms is not None and build(sk['effects'], forms)[0] is not None:
            raw, template = build(sk['effects'], forms)
            gid, g_name = example[key(template)]
            note.update(origin='built on the form', effects=sk['effects'],
                        detail=f'no Global row with identical effects; row built on that of the Global enhancement '
                        f'{gid} "{g_name}" (same form: `{" / ".join(raw_inverse(template, index))}`), only the numbers '
                        'that differ replaced')
        elif rule and 'proc5' in rule:
            ((kind, effect),) = sk['effects'][0].items() if 'values' not in rule else [(rule['proc5'], None)]
            if 'values' in rule:
                effect = {'buff turns': 0, 'element buffed': 'all', 'proc id': '5', **rule['values']}
            elif kind != rule['proc5'] or len(sk['effects']) != 1:
                raise SystemExit(f'{uid}: {sid}: the rule does not match the sheet')
            raw = proc5(rule['proc5'], effect)
            note.update(origin='built', detail=rule['why'], effects=[{rule['proc5']: effect}])
        elif rule and 'raw' in rule:
            raw = tuple(rule['raw'])
            note.update(origin=rule.get('origin', 'substituted'), detail=rule['why'],
                        effects=rule.get('effects', sk['effects']))
        elif rule and 'take' in rule:
            # Invented: the row of an existing Global enhancement, taken as is from an equivalent Global Omni
            # (same element, same role); the name shown is that of this row.
            g = fe[rule['take']]
            raw = (g['jeR2rN3V'], g['hjAy9St3'], g['2Smu5Mtq'])
            note.update(origin='invented', detail=rule['why'], effects=sk['effects'])
        elif omnis is not None and inventer(sheet, s, omnis)[0] is not None:
            o, score = inventer(sheet, s, omnis)
            g = fe[o['id']]
            raw = (g['jeR2rN3V'], g['hjAy9St3'], g['2Smu5Mtq'])
            why_ = {3: 'same kind, same effect and same triggered effect', 2: 'same kind and same effect',
                        1: 'same kind (BB, SBB, UBB, passive or leader skill)'}[score]
            note.update(origin='invented', effects=sk['effects'], invented=o,
                        detail=f'no Global row with identical effects or of the same form; row of the enhancement '
                        f'{o["id"]} "{o["nom"]}" ({o["bp"]} SP) of the Global Omni {o["unite"]} "{o["nom_unite"]}" ({"same element" if o["element"] == sheet.get("element") else "element " + str(o["element"]) + ", no Omni " + str(sheet.get("element")) + " has this effect"}, '
                        f'{why_}), taken as is; cost from the sheet ({sk["bp"]} SP) kept')
            note['invented_name'] = f'{o["nom"]} [replaces: {NAMES.get(sid, sk["name"])}]'
        else:
            raise SystemExit(f'{uid}: enhancement {sid} "{sk["name"]}": no Global row with identical effects '
                             f'and no rule in CHOICES. Nothing is invented: write the rule.')
        if rule:
            note['uncertain'] = bool(rule.get('uncertain'))
        note['name'] = existing_one['yRlCNyvk'] if existing_one is not None else (rule or {}).get('name', note.get('invented_name') or NAMES.get(sid, sk['name']))
        note['raw'] = raw
        lines.append((s, sk, note))
        log.append(note)
    return sheet, lines, log


def summary(uid: str, eu: Path, index, fe: dict) -> str:
    """For a set-aside unit: how many of its enhancements have a Global row with identical effects,
    and which ones have none (each one needs a rule in CHOICES)."""
    try:
        sheet = json.loads(sheet_path(uid, eu).read_text(encoding='utf-8'))
    except (OSError, ValueError):
        return 'no EU sheet'
    skills = sheet.get('feskills') or []
    without = [s['id'] for s in skills if not index.get(key(s['skill']['effects']))]
    already = [s['id'] for s in skills if s['id'] in fe]
    text = f'{len(skills)} enhancements, {len(skills) - len(without)} with an identical Global row, {len(without)} without'
    if without:
        text += ' (' + ', '.join(without) + ')'
    if already:
        text += f'; {len(already)} id(s) already taken in fe_skill_mst (' + ', '.join(already[:4]) + ('…' if len(already) > 4 else '') + ')'
    return text


def table_lines(uid: str, lines: list, cat_names: dict) -> dict:
    fe, links, rank = [], [], collections.OrderedDict()
    for s, sk, note in lines:
        kind, pid, params = note['raw']
        if not note.get('existing'):
            fe.append({'ri6D9yBi': s['id'], 'yRlCNyvk': note['name'], '9PsmH7tz': s['id'], 'D9wXQI2V': str(sk['level']),
                       'G5wFDad6': str(sk['bp']), 'jeR2rN3V': kind, 'hjAy9St3': pid, '2Smu5Mtq': params, 'qp37xTDh': ''})
        rank[s['category']] = rank.get(s['category'], 0) + 1
        links.append({'pn16CNah': uid, 'VgU78CYj': s['category'], 'XuJL4pc5': str(rank[s['category']]),
                      'ri6D9yBi': s['id'], 'FHThxDv4': s['dependency'], '7XYkj2EU': s['dependency comment']})
    zeros = dict.fromkeys(('Rs7bCE3t', 'HTVh8a65', 'Xyt6rhx2', '0tna4Idu', '6GwnugW3', 'hdF8ND2H', 'nB7pFdR0',
                           '85X6JHQA', 'wh3YRU08', '7MxucW2J', 'j7fTS3ca', 'Hb8yfmv7'), '0')
    cats = [{'pn16CNah': uid, 'VgU78CYj': c, 'XLSB42ED': cat_names[c], 'XuJL4pc5': str(i), **zeros}
            for i, c in enumerate(rank, 1)]
    return {'unit_fe_category_mst.json': cats, 'unit_fe_skill_mst.json': links, 'fe_skill_mst.json': fe}


def text_lines(uid: str, sheet: dict, mst: Path) -> tuple:
    """The server's skill rows whose description is only a dictionary key
    ("MST_SKILLS_<id>_DESCRIPTION"): the Global client has no entry for an EU unit and shows
    the key. The row is taken as is, the description replaced by the text of the EU sheet."""
    unit = [r for r in read_table(mst, 'unit_mst.json', '2r9cNSdt') if r['pn16CNah'] == uid]
    if len(unit) != 1:
        raise SystemExit(f'{uid}: missing from unit_mst')
    u = unit[0]
    wanted = [('leader_skill_mst.json', '2bGtP7vV', 'oS3kTZ2W', 'dJPf9a5v', u['oS3kTZ2W'], sheet['leader skill'])]
    for col, label in (('nj9Lw7mV', 'bb'), ('iEFZ6H19', 'sbb'), ('cb0P4mp1', 'ubb')):
        wanted.append(('skill_mst.json', '8aiBoHg5', 'nj9Lw7mV', '0nxpBDz2', u[col], sheet[label]))
    tables, out_path, notes = {}, collections.OrderedDict(), []
    for file, envelope, col_id, name_col, ident, source in wanted:
        if file not in tables:
            tables[file] = {r[col_id]: r for r in read_table(mst, file, envelope)}
        line = tables[file].get(ident)
        if line is None or source.get('id') != ident or line[name_col] != source.get('name'):
            raise SystemExit(f'{uid}: {file} {ident}: the server row and the EU sheet do not match')
        if not line['qp37xTDh'].startswith('MST_'):
            continue
        out_path.setdefault(file, []).append({**line, 'qp37xTDh': source['desc']})
        notes.append((file, ident, source['name'], line['qp37xTDh'], source['desc']))
    return out_path, notes


def reread_texts(path: Path, mst: Path, notes: list) -> int:
    batch = json.loads(path.read_text(encoding='utf-8'))
    for file, ident, _, _, text in notes:
        envelope, col = ('2bGtP7vV', 'oS3kTZ2W') if file == 'leader_skill_mst.json' else ('8aiBoHg5', 'nj9Lw7mV')
        base = [r for r in read_table(mst, file, envelope) if r[col] == ident][0]
        written = [r for r in batch['rows'][file] if r[col] == ident][0]
        if {**base, 'qp37xTDh': text} != written:
            raise SystemExit(f'reread: {file} {ident}: the written row changes something other than the description')
    return len(notes)


def reread(path: Path, sheets: dict, logs: dict, inverse: dict, table_fe: dict) -> list:
    """Rereads the written file and compares each enhancement to the EU sheet. Returns the lines of the findings."""
    batch = json.loads(path.read_text(encoding='utf-8'))
    constat = []
    fe = {r['ri6D9yBi']: r for r in batch['rows'].get('fe_skill_mst.json', [])}
    for uid in batch['units']:
        links = [r for r in batch['rows']['unit_fe_skill_mst.json'] if r['pn16CNah'] == uid]
        cats = {r['VgU78CYj'] for r in batch['rows']['unit_fe_category_mst.json'] if r['pn16CNah'] == uid}
        expected = sheets[uid]['feskills']
        if [r['ri6D9yBi'] for r in links] != [s['id'] for s in expected]:
            raise SystemExit(f'reread: {uid}: the written enhancements are not those of the EU sheet')
        notes = {n['id']: n for n in logs[uid]}
        for link, s in zip(links, expected):
            sk, note = s['skill'], notes[s['id']]
            if note.get('existing') and link['ri6D9yBi'] in fe:
                raise SystemExit(f'reread: {uid}: {s["id"]} is an existing row, the batch must not rewrite it')
            r = fe.get(link['ri6D9yBi']) or table_fe[link['ri6D9yBi']]
            gaps = []
            if link['VgU78CYj'] != s['category'] or link['VgU78CYj'] not in cats:
                gaps.append('category')
            if link['FHThxDv4'] != s['dependency']:
                gaps.append('dependency')
            if r['G5wFDad6'] != str(sk['bp']):
                gaps.append('cost')
            if r['yRlCNyvk'] != sk['name'] and not note.get('existing'):
                gaps.append('name')
            raw = (r['jeR2rN3V'], r['hjAy9St3'], r['2Smu5Mtq'])
            reread_one = json.loads(inverse[raw]) if raw in inverse else (reread_proc5(raw) if r['hjAy9St3'] == '5' else None)
            if note['origin'] in ('substituted', 'invented') or (reread_one is None and note['origin'] == 'built on the form'):
                # Substituted or invented: the intended effect is the rule's; built on the shape: the
                # method is proven on the Global rows (prove_form), the row cannot be reread any other way.
                reread_one = note['effects'] if note['origin'] != 'invented' else (reread_one or note['effects'])
            if reread_one is None:
                raise SystemExit(f'reread: {uid}: row {raw} unreadable')
            if key(reread_one) != key(sk['effects']):
                gaps.append('effects')
            wanted = note['origin'] in ('substituted', 'invented') or (gaps == ['name'] and s['id'] in NAMES) or bool(CHOICES.get(uid, {}).get(s['id'], {}).get('values')) \
                or (note.get('existing') and gaps == ['cost'])
            if gaps and not wanted:
                raise SystemExit(f'reread: {uid}: {s["id"]} differs from the EU sheet without a rule: {gaps}')
            constat.append((uid, s['id'], gaps))
    return constat


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument('--unit', action='append', required=True)
    ap.add_argument('--eu', type=Path, default=Path('data/sources/bfmt-data/eu/unit'))
    ap.add_argument('--gl', type=Path, default=Path('data/sources/bfmt-data/gl/unit'))
    ap.add_argument('--mst', type=Path, default=Path('data/game/mst-json'))
    ap.add_argument('--out', type=Path, required=True)
    ap.add_argument('--name', help='name of the written file (default batch-1-unit-<ids>.json; lot-1-unite-<ids>.json before 2026-12-06)')
    ap.add_argument('--sort', action='store_true',
                    help='a unit that cannot be rebuilt is set aside and named, instead of stopping the script')
    args = ap.parse_args()

    raw_rows = read_table(args.mst, 'fe_skill_mst.json', '2h9r3yEY')
    fe = {r['ri6D9yBi']: r for r in raw_rows}
    cats = read_table(args.mst, 'unit_fe_category_mst.json', 'kvSPgNAk')
    cat_names = {}
    for c, n in collections.Counter((r['VgU78CYj'], r['XLSB42ED']) for r in cats).most_common():
        cat_names.setdefault(c[0], c[1])  # the most frequent name of each category
    index, inverse, example = index_global(args.gl, fe)
    forms = forms_index(index)
    omnis = omni_global(args.gl, fe)
    form_proof = prove_form(index, forms)
    print('construction on the shape, redone on the Global effects: ' + json.dumps(form_proof, ensure_ascii=False))

    rows = {'unit_fe_category_mst.json': [], 'unit_fe_skill_mst.json': [], 'fe_skill_mst.json': []}
    sheets, logs, texts, set_aside_ones, taken = {}, {}, [], [], set()
    for uid in args.unit:
        try:
            sheet, lines, log = convert(uid, args.eu, index, example, fe, forms, omnis)
            for s, _, note in lines:
                if s['id'] in taken and not note.get('existing'):
                    raise SystemExit(f'{uid}: enhancement {s["id"]} is already written for another unit of the batch')
                if s['category'] not in cat_names:
                    raise SystemExit(f'{uid}: enhancement category {s["category"]} unknown to the Global tables')
            en_plus, notes = text_lines(uid, sheet, args.mst)
        except (SystemExit, OSError, KeyError, ValueError, TypeError) as e:
            if not args.sort:
                raise
            set_aside_ones.append((uid, f'{uid}: ' + summary(uid, args.eu, index, fe) + ' — stopped on: ' + (str(e) or type(e).__name__)))
            continue
        taken |= {s['id'] for s, _, note in lines if not note.get('existing')}
        for table, addition in table_lines(uid, lines, cat_names).items():
            rows[table] += addition
        sheets[uid], logs[uid] = sheet, log
        for table, addition in en_plus.items():
            rows.setdefault(table, []).extend(addition)
        texts += [(uid, *n) for n in notes]
    args.unit = [u for u in args.unit if u in sheets]
    for uid, why in set_aside_ones:
        print(f'set aside: {why}')
    if not args.unit:
        args.out.mkdir(parents=True, exist_ok=True)
        (args.out / 'SUMMARY.md').write_text('# Omni: none can be rebuilt without a rule\n\n' + '\n'.join(
            f'- {why}' for _, why in set_aside_ones) + '\n', encoding='utf-8')
        raise SystemExit('no unit can be rebuilt; summary: ' + str(args.out / 'SUMMARY.md'))

    args.out.mkdir(parents=True, exist_ok=True)
    label = args.name or 'batch-1-unit-' + '-'.join(args.unit) + '.json'
    rows = {t: lines for t, lines in rows.items() if lines}
    batch = {'format': 1, 'units': list(args.unit), 'rows': rows}
    text = json.dumps(batch, ensure_ascii=False, indent=1) + '\n'
    (args.out / label).write_text(text, encoding='utf-8')
    constat = reread(args.out / label, sheets, logs, inverse, fe)
    reread_ones = reread_texts(args.out / label, args.mst, [t[1:] for t in texts])

    sources = {}
    for uid in args.unit:
        p = sheet_path(uid, args.eu)
        b = p.read_bytes()
        sources[f'bfmt-data/{p.parent.parent.name}/unit/{uid}.json'] = hashlib.sha256(b).hexdigest()
    manifest = {'batch': label, 'target': 'server/client_units.json', 'extension': 'X9',
                'sha256': hashlib.sha256(text.encode()).hexdigest(), 'units': list(args.unit),
                'rows': {t: len(r) for t, r in rows.items()}, 'sources': sources,
                'global_index': {'sheets': len(list(args.gl.glob('*.json'))), 'distinct_effects': len(index),
                                 'fe_skill_mst': len(raw_rows)},
                'set_aside': [{'unit': u, 'reason': w} for u, w in set_aside_ones],
                'converter': 'scripts/units_sp.py'}
    (args.out / 'MANIFEST.json').write_text(json.dumps(manifest, ensure_ascii=False, indent=1) + '\n', encoding='utf-8')

    r = ['# "Units" batch: rebuilt SP enhancements\n',
         f'File: `{label}` (target `server/client_units.json`, extension X9). Produced by `scripts/units_sp.py`.\n',
         f'Global index: {len(index)} distinct effects, collected from {manifest["global_index"]["sheets"]} sheets '
         f'and {len(raw_rows)} rows of `fe_skill_mst`.\n']
    for uid in args.unit:
        r.append(f'\n## {uid} "{sheets[uid]["name"]}": {len(logs[uid])} enhancements\n')
        r.append('| Id | Cost | Category | Name | Raw row (kind / effect / parameters) | Origin | Reread |')
        r.append('|---|---|---|---|---|---|---|')
        gaps = {c[1]: c[2] for c in constat if c[0] == uid}
        for n in logs[uid]:
            vu = 'identical to the EU sheet' if not gaps[n['id']] else 'differs (intended): ' + ', '.join(gaps[n['id']])
            origin = n['origin'] + (' — **uncertain**' if n['uncertain'] else '')
            r.append(f'| {n["id"]} | {n["cost"]} | {n["category"]} | {n["name"]} | `{" / ".join(n["raw"])}` | {origin} | {vu} |')
        r.append('')
        for n in logs[uid]:
            r.append(f'- **{n["id"]}** ({n["origin"]}): {n["detail"]}.')
    if set_aside_ones:
        r.append('\n## Units set aside: nothing is invented\n')
        r += [f'- {why}' for _, why in set_aside_ones]
    r.append('\n## Skill texts\n')
    r.append('The skill rows of these units exist in the server tables, but their description is '
             'only a dictionary key that the Global client does not know (it displays it as is). '
             'Row taken as is, description replaced by the text of the EU sheet:\n')
    r.append('| Unit | Table | Id | Name | Before | Text of the EU sheet |')
    r.append('|---|---|---|---|---|---|')
    for uid, file, ident, name_c, before, text in texts:
        r.append(f'| {uid} | `{file}` | {ident} | {name_c} | `{before}` | {text} |')
    r.append('\n## What is not rebuilt\n')
    r.append('- The extra skill of the EU sheet ("extra skill"): `unit_mst` leaves it at 0, this batch does not touch it.')
    r.append('- The names and texts are those of the EU sheet, in English. The Global rows carry Japanese and the '
             'client displays English (its dictionary); for these rows, it displays the text of the row (seen on '
             'the emulator).')
    (args.out / 'REPORT.md').write_text('\n'.join(r) + '\n', encoding='utf-8')

    for uid in args.unit:
        c = collections.Counter(n['origin'] for n in logs[uid])
        print(f'{uid}: {len(logs[uid])} enhancements: ' + ', '.join(f'{v} {k}' for k, v in c.items())
              + f'; {sum(n["uncertain"] for n in logs[uid])} uncertain')
    print(f'{args.out / label}: sha256 {manifest["sha256"]}; reread: {len(constat)} row(s) compared to the EU sheet, '
          f'{sum(1 for c in constat if c[2])} intended deviation(s); {reread_ones} skill text(s) reread')
    return 0


if __name__ == '__main__':
    sys.exit(main())
