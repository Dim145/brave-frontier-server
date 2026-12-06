// Package mcpkeys holds the access keys of the admin MCP server (batch 131, docs/web/mcp.md;
// extension X16): creation by an admin account, rights by scopes, secret shown only once and
// kept hashed (SHA-256), expiry, revocation, last use. Table admin_mcp_keys (migration
// 16112026_McpKeys).
//
// A key never exceeds the rights of its creator: its scopes are bounded at creation and at
// each modification, and cross-checked at each request against the creator's current role
// (Effective); a creator who is disabled, or whose password must be changed (reset by an
// owner), turns off all their keys at the same moment.
//
// The admin accounts, their sessions, their two-factor authentication, the log and the
// configuration have no scope: no key can reach them.
package mcpkeys

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"bfserver/internal/adminauth"
	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
)

// Prefix is the readable start of each secret.
const Prefix = "bfmcp_"

// secretBytes: the randomness of a secret (256 bits); secretLen: its length, prefix included.
const (
	secretBytes = 32
	secretLen   = len(Prefix) + 43 // unpadded base64url of 32 bytes
)

// Lifetimes: 30 days by default, one year at most; no key without expiry.
const (
	DefaultDays = 30
	MaxDays     = 365
)

// MaxActive is the maximum number of active keys (a common-sense limit, not a security one).
const MaxActive = 100

// touchEvery: the last use is written at most once per minute per key.
const touchEvery = 60

// Scope is a scope, read separate from write, per domain. Perm: the admin right the creator
// must have to grant it.
type Scope struct {
	ID    string
	Label i18n.Msg
	Perm  adminauth.Permission
	Write bool
}

// The scopes, in the order of the "MCP keys" page.
const (
	ScopeServerRead      = "server.read"
	ScopePlayersRead     = "players.read"
	ScopePlayersWrite    = "players.write"
	ScopePlayersDelete   = "players.delete"
	ScopeGameRead        = "game.read"
	ScopeGameWrite       = "game.write"
	ScopeSiteRead        = "site.read"
	ScopeSiteWrite       = "site.write"
	ScopeOverlayRead     = "overlay.read"
	ScopeOverlayWrite    = "overlay.write"
	ScopeOverlayRollback = "overlay.rollback"
	ScopeRestart         = "server.restart"
	// The creation workshop (batch AT4b): publishing also requires the "import" right from
	// the key's creator, like the page.
	ScopeWorkshopRead  = "workshop.read"
	ScopeWorkshopWrite = "workshop.write"
	// Seasonal themes (extension X19, docs/web/themes.md): a switch makes every phone download
	// files again; force, reload and delete are done in two steps.
	ScopeThemesRead  = "themes.read"
	ScopeThemesWrite = "themes.write"
)

// Scopes lists all the scopes. None touches the admin accounts, their sessions, their
// two-factor authentication, the log or the configuration.
var Scopes = []Scope{
	{ScopeServerRead, tr.N("Server state: figures, current week, overlay"), adminauth.PermView, false},
	{ScopePlayersRead, tr.N("Players: search, sheet, units, items, gifts, username account"), adminauth.PermView, false},
	{ScopePlayersWrite, tr.N("Players: currencies, items, units, gifts, username account, end of session"), adminauth.PermPlayersWrite, true},
	{ScopePlayersDelete, tr.N("Players: deletion (in two steps)"), adminauth.PermPlayersDelete, true},
	{ScopeGameRead, tr.N("Game: campaigns, shop, events, login, missions, Vortex, gates, challenges, announcements, texts"), adminauth.PermView, false},
	{ScopeGameWrite, tr.N("Game: gift campaigns (launch in two steps), shop, texts of the in-game pages"), adminauth.PermContentWrite, true},
	{ScopeSiteRead, tr.N("Public site and bounties"), adminauth.PermView, false},
	{ScopeSiteWrite, tr.N("Public site: settings, cache, bounties"), adminauth.PermContentWrite, true},
	{ScopeOverlayRead, tr.N("Overlay: list, read, history, validate as a dry run"), adminauth.PermView, false},
	{ScopeOverlayWrite, tr.N("Overlay: write a version (in two steps)"), adminauth.PermContentWrite, true},
	{ScopeOverlayRollback, tr.N("Overlay: go back to a version (in two steps)"), adminauth.PermImport, true},
	{ScopeRestart, tr.N("Server restart (in two steps, if BF_WEB_RESTART)"), adminauth.PermRestart, true},
	{ScopeWorkshopRead, tr.N("Creation workshop: contents, forms, dry-run validation, preview of the publication"), adminauth.PermView, false},
	{ScopeWorkshopWrite, tr.N("Creation workshop: drafts, files, publication (in two steps, with the \"import\" right)"), adminauth.PermContentWrite, true},
	{ScopeThemesRead, tr.N("Seasonal themes: served state, themes, calendar, switches"), adminauth.PermView, false},
	{ScopeThemesWrite, tr.N("Seasonal themes: create, edit, files; force, reload, delete (in two steps)"), adminauth.PermContentWrite, true},
}

// LegacyScopes maps the scope ids of the releases before the English names (stored in
// admin_mcp_keys.scopes until the 06122026_McpScopesEnglish migration rewrites them) to the
// current ids. An old id still reads as its new one, for one release: remove this table,
// and its uses (CanonicalScope), in the release after.
var LegacyScopes = map[string]string{
	"serveur.lire": ScopeServerRead, "joueurs.lire": ScopePlayersRead, "joueurs.ecrire": ScopePlayersWrite,
	"joueurs.supprimer": ScopePlayersDelete, "jeu.lire": ScopeGameRead, "jeu.ecrire": ScopeGameWrite,
	"site.lire": ScopeSiteRead, "site.ecrire": ScopeSiteWrite, "surcouche.lire": ScopeOverlayRead,
	"surcouche.ecrire": ScopeOverlayWrite, "surcouche.revenir": ScopeOverlayRollback, "serveur.redemarrer": ScopeRestart,
	"atelier.lire": ScopeWorkshopRead, "atelier.ecrire": ScopeWorkshopWrite, "themes.lire": ScopeThemesRead,
	"themes.ecrire": ScopeThemesWrite,
}

// CanonicalScope returns the current id of a scope id (an old id: its new one; any other id:
// itself).
func CanonicalScope(id string) string {
	if n, ok := LegacyScopes[id]; ok {
		return n
	}
	return id
}

// LookupScope returns the scope with id id (an old id: the scope it was renamed to).
func LookupScope(id string) (Scope, bool) {
	id = CanonicalScope(id)
	for _, s := range Scopes {
		if s.ID == id {
			return s, true
		}
	}
	return Scope{}, false
}

// Allowed returns the scopes the account can grant (those of its rights).
func Allowed(acc *adminauth.Account) []string {
	var out []string
	for _, s := range Scopes {
		if acc.Can(s.Perm) {
			out = append(out, s.ID)
		}
	}
	return out
}

// Effective returns the key's scopes that its creator still has; none if the creator is
// absent, disabled, or must change their password.
func Effective(k Key, creator *adminauth.Account) []string {
	if creator == nil || creator.Disabled || creator.MustChange {
		return nil
	}
	var out []string
	for _, id := range k.Scopes {
		if s, ok := LookupScope(id); ok && creator.Can(s.Perm) {
			out = append(out, s.ID)
		}
	}
	return out
}

// Key is a key as read (never its secret).
type Key struct {
	ID           int64
	Name         string
	Hint         string // "bfmcp_AbCd…"
	Scopes       []string
	CreatedBy    int64
	CreatorLogin string // the creator's username ("": unknown account)
	CreatedAt    int64
	UpdatedAt    int64
	ExpiresAt    int64
	LastUsedAt   int64
	LastUsedIP   string
	RevokedAt    int64
	RevokedBy    int64
}

// Active reports whether the key is usable at instant now (neither revoked nor expired).
func (k Key) Active(now int64) bool { return k.RevokedAt == 0 && now < k.ExpiresAt }

// State returns the state: "active", "expired", "revoked".
func (k Key) State(now int64) i18n.Msg {
	switch {
	case k.RevokedAt != 0:
		return tr.N("revoked")
	case now >= k.ExpiresAt:
		return tr.N("expired")
	}
	return tr.N("active")
}

// Has reports whether the key has this scope (before the cross-check with the creator).
func (k Key) Has(scope string) bool { return slices.Contains(k.Scopes, scope) }

// ActorName returns the actor's name in the log: "mcp:<name>".
func (k Key) ActorName() string { return "mcp:" + k.Name }

// Rejections.
var (
	// ErrInvalid: unknown or malformed secret, key expired or revoked, creator turned off.
	// The message is the same for all: it does not say which.
	ErrInvalid = errors.New("invalid, expired or revoked MCP key")
	// ErrNotFound: the key does not exist.
	ErrNotFound = tr.Errorf("unknown key")
)

// InputError is a rejected input (name, scopes, duration). Error is the English text;
// i18n.Localize (Ctx.Localize) gives it in the reader's language.
type InputError struct {
	Field string
	Msg   i18n.Msg
}

func (e *InputError) Error() string { return e.Msg.String() }

// Unwrap returns the message as an *i18n.Error, for i18n.Localize.
func (e *InputError) Unwrap() error { return &i18n.Error{Msg: e.Msg} }

// Input is what is requested at creation or modification.
type Input struct {
	Name   string
	Scopes []string
	Days   int // lifetime (creation only); 0: DefaultDays
}

// Store holds the keys of a database.
type Store struct {
	db  *db.DB
	now func() time.Time
}

// NewStore returns the keys of database d; now nil: time.Now.
func NewStore(d *db.DB, now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{db: d, now: now}
}

// Now returns the store's time.
func (s *Store) Now() time.Time { return s.now() }

// HashSecret returns the SHA-256 digest (hex) of a secret.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// wellFormed reports whether a secret has the right form (prefix, length, base64url).
func wellFormed(secret string) bool {
	if len(secret) != secretLen || !strings.HasPrefix(secret, Prefix) {
		return false
	}
	for _, c := range secret[len(Prefix):] {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// newSecret returns a fresh secret (256 random bits).
func newSecret() (string, error) {
	var b [secretBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return Prefix + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// checkInput checks the name and the scopes, bounded to the rights of each account of accs.
func checkInput(in *Input, accs ...*adminauth.Account) error {
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n == 0 || n > 64 {
		return &InputError{"name", tr.N("The name is 1 to 64 characters long.")}
	}
	for _, c := range in.Name {
		if !unicode.IsPrint(c) {
			return &InputError{"name", tr.N("The name cannot contain a control character.")}
		}
	}
	if len(in.Scopes) == 0 {
		return &InputError{"scopes", tr.N("Choose at least one scope.")}
	}
	var clean []string
	for _, id := range in.Scopes {
		sc, ok := LookupScope(id)
		if !ok {
			return &InputError{"scopes", tr.M("Unknown scope: %s.", id)}
		}
		for _, acc := range accs {
			if !acc.Can(sc.Perm) {
				return &InputError{"scopes", tr.M("The scope \"%s\" exceeds the rights of the account %s (right %s).", id, acc.Login, string(sc.Perm))}
			}
		}
		if !slices.Contains(clean, sc.ID) {
			clean = append(clean, sc.ID)
		}
	}
	// In catalogue order.
	slices.SortFunc(clean, func(a, b string) int { return scopeRank(a) - scopeRank(b) })
	in.Scopes = clean
	return nil
}

func scopeRank(id string) int {
	for i, s := range Scopes {
		if s.ID == id {
			return i
		}
	}
	return len(Scopes)
}

const keyColumns = "k.id, k.name, k.hint, k.scopes, k.created_by, k.created_at, k.updated_at, k.expires_at," +
	" k.last_used_at, k.last_used_ip, k.revoked_at, k.revoked_by, COALESCE(a.login, '') AS creator"

func readKeys(res db.Result) (out []Key, err error) {
	defer db.Recover(&err)
	for _, r := range res.Rows() {
		k := Key{ID: r.Int64("id"), Name: r.String("name"), Hint: r.String("hint"), CreatedBy: r.Int64("created_by"),
			CreatedAt: r.Int64("created_at"), UpdatedAt: r.Int64("updated_at"), ExpiresAt: r.Int64("expires_at"),
			LastUsedAt: r.Int64("last_used_at"), LastUsedIP: r.String("last_used_ip"), RevokedAt: r.Int64("revoked_at"),
			RevokedBy: r.Int64("revoked_by"), CreatorLogin: r.String("creator")}
		k.Scopes = strings.Fields(r.String("scopes"))
		for i, id := range k.Scopes {
			k.Scopes[i] = CanonicalScope(id)
		}
		out = append(out, k)
	}
	return out, nil
}

// List returns all the keys, most recent first.
func (s *Store) List(ctx context.Context) ([]Key, error) {
	res, err := s.db.Exec(ctx, "SELECT "+keyColumns+" FROM admin_mcp_keys k LEFT JOIN admin_accounts a ON a.id = k.created_by"+
		" ORDER BY k.id DESC;")
	if err != nil {
		return nil, err
	}
	return readKeys(res)
}

// Get returns the key with id id; ErrNotFound.
func (s *Store) Get(ctx context.Context, id int64) (Key, error) {
	return s.getTx(ctx, s.db, id)
}

func (s *Store) getTx(ctx context.Context, d db.Database, id int64) (Key, error) {
	res, err := d.Exec(ctx, "SELECT "+keyColumns+" FROM admin_mcp_keys k LEFT JOIN admin_accounts a ON a.id = k.created_by"+
		" WHERE k.id = $1;", id)
	if err != nil {
		return Key{}, err
	}
	keys, err := readKeys(res)
	if err != nil {
		return Key{}, err
	}
	if len(keys) == 0 {
		return Key{}, ErrNotFound
	}
	return keys[0], nil
}

// view is what the log keeps of a key (never the secret nor its digest).
func view(k Key) map[string]any {
	return map[string]any{"name": k.Name, "scopes": strings.Join(k.Scopes, " "), "expires_at": k.ExpiresAt,
		"creator": k.CreatedBy, "revoked": k.RevokedAt != 0}
}

func adminEntry(acc *adminauth.Account, ip string, e audit.Entry) audit.Entry {
	e.ActorKind, e.ActorID, e.ActorName, e.IP = audit.ActorAdmin, strconv.FormatInt(acc.ID, 10), acc.Login, ip
	return e
}

// Create makes a new key, in creator's name; returns the key and its secret, to be shown only
// once. The scopes are bounded to the creator's rights. Audited in its transaction.
func (s *Store) Create(ctx context.Context, creator *adminauth.Account, ip string, in Input) (Key, string, error) {
	if creator == nil || !creator.Can(adminauth.PermMCPKeys) {
		return Key{}, "", &InputError{"", tr.N("This account cannot create an MCP key.")}
	}
	if err := checkInput(&in, creator); err != nil {
		return Key{}, "", err
	}
	if in.Days == 0 {
		in.Days = DefaultDays
	}
	if in.Days < 1 || in.Days > MaxDays {
		return Key{}, "", &InputError{"duration", tr.M("The lifetime is 1 to %d days.", MaxDays)}
	}
	secret, err := newSecret()
	if err != nil {
		return Key{}, "", err
	}
	now := s.now().Unix()
	var key Key
	err = db.RunInTx(ctx, s.db, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, "SELECT COUNT(*) AS n FROM admin_mcp_keys WHERE revoked_at = 0 AND expires_at > $1;", now)
		if err != nil {
			return err
		}
		if res.Front().Int64("n") >= MaxActive {
			return &InputError{"", tr.M("Already %d active keys: revoke one first.", MaxActive)}
		}
		ins, err := tx.Exec(ctx, "INSERT INTO admin_mcp_keys(name, secret_hash, hint, scopes, created_by, created_at, updated_at, expires_at)"+
			" VALUES($1, $2, $3, $4, $5, $6, $6, $7);", in.Name, HashSecret(secret), secret[:len(Prefix)+4]+"…",
			strings.Join(in.Scopes, " "), creator.ID, now, now+int64(in.Days)*86400)
		if err != nil {
			return err
		}
		if key, err = s.getTx(ctx, tx, ins.InsertID()); err != nil {
			return err
		}
		_, err = audit.Write(ctx, tx, adminEntry(creator, ip, audit.Entry{Action: "mcp.key.create", TargetKind: "mcp_key",
			TargetID: strconv.FormatInt(key.ID, 10), Summary: i18n.Encode(tr.M("MCP key created (%d days)", in.Days)), After: view(key)}))
		return err
	})
	if err != nil {
		return Key{}, "", err
	}
	return key, secret, nil
}

// Update changes the name and the scopes of an active key, bounded to the rights of its
// creator and of the editor. Audited.
func (s *Store) Update(ctx context.Context, editor *adminauth.Account, ip string, id int64, in Input) (Key, error) {
	if editor == nil || !editor.Can(adminauth.PermMCPKeys) {
		return Key{}, &InputError{"", tr.N("This account cannot edit an MCP key.")}
	}
	var after Key
	err := db.RunInTx(ctx, s.db, func(tx *db.Tx) error {
		before, err := s.getTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if !before.Active(s.now().Unix()) {
			return &InputError{"", tr.N("A revoked or expired key can no longer be edited.")}
		}
		creator, err := adminauth.AccountByID(ctx, tx, before.CreatedBy)
		if err != nil {
			return err
		}
		if creator == nil {
			return &InputError{"", tr.N("The creator of this key no longer exists.")}
		}
		if err := checkInput(&in, creator, editor); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE admin_mcp_keys SET name = $1, scopes = $2, updated_at = $3 WHERE id = $4;",
			in.Name, strings.Join(in.Scopes, " "), s.now().Unix(), id); err != nil {
			return err
		}
		if after, err = s.getTx(ctx, tx, id); err != nil {
			return err
		}
		_, err = audit.Write(ctx, tx, adminEntry(editor, ip, audit.Entry{Action: "mcp.key.update", TargetKind: "mcp_key",
			TargetID: strconv.FormatInt(id, 10), Summary: i18n.Encode(tr.N("MCP key edited")), Before: view(before), After: view(after)}))
		return err
	})
	return after, err
}

// Revoke revokes a key (permanent). Audited; an already revoked key does not change.
func (s *Store) Revoke(ctx context.Context, editor *adminauth.Account, ip string, id int64) (Key, error) {
	if editor == nil || !editor.Can(adminauth.PermMCPKeys) {
		return Key{}, &InputError{"", tr.N("This account cannot revoke an MCP key.")}
	}
	var after Key
	err := db.RunInTx(ctx, s.db, func(tx *db.Tx) error {
		before, err := s.getTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if before.RevokedAt != 0 {
			after = before
			return nil
		}
		now := s.now().Unix()
		if _, err := tx.Exec(ctx, "UPDATE admin_mcp_keys SET revoked_at = $1, revoked_by = $2, updated_at = $1 WHERE id = $3;",
			now, editor.ID, id); err != nil {
			return err
		}
		if after, err = s.getTx(ctx, tx, id); err != nil {
			return err
		}
		_, err = audit.Write(ctx, tx, adminEntry(editor, ip, audit.Entry{Action: "mcp.key.revoke", TargetKind: "mcp_key",
			TargetID: strconv.FormatInt(id, 10), Summary: i18n.Encode(tr.N("MCP key revoked")), Before: view(before), After: view(after)}))
		return err
	})
	return after, err
}

// Reason is why Authenticate rejects, for the server log (never for the client).
type Reason string

// Authenticate returns the key of the presented secret and its creator. ErrInvalid, with the
// exact reason for the log: secret malformed or unknown, key revoked or expired, creator
// absent or turned off (disabled, password to change).
func (s *Store) Authenticate(ctx context.Context, secret string) (Key, *adminauth.Account, Reason, error) {
	if !wellFormed(secret) {
		return Key{}, nil, "malformed secret", ErrInvalid
	}
	hash := HashSecret(secret)
	res, err := s.db.Exec(ctx, "SELECT k.secret_hash, "+keyColumns+" FROM admin_mcp_keys k LEFT JOIN admin_accounts a ON a.id = k.created_by"+
		" WHERE k.secret_hash = $1;", hash)
	if err != nil {
		return Key{}, nil, "", err
	}
	if res.Empty() || subtle.ConstantTimeCompare([]byte(res.Front().String("secret_hash")), []byte(hash)) != 1 {
		return Key{}, nil, "unknown secret", ErrInvalid
	}
	keys, err := readKeys(res)
	if err != nil {
		return Key{}, nil, "", err
	}
	k := keys[0]
	now := s.now().Unix()
	switch {
	case k.RevokedAt != 0:
		return k, nil, "key revoked", ErrInvalid
	case now >= k.ExpiresAt:
		return k, nil, "key expired", ErrInvalid
	}
	creator, err := adminauth.AccountByID(ctx, s.db, k.CreatedBy)
	if err != nil {
		return k, nil, "", err
	}
	switch {
	case creator == nil:
		return k, nil, "unknown creator", ErrInvalid
	case creator.Disabled:
		return k, creator, "creator disabled", ErrInvalid
	case creator.MustChange:
		return k, creator, "creator's password to change", ErrInvalid
	}
	return k, creator, "", nil
}

// Touch records the last use (date, address), written at most once per minute.
func (s *Store) Touch(ctx context.Context, k Key, ip string) {
	now := s.now().Unix()
	if now-k.LastUsedAt < touchEvery && k.LastUsedIP == ip {
		return
	}
	_, _ = s.db.Exec(ctx, "UPDATE admin_mcp_keys SET last_used_at = $1, last_used_ip = $2 WHERE id = $3;", now, ip, k.ID)
}
