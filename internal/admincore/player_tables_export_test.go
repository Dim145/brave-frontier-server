package admincore

// PlayerTableNames exposes the names of playerTables to the external test of
// player_tables_test.go, which needs internal/contentexport (that package imports admincore).
func PlayerTableNames() map[string]bool {
	out := map[string]bool{}
	for _, t := range playerTables {
		out[t.Name] = true
	}
	return out
}

// PlayerTableConsistent reports whether a table of playerTables is deleted with the player or
// kept with a stated reason (true), rather than kept without one (false).
func PlayerTableConsistent(name string) bool {
	for _, t := range playerTables {
		if t.Name == name {
			return t.Delete != "" || !t.Kept.IsZero()
		}
	}
	return false
}
