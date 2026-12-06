import struct, sys, bisect
sys.path.insert(0, sys.argv[2])
from rdstr import load
data, segs = load(sys.argv[1])
needle = sys.argv[3].encode() + b'\0'
# locate string VA(s)
targets = []
for v,o,sz in segs:
    seg = data[o:o+sz]; i = seg.find(needle)
    while i != -1:
        if i == 0 or seg[i-1] == 0: targets.append(v+i)
        i = seg.find(needle, i+1)
targets = set(targets)
print("string VAs:", [hex(t) for t in targets])
# exec segment = first LOAD with code; scan all segs conservatively (only first, typically r-x)
syms = []
for line in open(sys.argv[4]):
    p = line.rstrip('\n').split(' ',1)
    if len(p)==2:
        try: syms.append((int(p[0],16), p[1]))
        except: pass
syms.sort(); addrs = [a for a,_ in syms]
def sx(v,b): return v-(1<<b) if v&(1<<(b-1)) else v
v,o,sz = segs[0]
words = struct.unpack_from('<%dI' % (sz//4), data, o)
last_adrp = {}
for idx, ins in enumerate(words):
    va = v + idx*4
    if (ins & 0x9F000000) == 0x90000000:
        rd = ins & 0x1F; immlo=(ins>>29)&3; immhi=(ins>>5)&0x7FFFF
        last_adrp[rd] = ((va & ~0xFFF) + (sx((immhi<<2)|immlo,21)<<12), idx)
    elif (ins & 0xFF800000) == 0x91000000:
        rn=(ins>>5)&0x1F
        if rn in last_adrp and idx - last_adrp[rn][1] < 16:
            t = last_adrp[rn][0] + (((ins>>10)&0xFFF) << (12 if (ins>>22)&1 else 0))
            if t in targets:
                k = bisect.bisect_right(addrs, va)-1
                print(hex(va), syms[k][1][:150] if k>=0 else '?')
