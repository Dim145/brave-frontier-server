package storage

import (
	"io/fs"
	"path/filepath"
)

// walkDir is filepath.WalkDir on any engine (same algorithm: the root, then each
// directory in ReadDir order, depth first). With a ReadDir sorted like os.ReadDir, the
// order of the calls is that of the disk.
func walkDir(e Engine, root string, fn fs.WalkDirFunc) error {
	info, err := e.Stat(root)
	if err != nil {
		err = fn(root, nil, err)
	} else {
		err = walkDirRec(e, root, fs.FileInfoToDirEntry(info), fn)
	}
	if err == filepath.SkipDir || err == filepath.SkipAll {
		return nil
	}
	return err
}

func walkDirRec(e Engine, path string, d fs.DirEntry, fn fs.WalkDirFunc) error {
	if err := fn(path, d, nil); err != nil || !d.IsDir() {
		if err == filepath.SkipDir && d.IsDir() {
			// The directory is skipped, not its siblings.
			err = nil
		}
		return err
	}
	dirs, err := e.ReadDir(path)
	if err != nil {
		// Second call, to report the directory read error.
		err = fn(path, d, err)
		if err != nil {
			if err == filepath.SkipDir && d.IsDir() {
				err = nil
			}
			return err
		}
	}
	for _, d1 := range dirs {
		path1 := filepath.Join(path, d1.Name())
		if err := walkDirRec(e, path1, d1, fn); err != nil {
			if err == filepath.SkipDir {
				break
			}
			return err
		}
	}
	return nil
}
