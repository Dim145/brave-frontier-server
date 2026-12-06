import struct, sys
def load(path):
    data = open(path,'rb').read()
    is64 = data[4] == 2
    if is64:
        e_phoff = struct.unpack_from('<Q', data, 0x20)[0]; e_phentsize, e_phnum = struct.unpack_from('<HH', data, 0x36)
    else:
        e_phoff = struct.unpack_from('<I', data, 0x1c)[0]; e_phentsize, e_phnum = struct.unpack_from('<HH', data, 0x2a)
    segs = []
    for i in range(e_phnum):
        off = e_phoff + i*e_phentsize
        if is64:
            p_type, p_flags, p_offset, p_vaddr, p_paddr, p_filesz = struct.unpack_from('<IIQQQQ', data, off)
        else:
            p_type, p_offset, p_vaddr, p_paddr, p_filesz = struct.unpack_from('<IIIII', data, off)
        if p_type == 1: segs.append((p_vaddr, p_offset, p_filesz))
    return data, segs
def cstr(data, segs, va):
    for v,o,sz in segs:
        if v <= va < v+sz:
            fo = o + (va - v); end = data.index(b'\0', fo); return data[fo:end].decode('latin1')
    return None
if __name__ == '__main__':
    data, segs = load(sys.argv[1])
    for a in sys.argv[2:]:
        print(a, repr(cstr(data, segs, int(a,16))))
