// Package storage is the access to the server's files (game data, balance overlay, logs)
// through an engine chosen at startup (BF_STORAGE):
//
//   - Local (default): the disk, through the os.* and filepath.* calls as they are;
//   - S3: a bucket (minio-go). Paths under the mounted root (BF_BASE_DIR) designate
//     bucket keys; the others stay on the local disk.
//
// The server code keeps its string paths and calls storage.Open, ReadFile, Stat, ReadDir,
// WalkDir… instead of os.*: locally, the behaviour is the same as before, call for call.
// See README.md.
package storage

import (
	"context"
	"io"
	"io/fs"
	"os"
	"sync/atomic"
)

// File is an open file, for reading (Read, Seek: an io.ReadSeeker for http.ServeContent)
// or for writing (Write). *os.File is one.
type File interface {
	io.Reader
	io.Writer
	io.Seeker
	io.Closer
	Stat() (fs.FileInfo, error)
}

// Engine is a storage engine. The methods have the semantics of the os and filepath
// functions of the same name (errors included: errors.Is(err, fs.ErrNotExist) for a missing
// file).
type Engine interface {
	// Name returns "local" or "s3".
	Name() string
	Open(name string) (File, error)
	// OpenFile is os.OpenFile; for writing, O_APPEND appends at the end, otherwise O_TRUNC.
	OpenFile(name string, flag int, perm fs.FileMode) (File, error)
	ReadFile(name string) ([]byte, error)
	Stat(name string) (fs.FileInfo, error)
	// ReadDir returns the entries sorted by name, like os.ReadDir.
	ReadDir(name string) ([]fs.DirEntry, error)
	// WalkDir is filepath.WalkDir (lexical order, depth first).
	WalkDir(root string, fn fs.WalkDirFunc) error
	// EvalSymlinks is filepath.EvalSymlinks (error for a missing path).
	EvalSymlinks(name string) (string, error)
	Rename(oldpath, newpath string) error
	Mkdir(name string, perm fs.FileMode) error
	MkdirAll(name string, perm fs.FileMode) error
	Remove(name string) error
	// WriteFileAtomic writes the whole file at once: a reader sees the old content or the
	// new one, never a half-written file, and the write is done when the call returns
	// (disk: temporary file, fsync, rename; S3: synchronous PutObject, index up to date).
	// Missing directories are created.
	WriteFileAtomic(name string, data []byte, perm fs.FileMode) error
	// Close sends the pending writes and stops the background tasks.
	Close() error
}

type holder struct{ e Engine }

var current atomic.Pointer[holder]

func init() { current.Store(&holder{e: Local{}}) }

// Use installs the engine (at startup, before any read) and returns the previous one.
func Use(e Engine) Engine {
	if e == nil {
		e = Local{}
	}
	return current.Swap(&holder{e: e}).e
}

// Current returns the engine in service.
func Current() Engine { return current.Load().e }

// IsLocal reports whether the engine in service is the local disk.
func IsLocal() bool {
	_, ok := Current().(Local)
	return ok
}

// Open is os.Open.
func Open(name string) (File, error) { return Current().Open(name) }

// OpenFile is os.OpenFile.
func OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	return Current().OpenFile(name, flag, perm)
}

// Create is os.Create.
func Create(name string) (File, error) {
	return Current().OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o666)
}

// ReadFile is os.ReadFile.
func ReadFile(name string) ([]byte, error) { return Current().ReadFile(name) }

// Stat is os.Stat (links followed).
func Stat(name string) (fs.FileInfo, error) { return Current().Stat(name) }

// ReadDir is os.ReadDir.
func ReadDir(name string) ([]fs.DirEntry, error) { return Current().ReadDir(name) }

// WalkDir is filepath.WalkDir.
func WalkDir(root string, fn fs.WalkDirFunc) error { return Current().WalkDir(root, fn) }

// EvalSymlinks is filepath.EvalSymlinks.
func EvalSymlinks(name string) (string, error) { return Current().EvalSymlinks(name) }

// Rename is os.Rename.
func Rename(oldpath, newpath string) error { return Current().Rename(oldpath, newpath) }

// Mkdir is os.Mkdir.
func Mkdir(name string, perm fs.FileMode) error { return Current().Mkdir(name, perm) }

// MkdirAll is os.MkdirAll.
func MkdirAll(name string, perm fs.FileMode) error { return Current().MkdirAll(name, perm) }

// Remove is os.Remove.
func Remove(name string) error { return Current().Remove(name) }

// WriteFileAtomic writes the file at once, with no visible intermediate state
// (Engine.WriteFileAtomic); used for the admin's writes to the overlay.
func WriteFileAtomic(name string, data []byte, perm fs.FileMode) error {
	return Current().WriteFileAtomic(name, data, perm)
}

// Close closes the engine in service (pending writes sent).
func Close() error { return Current().Close() }

// Refresher is an engine whose index of the files can be rebuilt (S3: the listing of the
// bucket). The disk has no index: what Stat and ReadDir return is always current.
type Refresher interface {
	RefreshAll(ctx context.Context) (RefreshStats, error)
}

// Refresh rebuilds the index of the engine in service, if it has one (Go extension: files
// added to the bucket after startup). indexed false: nothing to do (disk).
func Refresh(ctx context.Context) (st RefreshStats, indexed bool, err error) {
	r, ok := Current().(Refresher)
	if !ok {
		return RefreshStats{}, false, nil
	}
	st, err = r.RefreshAll(ctx)
	return st, true, err
}

// ETag returns the ETag of an S3 object described by fi, "" for a local file: it serves as
// the content identity where the disk gives the inode.
func ETag(fi fs.FileInfo) string {
	if fi == nil {
		return ""
	}
	if o, ok := fi.Sys().(*ObjectInfo); ok {
		return o.ETag
	}
	return ""
}
