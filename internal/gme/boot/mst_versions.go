package boot

// Port of gme/common/MstVersions.hpp: the version and download channel of the MST tables
// (KeC10fuL of InitializeResp).
//
// The client downloads any table whose announced version DIFFERS from the one it kept
// (VersionInfo::isVersionUp tests "server != local"). A version number must therefore never
// be reused, and announcing a table that cannot be served sends the client to a 404 at
// startup: nothing is hard-coded, we read the manifests that tools/gen_mst_download.py writes
// NEXT TO the files it generates.

import (
	"path/filepath"

	"bfserver/internal/forge"
	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/themes"
)

// MstDownloadManifest is what tools/gen_mst_download.py writes next to each generated table
// (<racine>/<TABLE>/manifest.json).
type MstDownloadManifest struct {
	Table     string
	FileKey   string
	Version   int32
	FileCount int32
	RecordNum int32
}

// fields is glaze's aggregate reflection (keys = names of the C++ members).
func (m *MstDownloadManifest) fields() []forge.GlzField {
	return []forge.GlzField{
		{Key: "table", Required: true, Read: func(r *forge.GlzReader) { r.String(&m.Table) }},
		{Key: "file_key", Required: true, Read: func(r *forge.GlzReader) { r.String(&m.FileKey) }},
		{Key: "version", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&m.Version) }},
		{Key: "file_count", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&m.FileCount) }},
		{Key: "record_num", Required: true, Read: func(r *forge.GlzReader) { r.Int32(&m.RecordNum) }},
	}
}

// StagedMstTable is a table found under a content root, and that root.
type StagedMstTable struct {
	Row  packets.VersionInfo
	Root string
}

// isDir, isRegular are fs::is_directory, fs::is_regular_file (links followed); an error
// counts as false, like the C++ test "!… || ec". Disk or S3 bucket (internal/storage: the
// bucket index, without a network call).
func isDir(p string) bool {
	st, err := storage.Stat(p)
	return err == nil && st.IsDir()
}

func isRegular(p string) bool {
	st, err := storage.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// ScanMstRoot is scanMstRoot(root), each servable <root>/<TABLE>/manifest.json. A directory
// without a readable manifest, or with an announced part missing, is SKIPPED: the
// announcement and the bytes cannot diverge.
//
// Known deviation: directory_iterator follows readdir order; os.ReadDir sorts the names
// (only the order of the added tables changes).
func ScanMstRoot(root string) []StagedMstTable {
	var tables []StagedMstTable

	entries, err := storage.ReadDir(root)
	if err != nil {
		logWarn("mstVersions: cannot list " + root + " (" + err.Error() + "); offering nothing from it")
		return tables
	}

	looked := int32(0)
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		if !isDir(dir) {
			continue
		}

		manifestPath := filepath.Join(dir, "manifest.json")
		if !isRegular(manifestPath) {
			continue
		}
		looked++

		// On S3, a manifest reread with the same ETag comes from memory.
		text, err := storage.ReadFile(manifestPath)
		if err != nil {
			continue
		}

		var manifest MstDownloadManifest
		r := forge.NewGlzReader(text, glzLenientOpts)
		if err := r.Read(func(r *forge.GlzReader) { r.Object(manifest.fields()) }); err != nil {
			logWarn("mstVersions: " + manifestPath + " is not readable as a manifest; skipping")
			continue
		}
		if manifest.Table == "" || manifest.FileKey == "" || manifest.Version <= 0 || manifest.FileCount <= 0 {
			logWarn("mstVersions: " + manifestPath + " is incomplete; skipping")
			continue
		}

		// ALL the parts must exist: a half-generated table would be announced, then
		// return a 404 in the middle of the client's download.
		complete := true
		for i := int32(1); i <= manifest.FileCount && complete; i++ {
			name := "Ver" + itoa(manifest.Version) + "_" + manifest.FileKey + ".dat"
			if manifest.FileCount != 1 {
				name = "Ver" + itoa(manifest.Version) + "_" + manifest.FileKey + "_" + itoa(i) + ".dat"
			}
			if !isRegular(filepath.Join(dir, name)) {
				logWarn("mstVersions: " + manifest.Table + " declares " + itoa(manifest.FileCount) +
					" part(s) but " + name + " is missing; not offering this table")
				complete = false
			}
		}
		if !complete {
			continue
		}

		// The client downloads from the directory name: a manifest that names another
		// table would send it to the wrong place.
		if entry.Name() != manifest.Table {
			logWarn("mstVersions: " + manifestPath + " names table " + manifest.Table +
				" but sits in " + entry.Name() + "; skipping rather than misdirecting the download")
			continue
		}

		row := packets.VersionInfo{
			ID:          manifest.Table,
			Description: "", // not read by readParam
			Version:     packets.I32Str(manifest.Version),
			FileCount:   packets.I32Str(manifest.FileCount),
			RecordNum:   packets.I32Str(manifest.RecordNum),
		}
		tables = append(tables, StagedMstTable{Row: row, Root: root})
	}

	logDebug("mstVersions: " + itoa(looked) + " manifest(s) under " + root + ", " +
		itoa(len(tables)) + " servable")
	return tables
}

// MstVersions is mstVersions(), each MST table this server can serve, as KeC10fuL rows.
// Scans game_content/content/<TABLE>/manifest.json, then, if balance_root is set,
// <balance_root>/content/<TABLE>/manifest.json; a table present on both sides is offered
// from balance_root. Light enough for each Initialize: a regenerated table applies from the
// next login.
func MstVersions() []packets.VersionInfo {
	var staged []StagedMstTable

	// drogon's document root first, then the two paths of config.json, saying
	// which one answered.
	root := ""
	candidates := []string{"", resolve("./game_content/content"), resolve("game_content/content")}
	if docRoot := documentRoot(); docRoot != "" {
		candidates[0] = filepath.Join(docRoot, "content")
	}
	for _, base := range candidates {
		if base != "" && isDir(base) {
			root = base
			break
		}
	}
	if root == "" {
		logWarn("mstVersions: no content directory found (tried the document " +
			"root and ./game_content/content)")
	} else {
		logDebug("mstVersions: scanning " + root)
		staged = ScanMstRoot(root)
	}

	// The balance overlay: missing root = feature disabled; content/ missing
	// under it = nothing published.
	if balance := balanceRoot(); balance != "" {
		balanceContent := filepath.Join(resolve(balance), "content")
		if isDir(balanceContent) {
			for _, table := range ScanMstRoot(balanceContent) {
				clash := -1
				for i := range staged {
					if staged[i].Row.ID == table.Row.ID {
						clash = i
						break
					}
				}
				if clash >= 0 {
					logInfo("mstVersions: " + table.Row.ID + " v" + itoa(int32(table.Row.Version)) +
						" in " + balanceContent + " supersedes v" + itoa(int32(staged[clash].Row.Version)) +
						" in " + staged[clash].Root)
					staged[clash] = table
				} else {
					staged = append(staged, table)
				}
			}
		}
	}

	// Go extension (X9, docs/intended-deviations.md): the tables that server/client_units.json
	// has published (the rows of the units the client does not know). Without an
	// accepted file: none, the list is the one from before.
	for _, t := range forge.ClientUnitTables() {
		// Batch AT7b: the file that has it published (X9 or X20), for the log.
		source := t.Source
		if source == "" {
			source = forge.PathClientUnits
		}
		table := StagedMstTable{Root: source, Row: packets.VersionInfo{
			ID:        t.ID,
			Version:   packets.I32Str(t.Version),
			FileCount: packets.I32Str(t.FileCount),
			RecordNum: packets.I32Str(t.RecordNum),
		}}
		clash := -1
		for i := range staged {
			if staged[i].Row.ID == t.ID {
				clash = i
				break
			}
		}
		if clash >= 0 {
			staged[clash] = table
		} else {
			staged = append(staged, table)
		}
	}

	// Go extension (X13, docs/intended-deviations.md): F_RESOURCE_MST that
	// server/client_texts.json, or server/client_texts/, has published (the client dictionaries with the column of a
	// language). Without an accepted file: nothing, the list is the one from before.
	if t, ok := forge.ClientTextsTable(); ok {
		table := StagedMstTable{Root: forge.ClientTextsOrigin(), Row: packets.VersionInfo{
			ID:        t.ID,
			Version:   packets.I32Str(t.Version),
			FileCount: packets.I32Str(t.FileCount),
			RecordNum: packets.I32Str(t.RecordNum),
		}}
		clash := -1
		for i := range staged {
			if staged[i].Row.ID == t.ID {
				clash = i
				break
			}
		}
		if clash >= 0 {
			staged[clash] = table
		} else {
			staged = append(staged, table)
		}
	}

	// Go extension (X19, docs/web/themes.md): F_RELOAD_FILE_MST of a seasonal theme
	// switch (the rows of the dump and its own). Without a registered switch: nothing
	// answers here.
	if t, ok := themes.ReloadTable(); ok {
		table := StagedMstTable{Root: "themes", Row: packets.VersionInfo{
			ID:        t.ID,
			Version:   packets.I32Str(t.Version),
			FileCount: packets.I32Str(t.FileCount),
			RecordNum: packets.I32Str(t.RecordNum),
		}}
		clash := -1
		for i := range staged {
			if staged[i].Row.ID == t.ID {
				clash = i
				break
			}
		}
		if clash >= 0 {
			staged[clash] = table
		} else {
			staged = append(staged, table)
		}
	}

	rows := make([]packets.VersionInfo, 0, len(staged))
	for _, table := range staged {
		logInfo("mstVersions: offering " + table.Row.ID + " v" + itoa(int32(table.Row.Version)) +
			" (" + itoa(int32(table.Row.FileCount)) + " part(s), " + itoa(int32(table.Row.RecordNum)) +
			" row(s)) from " + table.Root)
		rows = append(rows, table.Row)
	}

	logInfo("mstVersions: offering " + itoa(len(rows)) + " table(s)")
	return rows
}
