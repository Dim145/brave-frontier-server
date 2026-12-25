# Player accounts: username and password (Go extension)

A player picks a **username** and a **password** to get their account back on another phone. It is an extension of the Go server: the C++ server (the oracle) does not have it. It is listed as X1 in [intended-deviations.md](intended-deviations.md#extensions).

- **Step 1, done**: the server (this document).
- **Step 2, done**: the patched client (option `--accounts` of `scripts/patch-apk.sh`), which opens the page from the menu ("Account") and accepts a username on the transfer input screen, opened by the support button of the title screen. Tested on the emulator on 2026-11-08: [accounts-client.md](accounts-client.md). The original client cannot use the extension.
- **Step 3, done**: on the home screen of the patched client, a "Secure your account?" Yes/No window for a player who does not have a username yet. The server announces it in the login block (§ 2.5); the client opens it once per session ([accounts-client.md](accounts-client.md#35-the-home-screen-window-step-3)). Tested on the emulator on 2026-11-08.


## 1. Principle

Transfer codes already exist: 10 digits and a password, valid 30 days, consumed by the first transfer. The username account, on the other hand, is permanent and is reused at each change of phone.

1. **Open the page.** The "Account" button of the patched client sends a `TransferCodeIssue` with an **empty password**. The original screen requires 4 to 12 characters: it never sends an empty password. The server does not issue a code. It creates a **page token** bound to the session's player and responds like a successful issue, with the page address in the code's expiration date field.
2. **The "Account" page.** The client opens this address in its WebView. The token proves the player, which the WebView does not transmit (study, Q3). The player creates their username and password there, and can then change them.
3. **Another phone.** On the transfer input screen, the player enters their username in place of the Transfer ID, with their password. `TransferCodeCheck` then `Transfer` move the device to their account, by the same mechanism as a transfer code. The device's next guest login gives the account.

Code:

| Where | What |
|---|---|
| `internal/playeraccount` | rules, hashing, storage, tokens and page address |
| `internal/gme/handlers/boot/transfer.go` | `issueAccountPage`, `verifyAccount`, `commitTransfer` |
| `internal/gme/handlers/boot/account_reminder.go`, `internal/playeraccount/reminder.go` | the signal for the home screen window (step 3, § 2.5) |
| `internal/server/account_page.go` | the `/bf/web/account` page |
| `internal/server/shop_page.go` | the shop `/bf/web/shop`, opened by the page's "Shop" button, with its token (batch B3, [web/shop.md](web/shop.md#6-the-player-page)) |
| `internal/admin/accounts.go` | the admin of accounts |
| `internal/db/migration_extensions.go` | the tables, as an extension migration |
| `internal/packets/net_transfer_account.go` | the response that carries the page address |

## 2. Contract with the patched client (steps 2 and 3)

### 2.1 Opening the page: `TransferCodeIssue` with an empty password

`TransferCodeIssue` request (`LK9e0WyX`, key `B6siV3AT`) as the client already sends it, with `4WSu1irc` empty:

```json
{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}],
 "IKqx1Cn9":[{"h7eY3sAK":"<user_id>","4WSu1irc":"","nrg19RGe":"0","iN7buP0j":"<model>","DFY3k6qp":"2",
              "iN7buP2h":"<gumi_user_id>","iN7buP1i":"<session token>"}]}
```

The principle: clear the password and the expiration date of `UserInfo` (`setPassword("")`, `setCodeExpireDate("")`), then send the native `TransferCodeIssueRequest`.

Response on success, in the form of a successful issue:

```json
{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}],
 "IKqx1Cn9":[{"LZ2PfNm4":"","4WSu1irc":"","iyJH5k6p":"http://10.0.2.2:9960/bf/web/account?t=<64 hexadecimal characters>"}]}
```

- The `IKqx1Cn9` node has only the three keys that `UserInfoResponse::readParam` reads: `LZ2PfNm4` (`setAccountID`), `4WSu1irc` (`setPassword`) and `iyJH5k6p` (`setCodeExpireDate`). Any other key would overwrite the client's state.
- Transfer ID and password are **empty**: no code is issued.
- **`iyJH5k6p` carries the absolute URL of the page**: `<base>/bf/web/account?t=<token>`.
- The client reads `UserInfo::getCodeExpireDate` (`UserInfo+0x138`). If the string starts with `http://` or `https://`, it opens it in the WebView (`pushWebViewScene`, 320 × 464), then clears the expiration date.
  - Our patched client accepts `https://` and also `http://`, which the server gives by default on a local network, and adds no parameter to the address ([accounts-client.md](accounts-client.md#33-the-added-code)).

The base of the address:
1. `BF_WEB_BASE_URL` if it is given (`https://bf.example.com`, or with a path: `https://bf.example.com/jeu`);
2. otherwise `http://` and the host that `/dls` announces to the client: `BF_PUBLIC_HOST`;
3. otherwise `http://` and the `Host` header of the game request (for example `10.0.2.2:9960` for the emulator).

Rejections, like the other transfer rejections (`GmeErrorCommand` Retry, message displayed, the screen stays):
- without a valid session or without a player: "Please restart the game, tap the title screen once, then try again.";
- no usable base (no `BF_WEB_BASE_URL`, no `BF_PUBLIC_HOST`, invalid `Host`): "Server error, please try again.".

A `TransferCodeIssue` with a non-empty password keeps exactly the C++ behaviour: 10-digit code, password of 4 to 12 letters or digits, five issues per hour. Opening the page does not count toward these five issues.

### 2.2 The page token
- 32 random bytes from the system, written as 64 lowercase hexadecimal characters; only its SHA-256 digest is in the database.
- Bound to the `user_id` of the session's player, valid for **15 minutes**.
- It serves for several changes in the same page until it expires.
- A player keeps their 5 most recent tokens; the expired tokens of all players are deleted at each new token.
- Any transfer of the account to another device (username or code) revokes its tokens: the old device no longer manages the account.
- So do the admin's end of session, password reset and deletion of the username account (review ACC-2).

### 2.3 The `/bf/web/account` page

| Request | Effect |
|---|---|
| `GET <base>/bf/web/account?t=<token>` | the page of the token's player |
| `POST <base>/bf/web/account` (`application/x-www-form-urlencoded`) | a form of the page; the token travels in the hidden field `t` |

Form fields (the client has nothing to build, the page carries them):

| `action` | Fields | Condition |
|---|---|---|
| `create` | `username`, `password`, `confirm` | no account yet |
| `password` | `old_password`, `password`, `confirm` | an account |
| `rename` | `username`, `old_password` | an account |

- Responses: 200 (page, with the success or error message); 403 (unknown, expired or revoked token: "This page has expired. Close it and open Account again from the menu."); 400 (body that is not a form).
- **Close** button: a link to `bfcall://closewebview`, the only command the client recognizes (study, Q4).
- **Shop** button ("Boutique" in French, batch B3, 2026-11-14): a link to the shop, `shop?t=<token>`, relative like the forms, **with the same token**, above Close. It appears only if `BF_SHOP` is enabled (§ 7) and the page has not expired. The shop proves the player by this token, like the Account page: [web/shop.md](web/shop.md#6-the-player-page) § 6.
- The forms target `account`, relative to the page address: a path prefix in `BF_WEB_BASE_URL` works too.
- The page is in English like the game, in the game's style (night background, gold frame and titles), readable at 320 × 464; the two forms of an existing account are collapsed (`<details>`).

### 2.4 Logging in on another phone: `TransferCodeCheck` and `Transfer`

The client's requests, as it sends them for a code, with the **username** in the Transfer ID field:

| Field | Content |
|---|---|
| `LZ2PfNm4` (`getAccountID`) | the username, case-insensitive; surrounding ASCII whitespace is removed |
| `4WSu1irc` (`getPassword`) | the password, as is |

Routing: an `LZ2PfNm4` that has only digits (surrounding whitespace removed), or nothing, follows the original code path, unchanged. Everything else is a username.

Responses: those of a code.
- Successful `TransferCodeCheck`: the target in `u3JU7LzQ` (`h7eY3sAK` the id, `B5JQyV8j` the name, `D9wXQI2V` the level…). On Confirm OK, the client puts this id in `h7eY3sAK` before `Transfer`, as for a code.
- Successful `Transfer`: `{"6FrKacq7":[{"Kn51uR4Y":"5EdKHavF"}]}`. With a session bound to the device, its key moves to the account (path A). Without a session (fresh install), the device is claimed (path B) by the advertising id and by altvid (by the usable one when only one is), and the next login honours it: a Facebook login, in fact, on a fresh install (§ 2.6).
- Rejections (Retry), existing messages:
  - "The Transfer ID or password is incorrect.": unknown username, wrong password or malformed username. The same response in all three cases: **no existence oracle**, and an unknown username costs a dummy derivation;
  - "Too many attempts. Please wait 15 minutes and try again.": the requester's budget exhausted, or derivation queue full;
  - "This Transfer ID belongs to the account you are already using.": their own account;
  - "Please restart the game, tap the title screen once, then try again.": `Transfer` without a session and without a usable device id (a client older than the altvid patch, on a phone with its advertising id deleted: § 2.6). The advice can now be followed: tapping the title screen logs the device in (§ 2.6);
  - a single new message: "This account is locked for 24 hours after too many failed attempts." (§ 3).

The username is not consumed: it is reused for the next phone. The most recent transfer wins: the previous device gets a new account at its next guest login, as after a code.

Input fields of the patched client: Transfer ID up to 16 characters, text keyboard; password up to 32 characters, masked. The game's filter rejects `" # ' * , < > \`: a password that contains one cannot be typed ([accounts-client.md](accounts-client.md#5-what-the-fields-let-through)).

### 2.5 Reminder on the home screen (step 3): `iyJH5k6p` is "1"

The signal: the `iyJH5k6p` field (`code_expire_date`) of the login block `IKqx1Cn9` (`LoginInfoResp`) is **"1"** instead of the C++ server's "0", in the responses:
- `Initialize`, when the device already has a player;
- `UserInfo` (`GetUserInfoRequest`).

It is "1" only if the player **has no username** (no row in `player_accounts`) and the reminder is enabled (`BF_ACCOUNT_REMINDER`, § 7). Otherwise the block stays the C++ one.

- **Who reads this field in the client**: `UserInfoResponse::readParam` (`0x13ff4b0`) stores it through `UserInfo::setCodeExpireDate` in `UserInfo+0x138`. In the original client, **nothing reads it**:
  - `UserInfo::getCodeExpireDate` (`0x1295db8`) has no caller;
  - no inline access to `+0x138` after `UserInfo::shared()`, outside the constructor and destructor;
  - the code issue screen (`OptionTransferCodeIssueRequestScene`) only displays the Transfer ID and the password.
  
  The patched client reads it in two places: the response of the Account page (step 2, an `http(s)://` address) and the home screen (step 3, "1"). The response of a `TransferCodeIssue` writes its expiration there (Unix seconds) or the page address: never "1".
- **Why `Initialize` and `UserInfo`**: they are the login responses. The client sends `UserInfo` at startup, then at a few other times (after an account creation, a gem purchase…). `MissionEnd`, which also carries this block, keeps the C++ server's "0": the window depends only on the first arrival on the home screen, and the client counts its sessions itself.
- **Cost**: one read of `player_accounts` (`playeraccount.Get`, existing query) per `Initialize` or `UserInfo` response.

Code: `internal/playeraccount/reminder.go` (`SetReminder`, `NeedsReminder`), `internal/gme/handlers/boot/account_reminder.go` (`applyAccountReminder`), called by `Initialize` and `UserInfo`.

**ISO**: it is the only field that changes, and only for a player without a username. With `BF_ACCOUNT_REMINDER=false`, the responses are the C++ server's: it is the setting of the bfdiff regressions against the oracle (§ 8). The choice of a variable rather than a bfdiff rule:
- the comparisons stay exact: no field is masked;
- the operator can disable the reminder, for example if they do not distribute the patched client.

### 2.6 Fresh install: the login that follows "Confirm OK" (fix of 2026-11-09)

**The bug** (Fold 5, bf-dev stack, 2026-11-09): app data cleared, then support, username and password, Begin.
- `TransferCodeCheck` finds the account. `Transfer` is rejected: "Please restart the game, tap the title screen once, then try again.". No login has happened yet (no session), and the phone sends `Ma5GnU0H` and `6K7LToCD` as zero: its advertising id is deleted (ad personalisation refused). Path B has nothing to claim the device with.
- On the next tap of the title screen, the client does not call `/accounts/guest/login/` but `GET /accounts/facebook/login/?…&facebook_access_info=%7C` (the rest of the parameters as in the guest login). The C++ and Go servers answered 404 (drogon page): "Server Error, Internal server error. 0(404)0", at each attempt. Only clearing the data unblocked the game.

**Why Facebook** (`libgame.so`):
- Confirm OK stores the target's id in the keychain (`auth.xml`, key `name`) before `Transfer`, successful or not;
- `TitleScene::touchBegan` (`0x1b884a0`): with a player id, it opens `GumiLiveScene` in state 5;
- `GumiLiveScene::onSceneVisible` (`0xf6f428`): if the last login type (`GumiLiveManager::getLastLoginTypeFromUserDefault`, `0xf66ca8`, read from `SaveData`) is not "guest" (6), it goes to Facebook (`PWFacebook::login`, then `networkRequestFacebookGumiLiveLogin`). On a fresh install, this type is empty, hence invalid (7);
- **a successful path B leads to the same place**. Test on the emulator before the fix: `Transfer: user u5Tq8Lm2 moved to a device claim (username)`, "Transfer complete", restart, tap of the title screen, then `/accounts/facebook/login/` 404. Path B had therefore never succeeded with the real client. Earlier tests only had path A (device already logged in).

**The fix**:
- **Server, `/accounts/facebook/login/`** (`handleFacebookLogin`, extension X5 of [intended-deviations.md](intended-deviations.md)): the guest login, same parameters and same response. `facebook_access_info` is ignored and masked in the dump. The client reads the response like the guest one: `onGumiLiveTokenRequestFacebookUserJsonObtained` (`0xf6a348`) makes the same checks as `…GuestUserJsonObtained` (`0xf6a218`), then `onLoginToGumiLiveSuccessful`. The client then keeps the Facebook type, and each startup goes through this route again, served the same way.
- **Server, claim by altvid**: `applyTransferClaim` looks up the claim by `vid`, then by `altvid` (same digest `vid:<id>`, same rules: a device that plays another account does not take it). Completed on 2026-12-25, see below.
- **Client, patch 34** (`scripts/accounts/accounts.s`, `0x13adca0`): `TransferRequest::createBody` puts `Utils::getDeviceAltVid()` in `Ma5GnU0H` instead of `CommonUtils::getDeviceID()`. The original put the advertising id there, already in `6K7LToCD`. altvid is the installation id (`DEVUUID.xml`), which the next login also sends (`altvid`).
- **Server, `claimIDOf`**: `6K7LToCD` if it is usable (like the C++ server), otherwise `Ma5GnU0H`. An unpatched client sends the same id twice: nothing changes for it. Since 2026-12-25 this id is only the first of the two the device is claimed by.

**After the fix**:
- **the same flow succeeds** with the regenerated APK: claim by altvid, "Transfer complete", restart, Facebook login served, account recovered;
- **a rejection no longer blocks**: tapping the title screen logs the device in, whether the APK is the old or the new one. `Initialize` responds with the device's account, even if the keychain keeps the target (`ignoreClientUserID`: "User ID mismatch … answering with the database user"). On the phone of the report, the device was already playing the target: it gets its account back. The transfer can then be redone, with a session this time (path A).

**When the advertising id changes between the two starts** (fix of 2026-12-25). The transfer said "Transfer complete", then the game started the new-player tutorial on a new account.
- **The cause**: the client reads its advertising id once per start, from Google Play services (`BraveFrontier$1.run`). When they do not answer, it takes `android_id` instead, and sends it in `6K7LToCD` and in `vid`. If the first start of a fresh install falls into that case and the next one does not, `Transfer` claimed the device by `android_id` and the login brought the real advertising id: no match, although both requests carried the same altvid. `claimIDOf` only kept one id, the first usable one.
- **`Transfer`** (`claimKeyOf`, `leaveDeviceClaim`) now claims the device by both ids of the request, when they are usable and different: two rows of `transfer_device_claims` with the same target and the same date. The audit row (`account_transfers.claim_vid_hash`) and the rate limits keep the first one.
- **The login** (`claimHashes`, `applyTransferClaim`) looks up `vid`, `altvid`, then the `android_id` of `identifiers`: the last one also covers the original client, which sends the same id in both fields. The latest transfer wins. The rows of a transfer are deleted together, whether the claim is honoured or refused: it still serves once.
- **Who meets it**: a phone whose Google Play services fail to answer at one of the two starts only (first start after a boot, services being updated, very slow device). A phone where they always answer, one without them (`android_id` both times) and one whose advertising id is deleted (altvid) were already served.
- **Seen on the emulator** (`google_apis` image, accounts client, fresh install, the service that gives the advertising id disabled for the first start, enabled again before the second). Before: claimed by `android_id`, then `new gumi user`. After: claimed by `android_id` and altvid, then `transfer claim bound this device`, `UserInfo` of the transferred account, no row left. With the service answering at both starts, the server before the fix already bound the account.

**Security**: altvid is drawn at random at install and is never displayed. A claim lasts 24 h (`transfer_claim_ttl_seconds`), serves once, and does not take a device that plays another account. The Facebook login opens nothing more than the guest login: same device ids, no Facebook token read.

## 3. Rules
- **Username**: 3 to 16 characters `[A-Za-z0-9_-]`, with at least one letter, so that it is never mistaken for a numeric Transfer ID.
  - Unique regardless of case: the key `username_key` is lowercase, the display stays as typed.
  - "Alice" can become "ALICE"; "alice" is taken as soon as "Alice" exists.
- **Password**: 8 to 32 printable ASCII characters, without spaces (0x21 to 0x7E) and without any of the characters the game's field rejects: `" # ' * , < > \`. Otherwise, the player could not type it again on the game's login screen. A password drawn by the admin has only letters and digits.
  - A **new** password (creation, change in the page, password set by the admin) must not appear in the admin's lists of common passwords (`adminauth.IsCommonPassword`, regardless of case): message "This password is too common. Please choose another one." in the page (`account.msg.common_password`), code `common_password` in the API. The response to the client keeps its shape: the page shows the message like the other password errors.
  - The lists (`internal/adminauth`, sources and licence in `common-passwords.NOTICE`, MIT): 10,000 passwords of 12 characters or more (SecLists `Pwdb_top-1000000.txt`), a few obvious words (`bravefrontier`…), and, since 2026-12-12, SecLists `Passwords/Common-Credentials/10k-most-common.txt` cut to this rule: its 2,087 entries of 8 to 32 characters, lowercased (`common-passwords-10k.txt`). "password", "iloveyou" or "12345678" no longer pass, nor "PassWord".
  - It never judges the current password: a player whose password is on it logs in and changes it as before.
- **Hashing**: same as the transfer codes.
  - PBKDF2-HMAC-SHA256, random 16-byte salt, `BF_TRANSFER_PBKDF2_ITERATIONS` iterations (600,000 by default);
  - constant-time comparison;
  - same derivation queue: a single computation at a time, at most 8 queued, beyond that "Too many attempts" or "The server is busy".
- **One account per player.** Creating it only requires the token. Changing the password or the username requires the current password.
- **Limited attempts**:
  - per requester, like the codes: 5 failures of `TransferCodeCheck` or `Transfer` per 15 minutes for a session or a device, 30 for anonymous requests;
  - per client address (Go extension, review 127), for codes as for usernames, session or not: a single `TransferCodeCheck` or `Transfer` validated at a time, and 30 failures per 15 minutes, "queue full" rejections included. Beyond that, "Too many attempts" with no database query and no derivation. A client that changes its device id, or opens a fresh guest session, on every attempt no longer gets around the limit, and no longer keeps the derivation queue full. The address is the peer's, or `X-Forwarded-For` behind `BF_WEB_TRUSTED_PROXIES` (`web.ClientAddr`, for IPv6 its /64 network); in-memory table of 4,096 addresses;
  - per account: at the 10th wrong password, the account locks for 24 hours. Failures count wherever they come from: login on another phone, or old password in the page;
  - during the lock, even the right password is rejected. A `Transfer` within 15 minutes of a successful `TransferCodeCheck` forgives the lock (the codes' tolerance), but not one from 10 failures counted since that Check (review 127: a username is not a secret, and the tolerance applied to any requester);
  - a right password (`TransferCodeCheck` or page) resets the counter to zero. After the lock expires, the counter is not reset: a new failure locks again (same rule as the codes). A reset by the admin lifts the lock.

## 4. Storage

Extension migration `08112026_PlayerAccounts`, tracked in `go_migration_status`, separate from the 124 migrations of the C++ server (mechanism: [internal/db/README.md](../internal/db/README.md#extension-migrations)):

| Table | Columns | Indexes |
|---|---|---|
| `player_accounts` | `user_id` (key), `username`, `username_key`, `password_hash`, `created_at`, `updated_at`, `failed_attempts`, `locked_until`, `last_check_ok_at` | unique on `username_key` |
| `account_page_tokens` | `id` (integer key), `token_hash`, `user_id`, `created_at`, `expires_at` | unique on `token_hash`; `(user_id, id)`; `expires_at` |

- SQL in SQLite dialect only, translated for PostgreSQL: SQL inventory and `-tags bfpgtest` tests green.
- `bfserver import-sqlite` accepts a database without these tables (the oracle's database, older Go server): they stay empty.
- Deleting an account does not touch the player's game.

## 5. Security and limits
- **In clear text on the network over HTTP**: the token and the page's passwords, and the game requests. Their AES encryption has a public key, in the APK. On a local network, this is the compromise of the whole server. **Outside a local network, HTTPS**:
  - `BF_WEB_BASE_URL=https://…` behind a TLS proxy that relays `/bf/web/account`;
  - for the game traffic, see [tls.md](tls.md).
- **WebView and HTTP**: Android rejects clear text in the WebView without `usesCleartextTraffic` (targetSdk 30 of the development APK, study § limits). The patched client (`--accounts`) allows it; without it, the page must be over HTTPS with a certificate the system accepts.
- **Token in the URL**: 15 minutes, 5 live tokens, revoked on transfer. It leaves no trace:
  - the HTTP log only writes the path;
  - the dumps (`BF_EXTRA_LOG_DIR`) mask it (`util.RedactAccountPageTokens`), in the page's address as in the shop's (`/bf/web/shop?t=`, password `#shop`, or `#boutique` from a client built before 2026-12-06);
  - the page is never dumped;
  - `Referrer-Policy: no-referrer`, and the page loads nothing external.
  - The access log of a proxy (nginx, Caddy), in the default format, keeps the whole request, token included: set a format without the parameters (`$uri` instead of `$request`).
  
  A POST replaces the URL with `/bf/web/account`, without a token. The "Shop" link (§ 2.3) puts the token back in the shop's URL, under the same rules: HTTP log without the query, pages never dumped, no external resource (the thumbnails come from the server itself).
- **Page**:
  - all text is escaped (`html/template`), and the page has no script;
  - the inline stylesheet is allowed by its digest: `Content-Security-Policy: default-src 'none'; style-src 'sha256-…'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'`;
  - headers `Cache-Control: no-store`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`;
  - the form's token also protects against cross-site request forgery (CSRF).
- **Existence of a username**:
  - login does not reveal it: same rejection for an unknown username, and a dummy derivation equalises the time;
  - the page, however, says a username is taken: a player can test usernames. This is unavoidable with unique usernames;
  - the lock reveals an existing username after 10 failures.
- **Denial of service**: whoever knows a username can lock it for 24 hours with 10 wrong passwords (from at least two requesters). The player keeps their game on their phone; only login elsewhere is blocked. The admin lifts the lock by resetting the password. The counter is reset only by a right password: after the lock, a single failure locks again, and the Account page is rejected during that time.
- **Dumps** (`BF_EXTRA_LOG_DIR`): device ids (`identifiers`, `device_id`, `vid`, `altvid`) and the session token (`token`) are masked in those of the guest login, of `/accounts/game_user/update/` and of `/accounts/guest/get/`; the value of cookies and of `Authorization` headers is written in no dump.
- **Reusable username**: a stolen password takes over the account as many times as wanted, with no expiry. Changing the password in the page cuts off access, without touching devices already transferred.
- **Game session**: the page token only proves the player if the session proves it. With `BF_REQUIRE_SESSION_TOKEN=false` (default: `true`), a `TransferCodeIssue` only requires the player's GumiLive id, like any game request, and anyone can then open another player's page.

## 6. Admin

On the operations listener (`BF_ADMIN_LISTEN`, token `BF_ADMIN_TOKEN`), see [operations.md](operations.md#player-accounts):

| Route | Effect |
|---|---|
| `GET /admin/players/{id}/account` | username, dates, failures, lock (never the digest) |
| `GET /admin/accounts/{pseudo}` | the player of a username, regardless of case |
| `POST /admin/players/{id}/account/password` | `{"password":"…"}` or `{"generate":true}` (drawn, returned only once); lifts the lock |
| `POST /admin/players/{id}/account/username` | `{"username":"…"}` |
| `DELETE /admin/players/{id}/account` | deletes the account; the player keeps their game and can create a new one |

Each action leaves a line "`admin: write`" (or "`admin: write rejected`"): `players.account.password.reset`, `players.account.rename`, `players.account.delete`. The password is never logged.

## 7. Configuration

| Variable | Role | Default |
|---|---|---|
| `BF_WEB_BASE_URL` | public base of the web pages, `http(s)://hôte[:port][/chemin]` (no credentials, no `?`, no `#`); the page is `<base>/bf/web/account`. HTTPS recommended outside a local network | empty: `http://` and `BF_PUBLIC_HOST`, otherwise the host requested by each client |
| `BF_TRANSFER_PBKDF2_ITERATIONS` | PBKDF2 iterations, shared with the transfer codes | `600000` |
| `BF_ACCOUNT_REMINDER` | "Secure your account?" reminder (§ 2.5): `iyJH5k6p` is "1" in `Initialize` and `UserInfo` for a player without a username. `false` (or `0`): the C++ server's responses, for bfdiff | `true` |
| `BF_SHOP` | the player's shop (`/bf/web/shop`, batch B3) and the "Shop" button of the Account page (§ 2.3). `false`: neither page (the C++ server's 404) nor button. No response compared by bfdiff changes | `true` |

An invalid value of `BF_WEB_BASE_URL` or of `BF_ACCOUNT_REMINDER` (a boolean: `true`, `false`, `1`, `0`…) prevents startup. The startup log shows `account_reminder=true` or `false`.

## 8. Tests
- Unit tests, on SQLite and on PostgreSQL (`-tags bfpgtest`):
  - `internal/playeraccount`: rules, hashing, tokens (creation, expiry, binding to the player, five live, revocation), storage, lock, page address;
  - `internal/gme/handlers/boot` (`transfer_account_test.go`): page through `TransferCodeIssue`, `TransferCodeCheck` and `Transfer` by username (success, wrong password, unknown, case, lock, tolerance, reservation without session, account changed in the meantime), numeric path unchanged;
  - `internal/gme/handlers/boot` (`transfer_limits_test.go`, review 127): limits per address (budget, one validation in flight, bounded table, context without address unchanged, PBKDF2 queue under burst), bounded tolerance after a Check (username and code), current common password accepted;
  - `internal/server` (`account_page_test.go`): rendering, escaping, headers and CSP, creations and changes, errors, expired token, rate limiting;
  - `internal/admin` (`accounts_test.go`);
  - common passwords (§ 3): `TestCommonPasswords10k` (`internal/adminauth`: shape of the list, any case, shared with the admin rule), `TestCheckNewPasswordCommon` (`internal/playeraccount`), `TestAccountPageCurrentPassword` (`internal/server`), `TestSetAccountPasswordCurrent` (`internal/admincore`);
  - `internal/db`: extension migration on a fresh database and on an existing database (Go from before the extension, oracle); C++ schema unchanged; PostgreSQL import of the oracle's database.
  - fix of 2026-11-09 (§ 2.6): `TestFacebookLogin` (`internal/server`: same account and fresh token through the Facebook route, same error without an id, reservation honoured by `altvid`, device already playing the target) and `TestTransferByUsernameClaimAltvid` (`internal/gme/handlers/boot`: rejection without a usable id, reservation through `Ma5GnU0H`, replay, priority of `6K7LToCD`);
  - fix of 2026-12-25 (§ 2.6): `TestTransferClaimsBothIDs` (`internal/gme/handlers/boot`: two reservations, one with the original client, replay), `TestTransferClaimAfterAdvertisingIDChange` (`internal/server`: advertising id different, missing or deleted at the login; the whole reservation served once, or dropped on a device that plays another account; another phone's one untouched) and `TestTransferClaimLatestWins`;
  - step 3: `TestNeedsReminder` (`internal/playeraccount`), `TestAccountReminder` (`internal/gme/handlers/boot`: "1" without username in `Initialize` and `UserInfo`, "0" reminder disabled, "0" with username, "1" after the username is deleted), `TestSettingsAccountReminder` (`cmd/bfserver`). No new SQL query: the reminder reuses `playeraccount.Get`.
- bfdiff against the oracle (SQLite, 2026-11-08): 999/999 steps identical, with no new rule; `l1-transfer` unchanged (31/31).
- Step 3, the same regression with `BF_ACCOUNT_REMINDER=false` (`data/diff/comptes3/regression.sh`, image `bfserver:comptes3`, outputs in `data/diff/comptes3/passe-225216`): **999/999**, with no new rule.
  - Check, reminder enabled, scenario `new-account`: 10/12. The two `GetUserInfo` steps differ, on the single field `IKqx1Cn9[0].iyJH5k6p` (oracle "0", Go "1").
- Fix of 2026-11-09 (§ 2.6), the same regression with `BF_ACCOUNT_REMINDER=false BF_WEB_PUBLIC=false BF_WEB_GAME_PAGES=false` (`data/diff/fb/regression.sh`, image `bfserver:fb`, outputs in `data/diff/fb/passe-202621`): **999/999**, with no new rule; `l1-transfer` 31/31. Emulator: [accounts-client.md](accounts-client.md#fix-of-2026-11-09-fresh-install-the-reported-phone).
- End to end on a test stack (outside git): `data/diff/comptes/e2e/run.sh`.
  - Device 1: new account, then `TransferCodeIssue` with an empty password.
  - The page with curl: creation of the username, then change of the password.
  - Device 2: `TransferCodeCheck` (the old password and an unknown username get the same rejection; the username in capitals gives the target), then `Transfer`.
  - Its next guest login gives the player of device 1.
