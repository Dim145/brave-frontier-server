package storage

import (
	"io/fs"
	"os"
	"path/filepath"
)

// Local is the disk, through os.* and filepath.* without changing anything (default engine).
type Local struct{}

var _ Engine = Local{}

// Name returns "local".
func (Local) Name() string { return "local" }

// Open is os.Open.
func (Local) Open(name string) (File, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// OpenFile is os.OpenFile.
func (Local) OpenFile(name string, flag int, perm fs.FileMode) (File, error) {
	f, err := os.OpenFile(name, flag, perm)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// ReadFile is os.ReadFile.
func (Local) ReadFile(name string) ([]byte, error) { return os.ReadFile(name) }

// Stat is os.Stat.
func (Local) Stat(name string) (fs.FileInfo, error) { return os.Stat(name) }

// ReadDir is os.ReadDir.
func (Local) ReadDir(name string) ([]fs.DirEntry, error) { return os.ReadDir(name) }

// WalkDir is filepath.WalkDir.
func (Local) WalkDir(root string, fn fs.WalkDirFunc) error { return filepath.WalkDir(root, fn) }

// EvalSymlinks is filepath.EvalSymlinks.
func (Local) EvalSymlinks(name string) (string, error) { return filepath.EvalSymlinks(name) }

// Rename is os.Rename.
func (Local) Rename(oldpath, newpath string) error { return os.Rename(oldpath, newpath) }

// Mkdir is os.Mkdir.
func (Local) Mkdir(name string, perm fs.FileMode) error { return os.Mkdir(name, perm) }

// MkdirAll is os.MkdirAll.
func (Local) MkdirAll(name string, perm fs.FileMode) error { return os.MkdirAll(name, perm) }

// Remove is os.Remove.
func (Local) Remove(name string) error { return os.Remove(name) }

// WriteFileAtomic uses a hidden temporary file in the same directory (".<name>.tmp-…",
// which the overlay readers skip), written, fsync, then rename to the final name and fsync
// of the directory. A failure leaves neither the temporary file nor a truncated file.
func (Local) WriteFileAtomic(name string, data []byte, perm fs.FileMode) (err error) {
	dir := filepath.Dir(name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(name)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if _, err = f.Write(data); err != nil {
		return err
	}
	if err = f.Chmod(perm); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmp, name); err != nil {
		return err
	}
	// The rename survives a power cut.
	if d, derr := os.Open(dir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Close has nothing to do.
func (Local) Close() error { return nil }
