import struct, sys
sys.path.insert(0, sys.argv[2])
from rdstr import load, cstr
data, segs = load(sys.argv[1])
def fo(va):
    for v,o,sz in segs:
        if v <= va < v+sz: return o + (va-v)
def sx(v,b): return v-(1<<b) if v&(1<<(b-1)) else v
start = int(sys.argv[3],16); length = int(sys.argv[4],16)
regs = {}
seen = []
for va in range(start, start+length, 4):
    ins = struct.unpack_from('<I', data, fo(va))[0]
    if (ins & 0x9F000000) == 0x90000000:
        rd = ins & 0x1F; immlo=(ins>>29)&3; immhi=(ins>>5)&0x7FFFF
        regs[rd] = (va & ~0xFFF) + (sx((immhi<<2)|immlo,21)<<12)
    elif (ins & 0xFF800000) == 0x91000000:
        rd = ins & 0x1F; rn=(ins>>5)&0x1F; imm=(ins>>10)&0xFFF; sh=(ins>>22)&1
        if rn in regs:
            t = regs[rn] + (imm << (12 if sh else 0))
            s = cstr(data, segs, t)
            if s and all(32 <= ord(c) < 127 for c in s) and len(s) >= 2: seen.append(s)
for s in seen: print(repr(s))
