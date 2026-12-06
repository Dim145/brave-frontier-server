import struct, sys, re
sys.path.insert(0, sys.argv[3])
from rdstr import load, cstr
data, segs = load(sys.argv[1])
def fo(va):
    for v,o,sz in segs:
        if v <= va < v+sz: return o + (va-v)
def sx(v, bits):
    return v - (1<<bits) if v & (1<<(bits-1)) else v
out = {}
for line in open(sys.argv[2]):
    parts = line.rstrip('\n').split(' ',1)
    if len(parts) < 2: continue
    addr, name = parts
    m = re.match(r'^(\w+)::getUrl\(\)$', name)
    if not m: continue
    va = int(addr,16); off = fo(va)
    i1, i2 = struct.unpack_from('<II', data, off)
    if (i1 & 0x9F000000) != 0x90000000: out[m.group(1)] = '?(not adrp)'; continue
    immlo = (i1>>29)&3; immhi = (i1>>5)&0x7FFFF
    page = (va & ~0xFFF) + (sx((immhi<<2)|immlo, 21) << 12)
    if (i2 & 0xFF800000) != 0x91000000: out[m.group(1)] = '?(not add)'; continue
    imm12 = (i2>>10)&0xFFF; sh=(i2>>22)&1
    target = page + (imm12 << (12 if sh else 0))
    out[m.group(1)] = cstr(data, segs, target)
for k in sorted(out): print(f"{k}\t{out[k]}")
