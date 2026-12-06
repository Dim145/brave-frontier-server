//go:build linux

package forge

import (
	"syscall"

	"bfserver/internal/storage"
)

// fileKey is the FileKey of RulesLoad.cpp and StarterPack.cpp: the identity of the
// file (a new inode at each atomic write), read by stat(2), which follows
// links; false if it is not a regular file. In an S3 bucket, the ETag stands in
// for the inode (objectKey).
type fileKey struct {
	ino     uint64
	size    int64
	mtimeNs int64
	ctimeNs int64
}

func statKey(path string) (fileKey, bool) {
	fi, err := storage.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return fileKey{}, false
	}
	if k, ok := objectKey(fi); ok {
		return k, true
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileKey{size: fi.Size(), mtimeNs: fi.ModTime().UnixNano()}, true
	}
	return fileKey{
		ino:     uint64(st.Ino),
		size:    int64(st.Size),
		mtimeNs: int64(st.Mtim.Sec)*1_000_000_000 + int64(st.Mtim.Nsec),
		ctimeNs: int64(st.Ctim.Sec)*1_000_000_000 + int64(st.Ctim.Nsec),
	}, true
}
