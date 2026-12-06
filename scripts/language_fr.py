"""Batch B2 of the multilanguage work: the French column (seventh value) of the Global client's texts.

docs/public-sources.md (§ 1.7, § 1.8, § 3.2 step 7); docs/intended-deviations.md (X13).
No translation: only official gumi Europe texts are placed, and the
only edit allowed: when only the numbers differ, keep the game's real numbers, and keep the
translation.

In the tools container (nothing on the host), from the root of the repository:
  scripts/tools.sh python3 -I scripts/language_fr.py --out /data/game/layers/language-fr-YYYY-MM-DD
With the decisions of a reviewed batch, a previous batch to compare with, and a translation of the interface (rule 5):
  scripts/tools.sh python3 -I scripts/language_fr.py --out /data/game/layers/language-fr-YYYY-MM-DD \\
      --decisions <reviewed batch>/decisions --before <previous batch> --translations <translation directory>

Sources, read only:
  - the 103 dictionaries of the Global client (data/game/assets/content/sgtext/*.zip) and
    assets/text_local.csv of the Global 2.19.6.0 APK (Brave+Frontier_2.19.6.0_APKPure.apk);
  - the interface of the EU 1.6.9 APK (eu-version/com.gumieurope.bravefrontier.apk: text_fr.csv,
    text_en.csv, fr_*.png images);
  - the texts of the official EU forum tied to a key (data/sources/eu-forum/textes_fr.tsv).

Rules (the details and the counts are in REPORT.md, written by the tool):
  1. interface of the EU APK: same key in the Global, same English in 2018 (EU text_en.csv) and
     today (spaces and case ignored), same templates; a key repeated in text_fr.csv
     keeps its FIRST line, like the EU client (TextManager::loadCsvList EU 0x890031 calls
     CCMutableDictionary::setObject 0x850e99 on each line, an insertion that does not replace;
     same in the Global, 0x1047b2c: __find_equal, then return without changing anything);
  2. forum: "sûrs" (sure) names; "probables" (likely) and "à vérifier" (to check) confirmed only by a
     mechanical check (identical to the English; proper noun shared with the Global's English, that is
     a capitalised word that the official French never writes in lowercase; or name of a
     skill of a unit whose name is confirmed); an interface key seen on the forum,
     only "sûre"; descriptions compared with today's
     English: same numbers, the French as is; only the numbers differ (same
     number of values, same order, same unit %/x after each value), the English numbers
     in the French text; otherwise the English; conflicts: the only version with the Global's numbers,
     otherwise the English;
  3. everywhere else, the English; templates (%d, %s, <br>, tags, \\n, {0}) of the French
     identical to those of the English, otherwise the English; never a "^", a line break,
     an empty text.
  4. decisions of the maintainer (--decisions, review of 2026-11-13), which take precedence over 1 and 2:
     conflicts: the "chosen" column of list_conflicts.tsv, as is (only edit:
     "Invocateurs," of MST_HELP_TOPIC_3100_NAME becomes "Invocateurs", leftover of the formula
     "Chers Invocateurs," of the forum); unconfirmed names: "Validé" in the
     "confidence" column of list_unconfirmed_names.tsv places the proposed French, "NON" keeps
     the English; repeated keys of text_fr.csv: two texts equal up to formatting
     (spaces, position of the <br>, typographic apostrophes and quotes, non-breaking spaces,
     punctuation) keep the first line; otherwise the line chosen in duplicates_choice.tsv,
     compared with the line of the same rank in the EU text_en.csv (which has the same repetitions);
     the templates are still checked.
  5. translation of the menus and the interface (--translations, batch 102 of 2026-11-14, request of
     the maintainer of 2026-11-13, which opens AI translation to the interface only):
     traductions.tsv (fichier, cle, anglais, francais, sorte), checked line by line, only places
     interface keys (scope below: never a unit, a skill, an item,
     a quest, a story), still in English after rules 1 to 4 (no official French
     replaced), with the same English as the game, the same templates and the same leading and
     trailing spaces; otherwise the tool stops. Origin "traduit". The doubts (a_trancher.tsv) stay in
     English; the texts of our server (file "serveur") go to server_texts_fr.tsv.

Outputs (--out directory, new):
  client_texts.json     overlay bundle (extension X13, docs/intended-deviations.md): the French
                        texts of the sgtext dictionaries, by dictionary and by key; the server
                        adds the English everywhere else
  apk/text_local.csv    the APK's text_local.csv with seven values (patch-apk.sh --language)
  apk/fr_*.png          the 5 French EU images that have a localised equivalent in the Global
  column_fr.tsv         each key of the 103 dictionaries and of text_local.csv: origin of its
                        seventh value (and the value when it is French)
  decisions/            copy of the decisions read (--decisions)
  changes.tsv           each key whose seventh value changes compared with the --before batch
  replaced_figures.tsv, list_*.tsv, REPORT.md, MANIFEST
  glossaire.tsv, traductions.tsv, a_trancher.tsv, garde.tsv, server_texts_fr.tsv
                        copies and extracts of the --translations directory (rule 5)
Batches written before 2026-12-06 carry French file names and headers (colonne_fr.tsv, changements.tsv,
chiffres_remplaces.tsv, liste_*.tsv, textes_serveur_fr.tsv, ajouts.tsv, decisions/doublons_choix.tsv):
--before and --decisions read both. The values in these tables (origins, confidences, choices) and
the input files of --translations, --additions and --forum keep their French names and columns.
"""
import argparse
import base64
import collections
import csv
import hashlib
import io
import json
import re
import shutil
import struct
import sys
import unicodedata
import zipfile
from pathlib import Path

# Templates: the same expression as the server's reader (internal/forge/client_texts.go).
TEMPLATE_SIZE = re.compile(r'%%|%(?:[0-9]+\$)?[-+#0]*[0-9]*(?:\.[0-9]+)?(?:hh|h|ll|l|z)?[diouxXfFeEgGcsp@]'
                     r'|<[^<>\n]{1,80}>|\\n|\{[0-9]+\}')
NB_EN = re.compile(r'(?<![\d.,])(\d{1,3}(?:,\d{3})+|\d+(?:\.\d+)?)(?![\d])')
NB_FR = re.compile(r'(?<![\d.,])(\d{1,3}(?:[   ]\d{3})+|\d+(?:[.,]\d+)?)(?![\d])')
WORD = re.compile(r"[^\W\d_]+(?:['’-][^\W\d_]+)*")
# Title words shared by both languages: a shared proper noun must be something else.
GENERIC = {'god', 'dieu', 'lv', 'niv', 'the', 'and', 'des', 'les', 'lord', 'king', 'queen', 'dark', 'light',
              'fire', 'water', 'earth', 'thunder', 'omni', 'bb', 'sbb', 'ubb', 'atk', 'att', 'def', 'rec', 'hp',
              'pv', 'bc', 'hc', 'cc', 'cv', 'sp', 'ex', 'ii', 'iii', 'iv', 'vi'}
INTERFACE_EU = ('sgtext_en', 'sgtext_MissionScript', 'sgtext_sphere_type', 'sgtext_BUFF_DESC', 'sgtext_info')

# Rule 5: the scope of the translation (menus and interface). Same definition as the
# check tool of batch 102 (a working script outside the repository); everything else is content.
SCOPE = {
    'sgtext_en': 'Interface (sgtext_en)',
    'sgtext_info': 'Infos des écrans (sgtext_info)',
    'sgtext_omni_plus': 'Interface Omni+ (sgtext_omni_plus)',
    'sgtext_Exchange_Token': 'Interface des échanges (sgtext_Exchange_Token)',
    'sgtext_GUILDTEXT': 'Interface des guildes (sgtext_GUILDTEXT)',
    'sgtext_BUFF_DESC': 'Effets (sgtext_BUFF_DESC)',
    'sgtext_MissionScript': 'Dialogues de combat',
    'sgtext_sphere_type': 'Types de sphères',
    'text_local.csv': 'Interface embarquée (text_local.csv)',
}


def scope(file: str, key: str):
    """The kind of an interface key (rule 5), or None if the key is content or a header."""
    if file == 'sgtext_help':
        # Batch 104 (2026-11-14): the game's help, requested by the maintainer; all its keys are
        # MST_HELP_* (taken from a working script).
        return 'Aide (sgtext_help)' if key.startswith('MST_HELP_') else None
    if file not in SCOPE or key.lstrip('﻿').startswith(('sgtext_', 'text_')) or not key:
        return None
    if file == 'sgtext_MissionScript':
        return SCOPE[file] if key.startswith('MST_MISSIONSCRIPT_') else None
    if file in ('sgtext_info', 'text_local.csv') and key.startswith('MST_INFO_'):
        return SCOPE[file]
    if key.startswith('MST_') or file == 'sgtext_info':
        return None
    if file == 'sgtext_en' and (key.startswith('SUMMON_PROMO_') or re.fullmatch(r'dummy\d*', key)):
        return None
    if file == 'sgtext_GUILDTEXT' and (key.startswith('GUILD_MEMBER_SKILL_') or re.fullmatch(r'\d+_\d+', key)):
        return None
    if file == 'sgtext_Exchange_Token' and re.match(r'EVENT_TOKEN_\d+|SUMMON_TICKET_V\d+_\d+', key):
        return None
    return SCOPE[file]


def edge_spaces(t: str):
    return (t[:len(t) - len(t.lstrip())], t[len(t.rstrip()):])


def read_tsv_raw(p: Path) -> list[dict]:
    """A TSV of batch 102: tabs, no quotes, one header."""
    lines = p.read_text(encoding='utf-8').split('\n')
    head = lines[0].lstrip('﻿').split('\t')
    return [dict(zip(head, l.split('\t'))) for l in lines[1:] if l.strip()]


def size_templates(t: str) -> list[str]:
    return TEMPLATE_SIZE.findall(t)


def default(t: str) -> str:
    """Why this text cannot go into a cell ("" if it can)."""
    if not t.strip():
        return 'texte vide'
    for c, label in (('^', '« ^ »'), ('\r', 'retour chariot'), ('\n', 'retour à la ligne'), ('\x00', 'NUL'),
                   ('�', 'caractère de remplacement')):
        if c in t:
            return 'contient ' + label
    if len(t.encode('utf-8')) > 4096:
        return 'plus de 4096 octets'
    return ''


def norm(t: str) -> str:
    return re.sub(r'\s+', ' ', t).strip().casefold()


def formatting(t: str) -> str:
    """A text without its formatting: <br> and spaces (non-breaking included) reduced to one space,
    typographic apostrophes and quotes, punctuation removed, case ignored. Two texts equal
    here are "the same up to formatting" (the user's rule, 2026-11-13)."""
    t = t.replace('<br>', ' ')
    t = ''.join(' ' if c.isspace() else ('' if unicodedata.category(c).startswith('P') else c) for c in t)
    return re.sub(r' +', ' ', t).strip().casefold()


def sha256(b: bytes) -> str:
    return hashlib.sha256(b).hexdigest()


# ---------------------------------------------------------------- dictionaries of the Global

class Dictionary:
    """A dictionary: its lines as they are, the English of the first line of each key."""

    def __init__(self, label: str, text: str, source: str):
        self.label, self.source = label, source
        self.end_nl = text.endswith('\n')
        self.lines = text.split('\n')
        if self.end_nl:
            self.lines.pop()
        self.english: dict[str, str] = {}
        self.order: list[str] = []
        for line in self.lines:
            l = line[:-1] if line.endswith('\r') else line
            if '^' not in l:
                continue
            fields = l.split('^')
            if fields[0] not in self.english:
                self.english[fields[0]] = fields[1]
                self.order.append(fields[0])

    def seventh(self, french: dict[str, str]) -> str:
        """The file with seven values: the server's rules (v[k mod n] for a short line,
        the seventh value after the sixth, the carriage return put back)."""
        out = []
        for line in self.lines:
            cr = line.endswith('\r')
            l = line[:-1] if cr else line
            if '^' not in l:
                out.append(line)
                continue
            fields = l.split('^')
            key, vals = fields[0], fields[1:]
            n = len(vals)
            if n < 6:
                vals = [vals[k % n] for k in range(6)]
            new_one = french.get(key, vals[0])
            vals = vals[:6] + [new_one] + vals[6:]
            out.append('^'.join([key] + vals) + ('\r' if cr else ''))
        return '\n'.join(out) + ('\n' if self.end_nl else '')


def read_sgtext(directory: Path) -> dict[str, Dictionary]:
    dictionaries = {}
    for p in sorted(directory.glob('sgtext_*.zip')):
        label = re.sub(r'_\d+\.zip$', '', p.name)
        with zipfile.ZipFile(p) as z:
            (entry,) = z.namelist()
            text = base64.b64decode(z.read(entry)).decode('utf-8')
        dictionaries[label] = Dictionary(label, text, p.name)
    return dictionaries


# ---------------------------------------------------------------- the EU APK

def read_csv_eu(z: zipfile.ZipFile, label: str):
    """EU text_<langue>.csv: KEY,"text". Returns the first value of each key and, for each repeated
    key, all its values in order."""
    lines = list(csv.reader(io.StringIO(z.read('assets/' + label).decode('utf-8-sig'))))
    premiere, all_ = {}, collections.defaultdict(list)
    for r in lines:
        if len(r) < 2 or not r[0]:
            continue
        v = ','.join(r[1:])
        all_[r[0]].append(v)
        premiere.setdefault(r[0], v)
    return premiere, all_


def png_size(b: bytes):
    if b[:8] != b'\x89PNG\r\n\x1a\n':
        return None
    return struct.unpack('>II', b[16:24])


# ---------------------------------------------------------------- numbers

def numbers(t: str, fr: bool):
    """The values of a text: (value, start, end, unit that follows: %, x or nothing)."""
    out = []
    for m in (NB_FR if fr else NB_EN).finditer(t):
        raw = m.group(1)
        if fr:
            v = raw.replace(' ', '').replace(' ', '').replace(' ', '').replace(',', '.')
        else:
            v = raw.replace(',', '')
        continuation = t[m.end():m.end() + 3].lstrip('   ')
        unit = '%' if continuation.startswith('%') else ('x' if continuation[:1] in ('x', 'X', '×') and not continuation[1:2].isalpha() else '')
        out.append((float(v), m.start(1), m.end(1), unit, raw))
    return out


def write_as(value_en: str, raw_fr: str) -> str:
    """The English value written in the style of the French number it replaces (separators)."""
    en = value_en.replace(',', '')
    integer, _, dec = en.partition('.')
    sep_thousands = next((c for c in raw_fr if c in '   '), '')
    if sep_thousands and len(integer) > 3:
        g = []
        while len(integer) > 3:
            g.insert(0, integer[-3:])
            integer = integer[:-3]
        integer = sep_thousands.join([integer] + g)
    if dec:
        sep_dec = '.' if ('.' in raw_fr and ',' not in raw_fr) else ','
        return integer + sep_dec + dec
    return integer


def compare_numbers(fr: str, en: str):
    """("mêmes" | "remplacés" | "structure"), final French text, reason."""
    nf, ne = numbers(fr, True), numbers(en, False)
    vf, ve = [n[0] for n in nf], [n[0] for n in ne]
    if vf == ve:
        return 'mêmes', fr, ''
    if len(vf) != len(ve):
        return 'structure', None, f'{len(vf)} valeur(s) en français, {len(ve)} en anglais'
    if [n[3] for n in nf] != [n[3] for n in ne]:
        return 'structure', None, 'unités (%, x) différentes après les valeurs'
    if sorted(vf) == sorted(ve):
        return 'structure', None, 'mêmes valeurs dans un autre ordre'
    for i, (a, b) in enumerate(zip(vf, ve)):
        if a != b and (a in ve or b in vf):
            return 'structure', None, 'une valeur change de place'
    pieces, pos = [], 0
    for (a, d, f, _, raw), (b, _, _, _, raw_en) in zip(nf, ne):
        pieces.append(fr[pos:d])
        pieces.append(raw if a == b else write_as(raw_en, raw))
        pos = f
    pieces.append(fr[pos:])
    return 'remplacés', ''.join(pieces), ''


# ---------------------------------------------------------------- names

COMMON: set[str] = set()  # words seen in lowercase in the official French (forum, EU APK)


def proper_names(t: str) -> set[str]:
    """The proper nouns of a text: a capitalised word of at least three letters that the official French
    never writes in lowercase ("Zone", "Ticket", "Raid" are therefore not ones)."""
    return {m for m in WORD.findall(t) if len(m) >= 3 and m[0].isupper() and m.casefold() not in GENERIC
            and m.lower() not in COMMON}


def is_description(key: str) -> bool:
    return bool(re.search(r'_(DESC|DESCRIPTION|SHORTDESCRIPTION|LONGDESCRIPTION)$', key))


# ---------------------------------------------------------------- kinds (for the report)

def kind_of(file: str, key: str) -> str:
    if file == 'text_local.csv':
        return 'Interface embarquée (text_local.csv)'
    for pattern, kind in ((r'^MST_UNIT_\d+_NAME$', 'Unités : noms'), (r'^MST_LEADERSKILLS_', 'Compétences de chef'),
                         (r'^MST_EXTRAPASSIVESKILL_', 'Compétences supplémentaires'),
                         (r'^MST_SKILLS_', 'Compétences BB, SBB, UBB'), (r'^MST_FE_SKILLS_', 'Améliorations SP'),
                         (r'^MST_MISSIONSCRIPT_', 'Dialogues de combat')):
        if re.search(pattern, key):
            return kind
    if file == 'sgtext_en':
        return 'Interface (sgtext_en)'
    if file in ('sgtext_sphere_type', 'sgtext_BUFF_DESC', 'sgtext_info'):
        return {'sgtext_sphere_type': 'Types de sphères', 'sgtext_BUFF_DESC': 'Effets (BUFF_DESC)',
                'sgtext_info': 'Infos'}[file]
    return 'Autres dictionnaires (' + file + ')'


# ---------------------------------------------------------------- the maintainer's decisions

# The only touch-up of a decision, wanted by the instruction of 2026-11-13: "Invocateurs," is
# a leftover of the forum's greeting "Chers Invocateurs,".
CONFLICT_FIXES = {'MST_HELP_TOPIC_3100_NAME': ('Invocateurs,', 'Invocateurs')}
DUPLICATE_CHOICES = {'première ligne': 0, 'autre ligne': 1}
DECISION_FILES = ('list_conflicts.tsv', 'list_unconfirmed_names.tsv', 'duplicates_choice.tsv')
# A decisions directory or a batch made before 2026-12-06 has the French file names and column headers:
# both are read (the new name first). Values (origins, confidences, choices) did not change.
OLD_NAMES = {'list_conflicts.tsv': 'liste_conflits.tsv', 'list_unconfirmed_names.tsv': 'liste_noms_non_confirmes.tsv',
             'duplicates_choice.tsv': 'doublons_choix.tsv', 'column_fr.tsv': 'colonne_fr.tsv'}
OLD_COLUMNS = {'fichier': 'file', 'cle': 'key', 'sorte': 'kind', 'origine': 'origin', 'raison si anglais': 'reason_if_english',
               'texte francais': 'french_text', 'confiance': 'confidence', 'francais': 'french',
               'anglais du Global': 'global_english', 'remarques': 'notes', 'textes francais': 'french_texts',
               'retenu': 'chosen', 'raison': 'reason', 'choix': 'choice', 'texte retenu': 'chosen_text'}


def read_table(directory: Path, label: str) -> list[dict]:
    """A table of this tool (label: its English name), under its English or French name and headers."""
    p = directory / label
    if not p.exists() and (directory / OLD_NAMES.get(label, label)).exists():
        p = directory / OLD_NAMES[label]
    return [{OLD_COLUMNS.get(k, k): v for k, v in r.items()} for r in csv.DictReader(open(p, encoding='utf-8'), delimiter='\t')]


class Decisions:
    """The maintainer's decisions on the lists of a previous batch (--decisions directory):
    each one must be used, otherwise the tool stops (a list that no longer matches the sources)."""

    def __init__(self, directory):
        self.directory = directory
        self.conflicts: dict[tuple[str, str], str] = {}
        self.names: dict[tuple[str, str], tuple[str, str]] = {}  # -> ("Validé" | "NON", French)
        self.duplicates: dict[str, tuple[int, str, str]] = {}  # key -> (rank of the line, reason, text)
        self.fixes: list[tuple[str, str, str]] = []
        self.served: set = set()
        if directory is None:
            return

        def read(label):
            return read_table(directory, label)

        for r in read('list_conflicts.tsv'):
            v = r['chosen']
            before, after = CONFLICT_FIXES.get(r['key'], (None, None))
            if before is not None and v.strip() == before:
                self.fixes.append((r['key'], v, after))
                v = after
            if not v.strip() or v.strip() == '(anglais)':
                raise SystemExit(f'list_conflicts.tsv: {r["key"]} has no chosen text')
            if v != v.strip():
                raise SystemExit(f'list_conflicts.tsv: the chosen text of {r["key"]} has spaces around it: {v!r}')
            self.conflicts[(r['file'], r['key'])] = v
        for r in read('list_unconfirmed_names.tsv'):
            c = r['confidence'].strip()
            if c not in ('Validé', 'NON'):
                raise SystemExit(f'list_unconfirmed_names.tsv: {r["key"]}: confidence "{c}" (Validé or NON expected)')
            self.names[(r['file'], r['key'])] = (c, r['french'])
        for r in read('duplicates_choice.tsv'):
            c = r['choice'].strip()
            if c not in DUPLICATE_CHOICES:
                raise SystemExit(f'duplicates_choice.tsv: {r["key"]}: choice "{c}" ({" or ".join(DUPLICATE_CHOICES)} expected)')
            self.duplicates[r['key']] = (DUPLICATE_CHOICES[c], r['reason'], r['chosen_text'])

    def unused(self) -> list[str]:
        out = [f'conflit {c}' for (_, c) in self.conflicts if ('conflit', c) not in self.served]
        out += [f'nom {c}' for (_, c) in self.names if ('nom', c) not in self.served]
        out += [f'doublon {c}' for c in self.duplicates if ('doublon', c) not in self.served]
        return out


def read_column(directory: Path) -> dict[tuple[str, str], tuple[str, str]]:
    """column_fr.tsv (colonne_fr.tsv before 2026-12-06) of a batch: (file, key) -> (origin, French text or "")."""
    out = {}
    for r in read_table(directory, 'column_fr.tsv'):
        out.setdefault((r['file'], r['key']), (r['origin'], r['french_text']))
    return out


# ---------------------------------------------------------------- the tool

def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__.split('\n')[0])
    ap.add_argument('--out', type=Path, required=True, help='new directory')
    ap.add_argument('--global-apk', type=Path, default=Path('/repo/Brave+Frontier_2.19.6.0_APKPure.apk'))
    ap.add_argument('--eu-apk', type=Path, default=Path('/repo/eu-version/com.gumieurope.bravefrontier.apk'))
    ap.add_argument('--sgtext', type=Path, default=Path('/data/game/assets/content/sgtext'))
    ap.add_argument('--forum', type=Path, default=Path('/data/sources/eu-forum/textes_fr.tsv'))
    ap.add_argument('--forum-no-key', type=Path, default=Path('/data/sources/eu-forum/textes_fr_sans_cle.tsv'),
                    help='official texts without a key: only to recognise common words')
    ap.add_argument('--decisions', type=Path, default=None,
                    help='directory of the user\'s decisions: ' + ', '.join(DECISION_FILES))
    ap.add_argument('--before', type=Path, default=None,
                    help='previous batch (its column_fr.tsv): the counts before and after, changes.tsv')
    ap.add_argument('--translations', type=Path, default=None,
                    help='directory of the translation of the interface (rule 5): traductions.tsv, a_trancher.tsv, '
                         'garde.tsv, glossaire.tsv')
    ap.add_argument('--additions', type=Path, default=None,
                    help='batch 104: keys missing from the dictionaries, to add (columns fichier, cle, anglais, francais, source): '
                         '"added" section of client_texts.json (X13)')
    ap.add_argument('--server', action='store_true',
                    help='batch 104: the translated server texts ("serveur" file of --translations) in the '
                         '"server" section of client_texts.json (X14)')
    args = ap.parse_args()
    dec = Decisions(args.decisions)
    column_before = read_column(args.before) if args.before else None
    # a new directory, or one that holds only this tool's files (rewritten in full)
    known = {'client_texts.json', 'apk', 'column_fr.tsv', 'replaced_figures.tsv', 'REPORT.md', 'MANIFEST',
             'list_unconfirmed_names.tsv', 'list_confirmed_names.tsv', 'list_different_structures.tsv',
             'list_conflicts.tsv', 'list_eu_duplicates.tsv', 'list_set_aside.tsv', 'decisions', 'changes.tsv',
             'glossaire.tsv', 'traductions.tsv', 'a_trancher.tsv', 'garde.tsv', 'server_texts_fr.tsv', 'additions.tsv',
             # the names of a batch built before 2026-12-06
             'RAPPORT.md', 'MANIFESTE', 'colonne_fr.tsv', 'chiffres_remplaces.tsv', 'liste_noms_non_confirmes.tsv',
             'liste_noms_confirmes.tsv', 'liste_structures_differentes.tsv', 'liste_conflits.tsv',
             'liste_doublons_eu.tsv', 'liste_ecartes.tsv', 'changements.tsv', 'textes_serveur_fr.tsv', 'ajouts.tsv'}
    if args.out.exists():
        others = [p.name for p in args.out.iterdir() if p.name not in known]
        if others:
            raise SystemExit(f'{args.out} holds files other than the tool\'s: {others[:5]}')
    (args.out / 'apk').mkdir(parents=True, exist_ok=True)
    for p in (args.out / 'apk').iterdir():
        if not re.fullmatch(r'text_local\.csv|fr_[a-z_]+[12]?\.png', p.name):
            raise SystemExit(f'{p}: unexpected file')
    if args.decisions:
        (args.out / 'decisions').mkdir(exist_ok=True)
        for p in (args.out / 'decisions').iterdir():
            if p.name not in DECISION_FILES:
                raise SystemExit(f'{p}: unexpected file')
        for label in DECISION_FILES:
            src = args.decisions / label
            shutil.copyfile(src if src.exists() else args.decisions / OLD_NAMES[label], args.out / 'decisions' / label)

    # common words: seen in lowercase in the official French
    sources_fr = [r['texte_fr'] for r in csv.DictReader(open(args.forum, encoding='utf-8'), delimiter='\t')]
    if args.forum_no_key.exists():
        sources_fr += [r.get('texte', '') for r in csv.DictReader(open(args.forum_no_key, encoding='utf-8'),
                                                                   delimiter='\t')]
    with zipfile.ZipFile(args.eu_apk) as z:
        sources_fr += list(read_csv_eu(z, 'text_fr.csv')[0].values())
    for t in sources_fr:
        COMMON.update(m for m in WORD.findall(t or '') if m.islower())

    dictionaries = read_sgtext(args.sgtext)
    with zipfile.ZipFile(args.global_apk) as z:
        text_local_raw = z.read('assets/text_local.csv')
        global_names = set(z.namelist())
    dictionaries['text_local.csv'] = Dictionary('text_local.csv', text_local_raw.decode('utf-8'), 'assets/text_local.csv')
    print(f'{len(dictionaries) - 1} sgtext dictionaries, text_local.csv; {sum(len(d.english) for d in dictionaries.values())} keys')

    # choix[(file, key)] = (text, origin); discarded: (file, key, origin, reason, text)
    choice: dict[tuple[str, str], tuple[str, str]] = {}
    discarded: list[tuple] = []
    lists = collections.defaultdict(list)

    # 1. interface of the EU APK
    zeu = zipfile.ZipFile(args.eu_apk)
    fr_eu, fr_eu_all = read_csv_eu(zeu, 'text_fr.csv')
    en_eu, en_eu_all = read_csv_eu(zeu, 'text_en.csv')
    # keys repeated with different texts: the chosen line (rank), rule 4
    duplicate_rank: dict[str, int] = {}
    duplicate_stats = collections.Counter()
    for key, vals in sorted(fr_eu_all.items()):
        if len({v for v in vals}) > 1:
            same = len({formatting(v) for v in vals}) == 1
            rank, why = 0, 'première ligne (règle du client EU)'
            if key in dec.duplicates:
                rank, why, text = dec.duplicates[key]
                dec.served.add(('doublon', key))
                if rank >= len(vals) or vals[rank] != text:
                    raise SystemExit(f'doublons_choix.tsv: {key}: the chosen text is not the chosen line')
            elif dec.directory is not None and not same:
                raise SystemExit(f'doublons_choix.tsv: {key} has no choice, and its texts differ')
            duplicate_rank[key] = rank
            duplicate_stats[('mêmes à la mise en forme près' if same else 'différents') + ', ' +
                           ('première ligne' if rank == 0 else 'autre ligne')] += 1
            lists['doublons_eu'].append((key, vals[0], ' | '.join(v for v in vals[1:] if v != vals[0]),
                                          'oui' if same else 'non', 'première ligne' if rank == 0 else 'autre ligne',
                                          why))
    stats_eu = collections.Counter()
    for file, d in dictionaries.items():
        if file not in INTERFACE_EU and file != 'text_local.csv':
            continue
        for key, en_g in d.english.items():
            if key not in fr_eu:
                continue
            rank = duplicate_rank.get(key, 0)
            fr = fr_eu_all[key][rank]
            # the 2018 English of the same line: the EU's text_en.csv has the same repetitions
            ens = en_eu_all.get(key, [])
            en_2018 = ens[rank] if rank < len(ens) else en_eu.get(key)
            if en_2018 is None or norm(en_2018) != norm(en_g):
                reason = 'anglais changé depuis 2018' if key in en_eu else 'clé absente de text_en.csv de l\'EU'
            elif size_templates(fr) != size_templates(en_g):
                reason = 'gabarits différents de l\'anglais'
            else:
                reason = default(fr)
            if reason:
                discarded.append((file, key, 'interface EU', reason, fr))
                stats_eu['écartée : ' + reason] += 1
                continue
            choice[(file, key)] = (fr, 'interface EU')
            stats_eu['posée' + (' (clé répétée : autre ligne)' if rank else '')] += 1

    # 2. forum
    forum = list(csv.DictReader(open(args.forum, encoding='utf-8'), delimiter='\t'))
    by_key = collections.defaultdict(list)
    for r in forum:
        file = r['fichier_sgtext']
        if file not in dictionaries or r['cle'] not in dictionaries[file].english:
            ou = [f for f, d in dictionaries.items() if r['cle'] in d.english and f != 'text_local.csv']
            if len(ou) != 1:
                discarded.append((file, r['cle'], 'forum', 'clé absente des dictionnaires du Global', r['texte_fr']))
                continue
            file = ou[0]
        by_key[(file, r['cle'])].append(r)

    def confirmed_name(r, en_g, units_ok):
        """Why this name is confirmed ("": it is not)."""
        fr = r['texte_fr']
        if r['confiance'] == 'sûr':
            return 'sûr'
        if not r['cle'].startswith('MST_'):
            return ''  # an interface key seen on the forum (alignment): only "sûre"
        if 'nom anglais de la fiche EU différent' in r['remarques']:
            return ''
        if norm(fr) == norm(en_g):
            return 'identique à l\'anglais du Global'
        common = proper_names(fr) & proper_names(en_g)
        if common:
            return 'nom propre commun avec l\'anglais : ' + ', '.join(sorted(common))
        if r['unit_id'] and r['unit_id'] in units_ok and 'statistiques d\'un autre type' in r['remarques'] \
                and not r['cle'].startswith('MST_UNIT_'):
            return 'compétence de l\'unité ' + r['unit_id'] + ', dont le nom est confirmé'
        return ''

    # the units whose name is confirmed (for their skills)
    units_ok = set()
    for (file, key), rs in by_key.items():
        if re.fullmatch(r'MST_UNIT_\d+_NAME', key) and len({norm(r['texte_fr']) for r in rs}) == 1:
            r = rs[0]
            en_g = dictionaries[file].english[key]
            if r['confiance'] == 'sûr' or (proper_names(r['texte_fr']) & proper_names(en_g)) \
                    or norm(r['texte_fr']) == norm(en_g):
                if 'nom anglais de la fiche EU différent' not in r['remarques']:
                    units_ok.add(key.split('_')[2])

    replaced = []
    stats_forum = collections.Counter()
    for (file, key), rs in sorted(by_key.items()):
        en_g = dictionaries[file].english[key]
        if (file, key) in choice:
            stats_forum['déjà posée par l\'interface EU'] += 1
            continue
        texts = collections.OrderedDict()
        for r in rs:
            texts.setdefault(re.sub(r"\s+", ' ', r['texte_fr'].replace('’', "'")).strip(), r)
        candidates_ = list(texts.values())
        # the "name" of an SP enhancement is the text of its description (same English): same rule
        description = (is_description(key) and key.startswith('MST_')) or bool(re.fullmatch(r'MST_FE_SKILLS_\d+_NAME', key))
        kept_one, origin, reason = None, '', ''
        if len(candidates_) > 1 and (file, key) in dec.conflicts:
            # conflict settled by the user (rule 4): their text, as is
            dec.served.add(('conflit', key))
            kept_one, origin = dec.conflicts[(file, key)], 'forum (conflit tranché par l\'utilisateur)'
            lists['conflits'].append((file, key, en_g, ' | '.join(r['texte_fr'] for r in candidates_), kept_one,
                                       'tranché par l\'utilisateur'))
        elif len(candidates_) > 1:
            # conflict: the only version with the Global's figures (descriptions), the only confirmed name (names)
            if description:
                good_ones = [r for r in candidates_ if 'nom anglais de la fiche EU différent' not in r['remarques']
                        and compare_numbers(r['texte_fr'], en_g)[0] == 'mêmes']
            else:
                good_ones = [r for r in candidates_ if confirmed_name(r, en_g, units_ok)]
            if len(good_ones) == 1:
                kept_one, origin = good_ones[0]['texte_fr'], 'forum (conflit tranché)'
            else:
                reason = f'conflit : {len(candidates_)} textes, {len(good_ones)} aux chiffres du Global' if description \
                    else f'conflit : {len(candidates_)} textes, {len(good_ones)} confirmé(s)'
            lists['conflits'].append((file, key, en_g, ' | '.join(r['texte_fr'] for r in candidates_),
                                       kept_one or '(anglais)', reason or 'tranché : la seule version qui passe'))
        else:
            r = candidates_[0]
            if description:
                if 'nom anglais de la fiche EU différent' in r['remarques']:
                    reason = 'rattachement douteux (nom anglais de la fiche EU différent)'
                    lists['structures'].append((file, key, r['confiance'], r['texte_fr'], en_g, reason))
                else:
                    verdict, final, why = compare_numbers(r['texte_fr'], en_g)
                    if verdict == 'mêmes':
                        kept_one, origin = r['texte_fr'], 'forum tel quel'
                    elif verdict == 'remplacés':
                        kept_one, origin = final, 'forum, chiffres remplacés'
                    else:
                        reason = 'structure différente : ' + why
                        lists['structures'].append((file, key, r['confiance'], r['texte_fr'], en_g, why))
            else:
                ok = confirmed_name(r, en_g, units_ok)
                decide = dec.names.get((file, key))
                if ok:
                    kept_one, origin = r['texte_fr'], 'forum tel quel'
                    if r['confiance'] != 'sûr':
                        lists['noms_confirmes'].append((file, key, r['confiance'], r['texte_fr'], en_g, ok))
                elif decide is not None:
                    # name settled by the user (rule 4)
                    dec.served.add(('nom', key))
                    if decide[1] != r['texte_fr']:
                        raise SystemExit(f'list_unconfirmed_names.tsv: {key}: the French of the decision '
                                         f'({decide[1]!r}) is not the forum\'s ({r["texte_fr"]!r})')
                    if decide[0] == 'Validé':
                        kept_one, origin = r['texte_fr'], 'forum (nom validé par l\'utilisateur)'
                    else:
                        reason = 'nom refusé par l\'utilisateur (NON)'
                else:
                    reason = 'nom non confirmé'
                    lists['noms_non_confirmes'].append((file, key, r['confiance'], r['texte_fr'], en_g,
                                                         r['remarques'][:200]))
        if kept_one is not None:
            if size_templates(kept_one) != size_templates(en_g):
                reason, kept_one = 'gabarits différents de l\'anglais', None
            elif default(kept_one):
                reason, kept_one = default(kept_one), None
        if kept_one is None:
            discarded.append((file, key, 'forum', reason, ' | '.join(r['texte_fr'] for r in candidates_)))
            stats_forum['écartée : ' + reason.split(' :')[0]] += 1
            continue
        if origin == 'forum, chiffres remplacés':
            replaced.append((file, key, candidates_[0]['texte_fr'], kept_one, en_g))
        choice[(file, key)] = (kept_one, origin)
        stats_forum['posée : ' + origin] += 1

    if dec.directory is not None and dec.unused():
        raise SystemExit('decisions that serve no purpose (lists of another batch?): ' + ', '.join(dec.unused()[:10]))

    # 2 bis. rule 5: the translation of the menus and the interface
    official_kept = dict(choice)  # the official French, before any translation
    translated = collections.Counter()
    doubts = collections.Counter()
    server = []
    if args.translations:
        for label in ('traductions.tsv', 'a_trancher.tsv', 'garde.tsv', 'glossaire.tsv'):
            if not (args.translations / label).exists():
                raise SystemExit(f'{args.translations / label} is missing')
        for r in read_tsv_raw(args.translations / 'traductions.tsv'):
            f, key, en, fr = r['fichier'], r['cle'], r['anglais'], r['francais']
            if f == 'serveur':
                server.append((key, en, fr))
                continue
            if f not in dictionaries or key not in dictionaries[f].english:
                raise SystemExit(f'traductions.tsv: {f} {key}: key missing from the game files')
            if dictionaries[f].english[key] != en:
                raise SystemExit(f'traductions.tsv: {f} {key}: English differs from the game\'s')
            kind = scope(f, key)
            if kind is None:
                raise SystemExit(f'traductions.tsv: {f} {key}: content key, outside the scope of rule 5')
            if (f, key) in choice:
                raise SystemExit(f'traductions.tsv: {f} {key}: already has an official French ({choice[(f, key)][1]})')
            if size_templates(fr) != size_templates(en) or default(fr) or edge_spaces(fr) != edge_spaces(en):
                raise SystemExit(f'traductions.tsv: {f} {key}: templates, spaces or text rejected: {fr[:80]!r}')
            choice[(f, key)] = (fr, 'traduit')
            translated[kind] += 1
        for r in read_tsv_raw(args.translations / 'a_trancher.tsv'):
            if r['fichier'] != 'serveur':
                if (r['fichier'], r['cle']) in choice and choice[(r['fichier'], r['cle'])][1] == 'traduit':
                    raise SystemExit(f'a_trancher.tsv: {r["cle"]} is also in traductions.tsv')
                doubts[scope(r['fichier'], r['cle']) or '?'] += 1
            else:
                doubts['Textes du serveur'] += 1
        for label in ('glossaire.tsv', 'traductions.tsv', 'a_trancher.tsv', 'garde.tsv'):
            shutil.copyfile(args.translations / label, args.out / label)
        with open(args.out / 'server_texts_fr.tsv', 'w', encoding='utf-8') as fh:
            fh.write('id\tenglish\tfrench\n')
            for key, en, fr in server:
                fh.write(f'{key}\t{en}\t{fr}\n')

    # 3. the outputs
    batch = {'format': 1, 'language': 'fr', 'texts': {}}
    french_by_file = collections.defaultdict(dict)
    for (file, key), (text, _) in choice.items():
        french_by_file[file][key] = text
        if file != 'text_local.csv':
            batch['texts'].setdefault(file, {})[key] = text
    # Batch 104: added keys (X13, "added" section): missing from the dictionary, the English for all
    # clients, the French in the seventh value, same templates.
    additions = []
    if args.additions:
        for r in read_tsv_raw(args.additions):
            f, key, en, fr = r['fichier'], r['cle'], r['anglais'], r['francais']
            if f not in dictionaries or f == 'text_local.csv':
                raise SystemExit(f'ajouts: {f}: unknown dictionary')
            if key in dictionaries[f].english:
                raise SystemExit(f'ajouts: {f} {key}: the key already exists; only a missing key can be added')
            if not re.fullmatch(r'[A-Za-z0-9_]+', key) or default(en) or default(fr) or size_templates(fr) != size_templates(en):
                raise SystemExit(f'ajouts: {f} {key}: key, text or templates rejected')
            batch.setdefault('added', {}).setdefault(f, {})[key] = en
            batch['texts'].setdefault(f, {})[key] = fr
            additions.append((f, key, en, fr, r.get('source', '')))
        shutil.copyfile(args.additions, args.out / 'additions.tsv')
    # Batch 104: the server texts shown in game (X14, "server" section): English -> French.
    # Outside the batch: the in-game pages and the Account page (i18n catalogue of the repository), the strings of the
    # patched client, the New Heroes gate (client table), the item descriptions of the bundles of the
    # daily tasks (content).
    server_taken, server_ambiguous = {}, set()
    if args.server:
        kinds = ('error.', 'phrase.', 'present.', 'daily_task.', 'daily_prize.title.', 'colosseum.', 'daily_spin.')
        for key, en, fr in server:
            if not key.startswith(kinds):
                continue
            if default(fr) or size_templates(fr) != size_templates(en) or re.findall(r'\{[^{}]*\}', fr) != re.findall(r'\{[^{}]*\}', en):
                raise SystemExit(f'server texts: {key}: text or templates rejected')
            if en in server_taken and server_taken[en] != fr:
                server_ambiguous.add(en)
            server_taken[en] = fr
        for en in server_ambiguous:
            del server_taken[en]
        if server_taken:
            batch['server'] = dict(sorted(server_taken.items()))
    batch['texts'] = {f: dict(sorted(t.items())) for f, t in sorted(batch['texts'].items())}
    (args.out / 'client_texts.json').write_text(json.dumps(batch, ensure_ascii=False, indent=1) + '\n',
                                                   encoding='utf-8')
    local = dictionaries['text_local.csv'].seventh(french_by_file['text_local.csv'])
    (args.out / 'apk' / 'text_local.csv').write_text(local, encoding='utf-8')
    # check: the first six values of each line of text_local.csv unchanged
    before = text_local_raw.decode('utf-8').split('\n')
    after = local.split('\n')
    assert len(before) == len(after)
    for a, b in zip(before, after):
        if '^' in a:
            fa, fb = a.split('^'), b.split('^')
            n = len(fa) - 1
            assert fb[0] == fa[0] and len(fb) == max(n, 6) + 2, (a[:60], b[:60])
            assert all(fb[1 + k] == fa[1 + k % n] for k in range(6)), a[:60]
            assert fb[1 + 6] != '' or fa[1] == ''
    images = []
    for label in ('agree_btn_label1.png', 'agree_btn_label2.png', 'caption_tnc.png', 'close_btn_label1.png',
                'close_btn_label2.png'):
        b = zeu.read('assets/fr_' + label)
        assert 'assets/en_' + label in global_names and 'assets/fr_' + label not in global_names
        with zipfile.ZipFile(args.global_apk) as z:
            ten = png_size(z.read('assets/en_' + label))
        (args.out / 'apk' / ('fr_' + label)).write_bytes(b)
        images.append(('fr_' + label, png_size(b), ten))

    # column_fr.tsv: every key
    origins = collections.Counter()
    by_kind = collections.defaultdict(collections.Counter)
    reasons_en = collections.Counter()
    gap_by_key = {(f, c): (o, r) for f, c, o, r, _ in discarded}
    with open(args.out / 'column_fr.tsv', 'w', encoding='utf-8', newline='') as fh:
        w = csv.writer(fh, delimiter='\t', lineterminator='\n')
        w.writerow(['file', 'key', 'kind', 'origin', 'reason_if_english', 'french_text'])
        for file, d in dictionaries.items():
            for key in d.order:
                kind = kind_of(file, key)
                if (file, key) in choice:
                    text, origin = choice[(file, key)]
                    w.writerow([file, key, kind, origin, '', text])
                else:
                    o, r = gap_by_key.get((file, key), ('', 'aucun texte officiel'))
                    reason = (o + ' : ' + r) if o else r
                    w.writerow([file, key, kind, 'anglais', reason, ''])
                    origin = 'anglais'
                    reasons_en[' : '.join(reason.split(' : ')[:2]).split(' (')[0]] += 1
                origins[origin] += 1
                by_kind[kind][origin] += 1

    def tsv(label, header, lines):
        with open(args.out / label, 'w', encoding='utf-8', newline='') as fh:
            w = csv.writer(fh, delimiter='\t', lineterminator='\n')
            w.writerow(header)
            w.writerows(lines)

    tsv('replaced_figures.tsv', ['file', 'key', 'french_before', 'french_after', 'global_english'], replaced)
    tsv('list_unconfirmed_names.tsv', ['file', 'key', 'confidence', 'french', 'global_english', 'notes'],
        lists['noms_non_confirmes'])
    tsv('list_confirmed_names.tsv', ['file', 'key', 'confidence', 'french', 'global_english', 'check'],
        lists['noms_confirmes'])
    tsv('list_different_structures.tsv', ['file', 'key', 'confidence', 'french', 'global_english', 'reason'],
        lists['structures'])
    tsv('list_conflicts.tsv', ['file', 'key', 'global_english', 'french_texts', 'chosen', 'reason'],
        lists['conflits'])
    tsv('list_eu_duplicates.tsv', ['key', 'first_line', 'other_lines', 'same_up_to_formatting',
                                   'chosen_line', 'reason'], lists['doublons_eu'])
    tsv('list_set_aside.tsv', ['file', 'key', 'origin', 'reason', 'french_text'], discarded)

    # changes.tsv: what changes compared with the --before batch
    changes = []
    if column_before is not None:
        after = {}
        for file, d in dictionaries.items():
            for key in d.order:
                t, o = choice.get((file, key), ('', 'anglais'))
                after[(file, key)] = (o, t)
        for k in sorted(set(column_before) | set(after)):
            (oa, ta), (ob, tb) = column_before.get(k, ('absente', '')), after.get(k, ('absente', ''))
            if ta != tb:
                verdict = ('anglais → français' if not ta else 'français → anglais' if not tb else 'français changé')
                changes.append((k[0], k[1], verdict, oa, ob, ta, tb))
        tsv('changes.tsv', ['file', 'key', 'change', 'origin_before', 'origin_after', 'text_before',
                           'text_after'], changes)

    # REPORT.md
    n_batch = sum(len(t) for t in batch['texts'].values())
    L = [f'# Batch {args.out.name}: the French column of the client texts', '',
         'Produced by `scripts/language_fr.py` (batch B2 of the multilingual work). Official texts from gumi Europe '
         '(interface of the EU APK 1.6.9, announcements of the official EU forum), with the figures of the current game when only '
         'the figures differ (the user\'s rule)'
         + ('. **Plus the translation of the menus and of the interface** (rule 5, origin "traduit", the user\'s request '
            'of 2026-11-13): never the content (units, skills, items, quests, story), never in place of an '
            'official French; the doubtful ones stay in English (`a_trancher.tsv`).' if args.translations else
            '. No translation.')
         + ' Everywhere else, English.', '',
         '## What the batch contains', '',
         f'- `client_texts.json`: the overlay file `server/client_texts.json` (extension X13). {n_batch} French '
         f'texts in {len(batch["texts"])} sgtext dictionaries; the server publishes the 103 dictionaries with a '
         'seventh value (this text, otherwise the English of the line).',
         f'- `apk/text_local.csv`: the APK\'s `assets/text_local.csv` with seven values ({len(french_by_file["text_local.csv"])} '
         'French texts); the first six values of each line are those of the APK (checked by the tool).',
         '- `apk/fr_*.png`: ' + ', '.join(f'`{n}` ({t[0]}×{t[1]}, the English {e[0]}×{e[1]})' for n, t, e in images) + '.',
         '- `column_fr.tsv`: each key, the origin of its seventh value, and the reason when it is English.',
         '- Lists for the user: `list_unconfirmed_names.tsv`, `list_different_structures.tsv`, '
         '`list_conflicts.tsv`, `list_eu_duplicates.tsv`; also `list_confirmed_names.tsv` ("probables" or '
         '"à vérifier" names set after a check), `list_set_aside.tsv` (everything that stayed in English despite a French '
         'text) and `replaced_figures.tsv`.', '',
         '## Importing the batch', '',
         '- Admin › Overlay › Import: choose `client_texts.json` (the path `server/client_texts.json` is '
         'deduced from its shape), apply, then restart the server. `fr` must be in `BF_LANGUAGES` (it is the default).',
         '- Rolling back: Overlay › `server/client_texts.json` › Delete, then restart.',
         '- The APK: `scripts/tools.sh bash scripts/patch-apk.sh --accounts --language …` reads `apk/` (docs/accounts-client.md § 8).', '']
    ORIGINS = ('interface EU', 'forum tel quel', 'forum, chiffres remplacés', 'forum (conflit tranché)',
                'forum (conflit tranché par l\'utilisateur)', 'forum (nom validé par l\'utilisateur)', 'traduit', 'anglais')
    origins_before = collections.Counter(o for o, _ in column_before.values()) if column_before is not None else None
    if args.decisions:
        L += ['## The user\'s decisions', '',
              f'Read from `{args.decisions}` (copied into `decisions/`); they come before the mechanical rules.', '',
              f'- conflicts: {len(dec.conflicts)} chosen texts, set as is'
              + (''.join(f'; touch-up: `{c}` "{a}" becomes "{b}"' for c, a, b in dec.fixes)) + ';',
              f'- unconfirmed names: {sum(1 for v in dec.names.values() if v[0] == "Validé")} "Validé" (the French), '
              f'{sum(1 for v in dec.names.values() if v[0] == "NON")} "NON" (the Global\'s English);',
              '- repeated keys of text_fr.csv (`list_eu_duplicates.tsv`, choices and reasons in `decisions/duplicates_choice.tsv`): '
              + ', '.join(f'{k}: {n}' for k, n in sorted(duplicate_stats.items())) + ';',
              '- the 152 descriptions with a different structure: English, as before.', '']
    L += ['## How many keys in French', '']
    if origins_before is not None:
        L += [f'Before: batch `{args.before.name}`; after: this batch.', '', '| Origin | Before | After |', '|---|---|---|']
        for o in ORIGINS:
            L.append(f'| {o} | {origins_before[o]} | {origins[o]} |')
        fr_before = sum(n for o, n in origins_before.items() if o != 'anglais')
        fr_after = sum(n for o, n in origins.items() if o != 'anglais')
        L += [f'| **in French** | **{fr_before}** | **{fr_after}** |',
              f'| **total** | **{sum(origins_before.values())}** | **{sum(origins.values())}** |', '']
        verdicts = collections.Counter(c[2] for c in changes)
        by_origin = collections.Counter((c[2], c[4] if c[2] != 'français → anglais' else c[3]) for c in changes)
        L += [f'Keys whose seventh value changes: **{len(changes)}** (`changes.tsv`).', '']
        for g in ('anglais → français', 'français changé', 'français → anglais'):
            if verdicts[g]:
                L.append(f'- {g}: {verdicts[g]} (' + ', '.join(f'{o}: {n}' for (gg, o), n in sorted(by_origin.items())
                                                             if gg == g) + ')')
        L.append('')
    else:
        L += ['| Origin | Keys |', '|---|---|']
        for o in ORIGINS:
            L.append(f'| {o} | {origins[o]} |')
        L += [f'| **total** | **{sum(origins.values())}** |', '']
    if args.translations:
        scope_ = collections.defaultdict(collections.Counter)
        for file, d in dictionaries.items():
            for key in d.order:
                s = scope(file, key)
                if s is None:
                    continue
                o = choice.get((file, key), (None, 'anglais'))[1]
                scope_[s]['officiel' if o not in ('traduit', 'anglais') else o] += 1
        L += ['## Translation of the menus and of the interface (rule 5)', '',
              f'Read from `{args.translations}`; `glossaire.tsv`, `traductions.tsv`, `a_trancher.tsv` and `garde.tsv` '
              'copied into the batch. Each line was checked: interface key, the game\'s English, identical templates and '
              'edge spaces, non-empty text, no official French replaced.', '',
              '| Kind | Keys in scope | Official kept | Translated | In doubt (`a_trancher.tsv`) | Left in English |',
              '|---|---|---|---|---|---|']
        for s in sorted(scope_, key=lambda s: -sum(scope_[s].values())):
            c = scope_[s]
            L.append(f'| {s} | {sum(c.values())} | {c["officiel"]} | {c["traduit"]} | {doubts[s]} | {c["anglais"]} |')
        tot = collections.Counter()
        for c in scope_.values():
            tot.update(c)
        L += [f'| **total** | **{sum(tot.values())}** | **{tot["officiel"]}** | **{tot["traduit"]}** | '
              f'**{sum(n for s, n in doubts.items() if s != "Textes du serveur")}** | **{tot["anglais"]}** |', '',
              '"Left in English": the doubtful ones, the keys without text (empty, addresses, references to another key, '
              'no word), and those kept in English by the translators (`garde.tsv`: proper nouns, legal '
              'notices, test texts).', '',
              f'Texts of our server: {len(server)} translated (`server_texts_fr.tsv`), '
              f'{doubts["Textes du serveur"]} in doubt; they do not go into `client_texts.json`.', '']
    L += ['| Kind | Keys | interface EU | forum tel quel | forum, chiffres remplacés | conflit tranché | conflit tranché par '
          'l\'utilisateur | nom validé par l\'utilisateur | traduit | anglais |',
          '|---|---|---|---|---|---|---|---|---|---|']
    for kind in sorted(by_kind, key=lambda s: -sum(by_kind[s].values())):
        c = by_kind[kind]
        L.append(f'| {kind} | {sum(c.values())} | ' + ' | '.join(str(c[o]) for o in ORIGINS) + ' |')
    L += ['', '## Left in English, and why', '', '| Reason | Keys |', '|---|---|']
    for r, n in reasons_en.most_common():
        L.append(f'| {r} | {n} |')
    L += ['', '### Interface of the EU APK (text_fr.csv)', '']
    for k, n in sorted(stats_eu.items()):
        L.append(f'- {k}: {n}')
    L += [f'- keys repeated with different texts in text_fr.csv: {len(lists["doublons_eu"])}, the first line kept '
          '(rule of the EU client: `TextManager::loadCsvList` EU 0x890031 calls `CCMutableDictionary::setObject` 0x850e99 on '
          'each line, an insertion that does not replace a key already there; same thing on the Global, 0x1047b2c)'
          + (', except the line chosen in `decisions/doublons_choix.tsv` for truly different texts' if args.decisions else '')
          + '; `list_eu_duplicates.tsv`.', '', '### Forum (textes_fr.tsv)', '']
    for k, n in sorted(stats_forum.items()):
        L.append(f'- {k}: {n}')
    L += ['', f'## Descriptions with replaced figures ({len(replaced)})', '',
          'Only the figures differ: same number of values, in the same order, same unit (%, x) after each one, '
          'no value moved. The figures of the Global\'s English replace those of the French, written the French '
          'way (decimal comma, space as thousands separator); the rest of the text is the forum\'s.', '',
          '| Key | Before | After | Global English |', '|---|---|---|---|']
    for f, key, a, b, en in replaced:
        L.append(f'| `{key}` | {a} | {b} | {en} |')
    L += ['', '## Rules', '', __doc__.split('Rules (the details')[1].split('Outputs (--out')[0].strip(), '']
    if args.additions or args.server:
        L += ['', '## Batch 104: added keys and server texts', '']
        if additions:
            L += [f'{len(additions)} key(s) added to the dictionaries (`added` section, X13; the English for all '
                  'clients, the French as the seventh value; **texts to be validated by the maintainer**):', '',
                  '| Dictionary | Key | English | French | Source |', '|---|---|---|---|---|']
            L += [f'| {f} | `{c}` | {e} | {fr} | {s} |' for f, c, e, fr, s in additions]
        if args.server:
            L += ['', f'{len(server_taken)} server text(s) in the `server` section (X14: errors, rejections, '
                  f'gift messages, daily tasks); {len(server_ambiguous)} English text(s) translated in two ways, '
                  'left in English.']
    (args.out / 'REPORT.md').write_text('\n'.join(L), encoding='utf-8')

    # MANIFEST
    lines = ['# file\tbytes\tsha256']
    for p in sorted(args.out.rglob('*')):
        if p.is_file() and p.name not in ('MANIFEST', 'MANIFESTE'):
            b = p.read_bytes()
            lines.append(f'{p.relative_to(args.out).as_posix()}\t{len(b)}\t{sha256(b)}')
    lines.append('# sources')
    for p in (args.global_apk, args.eu_apk, args.forum, Path(__file__)):
        b = p.read_bytes()
        lines.append(f'{p.name}\t{len(b)}\t{sha256(b)}')
    sg = hashlib.sha256()
    for p in sorted(args.sgtext.glob('sgtext_*.zip')):
        sg.update(p.name.encode() + b'\0' + hashlib.sha256(p.read_bytes()).digest())
    lines.append(f'sgtext/ (103 zips, digest of the names and contents)\t-\t{sg.hexdigest()}')
    (args.out / 'MANIFEST').write_text('\n'.join(lines) + '\n', encoding='utf-8')
    print(f'batch: {n_batch} texts in {len(batch["texts"])} dictionaries; text_local.csv: '
          f'{len(french_by_file["text_local.csv"])}; replaced figures: {len(replaced)}')
    print('origins:', dict(origins))
    return 0


if __name__ == '__main__':
    sys.exit(main())
