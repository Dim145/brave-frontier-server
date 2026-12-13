#!/usr/bin/env python3
"""The French Brave Frontier fan wikis, from the Wayback Machine: fetch, parse, match to the game.

The wiki (fr.bravefrontierrpg.wikia.com, 2014-2018; then bravefrontierrpg.fandom.com/fr) copied
the French texts of the EU client: unit names, skills and their descriptions, quotes, lore, items,
spheres, quests (a private study § 13.5 and 13.6, docs/public-sources.md
§ 1.9). Only the Wayback Machine keeps it.

  scripts/tools.sh python3 -I scripts/frwiki.py fetch --cdx /data/sources/frwiki/cdx-wikia.txt \\
      --out /data/sources/frwiki/wikia [--delay 2] [--limit N]

--cdx: the Wayback index of the wiki, one capture per line ("timestamp original"), as given by
  https://web.archive.org/cdx/search/cdx?url=<host>/wiki/&matchType=prefix&filter=statuscode:200
  &filter=mimetype:text/html&fl=timestamp,original&output=txt
One page per title (the latest capture of the plain article; else of ?action=render), the
namespaces of users, categories, templates and special pages left out. Each page is fetched raw
(the "id_" form: the original HTML, without the Wayback banner) and written to <out>/pages/;
<out>/index.tsv lists title, capture, file, size and sha256. A run picks up where the last one
stopped. Politeness: one request at a time, --delay seconds apart (default 2), a pause on 429 or
5xx (Retry-After, else 60 s, doubling), a stop after 5 failures in a row. No personal data in the
requests: a generic user agent, no cookie.

  scripts/tools.sh python3 -I scripts/frwiki.py parse --out /data/sources/frwiki/wikia
  scripts/tools.sh python3 -I scripts/frwiki.py match --base /data/game/layers/language-fr-YYYY-MM-DD \\
      --site /data/sources/frwiki/wikia [--site /data/sources/frwiki/fandom]

parse reads the unit pages (the unit is the number of its artwork, Unit_ills_full_<id>.png): its
name, lore, and the names and descriptions of its leader skill, BB, SBB, UBB and extra skill, as
the EU client wrote them (the wiki's own notes, in a nested block, left out); and the names written
next to a unit thumbnail (quests, evolutions). match puts them on the game's keys (skills through the
game's unit_mst.json) and writes <work>/wiki/: units.tsv, a translation file (origin "wiki", state
to_review; a doubt when the numbers differ from the game's English or the wiki has several
versions), compare.tsv (the keys the batch already has in French, the wiki next to them), forum.tsv
(the keys the official forum texts also give: how far the wiki agrees with them), REPORT.md. Where
two --site differ, the first wins (give the older wiki first). Enemy units (ids from 700000) have
no dictionary key and are left out.
"""
import argparse
import collections
import csv
import hashlib
import html
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

USER_AGENT = 'Mozilla/5.0 (compatible; archive-reader/1.0)'
SKIP_NS = {'Catégorie', 'Category', 'Spécial', 'Special', 'Utilisateur', 'User', 'Discussion', 'Talk',
           'Discussion_utilisateur', 'User_talk', 'MediaWiki', 'Modèle', 'Template', 'Fichier', 'File',
           'Module', 'Mur', 'Message_Wall', 'Fil', 'Thread', 'Blog_utilisateur', 'User_blog', 'Forum',
           'Aide', 'Help', 'Wikia', 'Board', 'Tableau'}
INDEX_COLUMNS = ['title', 'timestamp', 'original', 'file', 'bytes', 'sha256']


def choose(cdx: Path) -> dict[str, tuple[str, str]]:
    """title -> (timestamp, original URL) of the capture to fetch."""
    best: dict[str, tuple[int, str, str]] = {}
    for line in cdx.read_text(encoding='utf-8').splitlines():
        parts = line.split(' ', 1)
        if len(parts) != 2 or not parts[0].isdigit():
            continue
        ts, url = parts
        u = urllib.parse.urlsplit(url)
        m = re.match(r'^(?:/fr)?/wiki/(.+)$', u.path)
        if not m:
            continue
        title = urllib.parse.unquote(m.group(1))
        ns = title.split(':', 1)[0] if ':' in title else ''
        if ns in SKIP_NS:
            continue
        q = urllib.parse.parse_qs(u.query)
        if not u.query:
            rank = 2
        elif q.get('action') == ['render']:
            rank = 1
        else:
            continue
        old = best.get(title)
        if old is None or (rank, ts) > (old[0], old[1]):
            best[title] = (rank, ts, url)
    return {t: (ts, url) for t, (_, ts, url) in best.items()}


def file_name(title: str) -> str:
    safe = re.sub(r'[^\w.-]+', '_', title)[:80].strip('_') or 'page'
    return f'{safe}-{hashlib.sha1(title.encode()).hexdigest()[:8]}.html'


def fetch(url: str) -> bytes:
    req = urllib.request.Request(url, headers={'User-Agent': USER_AGENT})
    with urllib.request.urlopen(req, timeout=60) as r:
        return r.read()


def cmd_fetch(args) -> int:
    todo = choose(args.cdx)
    out = args.out
    (out / 'pages').mkdir(parents=True, exist_ok=True)
    index = out / 'index.tsv'
    done: set[str] = set()
    if index.exists():
        with open(index, encoding='utf-8', newline='') as fh:
            done = {r['title'] for r in csv.DictReader(fh, dialect='excel-tab')}
    else:
        with open(index, 'w', encoding='utf-8', newline='') as fh:
            csv.writer(fh, dialect='excel-tab', lineterminator='\n').writerow(INDEX_COLUMNS)
    titles = sorted(t for t in todo if t not in done)
    if args.limit:
        titles = titles[:args.limit]
    print(f'{len(todo)} titles, {len(done)} already fetched, {len(titles)} to fetch', flush=True)
    failures, pause, n = 0, 60.0, 0
    for title in titles:
        ts, original = todo[title]
        url = f'https://web.archive.org/web/{ts}id_/{original}'
        while True:
            try:
                body = fetch(url)
                failures, pause = 0, 60.0
                break
            except urllib.error.HTTPError as e:
                if e.code == 429 or e.code >= 500:
                    wait = float(e.headers.get('Retry-After') or pause)
                    print(f'{e.code} on {title}: pause {wait:.0f} s', flush=True)
                    time.sleep(wait)
                    pause = min(pause * 2, 900)
                    failures += 1
                    if failures >= 5:
                        print('5 failures in a row: stop (run again later to resume)', flush=True)
                        return 1
                    continue
                print(f'{e.code} on {title}: skipped', flush=True)
                body = None
                break
            except (urllib.error.URLError, TimeoutError, ConnectionError) as e:
                failures += 1
                print(f'{e} on {title}: pause {pause:.0f} s', flush=True)
                if failures >= 5:
                    print('5 failures in a row: stop (run again later to resume)', flush=True)
                    return 1
                time.sleep(pause)
                pause = min(pause * 2, 900)
        if body is not None:
            name = file_name(title)
            (out / 'pages' / name).write_bytes(body)
            with open(index, 'a', encoding='utf-8', newline='') as fh:
                csv.writer(fh, dialect='excel-tab', lineterminator='\n').writerow(
                    [title, ts, original, name, len(body), hashlib.sha256(body).hexdigest()])
        n += 1
        if n % 50 == 0:
            print(f'{n}/{len(titles)} fetched', flush=True)
        time.sleep(args.delay)
    print(f'done: {n} pages', flush=True)
    return 0


# ---------------------------------------------------------------- parse

# The skill rows of a unit page: an icon (its alt text), the skill's name, then a row whose <i> holds
# the game's description; the wiki's own notes follow in a nested <div> (gauge cost, odds), left out.
SKILL_ICONS = [('Compétence de Chef', 'ls'), ('Brave Burst', 'bb'), ('Super Brave Burst', 'sbb'),
               ('Ultimate Brave Burst', 'ubb'), ('Extra Skill', 'es')]
UNIT_ART = re.compile(r'Unit_ills_full_(\d+)\.(?:png|jpg|gif)')
THUMB = re.compile(r'<img[^>]*?data-image-name="Unit ills thum (\d+)\.png"[^>]*>(.*?)(?=<img|</td>|<br|<tr|<p>|$)', re.S)


def clean(fragment: str) -> str:
    t = re.sub(r'<br\s*/?>', ' ', fragment)
    t = re.sub(r'<[^>]+>', '', t)
    t = html.unescape(t).replace(' ', ' ').replace('​', '')
    return re.sub(r'\s+', ' ', t).strip()


def content_of(page: str) -> str:
    i = page.find('id="mw-content-text"')
    if i < 0:
        return ''
    j = page.find('printfooter', i)
    body = page[i:j if j > 0 else None]
    return re.sub(r'<noscript>.*?</noscript>', '', body, flags=re.S)


def thumb_name(t: str) -> str:
    """The unit name written next to a thumbnail, without the rarity stars, counts and commas
    around it; '' when it is not a name (a wave, a percentage, "OU")."""
    t = re.sub(r'^(?:★+|\d+)\s*', '', t)
    t = re.sub(r'\s*(?:x\s*\d+|\(\d+\))?\s*[,.;]*$', '', t)
    if (not re.search(r'[^\W\d_]', t) or re.search(r'[\d:%➨=+]', t) or len(t) > 40
            or t.isupper() or re.match(r'(?i)(vague|boss|drops?|notes?)\b', t)):
        return ''
    return t


def unit_fields(title: str, body: str) -> list[tuple[str, str]]:
    """(field, French) of a unit page: name, lore, ls_name, ls_desc, bb_name, bb_desc, ... es_desc."""
    # the title without what tells two pages apart: "(Omni)", "(7★)", "(unité)"
    out = [('name', re.sub(r'\s*\([^()]*\)$', '', title.replace('_', ' ')))]
    m = re.search(r'<b>Histoire</b>\s*<p class="mw-collapsible-content">(.*?)</p>', body, re.S)
    if m and clean(m.group(1)):
        # a line break of the lore stays a <br>, as in the game's English
        lore = clean(re.sub(r'<br\s*/?>', '\x01', m.group(1)))
        out.append(('lore', re.sub(r'\s*\x01\s*', '<br>', lore)))
    for alt, field in SKILL_ICONS:
        m = re.search(r'<img[^>]*\balt="' + re.escape(alt) + r'"[^>]*>', body)
        if not m:
            continue
        rest = body[m.end():]
        end = re.search(r'<div style="float:\s*right|</td>', rest)
        name = clean(rest[:end.start()] if end else '')
        if name:
            out.append((f'{field}_name', name))
        d = re.search(r'<td colspan="\d+"[^>]*>\s*<i>(.*?)(?:<div|</i>)', rest, re.S)
        # the description belongs to this skill only if no other skill row comes first
        nxt = re.search(r'<img[^>]*\balt="(?:' + '|'.join(re.escape(a) for a, _ in SKILL_ICONS) + r')"', rest)
        if d and (nxt is None or d.start() < nxt.start()) and clean(d.group(1)):
            out.append((f'{field}_desc', clean(d.group(1))))
    # what the wiki writes for a text it does not have
    return [(f, t) for f, t in out if not re.fullmatch(r'(?i)(manquant|inconnue?|aucune?|à compléter|\?+|-+)\.?', t)]


def cmd_parse(args) -> int:
    out = args.out
    with open(out / 'index.tsv', encoding='utf-8', newline='') as fh:
        pages = list(csv.DictReader(fh, dialect='excel-tab'))
    units, thumbs, kinds = [], {}, collections.Counter()
    for p in pages:
        body = content_of((out / 'pages' / p['file']).read_text(encoding='utf-8', errors='replace'))
        art = UNIT_ART.search(body)
        if art and 'Rareté' in body:
            kinds['unit'] += 1
            for field, fr in unit_fields(p['title'], body):
                units.append([art.group(1), field, fr, p['title'], p['timestamp']])
        else:
            kinds['other'] += 1
        for uid, after in THUMB.findall(body):
            name = thumb_name(clean(after))
            if name:
                thumbs.setdefault((uid, name), []).append(p['title'])
    with open(out / 'units.tsv', 'w', encoding='utf-8', newline='') as fh:
        w = csv.writer(fh, dialect='excel-tab', lineterminator='\n')
        w.writerow(['unit', 'field', 'french', 'title', 'timestamp'])
        w.writerows(units)
    with open(out / 'thumbs.tsv', 'w', encoding='utf-8', newline='') as fh:
        w = csv.writer(fh, dialect='excel-tab', lineterminator='\n')
        w.writerow(['unit', 'name', 'pages', 'title'])
        w.writerows([u, n, len(t), t[0]] for (u, n), t in sorted(thumbs.items(), key=lambda x: (int(x[0][0]), x[0][1])))
    fields = collections.Counter(r[1] for r in units)
    print(f'{len(pages)} pages: {kinds["unit"]} unit pages, {kinds["other"]} others; {len(units)} unit fields '
          f'({", ".join(f"{k} {v}" for k, v in sorted(fields.items()))}); {len(thumbs)} names next to a thumbnail', flush=True)
    return 0


# ---------------------------------------------------------------- match

# unit page field -> (dictionary, key pattern, skill field of the game's unit_mst.json or None)
FIELD_KEYS = {
    'name': ('sgtext_units', 'MST_UNIT_{}_NAME', None),
    'lore': ('sgtext_unitComments_D', 'MST_UNITCOMMENT_{}_DESCRIPTION', None),
    'ls_name': ('sgtext_leaderSkillName', 'MST_LEADERSKILLS_{}_NAME', 'oS3kTZ2W'),
    'ls_desc': ('sgtext_leaderSkillDescription', 'MST_LEADERSKILLS_{}_DESCRIPTION', 'oS3kTZ2W'),
    'es_name': ('sgtext_extraPassiveSkill_Name', 'MST_EXTRAPASSIVESKILL_{}_NAME', 'cP83zNsv'),
    'es_desc': ('sgtext_extraPassiveSkill_DESC', 'MST_EXTRAPASSIVESKILL_{}_DESCRIPTION', 'cP83zNsv'),
}
for _s, _f in (('bb', 'nj9Lw7mV'), ('sbb', 'iEFZ6H19'), ('ubb', 'cb0P4mp1')):
    FIELD_KEYS[f'{_s}_name'] = ('sgtext_skillName', 'MST_SKILLS_{}_NAME', _f)
    FIELD_KEYS[f'{_s}_desc'] = ('sgtext_SkillDescription', 'MST_SKILLS_{}_DESCRIPTION', _f)


def cmd_match(args) -> int:
    import difflib
    import json
    sys.path.insert(0, str(Path(__file__).resolve().parent))
    import content_fr as cf
    table = json.loads(args.units.read_text(encoding='utf-8'))
    units = {r['pn16CNah']: r for r in next(v for v in table.values() if isinstance(v, list))}
    official = {}
    if args.official:
        for r in cf.read_tsv(args.official):
            official.setdefault(r['cle'], r['texte_fr'])
    base = cf.Base(args.base)
    game = cf.Game(args.sgtext, base)
    found: dict[tuple[str, str], dict[str, list[str]]] = collections.defaultdict(dict)
    by_thumb: dict[tuple[str, str], dict[str, list[str]]] = collections.defaultdict(dict)
    field_of: dict[tuple[str, str], str] = {}
    unknown = collections.Counter()
    for n, site in enumerate(args.site):
        for r in cf.read_tsv(site / 'units.tsv'):
            dic, pattern, skill = FIELD_KEYS[r['field']]
            if skill:
                sid = (units.get(r['unit']) or {}).get(skill, '0')
                if sid in ('', '0'):
                    unknown['unit or skill not in the game'] += 1
                    continue
                key = pattern.format(sid)
            else:
                key = pattern.format(r['unit'])
            if (dic, key) not in game.english:
                unknown['key in no dictionary' + (' (enemy unit, id ≥ 700000)' if int(r['unit']) >= 700000 else '')] += 1
                continue
            found[(dic, key)].setdefault(r['french'], []).append(
                f'{site.name}:{r["title"]}@{len(args.site) - n}{r["timestamp"][:8]}')
            field_of[(dic, key)] = r['field']
        for r in cf.read_tsv(site / 'thumbs.tsv'):
            k = ('sgtext_units', f'MST_UNIT_{r["unit"]}_NAME')
            if k in game.english:
                # a thumbnail has no date: the name most pages write ranks first
                by_thumb[k].setdefault(r['name'], []).extend(
                    [f'{site.name}:{r["title"]} (vignette, {r["pages"]} pages)@{int(r["pages"]):08d}'])
                field_of.setdefault(k, 'name')
    for k, names in by_thumb.items():
        if k not in found:
            found[k] = names

    def norm(t: str) -> str:
        t = cf.fr_norm(t)
        t = re.sub(r'\s*%', '%', t)
        return re.sub(r'[\s.]+$', '', t)

    def verdict(a: str, b: str) -> str:
        a, b = norm(a), norm(b)
        return 'same' if a == b else ('close' if difflib.SequenceMatcher(None, a, b).ratio() >= 0.9 else 'different')

    def fit(fr: str, en: str) -> tuple[str, list[str]]:
        """The wiki's text made to fit the game's English: its edge spaces, its line breaks (the
        wiki mostly lost them: a <br> goes to the French sentence end nearest its place in the
        English), no stray quote. Returns the text and the doubts."""
        doubts = []
        if fr.count('"') % 2 and fr.startswith('"'):
            fr = fr[1:].lstrip()
        brs = en.count('<br>')
        if fr.count('<br>') != brs:
            fr = fr.replace('<br>', ' ')
            ends = [m.end() for m in re.finditer(r'[.!?…»] (?=\S)', fr)]
            spots, pos = [], 0
            for part in en.split('<br>')[:-1]:
                pos += len(part)
                want = pos / len(en.replace('<br>', '')) * len(fr)
                free = [e for e in ends if e not in spots]
                if not free:
                    break
                spots.append(min(free, key=lambda e: abs(e - want)))
            if len(spots) == brs:
                for e in sorted(spots, reverse=True):
                    fr = fr[:e - 1] + '<br>' + fr[e:]
            else:
                doubts.append(f'{brs} <br> in the English, not enough sentences to place them')
        lead, trail = re.match(r'\s*', en).group(), re.search(r'\s*$', en).group()
        fr = lead + fr.strip() + trail
        if re.search(r'(?:[,;:]|\b(?:et|de|des|du|la|le|les))\s*$', fr):
            doubts.append('truncated text?')
        return fr, doubts

    def show(srcs: list[str]) -> str:
        return '; '.join(x.rsplit('@', 1)[0] if '(vignette' in x else x.rsplit('@', 1)[0] + '@' + x.rsplit('@', 1)[1][1:]
                         for x in srcs)

    rows, compare, forum = [], [], []
    stats, agree = collections.Counter(), collections.Counter()
    for (dic, key), texts in sorted(found.items()):
        en = game.english[(dic, key)]
        field = field_of[(dic, key)]
        # the first --site wins (the older wiki copied the EU client), then the latest capture; the
        # others are listed as doubts
        ranked = sorted(texts.items(), key=lambda kv: max(s.rsplit('@', 1)[-1] for s in kv[1]), reverse=True)
        fr, sources = ranked[0]
        others = [t for t, _ in ranked[1:] if norm(t) != norm(fr)]
        if key in official and norm(official[key]).rstrip('!') == norm(en).rstrip('!'):
            del official[key]  # the forum kept the English: no reference
        if key in official:
            v = verdict(official[key], fr)
            agree[(field.split('_')[-1] if '_' in field else field, v)] += 1
            forum.append([dic, key, field, v, en, official[key], fr, show(sources)])
        current = base.french(dic, key)
        if current is not None and norm(current) == norm(en):
            stats[f'{field}: base keeps the English'] += 1
            current = None
        if current is not None:
            v = verdict(current, fr)
            stats[f'{field}: base {v}'] += 1
            compare.append([dic, key, field, v, en, current, fr, show(sources)])
            continue
        if key in official:
            stats[f'{field}: forum text exists'] += 1
            continue
        fr, doubt = fit(fr, en)
        if field.endswith('_desc') and cf.values(fr, True) != cf.values(en, False):
            doubt.append(f'nombres {cf.values(fr, True)} au lieu de {cf.values(en, False)} (texte EU plus ancien que l\'anglais du jeu ?)')
        if others:
            doubt.append('autres versions du wiki : ' + ' | '.join(others))
        stats[f'{field}: new' + (' (doubt)' if doubt else '')] += 1
        rows.append([dic, key, en, fr, 'to_review', 'wiki', ' ; '.join(doubt), 'wiki : ' + show(sources[:3])])
    out = args.work / 'wiki'
    out.mkdir(parents=True, exist_ok=True)
    cf.write_tsv(out / 'units.tsv', ['file', 'key', 'english', 'french', 'state', 'origin', 'doubt', 'note'], rows)
    cf.write_tsv(out / 'compare.tsv', ['file', 'key', 'field', 'verdict', 'english', 'base', 'wiki', 'sources'], compare)
    cf.write_tsv(out / 'forum.tsv', ['file', 'key', 'field', 'verdict', 'english', 'forum', 'wiki', 'sources'], forum)
    L = ['# Unit texts from the French fan wiki', '',
         f'Written by `scripts/frwiki.py match` from {", ".join(str(s) for s in args.site)}, '
         f'against the batch `{base.path}`.', '',
         f'- `units.tsv`: {len(rows)} keys still in English that the wiki gives in French '
         f'({sum(1 for r in rows if r[6])} with a doubt: other numbers than the game\'s English, or several versions).',
         f'- `compare.tsv`: {len(compare)} keys the batch already has in French (official forum texts, translated '
         'interface): the wiki\'s text next to it.',
         f'- `forum.tsv`: {len(forum)} keys an official forum text (`{args.official}`) also gives: the wiki next to '
         'it; a key the forum gives and the batch lacks is left out of units.tsv (the forum text is the reference).',
         f'- Left out: {", ".join(f"{k} {v}" for k, v in unknown.items()) or "nothing"}.', '',
         '| Wiki against the forum | same | close (≥ 90 %) | different |', '|---|---|---|---|']
    for kind in sorted({k for k, _ in agree}):
        L.append(f'| {kind} | ' + ' | '.join(str(agree[(kind, v)]) for v in ('same', 'close', 'different')) + ' |')
    L += ['', '| Field and outcome | Keys |', '|---|---|']
    L += [f'| {k} | {v} |' for k, v in sorted(stats.items())]
    (out / 'REPORT.md').write_text('\n'.join(L) + '\n', encoding='utf-8')
    print('\n'.join(L[4:]), flush=True)
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.split('\n')[0])
    sub = ap.add_subparsers(dest='cmd', required=True)
    p = sub.add_parser('fetch', help='fetch the archived pages listed by a Wayback index')
    p.add_argument('--cdx', type=Path, required=True)
    p.add_argument('--out', type=Path, required=True)
    p.add_argument('--delay', type=float, default=2.0)
    p.add_argument('--limit', type=int, default=0)
    p = sub.add_parser('parse', help='the unit texts of the fetched pages: <out>/units.tsv, <out>/thumbs.tsv')
    p.add_argument('--out', type=Path, required=True)
    p = sub.add_parser('match', help='the parsed texts on the game keys: <work>/wiki/units.tsv, compare.tsv')
    p.add_argument('--base', type=Path, required=True, help='the French batch in service')
    p.add_argument('--work', type=Path, default=Path('/data/translation/fr'))
    p.add_argument('--site', type=Path, action='append', required=True, help='a directory written by parse (repeatable; where they differ, the first wins)')
    p.add_argument('--sgtext', type=Path, default=Path('/data/game/assets/content/sgtext'))
    p.add_argument('--units', type=Path, default=Path('/data/game/mst-json/unit_mst.json'))
    p.add_argument('--official', type=Path, default=Path('/data/sources/eu-forum/textes_fr.tsv'),
                   help='the official French found on the EU forum (key cle, text texte_fr)')
    args = ap.parse_args()
    return {'fetch': cmd_fetch, 'parse': cmd_parse, 'match': cmd_match}[args.cmd](args)


if __name__ == '__main__':
    sys.exit(main())
