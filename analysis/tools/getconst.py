import struct, sys, re
sys.path.insert(0, sys.argv[3])
from rdstr import load, cstr
data, segs = load(sys.argv[1]); method = sys.argv[4]
def fo(va):
    for v,o,sz in segs:
        if v <= va < v+sz: return o + (va-v)
def sx(v,b): return v-(1<<b) if v&(1<<(b-1)) else v
res = {}
for line in open(sys.argv[2]):
    p = line.rstrip('\n').split(' ',1)
    if len(p)<2: continue
    m = re.match(r'^(\w+)::'+re.escape(method)+r'\(\)$', p[1])
    if not m: continue
    va = int(p[0],16); i1,i2 = struct.unpack_from('<II', data, fo(va))
    if (i1 & 0x9F000000)!=0x90000000 or (i2 & 0xFF800000)!=0x91000000: res[m.group(1)]='?'; continue
    page=(va&~0xFFF)+(sx((((i1>>5)&0x7FFFF)<<2)|((i1>>29)&3),21)<<12)
    res[m.group(1)] = cstr(data, segs, page+(((i2>>10)&0xFFF)<<(12 if (i2>>22)&1 else 0)))
for k in sorted(res): print(f"{k}\t{res[k]}")
