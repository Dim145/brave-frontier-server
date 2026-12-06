"""Assembles scripts/accounts/accounts.s and writes scripts/accounts/patches.json (patch --accounts).
With --source, another source of the same format, and its patches.json next to it (for example
scripts/language/language.s, patch --language, docs/accounts-client.md § 8, or
scripts/shop/shop.s, patch --shop, § 9).

A source can call the code added by another one (@requires, for example shop.s, which
calls account_handle from accounts.s): the addresses are read from the other source's patches.json,
which must be up to date (SHA-256 of its source checked), and copied into the "requires" field of the
written patches.json; bfpatch.py compares them again when applying both.

In the docker/asm image (keystone, capstone, pyelftools), from the root of the repository:
  docker build -t bf-asm:accounts -f docker/asm/Dockerfile docker/asm
  docker run --rm -v "$PWD:/repo" -w /repo bf-asm:accounts \
      python -I scripts/accounts/assemble.py --apk "Brave+Frontier_2.19.6.0_APKPure.apk"
  docker run --rm -v "$PWD:/repo" -w /repo bf-asm:accounts \
      python -I scripts/accounts/assemble.py --source scripts/language/language.s --apk "Brave+Frontier_2.19.6.0_APKPure.apk"
  docker run --rm -v "$PWD:/repo" -w /repo bf-asm:accounts \
      python -I scripts/accounts/assemble.py --source scripts/shop/shop.s --apk "Brave+Frontier_2.19.6.0_APKPure.apk"

Steps, all checked (nothing is written on any mismatch):
  1. reading accounts.s: symbols (@sym), sites (@site), added code (@cave), strings (@bytes),
     relocations (@reloc); addresses of the added code's labels, lengths of its strings;
  2. keystone assembly of each block at its address, then capstone read-back: number
     of instructions, and target of each branch, adr and adrp (keystone does not report an
     out-of-range target);
  3. reading the original libgame.so (known SHA-256): original bytes of each site, free
     area entirely zero, strings of the same length, expected .rela.dyn entries (one
     R_AARCH64_ABS64 without addend to the symbol named by each @reloc);
  4. no direct branch of the binary targets the inside of a site or the free area;
     no overlap between patches, nor with those of the required sources (@requires);
  5. patches.json: offset in the file, original bytes, new bytes, role, plus the
     SHA-256 of accounts.s (bfpatch.py rejects a patches.json that no longer matches the source).
"""
import argparse
import array
import hashlib
import io
import json
import re
import struct
import sys
import zipfile
from pathlib import Path

from capstone import CS_ARCH_ARM64, CS_MODE_ARM, Cs
from elftools.elf.elffile import ELFFile
from keystone import KS_ARCH_ARM64, KS_MODE_LITTLE_ENDIAN, Ks

HERE = Path(__file__).resolve().parent
SOURCE = HERE / 'accounts.s'
OUT = HERE / 'patches.json'
REPO = HERE.parent.parent
NAME = SOURCE.name  # name of the source in the messages (--source changes it)
LIB = 'lib/arm64-v8a/libgame.so'
LIB_SHA256 = '076c8ed12e84d122938255c1530a4d4b1853d876b5928dd0c2389538fc4cad95'
R_AARCH64_ABS64, R_AARCH64_RELATIVE = 257, 1027
BRANCHES = ('b', 'bl', 'cbz', 'cbnz', 'tbz', 'tbnz', 'adr', 'adrp')


class Error(SystemExit):
    pass


def no_comment(line: str) -> str:
    """Removes a // comment outside double-quoted strings."""
    in_ = False
    for i, c in enumerate(line):
        if c == '"':
            in_ = not in_
        elif not in_ and line.startswith('//', i):
            return line[:i].rstrip()
    return line.rstrip()


def read_source(text: str):
    syms, blocks, bytes_, relocs, required = {}, [], [], [], []
    current = None
    for num, raw_line in enumerate(text.splitlines(), 1):
        line = no_comment(raw_line).strip()
        if not line:
            continue
        if line.startswith('@'):
            words = re.findall(r'"[^"]*"|\{[^}]*\}|\S+', line)
            d = words[0]
            if d == '@sym' and len(words) == 3:
                syms[words[1]] = int(words[2], 16)
            elif d == '@site' and len(words) == 3:
                current = {'kind': 'site', 'address': int(words[1], 16), 'role': words[2].strip('"'), 'lines': []}
                blocks.append(current)
            elif d == '@cave' and len(words) == 4:
                current = {'kind': 'cave', 'address': int(words[1], 16), 'end': int(words[2], 16),
                           'role': words[3].strip('"'), 'lines': []}
                blocks.append(current)
            elif d in ('@bytes', '@octets') and len(words) == 4:
                bytes_.append({'address': int(words[1], 16), 'text': words[2].strip('"'), 'role': words[3].strip('"')})
                current = None
            elif d == '@reloc' and len(words) == 5:
                relocs.append({'address': int(words[1], 16), 'target': words[2].strip('{}'), 'symbol': words[3],
                               'role': words[4].strip('"')})
                current = None
            elif d in ('@requires', '@requiert') and len(words) >= 3:
                required.append({'path': words[1], 'names': words[2:], 'num': num})
                current = None
            else:
                raise Error(f'{NAME}:{num}: malformed directive: {line}')
            continue
        if current is None:
            raise Error(f'{NAME}:{num}: instruction outside an @site or an @cave')
        current['lines'].append((num, line))
    return syms, blocks, bytes_, relocs, required


def read_required(required, syms) -> tuple[dict, list]:
    """@requires PATH NAME…: the addresses NAME… of the code added by another source, read from
    its patches.json (PATH, relative to the repository), which must be up to date: same libgame.so, SHA-256
    of its source checked. They become external symbols, like @sym. Returns the
    "requires" field of the written patches.json, and the patches of those sources (overlap check)."""
    requires, others = {}, []
    for r in required:
        path = REPO / r['path']
        try:
            doc = json.loads(path.read_text(encoding='utf-8'))
        except (OSError, ValueError) as e:
            raise Error(f'{NAME}:{r["num"]}: @requires {r["path"]} unreadable ({e})')
        if doc.get('lib_sha256') != LIB_SHA256:
            raise Error(f'{NAME}:{r["num"]}: {r["path"]} is written for another libgame.so')
        source = REPO / doc.get('source', '')
        if not source.is_file() or hashlib.sha256(source.read_bytes()).hexdigest() != doc.get('source_sha256'):
            raise Error(f'{NAME}:{r["num"]}: {r["path"]} no longer matches its source: assemble it first')
        addresses = {}
        for sym_name in r['names']:
            if sym_name not in doc.get('symbols', {}):
                raise Error(f'{NAME}:{r["num"]}: {sym_name} missing from the symbols of {r["path"]}')
            if sym_name in syms:
                raise Error(f'{NAME}:{r["num"]}: {sym_name} already defined')
            syms[sym_name] = int(doc['symbols'][sym_name], 16)
            addresses[sym_name] = hex(syms[sym_name])
        requires.setdefault(r['path'], {}).update(addresses)
        others += [{'offset': int(p['offset'], 16), 'new': bytes.fromhex(p['new']), 'role': f'{r["path"]} : {p["role"]}'}
                   for p in doc['patches']]
    return requires, others


def disposer(block) -> tuple[dict, list, dict]:
    """Addresses of the labels and instructions of a block: 4 bytes per instruction, then
    the .asciz strings (after the code only, to keep the alignment). Also returns the
    length (without the trailing zero) of the string that follows each data label."""
    labels, elements, sizes = {}, [], {}
    a = block['address']
    data = False
    pending = []
    for num, line in block['lines']:
        if re.fullmatch(r'[A-Za-z_][A-Za-z0-9_]*:', line):
            sym_name = line[:-1]
            if sym_name in labels:
                raise Error(f'{NAME}:{num}: duplicate label {sym_name}')
            labels[sym_name] = a
            pending.append(sym_name)
            continue
        m = re.fullmatch(r'\.asciz\s+"([^"\\]*)"', line)
        if m:
            data = True
            size = len(m.group(1).encode('ascii')) + 1
            elements.append({'num': num, 'text': line, 'address': a, 'size': size, 'data': m.group(1)})
            for sym_name in pending:
                sizes[sym_name] = size - 1
            pending = []
            a += size
            continue
        pending = []
        if line.startswith('.'):
            raise Error(f'{NAME}:{num}: unsupported directive: {line}')
        if data:
            raise Error(f'{NAME}:{num}: instruction after the strings')
        elements.append({'num': num, 'text': line, 'address': a, 'size': 4})
        a += 4
    return labels, elements, sizes


def substitute(text: str, table: dict, num: int, sizes: dict | None = None) -> str:
    def repl(m):
        kind, sym_name = (m.group(1) or ''), m.group(2)
        if kind in ('size:', 'taille:'):  # taille: the name before 2026-12-06, still accepted
            if not sizes or sym_name not in sizes:
                raise Error(f'{NAME}:{num}: {sym_name} is not the label of an .asciz string')
            return hex(sizes[sym_name])
        if sym_name not in table:
            raise Error(f'{NAME}:{num}: unknown symbol {sym_name}')
        v = table[sym_name]
        if kind == 'page:':
            v &= ~0xFFF
        elif kind == 'lo12:':
            v &= 0xFFF
        return hex(v)
    return re.sub(r'\{(page:|lo12:|size:|taille:)?([A-Za-z_][A-Za-z0-9_]*)\}', repl, text)


def expected_target(text: str, table: dict, local_names: dict) -> int | None:
    """Target of a branch, adr or adrp in the source (after substitution)."""
    mnem = text.split()[0].lower()
    if not (mnem in BRANCHES or mnem.startswith('b.')):
        return None
    last = text.split(',')[-1].strip() if ',' in text else text.split(None, 1)[1].strip()
    if last in local_names:
        v = local_names[last]
    else:
        v = int(last.lstrip('#'), 0)
    return v & ~0xFFF if mnem == 'adrp' else v


def assembler(blocks, syms):
    ks = Ks(KS_ARCH_ARM64, KS_MODE_LITTLE_ENDIAN)
    md = Cs(CS_ARCH_ARM64, CS_MODE_ARM)
    # labels of the added code, visible everywhere, and lengths of its strings
    table = dict(syms)
    sizes = {}
    dispositions = []
    for block in blocks:
        lbl, elements, t = disposer(block)
        for sym_name, a in lbl.items():
            if sym_name in table:
                raise Error(f'label {sym_name} already defined')
            table[sym_name] = a
        sizes.update(t)
        dispositions.append((block, lbl, elements))
    results = []
    for block, lbl, elements in dispositions:
        text = []
        for num, line in block['lines']:
            text.append(substitute(line, table, num, sizes))
        source = '\n'.join(text)
        try:
            code, _ = ks.asm(source, block['address'])
        except Exception as e:  # keystone.KsError
            raise Error(f'keystone, block {block["address"]:#x}: {e}')
        code = bytes(code or b'')
        expected = sum(e['size'] for e in elements)
        if len(code) != expected:
            raise Error(f'block {block["address"]:#x}: {len(code)} bytes assembled, {expected} expected')
        # read-back
        for e in elements:
            off = e['address'] - block['address']
            piece = code[off:off + e['size']]
            if 'data' in e:
                if piece != e['data'].encode('ascii') + b'\0':
                    raise Error(f'{NAME}:{e["num"]}: string assembled wrongly')
                continue
            ins = list(md.disasm(piece, e['address']))
            if len(ins) != 1:
                raise Error(f'{NAME}:{e["num"]}: instruction unreadable by capstone: {e["text"]}')
            text_sub = substitute(e['text'], table, e['num'], sizes)
            expected_one = expected_target(text_sub, table, lbl)
            if expected_one is not None:
                m = re.search(r'#(0x[0-9a-f]+)$', ins[0].op_str)
                lue = int(m.group(1), 16) if m else None
                if lue != expected_one:
                    raise Error(f'{NAME}:{e["num"]}: target {lue and hex(lue)} instead of {expected_one:#x} '
                                 f'({e["text"]} -> {ins[0].mnemonic} {ins[0].op_str})')
            e['read'] = f'{ins[0].mnemonic} {ins[0].op_str}'
        if block['kind'] == 'cave' and block['address'] + len(code) > block['end']:
            raise Error(f'added code too long: {len(code)} bytes')
        results.append((block, code, elements))
    return results, table


def read_lib(args) -> bytes:
    if args.lib:
        lib = Path(args.lib).read_bytes()
    else:
        lib = zipfile.ZipFile(args.apk).read(LIB)
    if hashlib.sha256(lib).hexdigest() != LIB_SHA256:
        raise Error('libgame.so: this is not the known 2.19.6.0 build')
    return lib


def mapping_(elf: ELFFile):
    """vaddr -> offset in the file, and flags, per PT_LOAD segment."""
    segs = [(s['p_vaddr'], s['p_filesz'], s['p_offset'], s['p_flags']) for s in elf.iter_segments() if s['p_type'] == 'PT_LOAD']

    def offset(va: int, n: int, executable: bool | None = None) -> int:
        for v, fsz, off, flags in segs:
            if v <= va and va + n <= v + fsz:
                if executable is not None and bool(flags & 1) != executable:
                    raise Error(f'{va:#x}: unexpected {"non-" if executable else ""}executable segment')
                return off + (va - v)
        raise Error(f'{va:#x}: outside the loaded segments')
    return offset


def branches_to(lib: bytes, text_va: int, text_off: int, size: int, zones):
    """Direct branches (B, BL, B.cond, CBZ/CBNZ, TBZ/TBNZ) whose target falls in an area."""
    faults = []
    words = array.array('I', lib[text_off:text_off + size - size % 4])
    if sys.byteorder != 'little':
        words.byteswap()
    for k, w in enumerate(words):
        pc = text_va + 4 * k
        if w & 0x7C000000 == 0x14000000:          # B, BL
            imm = w & 0x3FFFFFF
            imm -= (imm & 0x2000000) << 1
        elif w & 0xFF000010 == 0x54000000:        # B.cond
            imm = (w >> 5) & 0x7FFFF
            imm -= (imm & 0x40000) << 1
        elif w & 0x7E000000 == 0x34000000:        # CBZ, CBNZ
            imm = (w >> 5) & 0x7FFFF
            imm -= (imm & 0x40000) << 1
        elif w & 0x7E000000 == 0x36000000:        # TBZ, TBNZ
            imm = (w >> 5) & 0x3FFF
            imm -= (imm & 0x2000) << 1
        else:
            continue
        target = pc + imm * 4
        for start, end, role in zones:
            if start < target < end and not (start <= pc < end):
                faults.append(f'{pc:#x} branches to {target:#x}, inside "{role}"')
    return faults


def main() -> int:
    ap = argparse.ArgumentParser()
    g = ap.add_mutually_exclusive_group(required=True)
    g.add_argument('--apk', help='original Global 2.19.6.0 APK')
    g.add_argument('--lib', help='original libgame.so')
    ap.add_argument('--verify', action='store_true',
                    help='write nothing: compare with the existing patches.json')
    ap.add_argument('--source', type=Path, default=SOURCE,
                    help='assembler source (default: scripts/accounts/accounts.s); patches.json is written next to it')
    args = ap.parse_args()
    global NAME
    source = args.source.resolve()
    out_path = source.with_name('patches.json')
    NAME = source.name

    raw = source.read_bytes()
    syms, blocks, strings, relocs, required = read_source(raw.decode('utf-8'))
    requires, others = read_required(required, syms)
    results, table = assembler(blocks, syms)
    lib = read_lib(args)
    elf = ELFFile(io.BytesIO(lib))
    offset = mapping_(elf)
    text = elf.get_section_by_name('.text')

    patches_ = []
    zones = []
    for block, code, elements in results:
        off = offset(block['address'], len(code), executable=True)
        old = lib[off:off + len(code)]
        if block['kind'] == 'cave':
            end_off = offset(block['end'] - 1, 1, executable=True) + 1
            if any(lib[offset(block['address'], 1):end_off]):
                raise Error(f'free area {block["address"]:#x}-{block["end"]:#x}: non-zero bytes')
            zones.append((block['address'] - 4, block['end'], block['role']))
        else:
            zones.append((block['address'], block['address'] + len(code), block['role']))
        patches_.append({'offset': off, 'address': block['address'], 'old': old, 'new': code, 'role': block['role'],
                       'instructions': [e.get('read') for e in elements if 'read' in e]})
    for c in strings:
        new = c['text'].encode('ascii') + b'\0'
        off = offset(c['address'], len(new))
        old = lib[off:off + len(new)]
        if old[-1:] != b'\0' or b'\0' in old[:-1] or any(b < 0x20 or b > 0x7E for b in old[:-1]):
            raise Error(f'{c["address"]:#x}: not a string of {len(new) - 1} characters ({old!r})')
        patches_.append({'offset': off, 'address': c['address'], 'old': old, 'new': new, 'role': c['role'],
                       'instructions': [f'"{old[:-1].decode()}" -> "{c["text"]}"']})
    rela = elf.get_section_by_name('.rela.dyn')
    dynsym = elf.get_section_by_name('.dynsym')
    for r in relocs:
        if r['target'] not in table:
            raise Error(f'@reloc: unknown target {r["target"]}')
        found = [i for i, x in enumerate(rela.iter_relocations()) if x['r_offset'] == r['address']]
        if len(found) != 1:
            raise Error(f'@reloc {r["address"]:#x}: {len(found)} entry(ies) in .rela.dyn')
        i = found[0]
        off = rela['sh_offset'] + 24 * i
        r_offset, r_info, r_addend = struct.unpack_from('<QQq', lib, off)
        sym_name = dynsym.get_symbol(r_info >> 32).name
        if (r_info & 0xFFFFFFFF) != R_AARCH64_ABS64 or r_addend != 0 or sym_name != r['symbol']:
            raise Error(f'@reloc {r["address"]:#x}: unexpected entry ({r_info:#x}, {sym_name}, {r_addend}), '
                         f'{r["symbol"]} expected')
        new = struct.pack('<QQq', r_offset, R_AARCH64_RELATIVE, table[r['target']])
        patches_.append({'offset': off, 'address': r['address'], 'old': lib[off:off + 24], 'new': new, 'role': r['role'],
                       'instructions': [f'R_AARCH64_ABS64 {sym_name} -> R_AARCH64_RELATIVE {table[r["target"]]:#x} ({r["target"]})']})

    # no overlap, including with the patches of the required sources
    tri = sorted(patches_ + others, key=lambda p: p['offset'])
    for a, b in zip(tri, tri[1:]):
        if a['offset'] + len(a['new']) > b['offset']:
            raise Error(f'overlap: {a["role"]} / {b["role"]}')
    # no branch from the original binary into the inside of a site or into the free area
    faults = branches_to(lib, text['sh_addr'], text['sh_offset'], text['sh_size'], zones)
    if faults:
        raise Error('branches into modified areas:\n  ' + '\n  '.join(faults))

    doc = {
        'source': source.relative_to(REPO).as_posix(),
        'source_sha256': hashlib.sha256(raw).hexdigest(),
        'lib': LIB,
        'lib_sha256': LIB_SHA256,
        'symbols': {k: hex(v) for k, v in sorted(table.items(), key=lambda kv: kv[1]) if k not in syms},
        **({'requires': requires} if requires else {}),
        'patches': [{'offset': hex(p['offset']), 'address': hex(p['address']), 'role': p['role'],
                    'old': p['old'].hex(), 'new': p['new'].hex(), 'instructions': p['instructions']}
                   for p in patches_],
    }
    json_text = json.dumps(doc, ensure_ascii=False, indent=1) + '\n'
    if args.verify:
        if out_path.read_text(encoding='utf-8') != json_text:
            raise Error(f'{out_path} does not match {source.name}: rerun assemble.py')
        print(f'{out_path.name} up to date ({len(patches_)} patches)')
        return 0
    out_path.write_text(json_text, encoding='utf-8')
    total = sum(len(p['new']) for p in patches_)
    print(f'{out_path}: {len(patches_)} patches, {total} bytes; added code:')
    for k, v in doc['symbols'].items():
        print(f'  {v}  {k}')
    return 0


if __name__ == '__main__':
    sys.exit(main())
