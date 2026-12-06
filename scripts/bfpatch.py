"""Minimal patch of the Brave Frontier Global 2.19.6.0 client (arm64 lib) towards a private server.

Keeps the client as close as possible to the original: neither the Java code (classes.dex) nor the
resources are rebuilt, only a few bytes change.
  1. libgame.so:
     - discovery host "api-sl.bfww.gumi.sg" -> --host (19 characters max, port included);
     - MST re-download host (old S3 bucket) -> --res-host (56 characters max);
     - the 7 "https://" sites (shared literal, GumiLiveManager::init, reinitEndPoints) -> "http://".
  2. --package (optional): renames the package at equal length (e.g. sg.gumi.bravefrontdev) to
     coexist with the original or another patched client. In the binary string pools, only the exact
     entries change: package, 4 "authorities", C2D permission and declared permission
     START_BACKGROUND_SERVICE (AndroidManifest.xml), account type (res/xml/authenticator.xml).
     Java class names stay the original ones.
  3. --label (optional): displayed name, same length as "Brave Frontier" (resources.arsc).
  4. --tls ca (instead of --tls http, the default): the API stays on HTTPS.
     - the 7 "https://" sites are NOT modified (game files stay on HTTP no matter
       what: the "http://" prefix of the file host is another literal, never touched);
     - the pinned Go Daddy Class 2 root (a single PEM, read by BFCertificateProvider with
       BIO_new_mem_buf(pem, -1) then PEM_read_bio_X509, hence terminated by the final zero) is replaced by
       --ca-pem: a single CA, 1,445 bytes at most, padded with zeros up to the original slot.
     - --host (API) and --res-host (files) are set separately: /dls announces both.
  5. --accounts (optional, can be combined with --tls): "username + password" player accounts
     (docs/accounts-client.md):
     - libgame.so: the patches of scripts/accounts/patches.json, assembled from
       scripts/accounts/accounts.s (support button -> transfer input, widened fields, menu
       "Account" button, "Secure your account?" window of the home screen, and their code, added
       in a free area); rejected if patches.json no longer matches accounts.s;
     - AndroidManifest.xml: android:usesCleartextTraffic="true" on <application>, so that the
       game's WebView displays pages over HTTP (Account, terms of use, credits);
     - assets/: the textures of the "Account" button (scripts/accounts/assets) and the files of the title's
       transfer screens, taken from the content served by the server (--content).
  6. --language (optional, can be combined with --accounts and --tls): the client's language choice,
     dormant (batches B1 and B3 of the multilingual work, docs/accounts-client.md § 8):
     - libgame.so: the patches of scripts/language/patches.json, assembled from
       scripts/language/language.s (phone language by default, filtered; language button in
       the options; language screen limited to languages that have a text column; French
       column); rejected if patches.json no longer matches language.s;
     - assets/ (batch B3, --language-fr: the apk/ folder of the batch from scripts/language_fr.py):
       text_local.csv with seven values, rejected if it changes anything other than the seventh value, and
       the 5 French images of the EU that have a localized equivalent (fr_agree_btn_label1/2,
       fr_caption_tnc, fr_close_btn_label1/2). No manifest.
  7. --shop (optional, requires --accounts): the Gems button of the Shop menu opens the server's
     shop page in the WebView (batch B5, docs/web/shop.md § 9):
     - libgame.so only: the patches of scripts/shop/patches.json, assembled from
       scripts/shop/shop.s; rejected if patches.json no longer matches shop.s, or
       if the addresses of the --accounts code it calls ("requires" field) are no longer those
       of scripts/accounts/patches.json. Neither manifest nor asset.
Each slot is checked before writing; nothing is written on a mismatch.
Then: removal of lib/armeabi-v7a and of the old signature, zipalign, apksigner signature.

The libgame.so offsets come from the reverse-engineering work published by the project
joppe2001/bf-private-server (tools/patch_apk.py), cross-checked with our own analysis.

Usage (in the tools container):
  python3 -I scripts/bfpatch.py --apk IN.apk --out OUT.apk --host 192.0.2.23:9960 \
      --package sg.gumi.bravefrontdev --label "BF Dev (local)" \
      --keystore-props /data/keys/keystore.properties
  python3 -I scripts/bfpatch.py --apk IN.apk --out OUT.apk --tls ca --ca-pem /data/keys/tls/ca.crt \
      --host 192.0.2.23:9443 --res-host 192.0.2.23:9960 --keystore-props /data/keys/keystore.properties
  python3 -I scripts/bfpatch.py --apk IN.apk --out OUT.apk --host 10.0.2.2:9960 --accounts \
      --package sg.gumi.bravefrontdev --label "BF Dev (local)" --keystore-props /data/keys/keystore.properties
"""
import argparse
import hashlib
import json
import os
import re
import struct
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path

LIB = 'lib/arm64-v8a/libgame.so'
LIB_SHA256 = '076c8ed12e84d122938255c1530a4d4b1853d876b5928dd0c2389538fc4cad95'
DROP_PREFIXES = ('lib/armeabi-v7a/',)

DISCOVERY_HOST_OFFSET = 0x232711F
DISCOVERY_HOST_ORIGINAL = b'api-sl.bfww.gumi.sg\0'
REDOWNLOAD_HOST_OFFSET = 0x23270E6
REDOWNLOAD_HOST_ORIGINAL = b'bravefrontier-dlc-130.s3-website-us-west-1.amazonaws.com\0'

# (file offset = virtual address, original bytes, patched bytes, role)
HTTP_PATCHES = [
    (0x2369CE3, b'https://\0', b'http://\0\0', 'literal "https://" (getPhpUrl & co)'),
    (0xF5FBEC, bytes.fromhex('694ec7f2'), bytes.fromhex('49e7c5f2'), 'GumiLiveManager::init movk x9,#0x2f3a,lsl#32'),
    (0xF5FBF0, bytes.fromhex('08028052'), bytes.fromhex('c8018052'), 'GumiLiveManager::init mov w8,#0xe'),
    (0xF5FBF4, bytes.fromhex('e9e5e5f2'), bytes.fromhex('e905e0f2'), 'GumiLiveManager::init movk x9,#0x2f,lsl#48'),
    (0x1C7A5C8, bytes.fromhex('08028052'), bytes.fromhex('c8018052'), 'reinitEndPoints mov w8,#0xe'),
    (0x1C7A5DC, bytes.fromhex('684ec7f2'), bytes.fromhex('48e7c5f2'), 'reinitEndPoints movk x8,#0x2f3a,lsl#32'),
    (0x1C7A5E0, bytes.fromhex('e8e5e5f2'), bytes.fromhex('e805e0f2'), 'reinitEndPoints movk x8,#0x2f,lsl#48'),
]

# Pinned root: "-----BEGIN CERTIFICATE-----" ... "-----END CERTIFICATE-----\n" (1,445 bytes) then
# a zero. The slot is therefore 1,446 bytes; the next string ("9PWWebView"…) starts right after.
CA_OFFSET = 0x2318F2F
CA_PEM_MAX = 1445
CA_SLOT = CA_PEM_MAX + 1
# SHA-256 of the original 1,446 bytes (Go Daddy Class 2 Certification Authority PEM and final zero)
CA_ORIGINAL_SHA256 = 'cbfb7dcf86bc532d0f503479109faa03fcc68d6b98ef121252551d365b5b4605'

ORIG_PKG = 'sg.gumi.bravefrontier'
# Manifest entries that depend on the package name (class names, for their part, do not change)
PKG_SUFFIXES = ('', '.FacebookInitProvider', '.IronsourceLifecycleProvider', '.firebaseinitprovider',
                '.vungle-provider', '.permission.C2D_MESSAGE')
# Non-system permission that the manifest *declares* (<permission>): only one installed app can
# own it, hence INSTALL_FAILED_DUPLICATE_PERMISSION next to the original or another patched client.
# Redeclared system permissions (INTERNET…) do not cause this problem. Replacement name
# of the same length: suffix added to the new package (21 + 22 = 43 characters).
DECLARED_PERMS = {'android.permission.START_BACKGROUND_SERVICE': '.perm.START_BG_SERVICE'}
AUTH_XML = 'res/xml/authenticator.xml'
ORIG_LABEL = 'Brave Frontier'

# --accounts: assembled patches (scripts/accounts/assemble.py), textures added to the assets
ACCOUNTS_DIR = Path(__file__).resolve().parent / 'accounts'
ACCOUNTS_JSON = ACCOUNTS_DIR / 'patches.json'
ACCOUNTS_SOURCE = ACCOUNTS_DIR / 'accounts.s'
ACCOUNTS_ASSETS = ('menu_bf_account_btn1.png', 'menu_bf_account_btn2.png')
# Files of the title's transfer screens (scenes 31 to 33 of the APK's resourceMap) missing from the
# original assets: the game downloads them only on demand, after login. Without them, a
# new device has neither layout nor buttons on the title screen (black screen). Game data:
# taken from the content served by the server (--content, data/game/assets/content), never versioned.
ACCOUNTS_CONTENT = (
    '_dlcbundle/layout_title_transfer_code_input.csv',
    '_dlcbundle/layout_title_transfer_code_confirm.csv',
    '_dlcbundle/layout_title_transfer_code_done.csv',
    'friend_id_search/friend_id_search_search_id_area.png',
    'friend_id_search/friend_id_search_player_id_area.png',
    'common/button/privilege_transmission_btn_label1.png',
    'common/button/privilege_transmission_btn_label2.png',
    'common/button/sub_s_r_btn1.png',
    'common/button/sub_s_r_btn2.png',
    'common/button/back_btn_label1.png',
    'common/button/back_btn_label2.png',
    'common/detail_btn_label1.png',
    'common/detail_btn_label2.png',
)
# --language: assembled patches (scripts/accounts/assemble.py --source scripts/language/language.s)
LANGUAGE_DIR = Path(__file__).resolve().parent / 'language'
LANGUAGE_JSON = LANGUAGE_DIR / 'patches.json'
LANGUAGE_SOURCE = LANGUAGE_DIR / 'language.s'
# --language-fr (batch B3): text_local.csv with seven values and the French images of the EU that have
# a localized equivalent in Global (CommonUtils::getTextureForResourceLan: <language>_<name>, otherwise
# en_<name>). Game data, produced by scripts/language_fr.py, never versioned.
TEXT_LOCAL = 'assets/text_local.csv'
LANGUAGE_FR_IMAGES = ('agree_btn_label1.png', 'agree_btn_label2.png', 'caption_tnc.png',
                    'close_btn_label1.png', 'close_btn_label2.png')
# --shop: assembled patches (scripts/accounts/assemble.py --source scripts/shop/shop.s),
# which call the --accounts code ("requires" field of patches.json)
REPO = Path(__file__).resolve().parent.parent
SHOP_DIR = Path(__file__).resolve().parent / 'shop'
SHOP_JSON = SHOP_DIR / 'patches.json'
SHOP_SOURCE = SHOP_DIR / 'shop.s'
ANDROID_NS = 'http://schemas.android.com/apk/res/android'
CLEARTEXT_ATTR = 'usesCleartextTraffic'
CLEARTEXT_RES_ID = 0x010104EC  # android:usesCleartextTraffic


def slot_patch(offset: int, original: bytes, value: str, label: str) -> tuple[int, bytes, bytes, str]:
    raw = value.encode('ascii')
    if not raw or len(raw) >= len(original):
        raise SystemExit(f'{label}: "{value}" must be between 1 and {len(original) - 1} characters')
    return offset, original, raw + b'\0' * (len(original) - len(raw)), f'{label} -> {value}'


def check_ca_pem(pem: bytes) -> bytes:
    """Checks the user's CA and returns the 1,446-byte slot (PEM, zeros)."""
    text = pem.replace(b'\r\n', b'\n')
    if not text.endswith(b'\n'):
        text += b'\n'
    if len(text) > CA_PEM_MAX:
        raise SystemExit(f'--ca-pem: {len(text)} bytes, at most {CA_PEM_MAX} (a single CA, preferably ECDSA P-256)')
    if text.count(b'-----BEGIN CERTIFICATE-----') != 1 or text.count(b'-----END CERTIFICATE-----') != 1 \
            or not text.startswith(b'-----BEGIN CERTIFICATE-----\n'):
        raise SystemExit('--ca-pem: a single PEM certificate expected, with no text before or after')
    if b'\0' in text or any(c > 0x7F for c in text):
        raise SystemExit('--ca-pem: ASCII PEM expected')
    # Must be a valid, self-signed certificate, and a CA (otherwise the client's OpenSSL 1.1 rejects it)
    try:
        out = subprocess.run(['openssl', 'x509', '-noout', '-subject', '-issuer', '-ext', 'basicConstraints', '-checkend', '0'],
                             input=text, capture_output=True, check=True).stdout.decode()
    except (OSError, subprocess.CalledProcessError) as e:
        raise SystemExit(f'--ca-pem: openssl cannot read this certificate ({e})')
    lines = {k: v.strip() for k, _, v in (l.partition('=') for l in out.splitlines()) if v}
    if lines.get('subject') != lines.get('issuer'):
        raise SystemExit('--ca-pem: certificate not self-signed (a root is expected)')
    if 'CA:TRUE' not in out:
        raise SystemExit('--ca-pem: basicConstraints CA:TRUE missing')
    if 'Certificate will expire' in out:
        raise SystemExit('--ca-pem: certificate expired')
    print(f'  CA: {lines.get("subject")} ({len(text)} bytes out of {CA_PEM_MAX})')
    return text + b'\0' * (CA_SLOT - len(text))


def assembled_patches(path: Path, source: Path, what: str) -> list[tuple[int, bytes, bytes, str]]:
    """libgame.so patches read from an assemble.py patches.json, checked against its source."""
    doc = json.loads(path.read_text(encoding='utf-8'))
    if doc.get('lib_sha256') != LIB_SHA256:
        raise SystemExit(f'{path}: written for another libgame.so, aborting')
    if hashlib.sha256(source.read_bytes()).hexdigest() != doc.get('source_sha256'):
        raise SystemExit(f'{path} no longer matches {source.name}: rerun '
                         'scripts/accounts/assemble.py (see docs/accounts-client.md), aborting')
    return [(int(p['offset'], 16), bytes.fromhex(p['old']), bytes.fromhex(p['new']), f'{what}: ' + p['role'])
            for p in doc['patches']]


def accounts_patches() -> list[tuple[int, bytes, bytes, str]]:
    """--accounts patches of libgame.so, read from scripts/accounts/patches.json."""
    return assembled_patches(ACCOUNTS_JSON, ACCOUNTS_SOURCE, 'accounts')


def language_patches() -> list[tuple[int, bytes, bytes, str]]:
    """--language patches of libgame.so, read from scripts/language/patches.json."""
    return assembled_patches(LANGUAGE_JSON, LANGUAGE_SOURCE, 'language')


def shop_patches() -> list[tuple[int, bytes, bytes, str]]:
    """--shop patches of libgame.so, read from scripts/shop/patches.json. They call the
    code added by --accounts: each address listed in "requires" must be the one in the
    required patches.json (scripts/accounts/patches.json), which is applied along with them."""
    patches = assembled_patches(SHOP_JSON, SHOP_SOURCE, 'shop')
    doc = json.loads(SHOP_JSON.read_text(encoding='utf-8'))
    requires = doc.get('requires') or {}
    if set(requires) != {ACCOUNTS_JSON.relative_to(REPO).as_posix()}:
        raise SystemExit(f'{SHOP_JSON}: "requires" must name scripts/accounts/patches.json, aborting')
    for rel_path, addresses in requires.items():
        symbols = json.loads((REPO / rel_path).read_text(encoding='utf-8')).get('symbols', {})
        for sym_name, address in addresses.items():
            if symbols.get(sym_name) != address:
                raise SystemExit(f'{SHOP_JSON} expects {sym_name} at {address}, {rel_path} puts it at '
                                 f'{symbols.get(sym_name)}: rerun scripts/accounts/assemble.py --source '
                                 'scripts/shop/shop.s (see docs/accounts-client.md § 9), aborting')
    return patches


def check_text_local(original: bytes, modified: bytes) -> bytes:
    """text_local.csv with seven values (batch B3): rejected if it changes anything other than the seventh.

    Line by line: same key; the first six values are those of the APK, a short line
    (n values) completed with v[k mod n], which every language already reads (TextManager::loadCsv
    starts again from the beginning of the line when a "^" is missing); the added seventh value, empty
    only if the English one is; extra values kept after it; a line without "^"
    unchanged."""
    try:
        a, b = original.decode('utf-8').split('\n'), modified.decode('utf-8').split('\n')
    except UnicodeDecodeError:
        raise SystemExit('--language-fr: text_local.csv is not UTF-8, aborting')
    if len(a) != len(b):
        raise SystemExit(f'--language-fr: text_local.csv has {len(b)} lines, the APK {len(a)}, aborting')
    french = 0
    for num, (la, lb) in enumerate(zip(a, b), 1):
        if '^' not in la:
            if la != lb:
                raise SystemExit(f'--language-fr: text_local.csv, line {num} changed, aborting')
            continue
        fa, fb = la.split('^'), lb.split('^')
        va, vb = fa[1:], fb[1:]
        n = len(va)
        expected = [va[k % n] for k in range(6)] if n < 6 else va[:6]
        if fb[0] != fa[0] or vb[:6] != expected or vb[7:] != va[6:] or len(vb) != max(n, 6) + 1:
            raise SystemExit(f'--language-fr: text_local.csv, line {num} ({fa[0]}): only a seventh value '
                             'may be added, aborting')
        if vb[6] == '' and va[0] != '':
            raise SystemExit(f'--language-fr: text_local.csv, line {num} ({fa[0]}): empty seventh value, aborting')
        if any(c in vb[6] for c in '\r\x00'):
            raise SystemExit(f'--language-fr: text_local.csv, line {num} ({fa[0]}): forbidden character, aborting')
        french += vb[6] != va[0]
    print(f'  text_local.csv with seven values: {french} French value(s), English elsewhere')
    return modified


def patch_lib(lib: bytes, host: str, res_host: str, tls: str = 'http', ca_pem: bytes | None = None,
              accounts: bool = False, language: bool = False, shop: bool = False) -> bytes:
    if hashlib.sha256(lib).hexdigest() != LIB_SHA256:
        raise SystemExit(f'{LIB}: not the known 2.19.6.0 build, aborting')
    if shop and not accounts:
        raise SystemExit('--shop requires --accounts (shared code and page token), aborting')
    patches = [
        slot_patch(DISCOVERY_HOST_OFFSET, DISCOVERY_HOST_ORIGINAL, host, 'discovery host'),
        slot_patch(REDOWNLOAD_HOST_OFFSET, REDOWNLOAD_HOST_ORIGINAL, res_host, 'MST re-download host'),
    ]
    if tls == 'ca':
        # original slot checked in full (hash), not only its beginning
        if hashlib.sha256(lib[CA_OFFSET:CA_OFFSET + CA_SLOT]).hexdigest() != CA_ORIGINAL_SHA256:
            raise SystemExit(f'unexpected bytes at {CA_OFFSET:#x} (Go Daddy root), aborting')
        slot = check_ca_pem(ca_pem or b'')
        patches.append((CA_OFFSET, lib[CA_OFFSET:CA_OFFSET + CA_SLOT], slot, 'pinned Go Daddy root -> user\'s CA'))
    else:
        patches += HTTP_PATCHES
    if accounts:
        patches += accounts_patches()
    if language:
        patches += language_patches()
    if shop:
        patches += shop_patches()
    if accounts or language or shop:
        order = sorted(patches)
        for (o1, a1, _, l1), (o2, _, _, l2) in zip(order, order[1:]):
            if o1 + len(a1) > o2:
                raise SystemExit(f'overlapping patches: {l1} / {l2}, aborting')
    data = bytearray(lib)
    for offset, old, new, label in patches:  # check everything before writing anything
        if data[offset:offset + len(old)] != old:
            raise SystemExit(f'unexpected bytes at {offset:#x} ({label}), aborting')
    for offset, old, new, label in patches:
        data[offset:offset + len(new)] = new
        print(f'  patch {offset:#09x}  {label}')
    return bytes(data)


def pool_rename(data: bytes, pool_off: int, mapping: dict[str, str], expect: int, what: str) -> bytes:
    """Replaces in place, at equal length, the exact entries of a ResStringPool (UTF-8 or UTF-16)."""
    buf = bytearray(data)
    typ, hsz, _size = struct.unpack_from('<HHI', buf, pool_off)
    if typ != 0x0001:
        raise SystemExit(f'{what}: string pool not found')
    count, _styles, flags, sstart, _ = struct.unpack_from('<IIIII', buf, pool_off + 8)
    utf8 = bool(flags & 0x100)
    done = 0
    for i in range(count):
        p = pool_off + sstart + struct.unpack_from('<I', buf, pool_off + hsz + 4 * i)[0]
        if utf8:
            p += 2 if buf[p] & 0x80 else 1  # length in UTF-16 characters, ignored
            n = buf[p]
            if n & 0x80:
                n = ((n & 0x7F) << 8) | buf[p + 1]
                p += 2
            else:
                p += 1
            enc, old = 'utf-8', bytes(buf[p:p + n])
        else:
            n = struct.unpack_from('<H', buf, p)[0]
            p += 2
            if n & 0x8000:
                n = ((n & 0x7FFF) << 16) | struct.unpack_from('<H', buf, p)[0]
                p += 2
            enc, old = 'utf-16le', bytes(buf[p:p + 2 * n])
        text = old.decode(enc, 'replace')
        if text in mapping:
            new = mapping[text].encode(enc)
            if len(new) != len(old):
                raise SystemExit(f'{what}: "{mapping[text]}" must have the length of "{text}"')
            buf[p:p + len(new)] = new
            done += 1
    if done != expect:
        raise SystemExit(f'{what}: {done} string(s) renamed instead of {expect}, aborting')
    print(f'  renaming {what}: {done} string(s)')
    return bytes(buf)


def add_cleartext(data: bytes) -> bytes:
    """Adds android:usesCleartextTraffic="true" to <application> of a binary manifest (AXML).

    - the string "usesCleartextTraffic" is added at the end of the pool (UTF-16, no styles);
    - the resource id table (aligned with the first strings of the pool) is
      extended up to it: 0 for the strings in between ("no id", like
      a string outside the table), 0x010104ec for it; no other reference changes;
    - the attribute (boolean true) is inserted in id order, as aapt2 does:
      the system reads the manifest attributes in that order.
    """
    typ, hsz, size = struct.unpack_from('<HHI', data, 0)
    if typ != 0x0003 or size != len(data):
        raise SystemExit('AndroidManifest.xml: binary manifest expected, aborting')
    chunks, off = [], hsz
    while off < size:
        ctyp, chsz, csize = struct.unpack_from('<HHI', data, off)
        if csize < chsz or off + csize > size:
            raise SystemExit('AndroidManifest.xml: malformed chunk, aborting')
        chunks.append([ctyp, data[off:off + csize]])
        off += csize
    if len(chunks) < 3 or chunks[0][0] != 0x0001 or chunks[1][0] != 0x0180:
        raise SystemExit('AndroidManifest.xml: string pool then resource table expected, aborting')
    pool = chunks[0][1]
    phsz = struct.unpack_from('<H', pool, 2)[0]
    count, styles, flags, sstart, _ = struct.unpack_from('<IIIII', pool, 8)
    if styles or flags & 0x101 or sstart != phsz + 4 * count:
        raise SystemExit('AndroidManifest.xml: unsorted UTF-16 pool without styles expected, aborting')
    strings = []
    for i in range(count):
        p = sstart + struct.unpack_from('<I', pool, phsz + 4 * i)[0]
        n = struct.unpack_from('<H', pool, p)[0]
        if n & 0x8000:
            raise SystemExit('AndroidManifest.xml: string too long, aborting')
        strings.append(pool[p + 2:p + 2 + 2 * n].decode('utf-16le'))
    if CLEARTEXT_ATTR in strings:
        raise SystemExit(f'AndroidManifest.xml: {CLEARTEXT_ATTR} already present, aborting')
    if strings.count(ANDROID_NS) != 1:
        raise SystemExit('AndroidManifest.xml: android namespace not found, aborting')
    ns_index, new_index = strings.index(ANDROID_NS), count
    # pool: one more offset, the string at the end of the data, padded to 4 bytes
    sdata = pool[sstart:]
    offsets = pool[phsz:sstart] + struct.pack('<I', len(sdata))
    sdata += struct.pack('<H', len(CLEARTEXT_ATTR)) + CLEARTEXT_ATTR.encode('utf-16le') + b'\0\0'
    sdata += b'\0' * (-len(sdata) % 4)
    nstart = phsz + len(offsets)
    header = bytearray(pool[:phsz])
    struct.pack_into('<HHIIIIII', header, 0, 0x0001, phsz, nstart + len(sdata), count + 1, 0, flags, nstart, 0)
    chunks[0][1] = bytes(header) + offsets + sdata
    # resource id table
    rmap = chunks[1][1]
    rhsz = struct.unpack_from('<H', rmap, 2)[0]
    ids = list(struct.unpack_from(f'<{(len(rmap) - rhsz) // 4}I', rmap, rhsz))
    if len(ids) > new_index:
        raise SystemExit('AndroidManifest.xml: resource table longer than the pool, aborting')
    old_ids = list(ids)
    ids += [0] * (new_index - len(ids)) + [CLEARTEXT_RES_ID]
    chunks[1][1] = struct.pack('<HHI', 0x0180, rhsz, rhsz + 4 * len(ids)) + rmap[8:rhsz] + struct.pack(f'<{len(ids)}I', *ids)
    # <application>
    done = 0
    for chunk in chunks[2:]:
        if chunk[0] != 0x0102:
            continue
        node = chunk[1]
        nhsz = struct.unpack_from('<H', node, 2)[0]
        ens, ename, astart, asize, acount, id_i, class_i, style_i = struct.unpack_from('<IIHHHHHH', node, nhsz)
        if ename >= count or strings[ename] != 'application' or ens != 0xFFFFFFFF:
            continue
        if asize != 20:
            raise SystemExit('AndroidManifest.xml: 20-byte attributes expected, aborting')
        base = nhsz + astart
        attrs = [node[base + 20 * k:base + 20 * (k + 1)] for k in range(acount)]
        if base + 20 * acount != len(node):
            raise SystemExit('AndroidManifest.xml: malformed <application>, aborting')

        def res_id(attr: bytes) -> int:
            name = struct.unpack_from('<I', attr, 4)[0]
            return old_ids[name] if name < len(old_ids) else 0
        pos = next((k for k, a in enumerate(attrs) if res_id(a) == 0 or res_id(a) > CLEARTEXT_RES_ID), acount)
        new_attr = struct.pack('<IIIHBBI', ns_index, new_index, 0xFFFFFFFF, 8, 0, 0x12, 0xFFFFFFFF)  # TYPE_INT_BOOLEAN, true
        attrs.insert(pos, new_attr)
        idx = [i + 1 if i > pos else i for i in (id_i, class_i, style_i)]  # 1-based indices, 0 = none
        head = bytearray(node[:base])
        struct.pack_into('<I', head, 4, len(head) + 20 * len(attrs))
        struct.pack_into('<HHHH', head, nhsz + 12, len(attrs), *idx)
        chunk[1] = bytes(head) + b''.join(attrs)
        done += 1
    if done != 1:
        raise SystemExit(f'AndroidManifest.xml: {done} <application> element(s), aborting')
    body = b''.join(c[1] for c in chunks)
    print(f'  manifest: android:{CLEARTEXT_ATTR}="true" on <application>')
    return struct.pack('<HHI', 0x0003, hsz, hsz + len(body)) + data[8:hsz] + body


def rebuild_zip(src: Path, dst: Path, replacements: dict[str, bytes], additions: dict[str, bytes] | None = None) -> None:
    with zipfile.ZipFile(src) as zin, zipfile.ZipFile(dst, 'w') as zout:
        for info in zin.infolist():
            name = info.filename
            if name.startswith(DROP_PREFIXES):
                continue
            if name.startswith('META-INF/') and name.rsplit('.', 1)[-1] in ('RSA', 'DSA', 'EC', 'SF', 'MF'):
                continue  # old signature
            new = zipfile.ZipInfo(name, date_time=info.date_time)
            new.compress_type = info.compress_type  # resources.arsc stays "stored", required by Android 11+
            new.external_attr = info.external_attr
            zout.writestr(new, replacements.get(name) or zin.read(name))
        if additions:
            date = zin.getinfo('AndroidManifest.xml').date_time  # fixed date: reproducible APK
            for name, payload in additions.items():
                if name in zin.namelist():
                    raise SystemExit(f'{name} already exists in the APK, aborting')
                new = zipfile.ZipInfo(name, date_time=date)
                new.compress_type = zipfile.ZIP_STORED  # like the other PNGs of the APK
                zout.writestr(new, payload)


def read_props(path: Path) -> dict[str, str]:
    props = {}
    for line in path.read_text().splitlines():
        if '=' in line and not line.lstrip().startswith('#'):
            k, v = line.split('=', 1)
            props[k.strip()] = v.strip()
    return props


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument('--apk', type=Path, required=True)
    ap.add_argument('--out', type=Path, required=True)
    ap.add_argument('--host', required=True, help='discovery host[:port] (/dls), 19 characters max')
    ap.add_argument('--res-host', help='MST re-download host[:port] (default: --host)')
    ap.add_argument('--tls', choices=('http', 'ca'), default='http',
                    help='http (default): everything over HTTP; ca: API over HTTPS with --ca-pem, files over HTTP')
    ap.add_argument('--ca-pem', type=Path, help='user\'s CA (--tls ca), 1,445 bytes at most')
    ap.add_argument('--package', help=f'new package, {len(ORIG_PKG)} characters like {ORIG_PKG}')
    ap.add_argument('--label', help=f'displayed name, {len(ORIG_LABEL)} characters like "{ORIG_LABEL}"')
    ap.add_argument('--accounts', action='store_true',
                    help='"username + password" accounts: patches from scripts/accounts, HTTP allowed in the WebView')
    ap.add_argument('--content', type=Path,
                    help='--accounts: content/ directory served by the server (files of the title transfer screens)')
    ap.add_argument('--language', action='store_true',
                    help='language choice: phone language by default, language button in the options, '
                         'French column (patches from scripts/language)')
    ap.add_argument('--language-fr', type=Path,
                    help='--language: apk/ directory of the batch from scripts/language_fr.py (text_local.csv with seven values, '
                         'fr_*.png images)')
    ap.add_argument('--shop', action='store_true',
                    help='Gems button of the Shop menu -> server shop page (patches from scripts/shop); '
                         'requires --accounts')
    ap.add_argument('--raids', action='store_true',
                    help='guild raids (batch R2, docs/guild-raids.md): classes.dex fixed by scripts/raids/dex.py')
    ap.add_argument('--keystore-props', type=Path, required=True)
    args = ap.parse_args()
    if args.accounts != bool(args.content):
        raise SystemExit('--accounts and --content go together')
    if args.language != bool(args.language_fr):
        raise SystemExit('--language and --language-fr go together')
    if args.shop and not args.accounts:
        raise SystemExit('--shop requires --accounts (shared code and page token)')

    if args.package is not None and not (len(args.package) == len(ORIG_PKG) and args.package != ORIG_PKG
                                         and re.fullmatch(r'[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+', args.package)):
        raise SystemExit(f'--package: valid package name of {len(ORIG_PKG)} characters expected')
    if args.label is not None and len(args.label.encode('utf-8')) != len(ORIG_LABEL):
        raise SystemExit(f'--label: {len(ORIG_LABEL)} ASCII characters expected')

    if args.tls == 'ca' and not args.ca_pem:
        raise SystemExit('--tls ca requires --ca-pem')
    if args.tls == 'http' and args.ca_pem:
        raise SystemExit('--ca-pem only makes sense with --tls ca')
    props = read_props(args.keystore_props)
    replacements: dict[str, bytes] = {}
    with zipfile.ZipFile(args.apk) as z:
        if args.tls == 'ca':
            print(f'Patching {LIB} for https://{args.host} (API), http://{args.res_host or args.host} (files):')
        else:
            print(f'Patching {LIB} for http://{args.host}:')
        replacements[LIB] = patch_lib(z.read(LIB), args.host, args.res_host or args.host, args.tls,
                                      args.ca_pem.read_bytes() if args.ca_pem else None, args.accounts, args.language,
                                      args.shop)
        if args.package:
            mapping = {ORIG_PKG + s: args.package + s for s in PKG_SUFFIXES}
            mapping.update({perm: args.package + suffix for perm, suffix in DECLARED_PERMS.items()})
            replacements['AndroidManifest.xml'] = pool_rename(z.read('AndroidManifest.xml'), 8, mapping,
                                                              len(mapping), 'AndroidManifest.xml')
            replacements[AUTH_XML] = pool_rename(z.read(AUTH_XML), 8, {ORIG_PKG: args.package}, 1, AUTH_XML)
        if args.label:
            arsc = z.read('resources.arsc')
            header_size = struct.unpack_from('<H', arsc, 2)[0]
            replacements['resources.arsc'] = pool_rename(arsc, header_size, {ORIG_LABEL: args.label}, 1,
                                                         'resources.arsc')
        additions: dict[str, bytes] = {}
        if args.accounts:
            manifest = replacements.get('AndroidManifest.xml') or z.read('AndroidManifest.xml')
            replacements['AndroidManifest.xml'] = add_cleartext(manifest)
            for name in ACCOUNTS_ASSETS:
                additions['assets/' + name] = (ACCOUNTS_DIR / 'assets' / name).read_bytes()
            for rel in ACCOUNTS_CONTENT:
                src = args.content / rel
                if not src.is_file():
                    raise SystemExit(f'--content: {src} not found (game data, see docs/accounts-client.md)')
                additions['assets/' + src.name] = src.read_bytes()
            print(f'  assets added: {", ".join(ACCOUNTS_ASSETS)} and {len(ACCOUNTS_CONTENT)} files of the transfer screens')
        if args.language:
            src = args.language_fr / 'text_local.csv'
            if not src.is_file():
                raise SystemExit(f'--language-fr: {src} not found (batch from scripts/language_fr.py, see docs/accounts-client.md)')
            replacements[TEXT_LOCAL] = check_text_local(z.read(TEXT_LOCAL), src.read_bytes())
            names = set(z.namelist())
            for sym_name in LANGUAGE_FR_IMAGES:
                img = args.language_fr / ('fr_' + sym_name)
                if not img.is_file():
                    raise SystemExit(f'--language-fr: {img} not found')
                b = img.read_bytes()
                if b[:8] != b'\x89PNG\r\n\x1a\n':
                    raise SystemExit(f'--language-fr: {img} is not a PNG image')
                if 'assets/en_' + sym_name not in names:
                    raise SystemExit(f'--language-fr: the APK has no assets/en_{sym_name}, aborting')
                additions['assets/fr_' + sym_name] = b
            print(f'  assets (language): text_local.csv with seven values, {len(LANGUAGE_FR_IMAGES)} fr_*.png images')
        if args.raids:
            # Guild raids (batch R2): the only change to the Java code of the APK.
            sys.path.insert(0, str(Path(__file__).resolve().parent / 'raids'))
            sys.dont_write_bytecode = True  # no __pycache__ in the repository
            import dex as raids_dex
            replacements['classes.dex'] = raids_dex.patch_dex(z.read('classes.dex'))
            print(f'  classes.dex (raids): Pusher WebSocket to the API host, signal "{raids_dex.SIGNAL}"')

    with tempfile.TemporaryDirectory() as tmp:
        unaligned, aligned, signed = (Path(tmp) / n for n in ('u.apk', 'a.apk', 's.apk'))
        rebuild_zip(args.apk, unaligned, replacements, additions)
        subprocess.run(['zipalign', '-f', '-p', '4', str(unaligned), str(aligned)], check=True)
        env = {**os.environ, 'BF_KS_PASS': props['password']}
        subprocess.run(['apksigner', 'sign', '--ks', props['storeFile'], '--ks-key-alias', props['alias'],
                        '--ks-pass', 'env:BF_KS_PASS', '--key-pass', 'env:BF_KS_PASS',
                        '--out', str(signed), str(aligned)], check=True, env=env)
        subprocess.run(['apksigner', 'verify', str(signed)], check=True)
        args.out.parent.mkdir(parents=True, exist_ok=True)
        args.out.write_bytes(signed.read_bytes())
    print(f'Wrote {args.out} ({args.out.stat().st_size / 1e6:.1f} MB), signed and verified')
    return 0


if __name__ == '__main__':
    sys.exit(main())
