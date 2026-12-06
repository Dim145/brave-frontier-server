//go:build linux

package archive

import (
	"os"
	"syscall"
)

// keyOf returns inode, size, mtime and ctime (struct stat), like the C++ on Linux.
func keyOf(st os.FileInfo) *fileKey {
	k := &fileKey{size: st.Size(), mtimeNs: st.ModTime().UnixNano()}
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		k.ino = s.Ino
		k.mtimeNs = s.Mtim.Sec*1_000_000_000 + s.Mtim.Nsec
		k.ctimeNs = s.Ctim.Sec*1_000_000_000 + s.Ctim.Nsec
	}
	return k
}
