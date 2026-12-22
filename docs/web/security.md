# Web interface security: review, two-factor authentication (batch W14)

The security review of the whole web interface ([../web.md](../web.md)): admin, public site, in-game pages, token-based JSON API. Its findings, their fixes, conformance to the design, then two-factor authentication (TOTP) for admin accounts.

## Method

- **Reference**: chapter 3 of the design (accounts and roles, emergency recovery, passwords, sessions, CSRF and origin, attempt limiting, audit, headers, HTTPS, "only an admin creates an admin", token API, public site and in-game pages).
- **Two passes**:
  - conformance: for each rule, where the code enforces it and which test covers it;
  - defect hunting per surface, following the method of the `security-review` skill: repository context, comparison with the patterns already in place, then the path of each input up to the sensitive operation, and weeding out false positives (a finding is kept only if the request that exploits it can be described).
- **Scope read**: `internal/web`, `internal/adminauth`, `internal/audit`, `internal/webadmin/**`, `internal/admincore`, `internal/overlay`, `internal/webgame`, `internal/webpublic`, `internal/unitanim`, `internal/catalog`, `internal/admin`, `cmd/bfserver/web*.go`, `settings.go`, `admin_reset.go`, all the HTML templates and the embedded scripts.
- **Tools**: the `security-review` skill does not load in this repository (it runs `git diff origin/HEAD...`, and the repository has no remote); its method was followed by hand. The `code-review` skill ran on the current diff (extension X7): its findings do not concern security.

## Findings

Severity: **high** (directly exploitable), **medium** (requires a condition), **low** (defence in depth). No high-severity finding.

| No. | Severity | Where | Finding | Fix | Test |
|---|---|---|---|---|---|
| S1 | medium | `adminauth/service.go`, `checkCurrent` | Re-authentication and password change respected neither the account lock nor the increasing delay. A stolen session could try passwords, bounded only by per-address limiting. | Locked account: rejection (`ErrLocked`). Increasing delay applied. Failures count as at login (`noteFailure`). | `TestReauthRespectsLock` |
| S2 | medium | `adminauth/limiter.go`, `webpublic/limiter.go` | With IPv6, the limiting key was the whole address: switching addresses within one's own /64 bypassed the admin attempt limiting and the public site's bucket. | `web.RateKey`: an IPv4 address is its own key, an IPv6 address counts for its /64. | `TestRateKey`, `TestIPRateLimitIPv6Prefix`, `TestRateLimitIPv6Prefix` |
| S3 | medium | `adminauth/service.go` (`Login`), `webadmin/server.go` (`wrap`) | Anonymous requests each wrote an audit row, without bound: a blocked address that keeps trying, and a `POST /login` from another origin. The design wants an attack to write nothing to the database. | A single rejection logged per address block. Anonymous origin rejections: 5 rows per address per quarter hour (`AllowAnonymousAudit`). The request is still rejected. | `TestBlockedAddressAuditedOnce`, `TestAnonymousOriginRefusalsThrottled` |
| S4 | low | `adminauth/service.go`, `Login` | Existence oracle through timing: the increasing delay applied only to existing accounts (read from the database). | The delay follows the failures of the id entered, whether an account exists or not (`attempts`, in memory, bounded table). The lock stays in the database. | `TestNoExistenceOracleByDelay` |
| S5 | low | `cmd/bfserver/web_game.go`, `gameTexts` | The in-game pages, anonymous and without rate limiting, made 4 to 5 SQL queries per visit (texts from `web_content`), on the game's connection. | Texts kept for 30 seconds (`cachedTexts`); the admin preview always reloads from the database. | `TestGameTextsCached` |
| S6 | low | `webpublic/webpublic.go`, `limiter.go` | A rejected request (429) rendered the whole error page; with the table full, each new address triggered a full sweep under the lock. | 429 page rendered once per language and served again; sweep at most once per second. | `TestRateLimit`, `TestRateLimitIPv6Prefix` |
| S7 | low | `webadmin/summon/transfer.go`, `pendingStore` | Pending gate imports had no bound: a manager could fill the server's memory with repeated uploads. | 8 pending imports per account, the oldest are dropped (like `overlayui/pending.go`). | `TestPendingStoreBounded` |
| S8 | low | `webadmin/summon/summon.go` | `POST /gates/import/apply` is an import, without sensitive mode (§ 3.4). | Route in sensitive mode. | module tests (fresh session) |
| S9 | low | `overlay/transfer.go` | The file name of a single-path export went as is into `Content-Disposition` (a `"` or a `;` from a file uploaded by hand). | `safeFileName`. | `TestSafeFileName` |
| S10 | low | `webadmin/gifts` | Sending a campaign to everyone and cancelling it did not require re-authentication. | See "Sensitive mode" below. | `TestCampaignSensitive` |

The tests pass after the fix. **Failure before the fix**: replayed on a copy of the earlier code (commit `eda31aa`, outside the repository) for S1, S2 (admin and public site), S3 (blocked address and anonymous rejections), S4, S7 and S10: eight tests, eight failures. S5, S6, S8 and S9 were not replayed: their tests cover functions that did not exist before.

### Dismissed or accepted

| Topic | Verdict |
|---|---|
| Deleting an overlay file that the server does not read (`overlay/validate.go`) | Intended: the allowlist bounds what the admin **writes**; deleting a file rejected at startup is the planned remedy, and its last version remains. |
| Expert editor (`POST /overlay/edit`) without re-authentication | Conforms to the letter of § 3.4 (only importing a batch and reverting to a version are sensitive); every write is versioned and reversible. |
| `X-Admin-Actor` of the token API in `actor_name` | Planned by § 3.11; `actor_kind=token` distinguishes these rows. |
| Render cache keys of `/units` (filters, page number) | Cache bounded to 512 entries, rate bounded by the bucket: a client can only make pages be recomputed. |
| Account lock kept up by an attacker (one attempt per quarter hour) | Fixed by review 127 (2-03): the lock now rejects only the addresses that failed on the account less than 15 minutes ago, and the sessions whose re-authentication failed. A two-factor code failure, however, closes the account for all addresses. The owner is therefore no longer kept out from another address. In return, the lock can be bypassed by changing address; brute force remains bounded by the increasing delay, the PBKDF2 queue, the password policy and two-factor authentication. |
| Rejections of a logged-in account (permission, CSRF) logged without bound | Kept: the actor is identified, and the design wants every rejection in the log. |
| HSTS of the public site on the same host as the in-game pages | Conforms to § 3.8; matters only if the site is on HTTPS and the game on HTTP under the same name. |

### Checked, nothing found

- **Permissions**: every route goes through `wrap`; the modules mount nothing outside `Mux`; no read page shows a digest, a token or a transfer code.
- **CSRF and origin**: origin check then session token on every unsafe method; `next` and `Referer` always brought back to a path of the site (`safeNext`).
- **Sessions**: new id at login, at re-authentication and at password change; `__Host-bfadmin` on HTTPS; 30 minutes of inactivity, 12 hours at most.
- **Uploads**: bounded bodies (`MaxBytesReader`), strict JSON, no archives; overlay paths cleaned (`CleanPath`) then passed to the allowlist.
- **SQL**: no query assembled from input; only constant column lists are concatenated.
- **Secrets**: masked in the audit (`Redact`), the Configuration page, a player's export; none in the logs.
- **Rendering**: every conversion to `template.HTML` starts from a constant or an escaped text; the restricted Markdown escapes everything; no data in a script or a style; the raw HTML of an announcement appears in the in-game page (CSP without scripts), the preview (`sandbox` frame, preview CSP) and the data: page of `NoticeInfo`, which has no CSP: the validation of `news/posts.json` therefore rejects scripts, `on…` attributes, `javascript:` addresses, elements that load or redirect, and "</style" in the stylesheet (batch 128, review 5-01; details in [news.md](news.md)). On the public site, the filter is stricter than the design: all tags are removed.
- **Public site and in-game pages**: only GET and HEAD are served (405 otherwise), no cookies, no database read for a player; absolute links taken from `BF_WEB_BASE_URL`, never from the `Host` header; animation composition bounded.
- **Token API**: constant-time comparison, disabled without a token, 64 KiB body, creates no admin account.

## Conformance to chapter 3

| Rule | Code | Test |
|---|---|---|
| 3.1 roles and permission matrix | `adminauth/roles.go`; `route.perm` in `webadmin/server.go` | `TestRoles`, `TestRolesAndAccounts` |
| 3.1 usernames, last owner | `adminauth/store.go`, `service.go` (`SetRole`, `SetDisabled`) | `TestLogins`, `TestLastOwnerProtected` |
| 3.2 initial account, forced change | `EnsureDefaultAdmin`; `wrap` | `TestDefaultAdmin`, `TestDefaultAdminPolicy`, `TestDefaultAdminForcedChange` |
| 3.2 emergency recovery | `EmergencyReset`, `cmd/bfserver/admin_reset.go` | `TestEmergencyReset`, `TestEmergencyResetClearsTOTP` |
| 3.3 hashing, derivation queue | `adminauth/password.go` | `TestKdfQueueBounded` |
| 3.3 policy, effects of the change | `CheckPassword`, `ChangePassword` | `TestPasswordPolicy`, `TestChangePassword` |
| 3.4 cookie, durations, renewed id | `webadmin/server.go`, `adminauth/service.go` | `TestLoginAndSession`, `TestInsecureHTTP`, `TestLoginWithStaleSession` |
| 3.4 kept form | `webadmin/kept_post.go` | `TestKept…` in `kept_post_test.go` |
| 3.4 sensitive mode | `route.sensitive`, `requireFresh`, `Mux.Reauth` | `TestSensitiveReauth`, `TestReauthenticate`, `TestCampaignSensitive` |
| 3.4 session management | `webadmin/sessions.go` | `TestRevokeSessions`, `TestSessionsPage`, `TestDisableClosesSessions` |
| 3.5 CSRF token, origin, POST only | `wrap` | `TestCSRFAndOrigin` |
| 3.5 single-use token | `overlayui/pending.go`, `summon/transfer.go`; gifts: state transitions in a transaction, not a token | tests of `overlayui`, `summon`, `admincore/campaigns_test.go` |
| 3.6 per address | `adminauth/limiter.go` | `TestIPRateLimit`, `TestIPRateLimitIPv6Prefix`, `TestLoginRateLimitHTTP` |
| 3.6 per account | `recordFailure`, `attempts` | `TestLockoutAndDelay`, `TestReauthRespectsLock` |
| 3.6 no oracle | `Login`, `dummyVerify` | `TestLockoutAndDelay`, `TestNoExistenceOracleByDelay` |
| 3.6 client address | `web.ClientAddr` | `TestClientAddr` |
| 3.7 log | `internal/audit` | `TestWriteListFilter`, `TestRedact`, `TestNoSecretsInLogs`, `TestAPIWritesAudited` |
| 3.8 headers | `web/headers.go` | `TestSecurityHeaders`, `TestRenderNoExternalResources` |
| 3.9 dashboard warnings | `webadmin/pages.go`, `cmd/bfserver/web.go` | `TestInsecureHTTP`, `TestPagesRender`, `TestDashboardTOTPWarning` |
| 3.10 only an admin creates an admin | `CreateAccount`, routes | `TestOnlyOwnerCreatesAccounts`, `TestDefaultAdmin` |
| 3.11 token API | `internal/admin` | `internal/admin/api_test.go`, `audit_test.go` |
| 3.12 read-only, texts, load | `webpublic`, `webgame`, `web/markdown.go` | `TestMarkdownXSS`, `TestRateLimit`, `TestGameTextsCached`, tests of `webpublic` and `webgame` |

**Deviations from the letter of the design**, all in the direction of safety:
- § 3.6: the increasing delay is counted in memory, per id entered, and no longer in the database (S4); a restart resets it. The lock stays in the database.
- § 3.9: the `BF_REQUIRE_SESSION_TOKEN=false` warning has no test of its own (it is set by `cmd/bfserver/web.go`).
- § 3.12: on the public site, the raw HTML of an announcement is not filtered by an allowlist but removed.

## Sensitive mode

The password re-entered less than 10 minutes ago (and the code, for an account with two-factor authentication). All the actions of § 3.4 are in it:

| Action | Route |
|---|---|
| admin accounts and roles | `/accounts/…` (writes) |
| deleting, exporting a player | `POST /players/{id}/delete`, `/export` |
| importing a batch, reverting to a version | `POST /import/{token}/apply`, `/overlay/versions/{id}/restore`, `/gates/import/apply` |
| restart | `POST /restart` |

Added to these: purging the log, closing a raid room, resetting a player's Frontier Gate, two-factor authentication (activation, codes, removal), and gifts:
- **cancelling** a campaign, always;
- **starting** (send, schedule, resume) a campaign that targets all players or filters. A campaign limited to named players starts without re-entry.

A form sent outside sensitive mode is redirected to `/reauth?next=…&posted=1&kept=ID`. Nothing is done, and the form is **kept** (`internal/webadmin/kept_post.go`): once the password is confirmed, `/reauth/resume?kept=ID` shows "Here is what you were about to do" with its values, and the operator sends it with one click or gives up. It is **never replayed by itself**.

Three handlers ask for it themselves (`Mux.Reauth`), because what they do reaches every player, or names them, and cannot be taken back: a notification sent to all registered players (`POST /notifications/send`), the publication of an announcement that carries a notification (`POST /news/announce/{id}/publish`), and the CSV export of the purchases (`GET /shop/purchases/export`, as the export of one player).

The check pages of a gift campaign and of an announcement send back a fingerprint of what they showed (`seen`). A start or a publication without it, or with another one, does nothing and is answered with the page read again (409).

What bounds a kept form:
- in memory only, never on disk, in the log or in the database; lost at a restart;
- 10 minutes, four per session (the oldest gives way), 32 in all, 256 KiB each, 2 MiB together, 2,000 fields;
- never a form with a file, nor one with a password, a code or a secret among its fields, nor the pages of passwords and of two-factor authentication, nor a request made by a script;
- tied to the session that sent it **and to its own request for the password**: its identifier (130 random bits) travels in the address and in the form of the password page, and the confirmation page shows and sends that form only. Two tabs that each keep a form get their own back, whatever the order; an identifier that is unknown, already used, expired or of another session sends nothing, and the page says so; sign-out forgets the forms of the session;
- used once: it leaves the memory when it is sent, before the request is carried out, so a double click or two tabs on the same confirmation send it once;
- its first sending passed the CSRF and origin checks; the click that sends it passes them again, with the token of the moment, and the request goes back through the whole chain (role, sensitive mode, validation, audit).

A form that is not kept gets the former page: nothing was done, send it again after the password. Tests: `kept_post_test.go` (`TestKeptPostTwoTabs` for the two tabs).

 Cancel goes back to the page the form came from (`next`, a path of the site), or to the home page when a sensitive page was only opened.

A module requests sensitive mode through `Mux.Sensitive` (route) or through `Mux.Reauth` (from the handler, when it depends on the data).

## Two-factor authentication (TOTP)

Optional per account. RFC 6238: HMAC-SHA-1, 30-second step, 6 digits, written in Go without dependencies (`internal/adminauth/totp.go`).

### Activation

**Two-factor authentication** page (shield, top right; `/two-factor`), in sensitive mode:
1. "Start activation" draws a 160-bit key, shown as a QR code, in Base32 (groups of four) and as an `otpauth://` address;
2. the holder scans the QR code with their app (Aegis, FreeOTP, Google Authenticator…), or enters the key by hand;
3. a code from the app confirms the key; it is stored in the database only at that point;
4. ten **recovery codes** are shown only once.

The QR code holds the `otpauth://` address printed under it (`internal/webadmin/totp_qr.go`):
- encoded on the server by `github.com/boombuler/barcode/qr` (v1.1.1, MIT, maintained, no dependency of its own), error correction level M, mask chosen by the standard's penalty rules, with a quiet zone of four modules: 57 modules a side for the `admin` login, 61 for a login of 32 characters (quiet zone included);
- drawn as inline SVG in the page: a white square and one path of the dark modules, `shape-rendering="crispEdges"`. No script, no `style` attribute, no image fetched: the admin's Content-Security-Policy is unchanged. Its size comes from the stylesheet (`.qr-code`, `admin.css`);
- text alternative: `role="img"` and a `<title>` ("QR code for your authenticator app. It holds the key written below."); the key stays written under it, with its "Copy" button, for whoever cannot scan;
- shown under the same conditions as the key: during the activation, in sensitive mode, never again once confirmed.

### Login

Password, then code:
- the correct password only grants a **ticket** (5 minutes, 5 attempts, in memory); no session exists before the code; a password changed or reset between the two steps cancels the ticket;
- the code is valid for its step, the one before and the one after; **it is accepted only once** (`totp_last_step` keeps the last accepted step);
- a recovery code (16 characters) replaces the code, only once;
- a failure counts toward the account lock, the increasing delay and per-address limiting, like a wrong password; neither the account's failures nor the address's are reset before the code;
- a single message for any code rejection: "Incorrect or already used code." A wrong password gets the usual message, whether or not the account has two-factor authentication.

Re-authentication and password change also require the code; the rejection says "Incorrect password or code." in both cases.

### Recovery codes, removal

- **Recovery codes**: ten 80-bit codes; only their SHA-256 digest (bound to the account) is in the database (`admin_totp_recovery`). "New recovery codes" replaces them all.
- **Removal**: by the holder (sensitive mode), or by an owner on another account's page (`POST /accounts/{id}/two-factor/deactivate`).
- **Emergency recovery**: `bfserver admin-reset-password <username>` also removes two-factor authentication (lost device, no recovery code left, no other owner).

### `BF_WEB_ADMIN_REQUIRE_TOTP`

`true`: an account without two-factor authentication is sent to `/two-factor` before any other page, after the forced password change. To set for an admin exposed on the Internet.

"To do" on the home page warns an owner when the admin is exposed (`BF_WEB_ADMIN_ORIGIN`, `BF_WEB_ADMIN_ALLOW_HTTP`, or a request coming from somewhere other than the loopback) and an active owner has no two-factor authentication.

### The secret at rest

**In plain text** in `admin_accounts.totp_secret`, as the design plans. Reasons:
- the server has no master secret, and its configuration goes only through environment variables: an encryption key would live in the same compose file as the database access, for a small gain;
- a lost key would remove two-factor authentication from every account at once;
- a database leak does not make an account weaker than without two-factor authentication: the PBKDF2 digest of the password still has to be cracked;
- whoever reads this database already reads all the player accounts; whoever writes it can create a session.

In return, the secret never leaves: a private field of the package (out of reach of the templates, the JSON and the audit), absent from the logs and the exports, shown only once, at activation. A database backup contains it: protect it like the database ([../operations.md](../operations.md)).

### Audit

`auth.two_factor.setup`, `.enable` (successful, or rejected for a wrong code), `.recovery_code.use` (with the number remaining), `.recovery_codes.regenerate`, `.disable`; a code rejected at login is a rejected `auth.login` line; the recovery records it in `accounts.password.recover`.

### Schema

Migration `11112026_AdminTotp`: `admin_accounts.totp_last_step`, table `admin_totp_recovery` (account, digest, creation, use). `totp_secret` has existed since `09112026_AdminWeb`.

### Limits

- Login tickets and the key being activated are in memory: a restart between the two steps asks for the password again; with several instances, the two steps must reach the same one.
- The server clock must be accurate to within 30 seconds.

## What remains open

- **Native TLS** for the admin (`BF_WEB_ADMIN_TLS_CERT`, `BF_WEB_ADMIN_TLS_KEY`): not done.
- `code-review` findings on extension X7 (outside security): reported separately, not fixed.

## Tests

- `internal/adminauth`: `totp_test.go` (RFC 6238 vectors, tolerance, replay, two-step login, lock by wrong codes, re-authentication, recovery codes, removals, recovery, findings S1 to S4).
- `internal/webadmin`: `twofactor_test.go` (activation, two-step login, replay, recovery code, sensitive mode, removal, `BF_WEB_ADMIN_REQUIRE_TOTP`, removal by an owner, anonymous rejections, dashboard warning); `totp_qr_test.go` (QR code: the drawn modules are those of the encoder for the address printed on the page, finder and timing patterns in place, well-formed SVG with its text alternative, hidden outside the sensitive mode). On 2026-12-12 an independent decoder (ZXing's Go port, outside the repository) read the drawn codes back to the exact address.
- `internal/webadmin/gifts` (`TestCampaignSensitive`), `internal/webadmin/summon` (`TestPendingStoreBounded`), `internal/webpublic` (`TestRateLimitIPv6Prefix`), `internal/web` (`TestRateKey`), `internal/overlay` (`TestSafeFileName`), `cmd/bfserver` (`TestGameTextsCached`).
- PostgreSQL: `TestPostgresMigrate`, `TestPostgresSchemaMatchesSQLite`, `TestPostgresInventory` (1,263 queries); `-tags bfpgtest` on `internal/adminauth`, `internal/audit`, `internal/webadmin`, `internal/webadmin/gifts`, `internal/webadmin/summon`.
- Browser: `BF_E2E_SCRIPT=docker/e2e/w14_security.py scripts/web-e2e.sh <network>` on a fresh stack; `BF_E2E_SENSITIVE_WAIT=610` waits for the sensitive mode to end before the send to everyone. Screenshots `data/web/screens/w14-*`, axe-core with no violations.
