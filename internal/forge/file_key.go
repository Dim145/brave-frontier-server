package forge

import (
	"hash/fnv"
	"io/fs"

	"bfserver/internal/storage"
)

// objectKey returns the key of an object in an S3 bucket (internal/storage): the hashed ETag
// stands in for the inode (a rewritten object changes ETag); false for a file on disk.
func objectKey(fi fs.FileInfo) (fileKey, bool) {
	etag := storage.ETag(fi)
	if etag == "" {
		return fileKey{}, false
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(etag))
	return fileKey{ino: h.Sum64(), size: fi.Size(), mtimeNs: fi.ModTime().UnixNano()}, true
}
