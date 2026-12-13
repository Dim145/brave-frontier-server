# internal/storage

Access to the server's files: game data (content, MST tables, archives, `system`), balance overlay (forge, announcements, hand-made missions, published tables) and written logs (`forge-clears.jsonl`, HTTP dumps). A backend is chosen at startup by `BF_STORAGE` (`cmd/bfserver/storage.go`):

| Backend | File | Paths |
|---|---|---|
| `Local` (default) | `local.go` | the disk, through `os.*` and `filepath.*` with nothing changed |
| `S3` | `s3.go`, `tree.go`, `walk.go` | under the mounted root (`BF_BASE_DIR`, `/data`): bucket keys; elsewhere: the disk |

The code keeps its string paths: it calls `storage.Open`, `ReadFile`, `Stat`, `ReadDir`, `WalkDir`, `EvalSymlinks`, `OpenFile`, `Rename`, `Mkdir` instead of `os.*`. Locally, each call is the former `os` call (an `*os.File` is returned: `sendfile` remains possible for `http.ServeContent`).

## Usage

```go
storage.Use(e)                              // at startup, before any read
b, err := storage.ReadFile("/data/mst/unit_mst.json")
f, err := storage.Open(p)                   // File: Read, Seek, Stat, Close (io.ReadSeeker)
http.ServeContent(w, r, st.Name(), st.ModTime(), f)
storage.WalkDir(root, fn)                   // order of filepath.WalkDir
etag := storage.ETag(fi)                    // "" on the disk: the identity of an S3 object
defer storage.Close()                       // at shutdown: pending writes sent
```

Errors: those of `os` (`errors.Is(err, fs.ErrNotExist)` for a missing file, including in the bucket).

## S3 backend

- **Mapping**: `/data/mst/x.json` → key `<BF_S3_PREFIX>mst/x.json`. A relative path is resolved against the current directory, like `os`. Outside the mounted root, the local disk (for example `/tmp`).
- **Listing at startup**: the whole bucket (under the prefix) is listed once, in parallel (directory by directory over three levels, then one recursive listing per directory, 16 at a time: 76,000 objects in about 15 s on RustFS in 2026-11, against 25 s in a single run; 33 s to over 4 minutes in 2026-12, depending on the load of the machine, [docs/s3.md](../../docs/s3.md#slow-startup-listing)). A line `S3 storage: listing the bucket` marks its start, then its progress every 30 s. A prefix whose listing brings no key for 2 minutes is listed again, 3 times at most, then the listing fails. The index keeps the size, date (`LastModified`) and ETag of each object, and the directory tree (implicit prefixes; an `x/` marker counts as an empty directory).
- **Without a network call**: `Stat`, `ReadDir` (sorted like `os.ReadDir`), `WalkDir` (same order as `filepath.WalkDir`, hence the same by-name index in `internal/content`), `EvalSymlinks` (no links: the path if it exists), `Open` of an empty file.
- **Reading**: `Open` returns a file that requests nothing before the first read, then relays the object by streaming (`GET`, `Range: bytes=<position>-` after a `Seek`). `Seek` only moves the position: `http.ServeContent` costs a single `GET`. `ReadFile` reads the whole object; a file of at most 1 MiB is kept in memory by ETag (32 MiB in all, forgotten after 2 min without a read): an MST manifest reread at each `Initialize` costs nothing as long as it does not change.
- **Live directories** (`S3Options.Live`: the balance overlay, `BF_BALANCE_ROOT`): relisted every `Poll` (`BF_S3_POLL`, 2 s like the reload of `rules.json` and of the hand-made missions; `0`: never). A file added, rewritten (new ETag, even at equal size) or removed there is seen at most one period later. The rest of the bucket keeps the startup listing: restart after a content upload (`scripts/s3-sync.sh`), like the by-name index of `internal/content` locally.
- **Identity of a file**: the forge and the hand-made missions compare inode, size and dates; an S3 object has no inode, its hashed ETag stands in for it (`forge/file_key.go`, `archive/mission_overlay.go`). The announcements and `tuning.json`/`capture.json` compare size and date: the ETag is added there (empty on the disk, hence no effect locally).
- **Atomic write** (`WriteFileAtomic`, overlay writes by the web admin): on the disk, a hidden temporary file in the same directory (`.<nom>.tmp-…`), `fsync`, `rename` then `fsync` of the directory; in the bucket, a synchronous `PutObject`: the object is sent on return, the index describes it (size, date, ETag), a deferred write of the same key is dropped, and a listing of the live directories started before the write (or a deletion by `Remove`) does not erase it from the index.
- **Writing**: S3 has neither append nor rename. `OpenFile` for writing (truncated, or `O_APPEND`: the existing content is read once) keeps the content in memory; it is sent whole (`PutObject`) every `Flush` (`BF_S3_FLUSH`, 5 s) and on `Close`. `Stat` and reads see what is written right away. A file truncated, closed and sent leaves memory; a file opened for append stays there (at most 8 MiB for `forge-clears.jsonl`). `Rename`: server-side copy then deletion (or move of the pending content). `Mkdir`: an implicit directory (nothing is written). Only one instance may write to a bucket.
- **Failures**: a bucket missing or unreachable at startup stops the server, and so does a prefix that keeps getting no answer (3 attempts of 2 minutes). A failed overlay listing keeps the previous one (logged once); a failed upload is retried at the next period (logged once per key).

## Known deviations

- `Last-Modified` of the served files: the date the object was uploaded to the bucket, not that of the original file.
- An object modified outside the overlay after startup is not seen (size and ETag from the listing); if it got shorter, its read ends in `io.ErrUnexpectedEOF`.
- A key that cannot be a clean path (`a//b`, `./a`) is ignored; a name that is both an object and a prefix is a directory.
- `O_NONBLOCK` (FIFO) and permissions make no sense in a bucket: ignored.

## Tests

`scripts/go.sh test ./internal/storage/...`: atomic write on the disk and in the fake S3 (`atomic_test.go`), local backend (generic walk identical to `filepath.WalkDir`), S3 backend against `storagetest.FakeS3` (a fake in-memory S3 service: paginated listing with delimiter, listing requests left unanswered (`StallList`), `GET` with `Range`, `PUT`, copy, deletion): same tree read identically from the disk and from the bucket, no request for `Stat`/`ReadDir`/`WalkDir`, a single `GET` per served file, reload of the live directories (rewrite at equal size), deferred writes, rotation, paths outside the bucket. `internal/server` (`TestFilesFromS3LikeLocal`) serves the same files from the disk and from the bucket: same statuses, types, headers and bytes.
