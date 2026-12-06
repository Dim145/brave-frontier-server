// Package db is the SQLite layer of the server, ported from gimuserver/db (C++)
// and from the drogon 1.9.12 sqlite3 client it uses.
//
// The goal is to copy the SQL of the C++ word for word. So the package reproduces
// what drogon does with a query, even when it is surprising:
//
//   - parameters are bound in the order of appearance of the distinct $n
//     (SQLite numbers named parameters), not by the number written;
//   - values read are kept as text (std::to_string for integers
//     and reals), then converted by Row/Field like as<T>():
//     std::stoi, std::stol, std::stoul, std::stod;
//   - a uint32 is bound like an int32 (reinterpreted), a uint64 like an
//     int64; a string is cut at the first null byte;
//   - an error in a transaction rolls it back at once (automatic rollback),
//     and the following queries fail;
//   - a single connection, on which everything is serialized.
//
// A second engine, PostgreSQL (OpenPostgres), executes the same SQL, translated on
// the fly with the behaviour of SQLite (postgres_*.go).
//
// See README.md for the API and how to port a C++ query.
package db
