// Package playeraccount implements the "username + password" player accounts (Go
// extension, docs/accounts.md).
//
// A player picks a username and a password in the game's "Account" page
// (internal/server, /bf/web/account). On another phone, they type them instead of a
// Transfer ID and its password: TransferCodeCheck and Transfer
// (internal/gme/handlers/boot) then move the device to their account, like a transfer
// code, without the username expiring or being used up.
//
// This package holds what the transfer handlers, the page and the admin
// (internal/admin) share:
//   - the username and password rules (rules.go);
//   - PBKDF2 hashing, in the KDF queue of the transfer codes (password.go);
//   - storage: table player_accounts, one row per player (store.go);
//   - the page tokens and its address (page.go);
//   - the patched client's "Secure your account?" reminder, step 3 (reminder.go);
//   - the Gems button of the --shop patched client (shop, batch B5): its password,
//     the address of the shop page and the switch that declares it served (shop.go).
//
// The tables come from an extension migration of internal/db (outside the C++
// schema). The SQL is in the SQLite dialect only; internal/db translates it for
// PostgreSQL. The package imports only internal/db and the leaf package
// internal/server/account.
package playeraccount
