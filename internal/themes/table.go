package themes

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/forge"
	"bfserver/internal/storage"
)

// The client's F_RELOAD_FILE_MST table: file key and AES key found in libgame.so 2.19.6.0
// (a private study § 2.3); id and file list columns (comma
// separated).
const (
	ReloadTableID  = "F_RELOAD_FILE_MST"
	reloadFileKey  = "kpN3M6tK"
	reloadAESKey   = "1U9ouXzP"
	reloadColID    = "92VHUDEC"
	reloadColFiles = "6qjD4Jdh"
	// reloadMinID: the client ignores a row below the smallest of the 30 ids it keeps;
	// those of the dump range from 2110 to 3134.
	reloadMinID = 10000
)

// TableInfo is the published table, for gme/boot.MstVersions.
type TableInfo struct {
	ID        string
	Version   int32
	FileCount int32
	RecordNum int32
	FileKey   string
}

// dumpTable is the game's F_RELOAD_FILE_MST table (dump), read once.
type dumpTable struct {
	rows    []json.RawMessage
	version int32
	file    string
	key     string
}

// loadDumpTable reads the game table, from version_info_mst.json of mstRoot and its parts
// mst/Ver<N>_kpN3M6tK[_i].dat of the content roots. key "": the key of the 2.19.6.0 client.
func loadDumpTable(mstRoot string, assetRoots []string, key string) (*dumpTable, error) {
	if key == "" {
		key = reloadAESKey
	}
	b, err := storage.ReadFile(filepath.Join(mstRoot, "version_info_mst.json"))
	if err != nil {
		return nil, tr.Errorf("version_info_mst.json unreadable: %v", err)
	}
	var doc map[string][]map[string]string
	if err := json.Unmarshal(b, &doc); err != nil || len(doc) != 1 {
		return nil, tr.Errorf("version_info_mst.json is not a list of rows")
	}
	var version, count int64
	for _, rows := range doc {
		for _, r := range rows {
			if r["moWQ30GH"] == ReloadTableID {
				version, _ = strconv.ParseInt(r["d2RFtP8T"], 10, 32)
				count, _ = strconv.ParseInt(r["H6k1LIxC"], 10, 32)
			}
		}
	}
	if version <= 0 || count <= 0 {
		return nil, tr.Errorf("version_info_mst.json has no %s row", ReloadTableID)
	}
	t := &dumpTable{version: int32(version), key: key}
	for i := int64(1); i <= count; i++ {
		name := "Ver" + strconv.FormatInt(version, 10) + "_" + reloadFileKey
		if count != 1 {
			name += "_" + strconv.FormatInt(i, 10)
		}
		name += ".dat"
		p := ""
		for _, root := range assetRoots {
			c := filepath.Join(root, "mst", name)
			if st, err := storage.Stat(c); err == nil && st.Mode().IsRegular() {
				p = c
				break
			}
		}
		if p == "" {
			return nil, tr.Errorf("part mst/%s missing from the game content", name)
		}
		blob, err := storage.ReadFile(p)
		if err != nil {
			return nil, tr.Errorf("part mst/%s unreadable: %v", name, err)
		}
		rows, err := forge.DecodeClientPart(blob, key)
		if err != nil {
			return nil, tr.Errorf("part mst/%s: %v", name, err)
		}
		t.rows = append(t.rows, rows...)
		if t.file == "" {
			t.file = p
		}
	}
	return t, nil
}

// publishedTable is the table of a switch: the dump rows and its own.
type publishedTable struct {
	info TableInfo
	name string // Ver<N>_kpN3M6tK.dat
	data []byte
}

// build returns the published table: the dump rows, then the server's rows (the last switch,
// the repair rows of extension X25), by id. Its version is the largest id: each new row gets an
// id larger than all those served, so a version always names the same content.
func (d *dumpTable) build(extra []reloadRow) (*publishedTable, error) {
	if len(extra) == 0 {
		return nil, fmt.Errorf("no row to publish")
	}
	extra = append([]reloadRow(nil), extra...)
	sort.SliceStable(extra, func(i, j int) bool { return extra[i].id < extra[j].id })
	rows := make([]json.RawMessage, 0, len(d.rows)+len(extra))
	rows = append(rows, d.rows...)
	var version int64
	for _, r := range extra {
		if r.id <= 0 || r.id > 1<<31-1 {
			return nil, fmt.Errorf("row id out of bounds: %d", r.id)
		}
		row, err := json.Marshal(map[string]string{reloadColID: strconv.FormatInt(r.id, 10), reloadColFiles: strings.Join(r.names, ",")})
		if err != nil {
			return nil, err
		}
		rows = append(rows, row)
		version = max(version, r.id)
	}
	return &publishedTable{
		info: TableInfo{ID: ReloadTableID, Version: int32(version), FileCount: 1, RecordNum: int32(len(rows)), FileKey: reloadFileKey},
		name: "Ver" + strconv.FormatInt(version, 10) + "_" + reloadFileKey + ".dat",
		data: forge.EncodeClientPart(rows, d.key),
	}, nil
}

// reloadNames returns the files the row of a switch names: all the slots, so that a phone
// that missed switches restarts from a clean state.
func reloadNames() []string {
	out := make([]string, 0, len(Slots))
	for _, s := range Slots {
		out = append(out, s.Name)
	}
	return out
}
