//go:build !linux

package archive

import "os"

// keyOf returns size and mtime only, like the Windows branch of the C++ (no inode or
// ctime).
func keyOf(st os.FileInfo) *fileKey {
	return &fileKey{size: st.Size(), mtimeNs: st.ModTime().UnixNano()}
}
