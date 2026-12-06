# Resolve "ldr rX,[pc,#imm]; add rX,pc; bx lr" constant-string getters in a 32-bit Thumb ELF
import struct, sys, re
sys.path.insert(0, sys.argv[3])
from rdstr import load, cstr
data, segs = load(sys.argv[1]); method = sys.argv[4]
def fo(va):
    for v,o,sz in segs:
        if v <= va < v+sz: return o + (va-v)
res = {}
for line in open(sys.argv[2]):
    p = line.rstrip('\n').split(' ',1)
    if len(p)<2: continue
    m = re.match(r'^(\w+)::'+re.escape(method)+r'\(\)$', p[1])
    if not m: continue
    va = int(p[0],16) & ~1
    h = struct.unpack_from('<4H', data, fo(va))
    out = '?'
    # find "ldr rX,[pc,#imm8*4]" followed by "add rX, pc" within first instructions
    for i in range(3):
        ins = h[i]
        if (ins & 0xF800) == 0x4800:
            rt = (ins>>8)&7; imm = (ins & 0xFF)*4
            ldr_va = va + 2*i
            read = struct.unpack_from('<I', data, fo(((ldr_va+4)&~3)+imm))[0]
            nxt = h[i+1]
            if (nxt & 0xFF78) == 0x4478 and ((nxt & 7) | ((nxt>>4)&8)) == rt:
                add_va = ldr_va + 2
                out = cstr(data, segs, (read + add_va + 4) & 0xFFFFFFFF)
            break
    res[m.group(1)] = out
for k in sorted(res): print(f"{k}\t{res[k]}")
