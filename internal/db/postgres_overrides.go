package db

// Overrides: SQLite requests whose generic translation does not fit, with their
// hand-written PostgreSQL equivalent. The key is the exact SQLite text (that of the
// game code or of a migration); the $n of the value designate the arguments in the
// order SQLite binds them (first appearance of the distinct names).
//
// An override keeps the rest of the translated request's behaviour: request
// type, names of the produced columns, number of parameters.

var pgOverrides = map[string]string{}
