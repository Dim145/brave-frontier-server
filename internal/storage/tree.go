package storage

import (
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"time"
)

// ObjectInfo is the fs.FileInfo of an object (or of an implicit directory) of the bucket; Sys()
// returns it, for ETag.
type ObjectInfo struct {
	// Key is the full key in the bucket ("" for a directory).
	Key string
	// ETag is the content digest given by the S3 server ("" until a write has been
	// sent).
	ETag string

	name  string
	size  int64
	mtime time.Time
	dir   bool
}

var _ fs.FileInfo = (*ObjectInfo)(nil)

// Name returns the last element of the path.
func (o *ObjectInfo) Name() string { return o.name }

// Size returns the size in bytes (0 for a directory).
func (o *ObjectInfo) Size() int64 { return o.size }

// Mode returns 0644 for an object, directory 0755 otherwise.
func (o *ObjectInfo) Mode() fs.FileMode {
	if o.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}

// ModTime returns the object's last modification time (LastModified).
func (o *ObjectInfo) ModTime() time.Time { return o.mtime }

// IsDir reports a prefix of the bucket (implicit directory).
func (o *ObjectInfo) IsDir() bool { return o.dir }

// Sys returns the ObjectInfo itself.
func (o *ObjectInfo) Sys() any { return o }

// objectNode is a listed object (or one written by the server).
type objectNode struct {
	size  int64
	mtime time.Time
	etag  string
}

// tree is a part of the bucket as a directory tree. Paths are relative to the mounted
// root, separated by "/", with no leading or trailing "/"; "" is the root.
type tree struct {
	files map[string]*objectNode
	dirs  map[string]map[string]bool // directory -> child name -> is a directory
}

func newTree() *tree {
	return &tree{files: map[string]*objectNode{}, dirs: map[string]map[string]bool{}}
}

// splitRel returns the parent directory and the name ("a/b/c" -> "a/b", "c"; "a" -> "", "a").
func splitRel(rel string) (string, string) {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i], rel[i+1:]
	}
	return "", rel
}

// joinRel returns rel + "/" + name ("" + name for the root).
func joinRel(rel, name string) string {
	if rel == "" {
		return name
	}
	return rel + "/" + name
}

// cleanRel returns the relative key of an object, or false if it cannot designate a clean
// path ("a//b", "./a", ".."…), which no server path reaches.
func cleanRel(rel string) (string, bool) {
	if rel == "" || rel != path.Clean(rel) || strings.HasPrefix(rel, "/") || rel == "." || rel == ".." ||
		strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

// addFile records an object and its parent directories.
func (t *tree) addFile(rel string, n *objectNode) {
	t.files[rel] = n
	t.link(rel, false)
}

// addDir records a directory (empty if it has no child yet) and its parents.
func (t *tree) addDir(rel string) {
	if _, ok := t.dirs[rel]; !ok {
		t.dirs[rel] = map[string]bool{}
	}
	t.link(rel, true)
}

// link registers rel with its parent, and the parent with its own if it is new.
func (t *tree) link(rel string, isDir bool) {
	for rel != "" {
		parent, name := splitRel(rel)
		children, existed := t.dirs[parent]
		if !existed {
			children = map[string]bool{}
			t.dirs[parent] = children
		}
		if isDir {
			children[name] = true // a name that is both object and prefix: the directory wins
		} else if _, ok := children[name]; !ok {
			children[name] = false
		}
		if existed {
			return
		}
		rel, isDir = parent, true
	}
}

// removeFile removes an object; its directory remains (as on a disk).
func (t *tree) removeFile(rel string) {
	if _, ok := t.files[rel]; !ok {
		return
	}
	delete(t.files, rel)
	parent, name := splitRel(rel)
	if children := t.dirs[parent]; children != nil && !children[name] {
		delete(children, name)
	}
}

// sortedNames returns the names of a children table, sorted like os.ReadDir.
func sortedNames(children map[string]bool) []string {
	return slices.Sorted(maps.Keys(children))
}
