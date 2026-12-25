"""Content translation into French: the tools of batches TR0 to TR6 (a private study).

scripts/language_fr.py builds the French column from official texts and from the translation of
the interface and the help (rules 1 to 5). This tool handles the game's content: units, skills,
items, quests, story, monsters (the user lifted the "never the content" rule on 2026-12-12). It
works on top of a batch in service and never replaces a French text that batch holds.

In the tools container (nothing on the host), from the root of the repository:
  scripts/tools.sh python3 -I scripts/content_fr.py segments --base <batch> --work /data/translation/fr
  scripts/tools.sh python3 -I scripts/content_fr.py candidates --base <batch> --work /data/translation/fr
  scripts/tools.sh python3 -I scripts/content_fr.py check --base <batch> --work /data/translation/fr <translations.tsv>...
  scripts/tools.sh python3 -I scripts/content_fr.py build --base <batch> --work /data/translation/fr \\
      --out /data/game/layers/language-fr-YYYY-MM-DD [--typography] <translations.tsv>...
<batch>: a directory that holds client_texts.json (data/game/layers/language-fr-...), or the file itself; or one
that holds client_texts/, one file per dictionary, or that folder itself (with both, a dictionary's own file
replaces what client_texts.json says of it, as on the server).

Subcommands:
  segments    every content text still in English in the batch, one line per key, with its
              context: kind, group (the evolution line of a unit), Spanish and Portuguese of the
              Global, Japanese original (datamine), width of the English in the game's font;
              plus the units (family, gender, element, rarity, skills) and the counts
  candidates  batch TR1: the pieces of the skill descriptions (phrasebook) and the terms
              (glossary), counted, with an official French example from the EU forum when one exists
  check       the checks below on translation files; check.tsv, exit status 1 on an error
  build       the checks, then a new batch: the base plus the translated texts (states chosen with
              --states), optionally the typography; the client texts in the layout of --layout,
              content_fr.tsv, changes.tsv, typography.tsv, check.tsv, REPORT.md, MANIFEST.
              --layout split (default): client_texts/<dictionary>.json and client_texts/server.json, plus
              overlay-import.json, the whole folder in one file for Admin > Overlay > Import;
              --layout single: client_texts.json

The working directory (--work, under data/, never in git):
  segments.tsv, units.tsv, SEGMENTS.md      written by segments
  rules/glossary.tsv, rules/phrasebook.tsv  the terms and skill formulas (batch TR1)
  candidates/                               written by candidates

Translation files (input of check and build), TSV with a header:
  file, key, english, french, state, origin, doubt, note
  state: to_review | reviewed | approved; origin: translated (by a model), revised (by a person),
  wiki (the EU's French as the French fan wiki copied it, scripts/frwiki.py);
  doubt: alternatives or a question (the text stays out of a batch while it is not empty, unless
  its state is reviewed or approved)
Packets (packets, expand): the translators work on <work>/packets/<name>/in/NNN.tsv, one line per
  distinct English text (id, file, key, kind, form, group, context, english, spanish, japanese,
  seed, seed_doubt, hints, keys; view/NNN.tsv is the same without the keys), and write <name>/out/NNN.tsv
  (id, french, note); merge joins that to the packet, checks it and writes <name>/merged/NNN.tsv, a
  translation file; expand then gives each translation to all the keys with the same English and form.
Added keys (check and build --added, repeatable), TSV with a header: file, key, english
  keys no dictionary has (the client shows its own table's text, the Japanese of a JP-only unit
  say): build adds them to the section "added" of the batch, and their translations are checked
  against that English. Their packets: packets --segments (a file with the columns of segments.tsv) --units
  --added; the set then holds its added.tsv, merge reads it, expand takes the same --segments
rules/glossary.tsv: english, french, kind, status, forbidden, source, note
  english: the term, variants separated by " | "; french: the accepted forms, " | ", the first one
  preferred; kind: term | name | keep (stays as in English); status: proposed | approved | rejected;
  forbidden: French forms refused where the English has the term, " | "
rules/phrasebook.tsv: english, french, count, status, example_key, example_english, source, note
  a piece of a skill description in lower case, its numbers written N (same order in the French)

Checks (an error stops build; a warning is listed):
  errors    the English is not the game's; placeholders (%d, <br>, tags, \\n, {0}) not those of
            the English in the same order (the server's rule, internal/forge/client_texts.go);
            spaces at the edges; empty text, "^", line break, NUL, over 4096 bytes; a character
            the game's font lacks; a French text already in the base; numbers (names and
            descriptions: the same values as the English, 1.5 = 1,5 and 1,000 = 1 000); an
            approved glossary term missing (names and descriptions) or a forbidden form
  warnings  numbers and glossary in prose; a phrasebook piece not used; one English translated
            two ways; English words left over; typography (straight quotes, no space before
            ! ? ; :); width over the threshold of its form (name 1.15, description 1.30 times the
            English, measured with the game's font, without kerning)
  --fit     (check, merge) an error on a unit name wider than its sheet's line, or a sphere's short
            description of more than five lines

Typography (build --typography, every French text of the batch, the base included): a
non-breaking space (U+00A0, the font has no U+202F) instead of the space before : ; ! ? %
and inside « »; --apostrophe typographic|straight|keep (default keep). Placeholders are checked
again after it.
"""
import argparse
import collections
import copy
import csv
import hashlib
import json
import re
import struct
import sys
import zipfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import language_fr as lf  # noqa: E402  (the shared rules: scope of rule 5, placeholders, cell rules, numbers)

csv.field_size_limit(1 << 24)

DEFAULT_WORK = Path('/data/translation/fr')
DATAMINE = Path('/data/sources/bravefrontier_data')
GLOBAL_APK = Path('/repo/Brave+Frontier_2.19.6.0_APKPure.apk')
FONT_ENTRY = 'assets/TT_RodinNTLG-EB.ttf'
# The frames that cut a text (--fit), measured on the emulator on 2026-12-24 (data/translation/fr/packets,
# NAMES-WIDTH and SPHERES-HEIGHT): a unit's name on its sheet, in em; the short description of a sphere, in
# lines of 25.92 em of the font that screen uses.
UNIT_NAME_EM = 11.15
SPHERE_FONT_ENTRY = 'assets/Arial Bold.ttf'
SPHERE_LINE_EM = 25.92
SPHERE_LINES = 5
STATES = ('to_review', 'reviewed', 'approved')
ORIGINS = ('translated', 'revised', 'wiki')
NBSP = ' '
# A number slot in the French of the phrasebook: N alone or before a unit ("Nx", "Nk"), never the N of a
# word ("Noël"). In the English of a piece, lower-cased, every N is a slot.
N_SLOT = re.compile(r'(?<![^\W\d_])N(?=[a-z]{0,2}(?![^\W\d_]))')

# ---------------------------------------------------------------- kinds and forms

KIND_FILES = {
    'unit_lore': ('sgtext_unitComments_D',),
    'unit_quotes': ('sgtext_unitComments_S', 'sgtext_unitComments_F', 'sgtext_unitComments_E'),
    'unit_names': ('sgtext_units',),
    'skill_names': ('sgtext_skillName',),
    'skill_descriptions': ('sgtext_SkillDescription',),
    'leader_skills': ('sgtext_leaderSkillName', 'sgtext_leaderSkillDescription'),
    'extra_skills': ('sgtext_extraPassiveSkill_Name', 'sgtext_extraPassiveSkill_DESC', 'sgtext_ExtraPassiveShortName'),
    'sp_enhancements': ('sgtext_FE_SKILL_NAME', 'sgtext_FE_SKILL_DESC'),
    'spheres': ('sgtext_spheresName', 'sgtext_spheresShortDescription', 'sgtext_spheresLongDescription', 'sgtext_LS_SPHERE'),
    'items': ('sgtext_itemMaterialName', 'sgtext_itemMaterialShortDesc', 'sgtext_itemMaterialLongDesc',
              'sgtext_itemConsumableName', 'sgtext_itemConsumableShortDescription',
              'sgtext_itemConsumableLongDescription', 'sgtext_EvoItem', 'sgtext_BOOSTER_ITEM'),
    'story': ('sgtext_ScenarioData', 'sgtext_ScenarioData_Category'),
    'monsters': ('sgtext_monsters',),
}
KIND_ORDER = ('unit_lore', 'skill_names', 'skill_descriptions', 'leader_skills', 'extra_skills', 'sp_enhancements',
              'spheres', 'unit_quotes', 'quests', 'items', 'story', 'unit_names', 'monsters', 'modes')
# Kinds whose descriptions are made of formulas (the phrasebook).
FORMULA_KINDS = ('skill_descriptions', 'leader_skills', 'extra_skills', 'sp_enhancements', 'spheres')
PROSE_FILES = {'sgtext_unitComments_D', 'sgtext_unitComments_S', 'sgtext_unitComments_F', 'sgtext_unitComments_E',
               'sgtext_npc_message', 'sgtext_GRANDMISSION_EVENT', 'sgtext_RaidMissionComment', 'sgtext_missionQuest'}
WIDTH_LIMIT = {'name': 1.15, 'description': 1.30}


def kind_of(file: str, key: str) -> str:
    for kind, files in KIND_FILES.items():
        if file in files:
            return kind
    if file.startswith('sgtext_Dungeons_') or file in ('sgtext_missionQuest', 'sgtext_dungeonKeyDungeon',
                                                       'sgtext_dungeonKeyName') or key.startswith('MST_DUNGEONS_'):
        return 'quests'
    return 'modes'


def form_of(file: str, key: str) -> str:
    """name (a short label in a narrow frame), description, or prose (a sentence someone says or tells)."""
    if file in PROSE_FILES or key.endswith('_COMMENT') or (file == 'sgtext_ScenarioData' and key.endswith('_DESC')):
        return 'prose'
    if file == 'sgtext_FE_SKILL_NAME':
        return 'description'  # the "name" of an SP enhancement is the text of its description
    if re.search(r'_NAME(_S)?$', key) or file in ('sgtext_units', 'sgtext_monsters', 'sgtext_skillName'):
        return 'name'
    return 'description'


def is_content(file: str, key: str, english: str) -> bool:
    """A text this tool translates: outside the scope of rule 5 (interface, help), not a header,
    with at least one letter, not a raw key."""
    if file == 'text_local.csv' or not key or key.lstrip('﻿').startswith(('sgtext_', 'text_')):
        return False
    if lf.scope(file, key) is not None:
        return False
    if not re.search(r'[^\W\d_]', english) or re.fullmatch(r'\s*[A-Z0-9_]+_[A-Z0-9_]+\s*', english):
        return False
    return True


# ---------------------------------------------------------------- TSV

def read_tsv(path: Path) -> list[dict]:
    with open(path, encoding='utf-8-sig', newline='') as fh:
        return [{k: (v or '') for k, v in r.items() if k is not None} for r in csv.DictReader(fh, dialect='excel-tab')]


def write_tsv(path: Path, header: list[str], rows) -> int:
    path.parent.mkdir(parents=True, exist_ok=True)
    n = 0
    with open(path, 'w', encoding='utf-8', newline='') as fh:
        w = csv.writer(fh, dialect='excel-tab', lineterminator='\n')
        w.writerow(header)
        for r in rows:
            w.writerow(r)
            n += 1
    return n


def split_bar(v: str) -> list[str]:
    return [x.strip() for x in (v or '').split('|') if x.strip()]


# ---------------------------------------------------------------- the game's font

class Font:
    """Advance widths of the game's font (TT_RodinNTLG-EB.ttf of the Global APK): cmap of format 4
    or 12, hmtx; no kerning."""

    def __init__(self, data: bytes):
        tables = {}
        for i in range(struct.unpack('>H', data[4:6])[0]):
            tag, _, off, length = struct.unpack('>4sIII', data[12 + 16 * i:28 + 16 * i])
            tables[tag.decode('latin-1')] = off
        self.em = struct.unpack('>H', data[tables['head'] + 18:tables['head'] + 20])[0]
        n_metrics = struct.unpack('>H', data[tables['hhea'] + 34:tables['hhea'] + 36])[0]
        h = tables['hmtx']
        self.advances = [struct.unpack('>H', data[h + 4 * i:h + 4 * i + 2])[0] for i in range(n_metrics)]
        self.cmap = self.read_cmap(data, tables['cmap'])

    @staticmethod
    def read_cmap(data: bytes, base: int) -> dict[int, int]:
        subtables = {}
        for i in range(struct.unpack('>H', data[base + 2:base + 4])[0]):
            pid, eid, off = struct.unpack('>HHI', data[base + 4 + 8 * i:base + 12 + 8 * i])
            subtables[(pid, eid)] = base + off
        for wanted in ((3, 10), (0, 4), (3, 1), (0, 3)):
            off = subtables.get(wanted)
            if off is None:
                continue
            fmt = struct.unpack('>H', data[off:off + 2])[0]
            out = {}
            if fmt == 12:
                for i in range(struct.unpack('>I', data[off + 12:off + 16])[0]):
                    start, end, glyph = struct.unpack('>III', data[off + 16 + 12 * i:off + 28 + 12 * i])
                    for c in range(start, end + 1):
                        out[c] = glyph + c - start
                return out
            if fmt == 4:
                segx2 = struct.unpack('>H', data[off + 6:off + 8])[0]
                seg = segx2 // 2
                ends = struct.unpack(f'>{seg}H', data[off + 14:off + 14 + segx2])
                p = off + 16 + segx2
                starts = struct.unpack(f'>{seg}H', data[p:p + segx2])
                deltas = struct.unpack(f'>{seg}h', data[p + segx2:p + 2 * segx2])
                ro = p + 2 * segx2
                ranges = struct.unpack(f'>{seg}H', data[ro:ro + segx2])
                for i in range(seg):
                    for c in range(starts[i], ends[i] + 1):
                        if c == 0xFFFF:
                            continue
                        if ranges[i] == 0:
                            g = (c + deltas[i]) & 0xFFFF
                        else:
                            q = ro + 2 * i + ranges[i] + 2 * (c - starts[i])
                            g = struct.unpack('>H', data[q:q + 2])[0]
                            g = (g + deltas[i]) & 0xFFFF if g else 0
                        if g:
                            out[c] = g
                return out
        raise SystemExit('font: no Unicode cmap of format 4 or 12')

    def has(self, ch: str) -> bool:
        return ord(ch) in self.cmap

    def width(self, text: str) -> float:
        """Width in em of a line."""
        last = len(self.advances) - 1
        return sum(self.advances[min(self.cmap.get(ord(c), 0), last)] for c in text) / self.em


def load_font(apk: Path, entry: str = FONT_ENTRY) -> Font:
    with zipfile.ZipFile(apk) as z:
        return Font(z.read(entry))


def wrapped_lines(font: Font, text: str, width: float) -> int:
    """Lines of a text in a frame, cut at its spaces (a no-break space does not cut)."""
    n = 0
    for para in re.sub(r'<br\s*/?>', '\n', text, flags=re.I).split('\n'):
        current = ''
        for word in para.split(' '):
            longer = f'{current} {word}' if current else word
            if current and font.width(longer) > width:
                n += 1
                longer = word
            current = longer
        n += 1
    return n


def fit_problems(rows: dict, font: Font, sphere_font: Font) -> list[tuple]:
    """--fit: the texts that leave their frame, measured with the typography the build writes."""
    out = []
    for (file, key), r in sorted(rows.items()):
        fr = typography(r['french'], 'straight')
        detail = ''
        if file == 'sgtext_units' and font.width(fr) > UNIT_NAME_EM:
            detail = f'{font.width(fr):.2f} em, at most {UNIT_NAME_EM}'
        elif file in ('sgtext_spheresShortDescription', 'sgtext_LS_SPHERE') and key.endswith('_SHORTDESCRIPTION'):
            n = wrapped_lines(sphere_font, fr, SPHERE_LINE_EM)
            if n > SPHERE_LINES:
                detail = f'{n} lines, at most {SPHERE_LINES}'
        if detail:
            out.append(('error', 'fit', file, key, r['english'], r['french'], detail))
    return out


PRINTF = re.compile(r'%(?:[0-9]+\$)?[-+#0]*[0-9]*(?:\.[0-9]+)?(?:hh|h|ll|l|z)?[diouxXfFeEgGcsp@]|\{[0-9]+\}')
TAG = re.compile(r'<[^<>\n]{1,80}>')


def shown_lines(text: str) -> list[str]:
    """The lines the player sees: <br> and a literal \\n break the line, tags are removed, a
    placeholder counts as two digits."""
    t = re.sub(r'<br\s*/?>', '\n', text, flags=re.I).replace('\\n', '\n')
    t = TAG.sub('', t).replace('%%', '%')
    return PRINTF.sub('00', t).split('\n')


def text_width(font: Font, text: str) -> float:
    return sum(font.width(line) for line in shown_lines(text))


# ---------------------------------------------------------------- the batch in service

SECTIONS = ('texts', 'added', 'english')  # of a dictionary, in client_texts.json and in its own file

class Base:
    """A batch: its French texts, its added keys and replaced English. One client_texts.json, or one
    file per dictionary in client_texts/; with both, a dictionary's own file replaces everything the
    single file says of it, and server.json its server texts (internal/forge/client_texts_files.go)."""

    def __init__(self, path: Path):
        self.path = path
        single, folder = path, None
        if path.is_dir():
            single, folder = path / 'client_texts.json', path / 'client_texts'
            if not single.exists() and not folder.is_dir():
                folder = path  # the folder itself
        self.files: list[Path] = []  # every file read
        self.doc = {'format': 1, 'language': 'fr'}
        if single.exists() or folder is None:
            self.files.append(single)
            self.doc = json.loads(single.read_bytes())
            if self.doc.get('format') != 1 or self.doc.get('language') != 'fr':
                raise SystemExit(f'{single}: not a French client_texts.json of format 1')
        own = sorted(p for p in folder.glob('*.json') if not p.name.startswith('.')) if folder is not None and folder.is_dir() else []
        for p in own:
            self.files.append(p)
            self._own_file(p)
        if not self.files:
            raise SystemExit(f'{path}: neither client_texts.json nor client_texts/')
        if not own:
            self.path = single
        # One file: its sha256; several: that of the list of theirs.
        self.sha256 = lf.sha256(single.read_bytes() if not own else
                                ''.join(f'{lf.sha256(p.read_bytes())}  {p.name}\n' for p in self.files).encode('utf-8'))
        self.texts: dict[str, dict[str, str]] = self.doc.get('texts', {})
        self.added: dict[str, dict[str, str]] = self.doc.get('added', {})
        self.english: dict[str, dict[str, str]] = self.doc.get('english', {})

    def _own_file(self, p: Path) -> None:
        d = json.loads(p.read_bytes())
        if d.get('format') != 2 or d.get('language') != 'fr':
            raise SystemExit(f'{p}: not a French file of format 2')
        if p.name == 'server.json':
            if set(d) - {'format', 'language', 'server'}:
                raise SystemExit(f'{p}: only the section "server" goes there')
            self.doc['server'] = d.get('server', {})
            return
        if not re.fullmatch(r'sgtext_[A-Za-z0-9_]+', p.stem) or d.get('dictionary') != p.stem \
                or set(d) - {'format', 'language', 'dictionary', *SECTIONS}:
            raise SystemExit(f'{p}: not the file of a dictionary (sgtext_<name>.json, "dictionary" the same name)')
        for section in SECTIONS:
            self.doc.setdefault(section, {}).pop(p.stem, None)
            if d.get(section):
                self.doc[section][p.stem] = d[section]

    def french(self, file: str, key: str):
        return self.texts.get(file, {}).get(key)

    def translated(self, file: str, key: str, english: str):
        """The base's French, None when it is only the English again (an official forum text that
        kept the English name, say): such a key is still to translate, and a translation replaces it."""
        fr = self.french(file, key)
        return None if fr is not None and fr.strip() == english.strip() else fr


class Game:
    """The 103 dictionaries of the Global client, read through the batch: the English of each key
    (the "english" section of the batch replaces it), the added keys, the Spanish and Portuguese."""

    def __init__(self, sgtext: Path, base: Base):
        self.dictionaries = lf.read_sgtext(sgtext)
        self.english: dict[tuple[str, str], str] = {}
        self.others: dict[tuple[str, str], tuple[str, str]] = {}  # (Spanish, Portuguese) when not the English
        self.order: list[tuple[str, str]] = []
        for file, d in self.dictionaries.items():
            seen = set()
            for line in d.lines:
                fields = line.rstrip('\r').split('^')
                if len(fields) < 2 or fields[0] in seen:
                    continue
                key = fields[0]
                seen.add(key)
                en = base.english.get(file, {}).get(key, fields[1])
                self.english[(file, key)] = en
                self.order.append((file, key))
                es = fields[5] if len(fields) > 5 else ''
                pt = fields[6] if len(fields) > 6 else ''
                self.others[(file, key)] = (es if es.strip() and es != fields[1] else '',
                                            pt if pt.strip() and pt != fields[1] else '')
        for file, keys in base.added.items():
            for key, en in keys.items():
                if (file, key) not in self.english:
                    self.english[(file, key)] = en
                    self.order.append((file, key))
                    self.others[(file, key)] = ('', '')


ADDED_KEY = re.compile(r'^[A-Za-z0-9_]+$')
MAX_ADDED = 20000  # kMaxClientAdded of internal/forge/client_texts.go
# The upload cap of the admin without client_texts.json (MaxImport of internal/overlay), and the kind of
# document it imports (Envelope of internal/overlay/transfer.go).
MAX_IMPORT = 16 << 20


def read_added(paths: list[Path], game: Game) -> dict[tuple[str, str], str]:
    """Keys no dictionary has, with their English (--added: columns file, key, english): the batch adds
    them (section "added" of X13), and a translation of them is checked against that English. Their
    text otherwise comes from the client's own tables (the Japanese of a JP-only unit, say)."""
    out: dict[tuple[str, str], str] = {}
    for p in paths:
        for r in read_tsv(p):
            file, key, en = r.get('file', ''), r.get('key', ''), r.get('english', '')
            where = f'{p}: {file} {key}'
            if not file.startswith('sgtext_') or file not in game.dictionaries:
                raise SystemExit(f'{where}: not a dictionary of the client')
            if not ADDED_KEY.match(key):
                raise SystemExit(f'{where}: an added key is made of letters, digits and _')
            if (file, key) in game.english:
                raise SystemExit(f'{where}: the key exists already (dictionary or added by the base)')
            if (file, key) in out:
                raise SystemExit(f'{where}: given twice')
            if not en or en != en.strip() or any(c in en for c in '^\r\n\t\x00') or len(en.encode('utf-8')) > 4096:
                raise SystemExit(f'{where}: the English must be one line, without ^ or edge spaces, at most 4096 bytes')
            out[(file, key)] = en
    for (file, key), en in out.items():
        game.english[(file, key)] = en
        game.order.append((file, key))
        game.others[(file, key)] = ('', '')
    return out


# ---------------------------------------------------------------- context from the datamine

KEY_ID = re.compile(r'^MST_(UNIT|UNITCOMMENT|SKILLS|LEADERSKILLS|EXTRAPASSIVESKILL|FE_SKILLS)_(\d+)_')


class Datamine:
    """Units, evolution lines, skills and Japanese texts of bravefrontier_data (Global and jp/)."""

    def __init__(self, root: Path):
        def load(rel):
            p = root / rel
            return json.load(open(p, encoding='utf-8')) if p.exists() else {}

        info, jp, evo, fe, jp_fe = (load('info.json'), load('jp/info.json'), load('evo_list.json'),
                                    load('feskills.json'), load('jp/feskills.json'))
        self.units: dict[str, dict] = {}
        self.owners: dict[tuple[str, str], list[str]] = collections.defaultdict(list)
        self.japanese: dict[tuple[str, str, str], str] = {}  # (prefix, id, NAME|DESCRIPTION) -> text
        fields = {'bb': 'SKILLS', 'sbb': 'SKILLS', 'ubb': 'SKILLS', 'leader skill': 'LEADERSKILLS',
                  'extra skill': 'EXTRAPASSIVESKILL'}
        for uid, u in info.items():
            skills = {}
            for f, prefix in fields.items():
                if isinstance(u.get(f), dict) and u[f].get('id'):
                    sid = str(u[f]['id'])
                    skills[f] = sid
                    self.owners[(prefix, sid)].append(uid)
            self.units[uid] = {'name': u.get('name', ''), 'gender': u.get('gender', ''), 'element': u.get('element', ''),
                               'rarity': u.get('rarity', ''), 'skills': skills, 'name_ja': ''}
        for uid, entry in fe.items():
            for s in entry.get('skills', []):
                sid = str(s.get('id') or s.get('skill', {}).get('id', ''))
                if sid:
                    self.owners[('FE_SKILLS', sid)].append(uid)
        for uid, u in jp.items():
            if uid in self.units:
                self.units[uid]['name_ja'] = u.get('name', '')
            self.japanese[('UNIT', uid, 'NAME')] = u.get('name', '')
            for f, prefix in fields.items():
                if isinstance(u.get(f), dict) and u[f].get('id'):
                    sid = str(u[f]['id'])
                    self.japanese.setdefault((prefix, sid, 'NAME'), u[f].get('name', ''))
                    self.japanese.setdefault((prefix, sid, 'DESCRIPTION'), u[f].get('desc', ''))
        for entry in jp_fe.values():
            for s in entry.get('skills', []):
                sk = s.get('skill', {})
                sid = str(s.get('id') or sk.get('id', ''))
                if sid:
                    self.japanese.setdefault(('FE_SKILLS', sid, 'NAME'), sk.get('name', ''))
                    self.japanese.setdefault(('FE_SKILLS', sid, 'DESC'), sk.get('desc', ''))
        # evolution lines: union of each unit with what it evolves into
        parent: dict[str, str] = {}

        def find(x):
            parent.setdefault(x, x)
            while parent[x] != x:
                parent[x] = parent[parent[x]]
                x = parent[x]
            return x

        for uid, e in evo.items():
            nxt = e.get('evo', {}).get('id')
            if nxt:
                a, b = find(str(uid)), find(str(nxt))
                if a != b:
                    lo, hi = sorted((a, b), key=int)
                    parent[hi] = lo
        self.family = {uid: find(uid) for uid in set(self.units) | set(parent)}

    def family_of(self, uid: str) -> str:
        return self.family.get(uid, uid)

    def unit_of_key(self, key: str):
        """The unit a key belongs to (the lowest id when units of one evolution line share it), or
        None (no unit, or units of several lines: a shared skill)."""
        m = KEY_ID.match(key)
        if not m:
            return None
        prefix, ident = m.group(1), m.group(2)
        if prefix in ('UNIT', 'UNITCOMMENT'):
            return ident
        owners = self.owners.get((prefix, ident))
        if not owners or len({self.family_of(o) for o in owners}) > 1:
            return None
        return min(owners, key=int)

    def japanese_of(self, key: str) -> str:
        m = KEY_ID.match(key)
        if not m:
            return ''
        prefix, ident = m.group(1), m.group(2)
        field = key[m.end():]
        if prefix == 'UNIT' and field == 'NAME':
            return self.japanese.get(('UNIT', ident, 'NAME'), '')
        if field in ('NAME', 'DESCRIPTION', 'DESC'):
            return self.japanese.get((prefix, ident, field), '')
        return ''


# ---------------------------------------------------------------- numbers, words, pieces

def values(text: str, fr: bool) -> list[float]:
    if not fr:
        # a few English texts group thousands with a space ("10 000"), as French does
        text = re.sub(r'(?<=\d) (?=\d{3}(?!\d))', '', text)
    # the point of an abbreviation is not a decimal point: "Lv.1" is level 1, not 0.1
    text = re.sub(r'(?<=[^\W\d_])\.(?=\d)', '. ', text)
    return sorted(n[0] for n in lf.numbers(text, fr))


def fr_norm(t: str, fold: bool = True) -> str:
    t = re.sub(r'\s+', ' ', t.replace(NBSP, ' ').replace(' ', ' ').replace('’', "'")).strip()
    return t.casefold() if fold else t


LOWER_WORD = re.compile(r"(?<![\w'’])[a-z]{4,}(?![\w'’])")
# After ", " these words continue a list ("boosts Atk, max HP"); any other lower-case word or a
# digit starts a new piece.
LIST_WORDS = {'max', 'critical', 'spark', 'elemental', 'and', 'hp', 'atk', 'def', 'rec', 'bb', 'sbb', 'ubb', 'or'}


def pieces(text: str) -> list[str]:
    """The pieces of a skill description: cut at " & ", "<br>", ". ", and at ", " when a new clause
    starts; numbers written N, lower case."""
    out = []
    for chunk in re.split(r'\s*&\s*|\s*<br>\s*|\.\s+|\\n', text):
        parts = re.split(r',\s+(?=[a-z0-9+-])', chunk)
        merged = []
        for p in parts:
            first = re.match(r'[a-z]+', p)
            if merged and first and first.group(0) in LIST_WORDS:
                merged[-1] += ', ' + p
            else:
                merged.append(p)
        for p in merged:
            n = normalize_piece(p)
            # a parenthesis and a closing duration are pieces of their own: "(damage relative to
            # remaining hp)", "for N turns" (French: "pendant N tours")
            extra = []
            m = re.search(r'\s*\(([^()]*)\)$', n)
            if m:
                extra.append('(' + m.group(1).strip() + ')')
                n = n[:m.start()]
            m = re.search(r'\s+(for N turns?|each turn for N turns?)$', n)
            if m and m.start() > 0:
                extra.insert(0, m.group(1))
                n = n[:m.start()]
            for x in [n] + extra:
                if re.search(r'[a-z]', x):
                    out.append(x)
    return out


def normalize_piece(p: str) -> str:
    p = re.sub(r'\d+(?:[.,]\d+)*', 'N', p.casefold())
    return re.sub(r'\s+', ' ', p).strip(' .,;:')


def french_number(raw: str) -> str:
    """An English number written the French way: 1.5 -> 1,5; 1,000 -> 1 000 (non-breaking space)."""
    integer, _, dec = raw.replace(',', '').partition('.')
    groups = []
    while len(integer) > 3:
        groups.insert(0, integer[-3:])
        integer = integer[:-3]
    out = NBSP.join([integer] + groups)
    return out + (',' + dec if dec else '')


# ---------------------------------------------------------------- rules (glossary, phrasebook)

CASED_TERMS = {'Weak', 'Sick', 'Light', 'Dark', 'Fire', 'Water', 'Earth', 'Thunder'}


class Term:
    def __init__(self, r: dict):
        self.english = split_bar(r.get('english', ''))
        self.french = split_bar(r.get('french', ''))
        self.forbidden = split_bar(r.get('forbidden', ''))
        self.kind = (r.get('kind') or 'term').strip()
        self.status = (r.get('status') or 'proposed').strip()
        if self.kind == 'keep' and not self.french:
            self.french = list(self.english)
        # an ailment or an element whose name is also an everyday word is looked for with its capital:
        # "Injury, Weak, Sick" is the ailment, "weak elements" is not
        cased = any(v in CASED_TERMS for v in self.english)
        self.en_re = re.compile('|'.join(r'(?<!\w)' + re.escape(v) + r'(?!\w)' for v in self.english),
                                0 if cased else re.I) if self.english else None
        self.fr_res = [re.compile(r'(?<!\w)' + re.escape(fr_norm(v)) + r'(?!\w)') for v in self.french]
        # a forbidden form that differs from the right one only by case ("de la Veda" for "de La
        # Veda") is looked for with its case
        folded = [fr_norm(v) for v in self.french]
        self.forbidden_res = [(v, re.compile(r'(?<!\w)' + re.escape(fr_norm(v, not exact)) + r'(?!\w)'), exact)
                              for v in self.forbidden for exact in [any(fr_norm(v) in f or f in fr_norm(v) for f in folded)]]


class Rules:
    def __init__(self, work: Path):
        g = work / 'rules' / 'glossary.tsv'
        p = work / 'rules' / 'phrasebook.tsv'
        self.terms = [Term(r) for r in read_tsv(g)] if g.exists() else []
        self.phrases: dict[str, tuple[str, re.Pattern]] = {}  # piece -> (French, what to look for in the French)
        if p.exists():
            for r in read_tsv(p):
                if r.get('status', '').strip() == 'approved' and r.get('french', '').strip():
                    fr = r['french'].strip()
                    parts = [re.escape(re.sub(r'\s+', ' ', x.replace(NBSP, ' ').replace('’', "'")).casefold())
                             for x in N_SLOT.split(fr)]
                    rx = re.compile(r'\d[\d ,.]*'.join(parts).strip())
                    # N stands for a number: protect it from the lower-casing of normalize_piece
                    self.phrases[normalize_piece(r['english'].replace('N', '0'))] = (fr, rx)
        self.vocabulary: set[str] = set()
        for t in self.terms:
            for v in t.french:
                self.vocabulary.update(w.casefold() for w in re.findall(r'[^\W\d_]+', v))
        for v, _ in self.phrases.values():
            self.vocabulary.update(w.casefold() for w in re.findall(r'[^\W\d_]+', v))


# ---------------------------------------------------------------- translations and checks

def read_translations(paths: list[Path]) -> dict[tuple[str, str], dict]:
    out: dict[tuple[str, str], dict] = {}
    for path in paths:
        for n, r in enumerate(read_tsv(path), 2):
            for col in ('file', 'key', 'english', 'french', 'state'):
                if col not in r:
                    raise SystemExit(f'{path}: column "{col}" missing')
            r = dict(r, source=f'{path.name}:{n}')
            if r['state'] not in STATES:
                raise SystemExit(f'{path}:{n}: state "{r["state"]}" ({" | ".join(STATES)} expected)')
            if r.get('origin', 'translated') not in ORIGINS:
                raise SystemExit(f'{path}:{n}: origin "{r.get("origin")}" ({" | ".join(ORIGINS)} expected)')
            k = (r['file'], r['key'])
            if k in out and out[k]['french'] != r['french']:
                raise SystemExit(f'{k[0]} {k[1]}: two French texts ({out[k]["source"]}, {r["source"]})')
            out[k] = r
    return out


class Checker:
    def __init__(self, game: Game, base: Base, rules: Rules, font: Font):
        self.game, self.base, self.rules, self.font = game, base, rules, font
        # French words: those of the rules, and those of the base's texts that their own English does
        # not have (an English word left in a text of the base is not French)
        # English words: the lower-case words of the game's English texts
        self.english_words = set()
        for en in set(game.english.values()):
            self.english_words.update(LOWER_WORD.findall(en))
        self.vocabulary = set(rules.vocabulary)
        for file, keys in base.texts.items():
            for key, fr in keys.items():
                en_words = {w.casefold() for w in re.findall(r'[^\W\d_]+', game.english.get((file, key), ''))}
                self.vocabulary.update(w.casefold() for w in re.findall(r'[^\W\d_]+', fr) if w.casefold() not in en_words)

    def check(self, r: dict) -> list[tuple[str, str, str]]:
        """(level, check, detail) for one translation."""
        out = []
        file, key, fr = r['file'], r['key'], r['french']
        en = self.game.english.get((file, key))
        if en is None:
            return [('error', 'key', 'key missing from the game files and from the base\'s added keys')]
        if r['english'] != en:
            out.append(('error', 'english', 'English differs from the game\'s: ' + en[:120]))
        if not is_content(file, key, en):
            out.append(('error', 'scope', 'not a content text (interface or help: scripts/language_fr.py)'))
        if self.base.translated(file, key, en) is not None:
            out.append(('error', 'base', 'the base already has a French text: ' + self.base.french(file, key)[:120]))
        problem = lf.default(fr)
        if problem:
            return out + [('error', 'cell', problem)]
        if lf.size_templates(fr) != lf.size_templates(en):
            out.append(('error', 'placeholders', f'{lf.size_templates(fr)} instead of {lf.size_templates(en)}'))
        if lf.edge_spaces(fr) != lf.edge_spaces(en):
            out.append(('error', 'edges', 'spaces at the edges differ from the English'))
        missing = sorted({c for c in fr if not self.font.has(c)})
        if missing:
            out.append(('error', 'font', 'characters the game font lacks: ' + ' '.join(f'U+{ord(c):04X}' for c in missing)))
        form = form_of(file, key)
        level = 'warning' if form == 'prose' else 'error'
        if values(fr, True) != values(en, False):
            out.append((level, 'numbers', f'{values(fr, True)} instead of {values(en, False)}'))
        nfr, cfr = fr_norm(fr), fr_norm(fr, False)
        for t in self.rules.terms:
            if t.status == 'rejected':
                continue
            # a forbidden form is refused where the English has the term ("Noel" is not "Noël",
            # but Christmas is)
            for v, rx, exact in (t.forbidden_res if t.en_re is None or t.en_re.search(en) else ()):
                if rx.search(cfr if exact else nfr):
                    out.append(('error', 'glossary', f'forbidden form "{v}"'))
            if t.status == 'approved' and t.en_re is not None and t.en_re.search(en) and t.fr_res \
                    and not any(rx.search(nfr) for rx in t.fr_res):
                # an official text (the EU's, by way of the fan wiki) may name things its own way; a
                # common word of the game ("Thunder", "Sick") is imposed in the formulas only: a name
                # ("Foudroyant Eze") or a sentence ("you start feeling sick") says it as French does
                formula = kind_of(file, key) in FORMULA_KINDS and form == 'description'
                soft = r.get('origin') == 'wiki' or (t.kind not in ('name', 'keep') and not formula)
                out.append(('warning' if soft else level, 'glossary',
                            f'"{t.english[0]}" calls for "{" | ".join(t.french)}"'))
        if kind_of(file, key) in FORMULA_KINDS and self.rules.phrases:
            for p in sorted(set(pieces(en))):
                want = self.rules.phrases.get(p)
                if want and not want[1].search(nfr):
                    out.append(('warning', 'phrasebook', f'"{p}" calls for "{want[0]}"'))
        left = sorted({w for w in LOWER_WORD.findall(fr) if w in self.english_words and w not in self.vocabulary})
        if left:
            out.append(('warning', 'english_left', ' '.join(left[:8])))
        if '"' in fr:
            out.append(('warning', 'typography', 'straight double quotes (« » in French)'))
        if re.search(r'[^\W\d_][!?;]|[^\W\d_]:(?!//)', fr):
            out.append(('warning', 'typography', 'no space before ! ? ; :'))
        if form in WIDTH_LIMIT:
            we = text_width(self.font, en)
            if we and text_width(self.font, fr) > WIDTH_LIMIT[form] * we:
                out.append(('warning', 'width', f'{text_width(self.font, fr) / we:.2f} times the English ({form})'))
        return out

    def consistency(self, rows: dict) -> list[tuple]:
        """One English translated two ways (same form), among the translations and the base."""
        seen = collections.defaultdict(lambda: collections.defaultdict(list))
        for file, keys in self.base.texts.items():
            for key, fr in keys.items():
                en = self.game.english.get((file, key))
                if en is not None and is_content(file, key, en):
                    seen[(form_of(file, key), en)][fr_norm(fr)].append(f'{key} (base)')
        for (file, key), r in rows.items():
            seen[(form_of(file, key), r['english'])][fr_norm(r['french'])].append(key)
        out = []
        for (form, en), variants in seen.items():
            if len(variants) > 1:
                detail = ' / '.join(f'"{v}" ({", ".join(ks[:3])}{"…" if len(ks) > 3 else ""})' for v, ks in variants.items())
                for (file, key), r in rows.items():
                    if r['english'] == en and form_of(file, key) == form:
                        out.append(('warning', 'consistency', file, key, en, r['french'], detail[:400]))
        return out


def run_checks(checker: Checker, rows: dict) -> list[tuple]:
    found = []
    for (file, key), r in sorted(rows.items()):
        for level, check, detail in checker.check(r):
            found.append((level, check, file, key, r['english'], r['french'], detail))
    found += checker.consistency(rows)
    return found


# ---------------------------------------------------------------- typography

def typography(text: str, apostrophe: str) -> str:
    t = re.sub(r' ([:;!?»])', NBSP + r'\1', text)
    t = t.replace('« ', '«' + NBSP)
    # "50 %" but not a printf placeholder after a number ("10 %d", "3 %1$s").
    t = re.sub(r'(\d) %(?![0-9]*\$|[-+#0-9.]*[diouxXfFeEgGcsp@])', r'\1' + NBSP + '%', t)
    if apostrophe == 'typographic':
        t = re.sub(r"(?<=[^\W\d_])'(?=[^\W\d_])", '’', t)
    elif apostrophe == 'straight':
        t = t.replace('’', "'")
    return t


# ---------------------------------------------------------------- subcommands

def common(ap):
    ap.add_argument('--base', type=Path, required=True, help='the batch in service (a directory with client_texts.json or client_texts/, or the file)')
    ap.add_argument('--work', type=Path, default=DEFAULT_WORK, help='working directory (under data/)')
    ap.add_argument('--sgtext', type=Path, default=Path('/data/game/assets/content/sgtext'))
    ap.add_argument('--global-apk', type=Path, default=GLOBAL_APK)


def cmd_segments(args) -> int:
    base = Base(args.base)
    game = Game(args.sgtext, base)
    dm = Datamine(args.datamine)
    font = load_font(args.global_apk)
    rows, by_english = [], collections.Counter()
    for file, key in game.order:
        en = game.english[(file, key)]
        if base.translated(file, key, en) is not None or not is_content(file, key, en):
            continue
        by_english[en] += 1
        rows.append((file, key, en))
    seg_rows, units_used = [], set()
    stats = collections.defaultdict(lambda: {'keys': 0, 'texts': set(), 'words': 0, 'chars': 0, 'es': 0, 'ja': 0})
    for file, key, en in rows:
        kind = kind_of(file, key)
        uid = dm.unit_of_key(key)
        group = f'unit:{dm.family_of(uid)}' if uid else f'file:{file}'
        if uid:
            units_used.add(uid)
        es, pt = game.others[(file, key)]
        ja = dm.japanese_of(key)
        words = len(re.findall(r'\w+', en))
        s = stats[kind]
        s['keys'] += 1
        if en not in s['texts']:
            s['texts'].add(en)
            s['words'] += words
            s['chars'] += len(en)
            s['es'] += bool(es)
            s['ja'] += bool(ja)
        seg_rows.append((file, key, kind, form_of(file, key), group, en, es, pt, ja,
                         f'{text_width(font, en):.2f}', words, by_english[en]))
    seg_rows.sort(key=lambda r: (KIND_ORDER.index(r[2]), r[4], r[0], r[1]))
    n = write_tsv(args.work / 'segments.tsv', ['file', 'key', 'kind', 'form', 'group', 'english', 'spanish', 'portuguese',
                                                 'japanese', 'width_en', 'words', 'same_english'], seg_rows)
    unit_rows = []
    for uid in sorted(units_used | set(dm.units), key=int):
        u = dm.units.get(uid, {})
        sk = u.get('skills', {})
        unit_rows.append((uid, dm.family_of(uid), u.get('name', ''), u.get('gender', ''), u.get('element', ''),
                          u.get('rarity', ''), u.get('name_ja', ''), sk.get('bb', ''), sk.get('sbb', ''), sk.get('ubb', ''),
                          sk.get('leader skill', ''), sk.get('extra skill', '')))
    write_tsv(args.work / 'units.tsv', ['unit', 'family', 'name', 'gender', 'element', 'rarity', 'name_ja', 'bb', 'sbb',
                                        'ubb', 'leader_skill', 'extra_skill'], unit_rows)
    total_texts = len({en for _, _, en in rows})
    L = ['# Content still in English', '',
         f'Written by `scripts/content_fr.py segments` from `{base.path}` (sha256 {base.sha256[:12]}…).', '',
         '| Kind | Keys | Distinct texts | Words | Characters | With Spanish | With Japanese |',
         '|---|---|---|---|---|---|---|']
    for kind in KIND_ORDER:
        s = stats.get(kind)
        if s:
            t = len(s['texts'])
            L.append(f'| {kind} | {s["keys"]} | {t} | {s["words"]} | {s["chars"]} | {s["es"] * 100 // max(t, 1)} % | '
                     f'{s["ja"] * 100 // max(t, 1)} % |')
    L += [f'| **total** | **{n}** | **{total_texts}** (distinct over all kinds) | '
          f'**{sum(s["words"] for s in stats.values())}** | **{sum(s["chars"] for s in stats.values())}** | | |', '',
          f'Units in the datamine: {len(dm.units)}; units with a key here: {len(units_used)}; '
          f'evolution lines: {len(set(dm.family.values()))}.']
    (args.work / 'SEGMENTS.md').write_text('\n'.join(L) + '\n', encoding='utf-8')
    print(f'segments: {n} keys, {total_texts} distinct texts; units.tsv: {len(unit_rows)} units')
    return 0


def cmd_candidates(args) -> int:
    base = Base(args.base)
    game = Game(args.sgtext, base)
    out = args.work / 'candidates'
    # The base's French of the content keys: the official texts of the EU forum (batch B2), aligned
    # with today's English (the interface and the help are not content).
    official = []  # (English, French, file, key)
    for file, keys in base.texts.items():
        for key, fr in keys.items():
            en = game.english.get((file, key))
            if en and is_content(file, key, en):
                official.append((en, fr, file, key))
    # 1. phrasebook: the pieces of the descriptions of the formula kinds (every text, translated or not)
    piece_texts = collections.defaultdict(set)
    piece_kinds = collections.defaultdict(set)
    example = {}
    texts = set()
    for (file, key), en in game.english.items():
        kind = kind_of(file, key)
        if kind not in FORMULA_KINDS or form_of(file, key) == 'name' or not is_content(file, key, en):
            continue
        if file == 'sgtext_FE_SKILL_NAME':
            continue  # the same text as its description
        texts.add(en)
        for p in pieces(en):
            piece_texts[p].add(en)
            piece_kinds[p].add(kind)
            example.setdefault(p, (key, en, game.others[(file, key)][0]))
    official_by_piece = {}
    for en, fr, file, key in official:
        if kind_of(file, key) not in FORMULA_KINDS or form_of(file, key) == 'name':
            continue
        for p in pieces(en):
            official_by_piece.setdefault(p, (key, en, fr))
    ranked = sorted(piece_texts, key=lambda p: (-len(piece_texts[p]), p))
    total_occ = sum(len(v) for v in piece_texts.values())
    rows, acc = [], 0
    for rank, p in enumerate(ranked, 1):
        acc += len(piece_texts[p])
        key, en, es = example[p]
        ok, oen, ofr = official_by_piece.get(p, ('', '', ''))
        rows.append((rank, p, len(piece_texts[p]), f'{acc * 100 / total_occ:.1f}', ','.join(sorted(piece_kinds[p])),
                     key, en, es, ok, oen, ofr))
    write_tsv(out / 'phrasebook.tsv', ['rank', 'english', 'texts', 'coverage_pct', 'kinds', 'example_key', 'example_english',
                                       'example_spanish', 'official_key', 'official_english', 'official_french'], rows)
    cover = {n: sum(len(piece_texts[p]) for p in ranked[:n]) * 100 / total_occ for n in (100, 300, 1000, 1500, 3000)}
    # 2. glossary: capitalised phrases of the content, and frequent word groups of the descriptions
    cap = re.compile(r"(?<![\w'])(?:[A-Z][\w'’-]*(?:\s+(?:of|the|de|du|des|la|le|and|von|van)?\s*[A-Z][\w'’-]*)*)")
    stop = {'The', 'A', 'An', 'This', 'That', 'These', 'Those', 'When', 'If', 'In', 'On', 'At', 'For', 'With', 'But', 'And',
            'Or', 'As', 'It', 'He', 'She', 'They', 'We', 'You', 'I', 'His', 'Her', 'Their', 'My', 'Your', 'Our', 'Its',
            'After', 'Before', 'Though', 'Although', 'However', 'While', 'Once', 'Even', 'Not', 'No', 'Yes', 'What',
            'Who', 'Why', 'How', 'Where', 'There', 'Then', 'So', 'All', 'Each', 'Some', 'One', 'Upon', 'From', 'To',
            'By', 'Only', 'Now', 'Still', 'Also', 'Such', 'Despite', 'Since', 'Because', 'Unlike', 'During', 'Later'}
    term_texts = collections.defaultdict(set)
    term_kinds = collections.defaultdict(set)
    term_example = {}
    distinct = {}
    for (file, key), en in game.english.items():
        if not is_content(file, key, en):
            continue
        distinct.setdefault(en, (file, key))
    for en, (file, key) in distinct.items():
        kind = kind_of(file, key)
        plain = TAG.sub(' ', en.replace('<br>', ' . '))
        for m in cap.finditer(plain):
            phrase = m.group(0).strip()
            words = phrase.split()
            while words and words[0] in stop:
                words = words[1:]
            if not words:
                continue
            phrase = ' '.join(words)
            if len(phrase) < 3:
                continue
            term_texts[phrase].add(en)
            term_kinds[phrase].add(kind)
            term_example.setdefault(phrase, (key, en))
    grams = collections.defaultdict(set)
    for en in texts:
        words = re.findall(r"[A-Za-z][A-Za-z'-]*", TAG.sub(' ', en))
        for n in (2, 3):
            for i in range(len(words) - n + 1):
                g = ' '.join(words[i:i + n])
                if not all(w.casefold() in {'for', 'to', 'of', 'the', 'and', 'all', 'on', 'a', 'an', 'in', 'by', 'when'}
                           for w in words[i:i + n]):
                    grams[g.casefold()].add(en)
    official_by_term = {}
    for en, fr, file, key in official:
        for phrase in re.findall(cap, en):
            official_by_term.setdefault(phrase.strip(), (key, en, fr))
    # A proper noun has a word the English never writes in lower case ("Grand Gaia": "gaia"); a
    # contraction or a word that starts a sentence ("I'll", "Boosts", "Please") is not one.
    lower = set()
    for en in distinct:
        lower.update(re.findall(r"(?<![\w'’])[a-z][\w'’-]*", TAG.sub(' ', en)))

    def proper(p: str) -> bool:
        if re.search(r"['’](s|ll|m|ve|re|t|d)\b", p, re.I) and len(p.split()) == 1:
            return False
        return any(w.casefold() not in lower for w in p.split() if w.casefold() not in ('of', 'the', 'and', 'de', 'du', 'la', 'le'))

    names = [(p, len(v)) for p, v in term_texts.items()
             if proper(p) and (len(v) >= 3 or term_kinds[p] & {'unit_names', 'monsters'})]
    names.sort(key=lambda x: (-x[1], x[0]))
    rows = []
    for p, n in names:
        key, en = term_example[p]
        ok, oen, ofr = official_by_term.get(p, ('', '', ''))
        rows.append(('name', p, n, ','.join(sorted(term_kinds[p])), key, en, ok, ofr))
    for g, v in sorted(grams.items(), key=lambda x: (-len(x[1]), x[0])):
        if len(v) < 25:
            break
        rows.append(('phrase', g, len(v), 'descriptions', '', next(iter(sorted(v)))[:200], '', ''))
    write_tsv(out / 'terms.tsv', ['type', 'english', 'texts', 'kinds', 'example_key', 'example_english', 'official_key',
                                  'official_french'], rows)
    # 3. the official content pairs, for the translators (EU forum, through the base)
    write_tsv(out / 'official.tsv', ['key', 'kind', 'english', 'french'],
              sorted((k, kind_of(f, k), en, fr) for en, fr, f, k in official))
    L = ['# Candidates for batch TR1', '',
         f'Written by `scripts/content_fr.py candidates` from `{base.path}`.', '',
         f'- `phrasebook.tsv`: {len(ranked)} distinct pieces in {len(texts)} distinct descriptions '
         f'({", ".join(f"{k}: {v:.0f} %" for k, v in cover.items())} of the occurrences covered by the first N); '
         f'{sum(1 for p in ranked if p in official_by_piece)} have an official French example.',
         f'- `terms.tsv`: {len(names)} capitalised phrases (seen in 3 texts or more, or unit and monster names), '
         f'{sum(1 for r in rows if r[0] == "phrase")} word groups seen in 25 descriptions or more.',
         f'- `official.tsv`: {len(official)} content texts that the base has in official French.']
    (out / 'CANDIDATES.md').write_text('\n'.join(L) + '\n', encoding='utf-8')
    print('\n'.join(L[4:]))
    return 0


def cmd_check(args) -> int:
    base = Base(args.base)
    game = Game(args.sgtext, base)
    read_added(args.added, game)
    checker = Checker(game, base, Rules(args.work), load_font(args.global_apk))
    rows = read_translations(args.translations)
    found = run_checks(checker, rows)
    if args.fit:
        found += fit_problems(rows, checker.font, load_font(args.global_apk, SPHERE_FONT_ENTRY))
    out = args.report or (args.work / 'check.tsv')
    write_tsv(out, ['level', 'check', 'file', 'key', 'english', 'french', 'detail'], found)
    count = collections.Counter((f[0], f[1]) for f in found)
    print(f'{len(rows)} translations; ' + (', '.join(f'{l} {c}: {n}' for (l, c), n in sorted(count.items())) or 'nothing found')
          + f'; {out}')
    return 1 if any(f[0] == 'error' for f in found) else 0


def encoded(doc) -> bytes:
    return (json.dumps(doc, ensure_ascii=False, indent=1) + '\n').encode('utf-8')


def write_layout(out: Path, doc: dict, layout: str) -> tuple[str, str]:
    """Writes the client texts; returns what was written and how to put it in service."""
    if layout == 'single':
        data = encoded(doc)
        (out / 'client_texts.json').write_bytes(data)
        return (f'`client_texts.json` (sha256 {lf.sha256(data)})',
                'Import: Admin › Overlay › Import (`server/client_texts.json`), then restart. The server checks every text '
                'again (placeholders, form) and refuses the whole file on an error.')
    head = {'format': 2, 'language': doc['language']}
    files = {}
    for name in sorted({f for s in SECTIONS for f, keys in doc.get(s, {}).items() if keys}):
        files[name] = {**head, 'dictionary': name, **{s: doc[s][name] for s in SECTIONS if doc.get(s, {}).get(name)}}
    if doc.get('server'):
        files['server'] = {**head, 'server': doc['server']}
    folder = out / 'client_texts'
    folder.mkdir()
    for name, d in files.items():
        (folder / f'{name}.json').write_bytes(encoded(d))
    envelope = {'format': 'bf-web-export', 'version': 1, 'exported_at': '', 'server_commit': '', 'domain': 'balance',
                'files': {f'server/client_texts/{name}.json': d for name, d in files.items()}, 'records': {}}
    data = (json.dumps(envelope, ensure_ascii=False, separators=(',', ':')) + '\n').encode('utf-8')
    written = f'`client_texts/`, {len(files)} files'
    after = ('then restart the server. It checks every text again (placeholders, form); a file with an error is refused '
             'alone. Once every dictionary has its file, `server/client_texts.json` can be deleted.')
    by_hand = 'copy `client_texts/` to `server/client_texts/` of the overlay (disk or bucket), or import its files one by one'
    if len(data) > MAX_IMPORT:
        return written, (f'Import: `overlay-import.json` is not written, it would be {len(data)} bytes and the admin takes '
                         f'{MAX_IMPORT >> 20} MiB at most: {by_hand}, {after}')
    (out / 'overlay-import.json').write_bytes(data)
    return (f'{written}, and `overlay-import.json`, the same files in one ({len(data)} bytes, sha256 {lf.sha256(data)})',
            f'Import: Admin › Overlay › Import, `overlay-import.json` (at most {MAX_IMPORT >> 20} MiB), or {by_hand}; {after}')


def cmd_build(args) -> int:
    base = Base(args.base)
    game = Game(args.sgtext, base)
    added = read_added(args.added, game)
    if sum(len(k) for k in base.added.values()) + len(added) > MAX_ADDED:
        raise SystemExit(f'more than {MAX_ADDED} added keys: the server refuses the batch')
    font = load_font(args.global_apk)
    checker = Checker(game, base, Rules(args.work), font)
    rows = read_translations(args.translations)
    wanted = set(args.states.split(','))
    if not wanted <= set(STATES):
        raise SystemExit(f'--states: {args.states}')
    taken = {k: r for k, r in rows.items()
             if r['state'] in wanted and (not r.get('doubt', '').strip() or r['state'] != 'to_review')}
    found = run_checks(checker, taken)
    if args.out.exists() and any(args.out.iterdir()):
        raise SystemExit(f'{args.out}: not empty (a batch is written into a new directory)')
    args.out.mkdir(parents=True, exist_ok=True)
    write_tsv(args.out / 'check.tsv', ['level', 'check', 'file', 'key', 'english', 'french', 'detail'], found)
    errors = [f for f in found if f[0] == 'error']
    if errors:
        print(f'{len(errors)} error(s), nothing written but check.tsv; first: {errors[0]}')
        return 1
    doc = copy.deepcopy(base.doc)
    texts = doc.setdefault('texts', {})
    if added:
        sec = doc.setdefault('added', {})
        for (file, key), en in added.items():
            sec.setdefault(file, {})[key] = en
        doc['added'] = {f: dict(sorted(k.items())) for f, k in sorted(sec.items())}
    for (file, key), r in taken.items():
        texts.setdefault(file, {})[key] = r['french']
    typo_rows = []
    if args.typography:
        for file, keys in texts.items():
            for key, fr in keys.items():
                new = typography(fr, args.apostrophe)
                if new != fr:
                    en = game.english.get((file, key), '')
                    if lf.size_templates(new) != lf.size_templates(fr) or lf.default(new):
                        raise SystemExit(f'typography breaks {file} {key}: {new!r}')
                    keys[key] = new
                    typo_rows.append((file, key, fr, new, en))
        for en, fr in list(doc.get('server', {}).items()):
            new = typography(fr, args.apostrophe)
            if new != fr:
                doc['server'][en] = new
                typo_rows.append(('server', en, fr, new, en))
    doc['texts'] = {f: dict(sorted(k.items())) for f, k in sorted(texts.items())}
    written, how = write_layout(args.out, doc, args.layout)
    content_rows = [(f, k, kind_of(f, k), r['state'], r.get('origin', 'translated'), r['english'],
                     doc['texts'][f][k]) for (f, k), r in sorted(taken.items())]
    write_tsv(args.out / 'content_fr.tsv', ['file', 'key', 'kind', 'state', 'origin', 'english', 'french'], content_rows)
    write_tsv(args.out / 'typography.tsv', ['file', 'key', 'before', 'after', 'english'], typo_rows)
    changes = []
    for f, keys in doc['texts'].items():
        for k, v in keys.items():
            before = base.french(f, k)
            if before != v:
                changes.append((f, k, 'new' if before is None else 'changed', before or '', v))
    write_tsv(args.out / 'changes.tsv', ['file', 'key', 'change', 'before', 'after'], changes)
    by_kind = collections.Counter((kind_of(f, k), r['state']) for (f, k), r in taken.items())
    warn = collections.Counter(f[1] for f in found if f[0] == 'warning')
    n_texts = sum(len(k) for k in doc['texts'].values())
    L = [f'# Batch {args.out.name}: content translated into French', '',
         f'Built by `scripts/content_fr.py build` on top of `{base.path}` (sha256 {base.sha256[:12]}…). '
         'The base\'s texts are kept as they are (no French replaced); its sections `added`, `english` and `server` are '
         'carried over' + (' (the typography applied to `server` too).' if args.typography else '.'), '',
         f'- {written}: {n_texts} French texts in {len(doc["texts"])} dictionaries '
         f'({n_texts - sum(len(k) for k in base.texts.values())} more than the base).',
         f'- Translations taken: {len(taken)} of {len(rows)} (states {args.states}; a text "to_review" with a doubt '
         'stays out).',
         f'- Keys added (section `added`, English in the first six values): {len(added)} more than the base'
         + (f' ({", ".join(p.name for p in args.added)}).' if added else '.'),
         '- `content_fr.tsv`: each translated key, its state and origin; `changes.tsv`: each key whose French changes; '
         '`check.tsv`: the warnings; `typography.tsv`: the texts the typography changed.', '',
         '| Kind | ' + ' | '.join(STATES) + ' |', '|---|' + '---|' * len(STATES)]
    for kind in KIND_ORDER:
        if any(by_kind[(kind, s)] for s in STATES):
            L.append(f'| {kind} | ' + ' | '.join(str(by_kind[(kind, s)]) for s in STATES) + ' |')
    L += ['', 'Warnings: ' + (', '.join(f'{c} {n}' for c, n in warn.most_common()) or 'none') + '.', '']
    if args.typography:
        L += [f'Typography ({len(typo_rows)} texts changed): non-breaking space before : ; ! ? % and inside « »; '
              f'apostrophe: {args.apostrophe}.', '']
    L += [how, '']
    (args.out / 'REPORT.md').write_text('\n'.join(L), encoding='utf-8')
    lines = ['# file\tbytes\tsha256']
    for p in sorted(args.out.rglob('*')):
        if p.is_file() and p.name != 'MANIFEST':
            b = p.read_bytes()
            lines.append(f'{p.relative_to(args.out).as_posix()}\t{len(b)}\t{lf.sha256(b)}')
    lines.append('# sources')
    for p in base.files + [Path(__file__), Path(lf.__file__)] + list(args.added) + list(args.translations) + \
            [args.work / 'rules' / n for n in ('glossary.tsv', 'phrasebook.tsv') if (args.work / 'rules' / n).exists()]:
        b = p.read_bytes()
        lines.append(f'{p}\t{len(b)}\t{lf.sha256(b)}')
    (args.out / 'MANIFEST').write_text('\n'.join(lines) + '\n', encoding='utf-8')
    print(f'batch {args.out}: {n_texts} texts ({len(taken)} translated taken), {len(typo_rows)} typography changes, '
          f'warnings {dict(warn)}; {written}')
    print(how)
    return 0


PACKET_HEADER = ['id', 'file', 'key', 'kind', 'form', 'group', 'context', 'english', 'spanish', 'japanese', 'seed', 'seed_doubt',
                 'hints', 'keys']
VIEW_HEADER = ['id', 'kind', 'context', 'english', 'japanese', 'seed', 'seed_doubt', 'hints']
OUT_HEADER = ['id', 'french', 'note']


NAME_WORD = re.compile(r"[^\W_]+(?:['’][^\W_]+)?")


def name_index(paths: list[Path]) -> dict[str, list[tuple[str, str]]]:
    """The names already translated (the rows of translation files whose key is a name), by first word."""
    index: dict[str, list[tuple[str, str]]] = collections.defaultdict(list)
    seen = set()
    for path in paths:
        for r in read_tsv(path):
            en, fr = r['english'].strip(), r['french'].strip()
            first = NAME_WORD.search(en)
            # a row without a key is a term a translator reported (terms.tsv: english, french)
            if ('key' in r and form_of(r['file'], r['key']) != 'name') or not fr or en == fr or not first or len(en) < 4 or en in seen:
                continue
            seen.add(en)
            index[first.group(0).casefold()].append((en, fr))
    for v in index.values():
        v.sort(key=lambda x: -len(x[0]))
    return index


def hints_of(rules: 'Rules', kind: str, form: str, english: str, names: dict | None = None) -> str:
    """What the rules say about a text: the phrasebook's French for its pieces, the glossary's for its
    names, and the French of the translated names it quotes (a text never hints at itself)."""
    out = []
    if kind in FORMULA_KINDS and form == 'description':
        out += [f'{p} = {rules.phrases[p][0]}' for p in pieces(english) if p in rules.phrases]
    low = english.casefold()
    for t in rules.terms:
        if t.kind in ('name', 'keep') and t.french and not (t.french[0] == t.english[0] and len(t.english[0]) < 5) and any(v.casefold() in low for v in t.english) and t.en_re.search(english):
            out.append(f'{t.english[0]} = {t.french[0]}')
    end = 0
    for m in NAME_WORD.finditer(english) if names else ():
        if m.start() < end:
            continue
        for en, fr in names.get(m.group(0).casefold(), ()):
            if english.startswith(en, m.start()) and en != english.strip() and not english[m.start() + len(en):][:1].isalnum():
                out.append(f'{en} = {fr}')
                end = m.start() + len(en)
                break
    return ' ¦ '.join(dict.fromkeys(out))


def cmd_terms(args) -> int:
    """The terms the translators reported (merged/NNN.terms.tsv of the named sets), one French per English:
    the most frequent, the first on a tie. Writes rules/terms.tsv and lists the terms given two ways."""
    seen: dict[str, collections.Counter] = collections.defaultdict(collections.Counter)
    order: dict[tuple[str, str], int] = {}
    out = args.work / 'rules' / 'terms.tsv'
    for r in (read_tsv(out) if out.exists() else []):   # what was settled before stays first
        seen[r['english']][r['french']] += 1000
        order.setdefault((r['english'], r['french']), len(order))
    for name in args.names:
        for path in sorted((args.work / 'packets' / name / 'merged').glob('*.terms.tsv')):
            for r in read_tsv(path):
                seen[r['english']][r['french']] += 1
                order.setdefault((r['english'], r['french']), len(order))
    rows, clashes = [], []
    for en in sorted(seen, key=str.casefold):
        best = min(seen[en], key=lambda fr: (-seen[en][fr], order[(en, fr)]))
        rows.append([en, best, seen[en][best] % 1000 or 1, ' | '.join(fr for fr in seen[en] if fr != best)])
        if len(seen[en]) > 1:
            clashes.append(f'  {en} = {best} (also: ' + ', '.join(fr for fr in seen[en] if fr != best) + ')')
    write_tsv(out, ['english', 'french', 'count', 'other'], rows)
    print(f'{out}: {len(rows)} terms; {len(clashes)} given two ways')
    print('\n'.join(clashes[:args.show]))
    return 0
TRANSLATION_HEADER = ['file', 'key', 'english', 'french', 'state', 'origin', 'doubt', 'note']


def cmd_packets(args) -> int:
    """Work packets for the translators: the distinct English texts of a selection of segments.tsv,
    one key standing for all the keys with the same English and form, the texts of a unit line
    kept together, each with its context (the line's units, their gender and element) and a seed
    (a French text to start from: the fan wiki's)."""
    segs = [r for path in args.segments or [args.work / 'segments.tsv'] for r in read_tsv(path)]
    done = {(r['file'], r['key']) for path in args.done for r in read_tsv(path)}
    seeds = {(r['file'], r['key']): (r['french'], r.get('doubt', '')) for path in args.seed for r in read_tsv(path)}
    rules = Rules(args.work)
    names = name_index(args.names)
    wanted = {name: set(v.split(',')) for name, v in (('kind', args.kinds), ('form', args.forms), ('file', args.files),
                                                      ('group', args.groups)) if v}
    only = {(r['file'], r['key']) for path in args.keys for r in read_tsv(path)} if args.keys else None
    lines: dict[str, list[dict]] = collections.defaultdict(list)
    for units in args.units or [args.work / 'units.tsv']:
        for u in (read_tsv(units) if units.exists() else []):
            lines['unit:' + u['family']].append(u)
    by: dict[tuple[str, str], list[dict]] = {}
    for r in segs:
        if (r['file'], r['key']) in done or any(r[col] not in v for col, v in wanted.items()):
            continue
        if args.seeded and (r['file'], r['key']) not in seeds:
            continue
        if only is not None and (r['file'], r['key']) not in only:
            continue
        by.setdefault((r['form'], r['english']), []).append(r)
    # a unit line reads name, story, quotes, then each skill's name and description together; the other
    # texts go by kind and by the number in their key, so a sphere's name sits by its descriptions
    rank = {'unit_names': 0, 'unit_lore': 1, 'unit_quotes': 2, 'skill_names': 3, 'skill_descriptions': 3,
            'leader_skills': 4, 'extra_skills': 5, 'sp_enhancements': 6}
    forms = {'name': 0, 'description': 1, 'prose': 2}

    def number(r):
        return next((int(x) for x in r['key'].split('_') if x.isdigit()), 0)

    def block(r):
        return r['group'] if r['group'].startswith('unit:') else f"{r['kind']}:{number(r)}"

    def order(v):
        r = v[0]
        unit = r['group'].startswith('unit:')
        return (not unit, r['group'] if unit else r['kind'], rank.get(r['kind'], 9) if unit else 0, number(r),
                forms.get(r['form'], 3), r['file'], r['key'])

    reps = sorted(by.values(), key=order)
    out = args.work / 'packets' / args.name
    if out.exists() and any(out.iterdir()):
        raise SystemExit(f'{out}: not empty (a set of packets is written into a new directory)')
    for d in ('in', 'view', 'out'):
        (out / d).mkdir(parents=True)
    if args.added:  # kept with the set: merge checks its translations against them
        keys = {(r['file'], r['key']): r['english'] for path in args.added for r in read_tsv(path)}
        write_tsv(out / 'added.tsv', ['file', 'key', 'english'],
                  [(r['file'], r['key'], keys[(r['file'], r['key'])]) for v in reps for r in v if (r['file'], r['key']) in keys])
    packets, current, last = [], [], None
    for v in reps:
        r = v[0]
        # a packet closes at a change of group once it is full, so a unit line is never split
        if len(current) >= args.size and block(r) != last:
            packets.append(current)
            current = []
        last = block(r)
        team = lines.get(r['group'], [])
        context = '; '.join(f"{u['name']} ({u['gender']}, {u['element']}, {u['rarity']}★)" for u in team[:8])
        seed = next((seeds[(x['file'], x['key'])] for x in v if (x['file'], x['key']) in seeds), ('', ''))
        current.append([r['file'], r['key'], r['kind'], r['form'], r['group'], context, r['english'], r['spanish'],
                        r['japanese'], seed[0], seed[1], hints_of(rules, r['kind'], r['form'], r['english'], names), len(v)])
    if current:
        packets.append(current)
    n = 0
    for i, rows in enumerate(packets, 1):
        full = [dict(zip(PACKET_HEADER, [f'{i:03d}-{j:04d}'] + row)) for j, row in enumerate(rows, 1)]
        write_tsv(out / 'in' / f'{i:03d}.tsv', PACKET_HEADER, [[r[c] for c in PACKET_HEADER] for r in full])
        # what a translator reads: no key, the context once per group
        view, last_group = [], None
        for r in full:
            view.append([r[c] if c != 'context' or r['group'] != last_group else '' for c in VIEW_HEADER])
            last_group = r['group']
        write_tsv(out / 'view' / f'{i:03d}.tsv', VIEW_HEADER, view)
        n += len(rows)
    words = sum(len(re.findall(r'\w+', v[0]['english'])) for v in reps)
    print(f'{out}: {len(packets)} packets, {n} texts ({words} English words) standing for '
          f'{sum(len(v) for v in reps)} keys; {sum(1 for v in reps if any((x["file"], x["key"]) in seeds for x in v))} with a seed')
    return 0


def cmd_merge(args) -> int:
    """A translator's output joined to its packet and checked: <name>/out/NNN.tsv (id, french, note)
    against <name>/in/NNN.tsv. A row without output keeps its seed (an official text read again
    and kept) or is reported missing. Writes <name>/merged/NNN.tsv, a translation file, and
    prints the errors by id; the code is 0 when nothing is missing and no error is left."""
    root = args.work / 'packets' / args.name
    packet = read_tsv(root / 'in' / f'{args.packet}.tsv')
    ids = {p['id'] for p in packet}
    given: dict[str, dict] = {}
    out = root / 'out' / f'{args.packet}.tsv'
    if out.exists():
        for n, r in enumerate(read_tsv(out), 2):
            if r.get('id') not in ids:
                raise SystemExit(f'{out}:{n}: unknown id "{r.get("id")}"')
            if r['id'] in given:
                raise SystemExit(f'{out}:{n}: id {r["id"]} given twice')
            if 'french' not in r or r['french'] is None:
                raise SystemExit(f'{out}:{n}: no "french" column (header: id, french, note)')
            given[r['id']] = r
    rows, missing = [], []
    for p in packet:
        g = given.get(p['id'])
        if g is None and not p['seed']:
            missing.append(p['id'])
            continue
        rows.append([p['file'], p['key'], p['english'], g['french'] if g else p['seed'], args.state,
                     'wiki' if p['seed'] else 'translated', '', (g.get('note') or '') if g else ''])
    (root / 'merged').mkdir(exist_ok=True)
    merged = root / 'merged' / f'{args.packet}.tsv'
    write_tsv(merged, TRANSLATION_HEADER, rows)
    # the names the translator had to settle (column terms: "English = Français ¦ …")
    terms = []
    for g in given.values():
        for pair in (g.get('terms') or '').split('¦'):
            en, sep, fr = pair.partition(' = ')
            if sep and en.strip() and fr.strip():
                terms.append([en.strip(), fr.strip(), g['id']])
    write_tsv(root / 'merged' / f'{args.packet}.terms.tsv', ['english', 'french', 'id'], terms)
    base = Base(args.base)
    game = Game(args.sgtext, base)
    if (root / 'added.tsv').exists():  # a set built with packets --added
        read_added([root / 'added.tsv'], game)
    checker = Checker(game, base, Rules(args.work), load_font(args.global_apk))
    translations = read_translations([merged])
    found = run_checks(checker, translations)
    if args.fit:
        found += fit_problems(translations, checker.font, load_font(args.global_apk, SPHERE_FONT_ENTRY))
    write_tsv(root / 'merged' / f'{args.packet}.check.tsv', ['level', 'check', 'file', 'key', 'english', 'french', 'detail'], found)
    id_of = {(p['file'], p['key']): p['id'] for p in packet}
    errors = [f for f in found if f[0] == 'error']
    shown = errors + ([f for f in found if f[0] == 'warning' and f[1] in args.warnings.split(',')] if args.warnings else [])
    print(f'{len(packet)} rows, {len(given)} given, {len(missing)} missing, {len(errors)} error(s)')
    if missing:
        print('  missing: ' + ' '.join(missing[:40]) + (' …' if len(missing) > 40 else ''))
    for level, check, file, key, _, _, detail in shown:
        print(f'  {id_of[(file, key)]} {level} {check}: {detail[:220]}')
    return 1 if errors or missing else 0


def cmd_expand(args) -> int:
    """A translation goes to every key of segments.tsv with the same English and the same form
    (the packets hold one key for all of them); the given translations pass through."""
    rows = read_translations(args.translations)
    # a key that an earlier file already translates keeps that French (the official text comes first)
    kept = {(r['file'], r['key']) for path in args.keep for r in read_tsv(path)}
    dropped = [k for k in rows if k in kept]
    rows = {k: r for k, r in rows.items() if k not in kept}
    by: dict[tuple[str, str], dict] = {}
    clash = 0
    for (file, key), r in rows.items():
        k = (form_of(file, key), r['english'])
        if k in by and by[k]['french'] != r['french']:
            clash += 1
            continue
        by.setdefault(k, r)
    out = {k: [r.get(c, '') for c in TRANSLATION_HEADER] for k, r in rows.items()}
    spread = 0
    for s_ in (r for path in args.segments or [args.work / 'segments.tsv'] for r in read_tsv(path)):
        k = (s_['file'], s_['key'])
        r = by.get((s_['form'], s_['english']))
        if k in out or k in kept or r is None:
            continue
        out[k] = [s_['file'], s_['key'], r['english'], r['french'], r['state'], r.get('origin', 'translated'),
                  r.get('doubt', ''), f'same English as {r["key"]}']
        spread += 1
    write_tsv(args.out, TRANSLATION_HEADER, [out[k] for k in sorted(out)])
    print(f'{args.out}: {len(out)} translations ({len(rows)} given, {spread} spread to keys with the same English; '
          f'{clash} texts translated two ways, the first kept; {len(dropped)} left to the files kept)')
    return 0


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.split('\n')[0])
    sub = ap.add_subparsers(dest='cmd', required=True)
    p = sub.add_parser('segments', help='content texts still in English, with their context')
    common(p)
    p.add_argument('--datamine', type=Path, default=DATAMINE)
    p = sub.add_parser('candidates', help='glossary and phrasebook candidates (batch TR1)')
    common(p)
    p = sub.add_parser('check', help='check translation files')
    common(p)
    p.add_argument('--report', type=Path, default=None, help='where to write check.tsv (default: <work>/check.tsv)')
    p.add_argument('--fit', action='store_true', help='also refuse a unit name or a sphere short description that leaves its frame')
    p.add_argument('--added', type=Path, action='append', default=[], help='keys to add (file, key, english); repeatable')
    p.add_argument('translations', type=Path, nargs='+')
    p = sub.add_parser('build', help='a new batch: the base plus the translations')
    common(p)
    p.add_argument('--out', type=Path, required=True, help='new directory')
    p.add_argument('--layout', choices=('split', 'single'), default='split',
                   help='split: one file per dictionary and the import file (default); single: one client_texts.json')
    p.add_argument('--states', default='approved,reviewed', help='states taken, comma-separated (default approved,reviewed)')
    p.add_argument('--typography', action='store_true', help='non-breaking spaces before : ; ! ? and inside « »')
    p.add_argument('--apostrophe', choices=('typographic', 'straight', 'keep'), default='keep')
    p.add_argument('--added', type=Path, action='append', default=[], help='keys to add (file, key, english); repeatable')
    p.add_argument('translations', type=Path, nargs='+')
    p = sub.add_parser('packets', help='work packets for the translators, from segments.tsv')
    p.add_argument('--work', type=Path, default=DEFAULT_WORK)
    p.add_argument('--name', required=True, help='the packets go to <work>/packets/<name>/in')
    p.add_argument('--kinds', default='', help='kinds taken, comma-separated (default all)')
    p.add_argument('--forms', default='', help='forms taken: name, description, prose (default all)')
    p.add_argument('--files', default='', help='dictionaries taken (default all)')
    p.add_argument('--groups', default='', help='groups taken, such as unit:10011 (default all)')
    p.add_argument('--keys', type=Path, action='append', default=[], help='TSV (file, key): only these keys')
    p.add_argument('--size', type=int, default=300, help='texts per packet (a unit line is never split)')
    p.add_argument('--done', type=Path, action='append', default=[], help='translation files whose keys are left out')
    p.add_argument('--seed', type=Path, action='append', default=[], help='translation files given as a starting point')
    p.add_argument('--seeded', action='store_true', help='only the texts that have a seed')
    p.add_argument('--segments', type=Path, action='append', default=[], help='instead of <work>/segments.tsv, same columns (texts of added keys)')
    p.add_argument('--units', type=Path, action='append', default=[], help='instead of <work>/units.tsv, same columns')
    p.add_argument('--added', type=Path, action='append', default=[],
                   help='keys to add (file, key, english) that --segments holds: copied to <name>/added.tsv, which merge reads')
    p.add_argument('--names', type=Path, action='append', default=[],
                   help='translation files whose names (units, spheres, items) are hinted where a text quotes them')
    p = sub.add_parser('merge', help="join a translator's output to its packet and check it")
    common(p)
    p.add_argument('--name', required=True)
    p.add_argument('--packet', required=True, help='NNN')
    p.add_argument('--state', choices=STATES, default='to_review')
    p.add_argument('--fit', action='store_true', help='also refuse a unit name or a sphere short description that leaves its frame')
    p.add_argument('--warnings', default='', help='warnings printed with the errors, comma-separated (phrasebook, width…)')
    p = sub.add_parser('terms', help='collect the terms the translators reported into rules/terms.tsv')
    p.add_argument('--work', type=Path, default=DEFAULT_WORK)
    p.add_argument('--show', type=int, default=40)
    p.add_argument('names', nargs='+', help='packet sets')
    p = sub.add_parser('expand', help='spread translations to the keys with the same English')
    p.add_argument('--work', type=Path, default=DEFAULT_WORK)
    p.add_argument('--out', type=Path, required=True)
    p.add_argument('--keep', type=Path, action='append', default=[], help='translation files whose keys keep their French')
    p.add_argument('--segments', type=Path, action='append', default=[], help='instead of <work>/segments.tsv, same columns (texts of added keys)')
    p.add_argument('translations', type=Path, nargs='+')
    args = ap.parse_args()
    return {'segments': cmd_segments, 'candidates': cmd_candidates, 'check': cmd_check, 'build': cmd_build,
            'packets': cmd_packets, 'merge': cmd_merge, 'terms': cmd_terms, 'expand': cmd_expand}[args.cmd](args)


if __name__ == '__main__':
    sys.exit(main())
