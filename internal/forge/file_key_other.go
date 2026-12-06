//go:build !linux

package forge

import "bfserver/internal/storage"

// fileKey: outside Linux, the size and modification time only (the _WIN32
// branch of the C++); in an S3 bucket, the ETag as well (objectKey).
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
	return fileKey{size: fi.Size(), mtimeNs: fi.ModTime().UnixNano()}, true
}
