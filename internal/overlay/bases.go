package overlay

// The image files under the overlay (tables of mst_root, archives of archive_root), read on
// demand and kept as long as they do not change (size and date): validation and diffs reread
// them often, and the image does not move in service. They weigh tens of megabytes and are read
// in bursts (a validation, a diff, the checklists of the workshop): the cache empties baseIdle
// after its last use.

import (
	"path/filepath"
	"sync"
	"time"

	"bfserver/internal/archive"
	"bfserver/internal/forge"
	"bfserver/internal/packets"
	"bfserver/internal/storage"
)

type baseEntry struct {
	size  int64
	mtime time.Time
	value any
	err   error
}

type baseCache struct {
	mu   sync.Mutex
	m    map[string]baseEntry
	idle *time.Timer // empties m, baseIdle after the last use
}

// baseIdle: the cache empties after this much time without use. A variable for the tests.
var baseIdle = 30 * time.Minute

// touch: the cache is in use; it will empty baseIdle later. Under the lock.
func (c *baseCache) touch() {
	if c.m == nil {
		c.m = map[string]baseEntry{}
	}
	if c.idle == nil {
		c.idle = time.AfterFunc(baseIdle, func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.m, c.idle = nil, nil
		})
		return
	}
	c.idle.Reset(baseIdle)
}

// get returns the value of key, recomputed by load if the file path changed.
func (c *baseCache) get(key, path string, load func() (any, error)) (any, error) {
	var size int64
	var mtime time.Time
	if fi, err := storage.Stat(path); err == nil {
		size, mtime = fi.Size(), fi.ModTime()
	}
	c.mu.Lock()
	c.touch()
	if e, ok := c.m[key]; ok && e.size == size && e.mtime.Equal(mtime) {
		c.mu.Unlock()
		return e.value, e.err
	}
	c.mu.Unlock()
	v, err := load()
	c.mu.Lock()
	c.touch() // the cache may have emptied during a long load
	c.m[key] = baseEntry{size: size, mtime: mtime, value: v, err: err}
	c.mu.Unlock()
	return v, err
}

// mstBase returns the image's table (bytes), read as MergedMstText reads it.
func (s *Service) mstBase(table string) ([]byte, error) {
	path := filepath.Join(s.cfg.MstRoot, table)
	v, err := s.bases.get("mst:"+table, path, func() (any, error) {
		return forge.ReadMstBase(s.cfg.MstRoot, table)
	})
	b, _ := v.([]byte)
	return b, err
}

// archiveBase returns an archive file of the image (bytes), nil if it is missing.
func (s *Service) archiveBase(name string) []byte {
	path := filepath.Join(s.cfg.ArchiveRoot, name)
	v, _ := s.bases.get("archive:"+name, path, func() (any, error) {
		b, err := storage.ReadFile(path)
		if err != nil {
			return []byte(nil), err
		}
		return b, nil
	})
	b, _ := v.([]byte)
	return b
}

// gachaBase returns the gates of the image's gacha.json.
func (s *Service) gachaBase() ([]packets.GachaRecord, error) {
	v, err := s.bases.get("gacha", filepath.Join(s.cfg.ArchiveRoot, "gacha.json"), func() (any, error) {
		return archive.LoadGachaRecords(s.cfg.ArchiveRoot)
	})
	r, _ := v.([]packets.GachaRecord)
	return r, err
}

// aiBase returns the AIs of the image's ai.json.
func (s *Service) aiBase() ([]packets.AiRecord, error) {
	v, err := s.bases.get("ai", filepath.Join(s.cfg.ArchiveRoot, "ai.json"), func() (any, error) {
		return archive.LoadAiRecords(s.cfg.ArchiveRoot)
	})
	r, _ := v.([]packets.AiRecord)
	return r, err
}
