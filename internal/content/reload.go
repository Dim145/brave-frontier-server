package content

import "time"

// ReloadReport is what a reload of the game files did (Go extension X23,
// docs/intended-deviations.md): the relisting of the storage, the index of the content names,
// the missing files found again, the AIs and the raids. cmd/bfserver runs it every
// BF_FILES_RELOAD and on demand (admin, MCP).
type ReloadReport struct {
	At       time.Time
	Duration time.Duration
	// By is who asked: empty for the periodic reload, otherwise an admin or an MCP key.
	By string
	// Listed: the storage keeps an index of its files (S3) and relisted it; Objects, Added,
	// Removed, Changed are its counts.
	Listed                           bool
	Objects, Added, Removed, Changed int
	// Files and Names: the index of the content names; NamesAdded and NamesRemoved, what it
	// gained and lost.
	Files, Names, NamesAdded, NamesRemoved int
	// Found are the missing files found again (their placeholder is repaired, X25).
	Found []string
	// AIs and Raids: server/archive/ai.json, server/raids.json read again and in service.
	AIs, Raids bool
	// Errors: what failed (that part kept what it had); empty: everything went through.
	Errors []string
}
