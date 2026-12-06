# Player accounts: the patched client (steps 2 and 3)

Step 1 ([accounts.md](accounts.md)) set up, on the server side, the "username + password" accounts and the "Account" page. This document describes the patch of the Global 2.19.6.0 client that makes them usable, enabled by the `--accounts` option of `scripts/patch-apk.sh`:
- step 2: the page from the menu, and login by username on the title screen;
- step 3: the "Secure your account?" window on the home screen, for a player without a username (§ 3.5).

§ 8 describes another option, independent and combinable: `--language`, the language choice (batch B1 of the multilingual work). § 9 describes `--shop` (batch B5 of the shop): the Gems button of the Shop menu opens the shop page; it requires `--accounts`.

- The ARM64 code of the patch is written and assembled here (§ 3), and our textures are drawn here (§ 4.2).
- Tested on 2026-11-08 on the emulator, steps 2 and 3 (§ 6). First test on a real phone (Fold 5) on 2026-11-09: it revealed the fresh-install bug, fixed the same day (patch 34, § 3.1; server: [accounts.md](accounts.md#26-fresh-install-the-login-that-follows-confirm-ok-fix-of-2026-11-09); tests: § 6).

## 1. What the player sees

- **Menu → Account**, the former Google Play button.
  - The game sends a `TransferCodeIssue` without a password. The server answers with the address of the Account page, which opens in the game's WebView.
  - On the page, the player creates their username and password, or changes them. **Close** closes the page (`bfcall://closewebview`).
- **Title screen → support**: the transfer input screen, unreachable in the original.
  - The first field takes a username or a Transfer ID, the second the password.
  - **Send** then shows the account found, and **Begin** starts the transfer.
  - The game then asks to restart the application. On the next startup, the device plays the account.
  - **Back** returns to the title screen.
- **Web pages over HTTP**: the Account page, the credits and the terms of use are displayed. Before, they stayed black.
- **Home screen, player without a username** (step 3): a window "Secure your account? Choose a username and password so you can get it back on a new phone later.", buttons **Yes** and **No**.
  - Yes opens the Account page, like the menu button; No closes the window.
  - It opens once per session, as soon as the home screen is free. The game's windows (daily wheel, tasks…) come before or after it, never at the same time.
  - It comes back on the next startup of the application, as long as the player has no username. Without the server's signal (§ 3.5), it never opens.

## 2. Building the APK

```bash
# emulator (10.0.2.2) and phone (IP of the Mac)
scripts/tools.sh bash scripts/patch-apk.sh --accounts "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9960
scripts/tools.sh bash scripts/patch-apk.sh --accounts "Brave+Frontier_2.19.6.0_APKPure.apk" 192.0.2.42:9960
# with the API over HTTPS (docs/tls.md)
scripts/tools.sh bash scripts/patch-apk.sh --tls ca --files 10.0.2.2:9961 --accounts "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9443
# with the language choice (batch B1 of the multilingual work, § 8)
scripts/tools.sh bash scripts/patch-apk.sh --accounts --language "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9960
```

- **Output**: `data/out/bf-accounts-<host>.apk`, or `bf-tls-accounts-<host>.apk` with `--tls ca`.
- **Package, display name and key**: those of the chosen mode, without the option (`sg.gumi.bravefrontdev`, "BF Dev (local)", `data/keys`).
  - The APK therefore installs **on top of** the development APK, and the data is kept: `scripts/emu.sh install data/out/bf-accounts-10-0-2-2-9960.apk`.
- **Files read**:
  - `scripts/accounts/patches.json` and `scripts/accounts/assets/*.png`: versioned;
  - the server's content, `data/game/assets/content`: 13 files of the transfer screens, see § 4.2. These are game data, never versioned. Another directory is given by `BF_CONTENT`.
- **Without `--accounts`, nothing changes.** Checked on 2026-11-08, at step 2 then at step 3: the development APKs (10.0.2.2:9960 and 192.0.2.42:9960) and the TLS APK (`--tls ca --files 10.0.2.2:9961`, 10.0.2.2:9443) are byte-identical to the earlier ones (SHA-256 `aec17d25…`, `45c358d3…`, `164007d7…`). The emulator one is also identical to the APK installed before step 2 (`base.apk`).
- **Reproducible**: two `--accounts` builds give the same APK (step 3: `ce3c6ab0…` for 10.0.2.2:9960). `--tls ca --accounts` also builds: no patch overlaps.

### Redoing the patches or the textures

Image `docker/asm`: keystone (compiled in the image), capstone, pyelftools, Pillow, Liberation Sans font.

```bash
docker build -t bf-asm:accounts -f docker/asm/Dockerfile docker/asm
docker run --rm -v "$PWD:/repo" bf-asm:accounts python -I scripts/accounts/assemble.py --apk "Brave+Frontier_2.19.6.0_APKPure.apk"
docker run --rm -v "$PWD:/repo" bf-asm:accounts python -I scripts/accounts/assemble.py --apk "…" --verify   # patches.json up to date?
docker run --rm -v "$PWD:/repo" bf-asm:accounts python -I scripts/accounts/textures.py
```

Docker Desktop may serve a stale mount. After a change to `accounts.s`, it is better to copy the files into the container (`docker cp` or a tar stream) than to mount them.

### Guarantees

These are those of the existing patch, plus a few checks specific to the added code.

- **`bfpatch.py`**:
  - checks the SHA-256 of `libgame.so`;
  - rejects a `patches.json` that no longer matches the SHA-256 of `accounts.s`;
  - checks the original bytes of each slot before any write;
  - rejects two overlapping patches, including with those of the host and of `--tls`.
- **`assemble.py`**:
  - rereads each assembled instruction with capstone: the targets of branches, `adr` and `adrp` are compared with the source. keystone does not report an out-of-range conditional branch;
  - checks that the free area is entirely zero;
  - scans the whole `.text`: no direct branch of the binary targets the inside of a modified slot, nor the free area;
  - checks each modified `.rela.dyn` entry: an `R_AARCH64_ABS64` without addend to the symbol named by the `@reloc` directive;
  - computes the length of the strings the code uses (`{size:name}`), instead of writing it by hand.
- **Manifest**: the insertion rejects an unexpected manifest, for example a UTF-8 pool, styles, or an attribute already present.

## 3. The patches of `libgame.so`

Source: `scripts/accounts/accounts.s`, commented. Assembly: `scripts/accounts/assemble.py`, result in `scripts/accounts/patches.json`, i.e. 34 patches and 1,539 bytes (step 2: 30 patches; step 3: 33; fix of 2026-11-09: 34). The addresses are virtual addresses; in the file, the offset is the same, except for `.rela.dyn` (§ 3.4).

### 3.1 Title screen and transfer screens

| Address | Function | Change |
|---|---|---|
| `0x1b87c60` | `TitleScene::touchBegan` | Support button: `changeSceneWithSceneID(31, false)` (input), then the epilogue, instead of gumi's support page |
| `0x1b8cb04` | `TitleTransferCodeInputScene::touchBegan` | Back: `changeSceneWithSceneID(30, false)` (title). The original opened `TitleInfoScene` |
| `0x1b8d83c` | `TitleTransferCodeRequestScene::noticeOK` | After a rejection of `Transfer` (notice -4000) or notice 350: back to the title input (31). The original went to 866, `OptionTransferCodeInputScene`, the menu's input screen, outside of a game session |
| `0x13adca0` | `TransferRequest::createBody` | `Ma5GnU0H`: `bl Utils::getDeviceAltVid` (`0xf2ef98`) instead of `CommonUtils::getDeviceID`, which returned the advertising id already sent in `6K7LToCD`. altvid (`DEVUUID.xml`) is the installation id that the next login also sends: the server reserves the device by it when the advertising id is zero ([accounts.md](accounts.md#26-fresh-install-the-login-that-follows-confirm-ok-fix-of-2026-11-09)). Same calling convention: function without argument, string returned through `x8` |
| `0x1b8b1fc`, `0x1b8c838` | `setLayoutControl`, `onSceneVisible` | Transfer ID: `setMaxLength(16)`, instead of 12 |
| `0x1b8b208`, `0x1b8c844` | same | Transfer ID: `setInputFlag(1)` (no suggestions), in place of `setReturnType(0)` |
| `0x1b8b214`, `0x1b8c850` | same | Transfer ID: `setInputMode(6)` (single-line text), instead of 2 (numeric) |
| `0x1b8b670`, `0x1b8c8e0` | same | Password: `setMaxLength(32)`, instead of 12 |
| `0x1b8b680`, `0x1b8c8f0` | same | Password: `setInputFlag(0)` (masked), in place of `setReturnType(0)` |
| `0x1b8c184`, `0x1b8c3b8` | `editBoxTextChanged` | `filterText(…, 16, 4)` and `filterText(…, 32, 4)`, instead of 12 |
| `0x1b8c508`, `0x1b8c720` | `editBoxTextChanged`, `editBoxReturn` | Password label: `account_mask` (`*` characters) instead of `StringLabelList::changeString` |
| `0x1b8b04c`, `0x1b8b4c8`, `0x1b8cc6c`, `0x1b8cce0` | input | Texts: label "Username or Transfer ID", "Password", empty-field errors |
| `0x1b89ee8`, `0x1b8a024` | `TitleTransferCodeConfirmScene::setLayoutControl` | Texts of the confirmation |
| `0x1b8d3c4` | `TitleTransferCodeRequestScene::setLayoutControl` | End-of-transfer text |

Remarks:
- **Fields created twice.** `setLayoutControl` creates the two fields, then `onSceneVisible` replaces them: both functions are patched.
- **Texts.** The `TRANSFER_CODE_INPUT_*` keys are in no table that `TextManager` loads: neither the downloaded `sgtext` dictionaries, nor `text_local.csv`. They are only in `text.csv`, which the game does not read. The original would therefore display the keys.
  - Each call to `GameScene::getText` on these screens receives a string of our own, placed in the added code. `getText` returns its argument as is when the table does not know it.
  - The keys themselves are not touched: `TRANSFER_CODE_INPUT_CODE` and `_PASSWORD` are also used by `OptionTransferCodeInputScene`.
- **Layouts.** The files of the three screens are only downloaded on demand, after login (§ 4.2).

### 3.2 Menu

| Address | Change |
|---|---|
| `0x23533d7`, `0x23533f0` | Button textures: `menu_googleplay_btn1/2.png` → `menu_bf_account_btn1/2.png`. Same length (24 characters), because the code copies 24 bytes. The two strings are only used by `MenuTopScene` |
| `0x175059c` | `MenuTopScene::setLayoutControl`: `nop` in place of `GCHandler::isUserAuthenticated()`, whose result was not used |
| `0x1751448` | `MenuTopScene::touchBegan`, button 0x2717: `mov x0, x19 ; bl account_open ; nop`, instead of `GCHandler::setDelegate` and `openGameCenterUI` |
| `0x278c380` (`.rela.dyn`) | Vtable of `MenuTopScene`, entry `checkConnectResult`: `account_response` (§ 3.4) |

Displaying the button still depends on `DefineMst::getVerifyFlg() != 1` (the server's MST), as in the original. The button is displayed with our server.

### 3.3 The added code

**Location**: `0x14eb080` to `0x14eb531`, i.e. 1,201 bytes (step 2: 804). 2,871 free bytes remain up to `0x14ec068`.

- It is the padding of a section of fixes for the Cortex-A53 erratum 843419, inserted by the linker (lld).
- At `0x14eb068`, `b 0x14ec068` jumps over it. Then comes a two-instruction fix, then, from `0x14eb074` to `0x14ec068`, 4,084 zero bytes that nothing reaches (checked by `assemble.py`).
- The lib has 17 of this kind. This one is before `CampaignFieldInterruptScene::updateEvent`.
- Step 3 adds its code there, right after: no other area is taken.

| Address | Function |
|---|---|
| `0x14eb080` | `account_open` (Account button of the menu), then `account_request` at `0x14eb084` |
| `0x14eb110` | `reminder_update` (home screen, step 3) |
| `0x14eb1d4` | `reminder_yes` (home screen, step 3) |
| `0x14eb1ec` | `account_response` (menu) |
| `0x14eb20c` | `reminder_response` (home screen, step 3), then `account_handle` at `0x14eb228` |
| `0x14eb338` | `account_mask` |
| `0x14eb36c` | strings |

**`account_open(MenuTopScene*)`**, called by the button: `w1 = 0x34c`, then **`account_request(GameScene*, marker offset)`**, shared by the menu and the home screen:
1. Nothing if a request is already in progress: bit 5 of the `GameScene` flags, at `+0x170`.
2. `UserInfo::setPassword("")` and `setCodeExpireDate("")`.
3. Marker at the given offset (§ 3.4), and bit 12 at `+0x170`: the "Connecting…" window, like `OptionTransferCodeIssueRequestScene::initConnect`.
4. `GameScene::accessPhp(new TransferCodeIssueRequest())`. `JsonNode::addParam` omits an empty parameter: `4WSu1irc` is absent from the request, and the server reads it as empty.

**`account_response(MenuTopScene*) -> bool`**, called by `GameScene::update` when a response arrives, in place of `checkConnectResult`:
1. **Without marker**: tail call of `GameScene::checkConnectResult`, the original behaviour. The menu sends other requests, for example the energy refill.
2. **With marker**: **`account_handle(GameScene*, marker offset) -> bool`**, shared by the menu and the home screen. The marker is cleared, then bit 12. We then call `GameScene::checkConnectResult`, which displays the error message if there is one and returns `false` in that case: we stop there.
3. **On success**: if `UserInfo::m_codeExpireDate` (`+0x138`) starts with `http://` or `https://` (`memcmp`), we call the full overload of `GameScene::pushWebViewScene`:
   - 320 × 464, like the Credits;
   - empty caption, frohunId, frohunInfo and gachaInfo;
   - no `friendId` or `os` added to the address;
   - a `WebViewScene`.
   We then empty the expiry date (`setCodeExpireDate("")`), which holds the token.
4. We return the result of `checkConnectResult`.

**`account_mask(StringLabelList*, std::string*, bool)`** replaces each byte of the temporary copy of the text with `*`, then calls `StringLabelList::changeString`. The password entered, read later from the field, is not touched.

**Strings**: the texts of the transfer screens, `http://`, `https://` and the text of the home-screen window.

**Empty caption.** The WebView requests its caption through `BaseScene::requestFile`. For an image, this function downloads it if it is missing from the downloaded files, without looking at the APK's assets. Tested with a caption of our own: the game requests `/contentcaption_….png`, receives 404, and displays a download error in a loop. An empty string is never requested, and the page has its own title.

### 3.4 Response and state: why the vtable, and where the marker is

- **The vtable.** `GameScene::update` calls `this->checkConnectResult()` (vtable `+0x310`) then `exitSceneConnect()`, which merely clears a byte.
  - `MenuTopScene` does not have its own version: its vtable entry is an `R_AARCH64_ABS64` relocation to the symbol `_ZN9GameScene18checkConnectResultEv`.
  - The patch replaces it with an `R_AARCH64_RELATIVE` to `account_response`. The entry is 24 bytes, in `.rela.dyn`: offset `0x964260` in the file, entry no. 100,353.
  - Only the vtables of `MenuTopScene` and, at step 3, of `HomeScene2` (§ 3.5) are touched; `GameScene::update` stays intact.
  - bionic's loader handles each relocation according to its type; `DT_RELACOUNT` does not prevent it.
- **The marker.** A 32-bit word, `0x41434354`, in the alignment padding of the scene that sent the request:
  - `MenuTopScene`, at `+0x34c`. The object is 0x350 bytes: `operator new(0x350)` in `GameScene::getGameScene`, its only constructor. Its last members are at `+0x340` (the Google Play button) and `+0x348` (a byte). No function of `MenuTopScene` accesses `0x349`…`0x34f`, and the code of `GameScene` does not go beyond `0x338`.
  - `HomeScene2` (step 3), at `+0x52c`. The object is 0x610 bytes (`operator new(0x610)`). Its last own member is an integer at `+0x528`, set to zero by the constructor. At `+0x530` comes an `InteractiveBannerUserInterface`, aligned on 8 (it holds pointers), which runs to the end of the object. No function of `HomeScene2` accesses `0x52c`…`0x52f`.
  - There is therefore neither a global variable nor an ELF header to modify.
  - The memory is not zeroed. A false marker left by chance (1 chance in 2^32) would have no effect: it would also need an expiry date starting with `http`, which only our request obtains.
- **Network error.** The marker stays set as long as `checkConnectResult` has not been called. Tested (§ 6): server stopped, then "Connection error" and OK after the server restart. The game resends the request, and the page opens.

### 3.5 The home screen window (step 3)

**The signal** comes from the server ([accounts.md](accounts.md#25-reminder-on-the-home-screen-step-3-iyjh5k6p-is-1)): `iyJH5k6p`, the expiry date of the login block, is "1" in `Initialize` and `UserInfo` for a player without a username. `UserInfoResponse::readParam` stores it in `UserInfo+0x138`, which the original client never reads (`getCodeExpireDate` has no caller). Without this "1" (C++ server, or `BF_ACCOUNT_REMINDER=false`), the window does not open.

**Three entries of the vtable of `HomeScene2`** (`0x2783148`), the home screen (scenes 40 and 41 of `GameScene::getGameScene`). As in § 3.4: an `R_AARCH64_ABS64` to the original function becomes an `R_AARCH64_RELATIVE` to our code. No instruction of the game is modified.

| Entry (address) | File | Before | After |
|---|---|---|---|
| `+0x3a8` (`0x2783500`) | `0xab7860` | `HomeScene2::updateEvent` | `reminder_update` |
| `+0x350` (`0x27834a8`) | `0xab77d0` | `HomeScene2::confirmAnswerYes(int)` | `reminder_yes` |
| `+0x310` (`0x2783468`) | `0xab77b8` | `HomeScene2::checkConnectResult` | `reminder_response` |

**`reminder_update(HomeScene2*)`**, called by `GameScene::update` on every frame, outside a request:
1. First `HomeScene2::updateEvent`, as is: the game's windows (daily login, tasks, campaigns) go through it and keep their order.
2. Then the window, if everything is in place:
   - not yet shown in this session: the word `0x56555052` ("VU") is not at `UserInfo+0x2dc`;
   - the signal: `m_codeExpireDate` is the libc++ short string "1" (byte 0 = 2, byte 1 = `'1'`);
   - no tutorial in progress: `UserInfo::isTutoPlaying()`;
   - the home screen idle: bits 1 (scene change), 2 (removal), 5 (request) and 12 (connection) of `+0x170` at zero, no next scene at `+0x1b0`, and `isTouchEnable()` true, the test `HomeScene2::updateEvent` starts with. It is false while another window is open, or while an animation is running.
3. Then: "VU" is set, then `GameScene::changeConfirmScene(0x4153, texte)` pushes a `ConfirmScene` onto the home screen.
   - The text is passed through a libc++ `std::string` in long form, on the stack, that points to our string: capacity rounded to 16 with bit 0, size, address, as libc++ writes them. `changeConfirmScene` takes it by const reference and copies it, without modifying or freeing it.
   - Otherwise, nothing: the test resumes on the next frame.

**Yes**: `ConfirmScene::touchBegan` calls `parent->confirmAnswerYes(0x4153)`, then removes itself. **`reminder_yes(HomeScene2*, int)`**:
- our id: `account_request(this, 0x52c)`, the request of the Account button, with the mark at `HomeScene2+0x52c` (§ 3.4). This is the pattern of 27 `confirmAnswerYes` of the game, which send their request directly, for example `FriendDetailScene::confirmAnswerYes`;
- another one: tail call to `HomeScene2::confirmAnswerYes`, unchanged. It only knows `0x13` to `0x20`, `0x2714`, `0xa2c2a` and `0xa2c2d`.

**No**: `ConfirmScene::touchBegan` calls `HomeScene2::confirmAnswerNo(0x4153)`, unchanged. It only knows `0x13`, `0x14` and `0x2714`, and does nothing for our id. The window removes itself.

**The response**: **`reminder_response(HomeScene2*) -> bool`**, in place of `HomeScene2::checkConnectResult`:
- without a mark: tail call to `HomeScene2::checkConnectResult`, for the home screen's requests;
- with a mark: `account_handle(this, 0x52c)`, like the menu (§ 3.3). `HomeScene2::checkConnectResult` does not show the errors of a request it does not know: `account_handle` goes through `GameScene::checkConnectResult`, which shows them.

**Once per session.** "VU" is a 32-bit word at `+0x2dc` of the `UserInfo` object, in its trailing padding:
- `UserInfo::shared()` creates it once per process (`operator new(0x2e0)`), and nothing destroys it;
- its last member is the byte `+0x2d8`;
- no function of `UserInfo`, nor any access that follows a call to `UserInfo::shared()`, touches `0x2d9`…`0x2df`.

On the next startup of the application, the object is new: the window comes back. The signal alone is not enough to count sessions: the client resends `UserInfo` during play (after an account creation, a gem purchase, through `HomeScene2` after a discovery scene), and `MissionEnd` sets "0" back. The memory is not zeroed: a value equal by chance (1 chance in 2^32) would skip the window for a session.

**Why `updateEvent`, and not the entry into the home screen.** On entry, the home screen is not free yet: arrival animation, requests (`HomeInfo`, `UpdateInfoLight`), the game's windows. `updateEvent` lets the game do its work, and waits for a frame where the home screen is free. Observed on the emulator (§ 6): our window came first; after No, the game opened its daily wheel then "Today's Tasks", one after the other.

## 4. Manifest and assets

### 4.1 Web pages over HTTP: `android:usesCleartextTraffic="true"`

Chosen route: the `usesCleartextTraffic` attribute on `<application>`, rather than `targetSdkVersion` 30 → 27.
- **What does not change**: the attribute only allows cleartext. The target API level, the permissions and the behaviours stay those of the APK.
- **Why not targetSdk 27**: on Android 14 and later, applications targeting less than 28 trigger the warning "built for an older version of Android".
- **Insertion into the binary manifest** (`bfpatch.py`, `add_cleartext`):
  - the string is appended at the end of the pool;
  - the resource id table is extended up to it. It mapped the first 41 strings; the new entries are 0, like a string outside the table, and the last one is `0x010104ec`;
  - the boolean attribute is inserted in id order, between `fullBackupContent` and `resizeableActivity`, as aapt2 does;
  - no other reference changes.
- **Verified**:
  - reading back the manifest: 11 attributes in order;
  - installation on Android 16 over the development APK;
  - `LARGE_HEAP` still read, and `ALLOW_BACKUP` still absent: the neighbouring attributes are read correctly;
  - HTTP pages loaded: the requests reach the server, and the Credits show (404 from the server, see § 7).

### 4.2 Assets added to the APK

- **Button textures**: `menu_bf_account_btn1.png` and `menu_bf_account_btn2.png` (180 × 156).
  - They are drawn by `scripts/accounts/textures.py`, with the free font Liberation Sans Bold, in the style of the menu labels: white text on a black halo, pressed state grey and shifted by 2 pixels.
  - They are versioned in `scripts/accounts/assets/`, since they are not game data, and added at the root of the assets.
  - `CommonUtils::getTextureForResource` looks first in the downloaded files, then in the APK (`BraveFrontierJNI.existsBundleFile`, `AssetManager.open`).
- **Files of the title transfer screens**: 13 files, taken from `data/game/assets/content`.
  - These are the files of scenes 31 to 33 in the APK's `assets/resourceMap`, minus those the APK already contains:
    - `layout_title_transfer_code_input.csv`, `_confirm.csv`, `_done.csv` (`_dlcbundle/`);
    - `friend_id_search_search_id_area.png`, `friend_id_search_player_id_area.png`;
    - `privilege_transmission_btn_label1/2.png` ("Send"), `sub_s_r_btn1/2.png`, `back_btn_label1/2.png` (`common/button/`);
    - `detail_btn_label1/2.png` (`common/`, the version the game downloads).
  - **Without them, the input screen is black.** Observed on the emulator: these files are not in the original assets, and the game only downloads them on demand, after login. A new device, at the title screen, does not have them.
  - The downloaded file, if it exists, keeps priority. The content is the same.

## 5. What the fields let through

Analysis of `TextInputUtils::filterText` (`0x11d4bb4`), mode 4, confirmed with the keyboard. For ASCII:
- everything passes, **except** `"` `#` `'` `*` `,` `<` `>` `\` (and the space passes);
- the text is truncated to the given length;
- 2-byte UTF-8 characters pass as well.

The mode was not changed:
- `JsonParam::getSendData` writes the JSON of requests **without escaping** (`"clé":"valeur"`). A `"` or a `\` would break the request;
- the other modes are stricter: 1 and 3 only accept letters and digits, 2 only digits. Mode 0, with no filter at all, would let `"` and `\` through.

Consequences:
- **username** (`[A-Za-z0-9_-]`): everything passes. Tried: `Ab_cd-ef.12`, shown as is; the server then rejects the `.`.
- **password**: all printable ASCII characters pass, except the 8 characters above. Tried: `Ab1!#*x` becomes `Ab1!x`.
  - **The Account page accepts these 8 characters** (rule of step 1: 0x21 to 0x7E). A password that contains one cannot be typed in the game. See § 7.
- **keyboards**: the Transfer ID goes in `inputType` 0x80001 (text, no suggestions) and the password in 0x81 (masked), seen with `dumpsys input_method`.
  - In the game, the password label shows one star per character.

## 6. Tests on the emulator (2026-11-08)

**Conditions**:
- AVD `bf-test`, Android 16;
- bf-dev stack rebuilt on the code of step 1; the extension migration ran on the existing database, which was not reset;
- APK `bf-accounts-10-0-2-2-9960.apk`, installed over the development APK; test account "Ada" (`u5Tq8Lm2`).

Screenshots: `data/emu/screens/comptes-*.png`. Logs: `data/emu/comptes-logcat-jeu.txt` and `data/emu/comptes-bfserver.txt`, tokens masked.

| # | Test | Result |
|---|---|---|
| 1 | Menu: "Account" button | Our own texture (`comptes-02`) |
| 2 | Account | `TransferCodeIssue: account page for user u5Tq8Lm2`, then `BFWebView: Showing webview: http://10.0.2.2:9960/bf/web/account?t=<token>` (address unchanged, no parameter), then `GET /bf/web/account 200`. Page "Account: Ada" (`comptes-03`) |
| 3 | Creation: username `Ada_emu` and password | `Account page: user u5Tq8Lm2 created a username account` (`comptes-04`). **Close** closes the WebView and goes back to the menu |
| 4 | Credits | HTTP page shown: the server's 404, instead of a black frame (`comptes-05`) |
| 5 | Account B, fake device (`data/diff/comptes/e2e/emu-compte-b.sh`, bf-dev network) | Player `Hn4kWz7P` "CompteB", username `Compte_B` |
| 6 | Title → support | Full input screen, files taken from the APK (`comptes-01`) |
| 7 | Send, empty fields | "Enter your username or Transfer ID." (`comptes-06`) |
| 8 | `Compte_B`, wrong password | `TransferCodeCheck … error`. Message "The Transfer ID or password is incorrect.", then back to the input, without a crash (`comptes-07`) |
| 9 | `Compte_B`, right password | Confirmation "Account to transfer : CompteB Lv.1" (`comptes-08`, `comptes-09`). Begin: `Transfer: user Hn4kWz7P moved to the requesting device (username)`. "Transfer complete" screen (`comptes-10`), then the application closes |
| 10 | Restart, tap the title | Guest login: `Initialize`, `UserInfo`, `FriendGet` for `Hn4kWz7P`. The tutorial of account B (never done) shows with its name (`comptes-11`) |
| 11 | Back: `Ada_emu` and its password | Confirmation "Ada Lv.2" (`comptes-12`). `Transfer: user u5Tq8Lm2 moved to the requesting device`. Home screen "Ada" (`comptes-13`) |
| 12 | Account, server stopped | "Connection error" (`comptes-14`). Server restarted, OK: the request goes out again, and the page opens ("Username: Ada_emu", `comptes-15`) |

**End of the test**: the emulator is back on "Ada" and it is stopped. "Ada" now has the username `Ada_emu`, with the test's password. Account B stays in the database, without a device, with its username.

**Pitfall of the test tool, not of the game**: `adb shell input text` sometimes swaps an initial capital and the next character in the masked field (`B-pass…` received as `-Bpass…`). Typing the first letter separately is enough. In step 3, a numeric code typed in one block also received an extra digit: same remedy.

### Step 3: the home screen window (2026-11-08)

**Conditions**:
- AVD `bf-test`, Android 16;
- bf-dev stack rebuilt on the code of step 3 (`account_reminder=true` at startup), database kept;
- APK `bf-accounts-10-0-2-2-9960.apk` (SHA-256 `ce3c6ab0…`), installed over, data kept;
- account without a username: "CompteC" (`Rt9cXe3L`), created on a fake device by `data/diff/comptes/e2e/emu-compte-c.sh` (tutorial marked done like Ada's, numeric transfer code), then brought onto the emulator through the title input screen.

Screenshots: `data/emu/screens/comptes3-*.png`. Logs: `data/emu/comptes3-bfserver.txt` (tokens masked) and `data/emu/comptes3-capture.txt`, the `iyJH5k6p` field of the `UserInfo` responses read from the proxy capture.

| # | Test | Result |
|---|---|---|
| 1 | "Ada" (username `Ada_emu`): home screen | `UserInfo`: `iyJH5k6p` "0". No window; the game's "Today's Tasks" as before |
| 2 | Menu → Account (step 2 code reorganised) | `TransferCodeIssue: account page for user u5Tq8Lm2`, page "Account: Ada", "Username: Ada_emu" |
| 3 | Account C on the emulator: 10-digit code and password | Confirmation "CompteC Lv.1", `Transfer: user Rt9cXe3L moved to the requesting device` |
| 4 | Restart, tap the title | `UserInfo`: `iyJH5k6p` "1". On the home screen, the window "Secure your account?", Yes and No (`comptes3-01-fenetre`) |
| 5 | No | The window closes. The game then goes on with its daily wheel and "Today's Tasks", then the home screen stays without a window (`comptes3-02-non`) |
| 6 | Arena, then back to the home screen (new `HomeScene2` object) | No window: once per session, while the "1" is still in `UserInfo` |
| 7 | Restart | The window comes back (`comptes3-03-redemarrage`) |
| 8 | Yes | `TransferCodeIssue: account page for user Rt9cXe3L`, `BFWebView: Showing webview: http://10.0.2.2:9960/bf/web/account?t=<token>`. Page "Account: CompteC" (`comptes3-04-page`) |
| 9 | Creation of the username `Compte_C` | `Account page: user Rt9cXe3L created a username account` (`comptes3-05-pseudo`). Close: back to the home screen, then the game's "Today's Tasks" |
| 10 | Restart | `UserInfo`: `iyJH5k6p` "0". No more window (`comptes3-06-avec-pseudo`) |
| 11 | Back on Ada: `Ada_emu` and its password | `Transfer: user u5Tq8Lm2 moved to the requesting device (username)`. Home screen "Ada", without a window |

**End of the test**: the emulator is back on "Ada" and it is stopped. Account C stays in the database, without a device, with the username `Compte_C`; its test credentials are in `data/diff/comptes/e2e/identifiants-essai.txt`.

### Fix of 2026-11-09: fresh install (the reported phone)

The reported path, identically: `pm clear`, terms accepted, support, `Ada_emu` and its password, Begin, then restart and tap on the title. AVD `bf-test`, bf-dev stack, database kept. Analysis and fix: [accounts.md](accounts.md#26-fresh-install-the-login-that-follows-confirm-ok-fix-of-2026-11-09). Screenshots: `data/emu/screens/fb-*.png`, `fbB-*.png`, `fbC-*.png`.

| # | Conditions | Result |
|---|---|---|
| 1 | Before the fix. Old APK (`ce3c6ab0…`), advertising id usable | `Transfer: user u5Tq8Lm2 moved to a device claim (username)`, "Transfer complete". On restart: `GET /accounts/facebook/login/` 404, "Server Error … 0(404)0" (`fb-11`). **The successful path B also blocks the game.** |
| 2 | Server fixed, same blocked client, data kept | Tap on the title: `/accounts/facebook/login/` 200, `Initialize`, `UserInfo`, `HomeInfo`; home screen "Ada" (`fb-16`). **Unblocked without wiping the data.** |
| 3 | Advertising id deleted ("Opt out of Ads Personalization": all zeros, like the Fold 5), old APK: the real failure | `Transfer` rejected: "Please restart the game, tap the title screen once, then try again.", `Ma5GnU0H` and `6K7LToCD` at zero (`fbB-07`). Restart, title: `/accounts/facebook/login/` 200, home screen "Ada" (`fbB-10`). The keychain keeps the type `enumGumiLiveLoginTypeFacebook`. |
| 4 | Same setting, new APK (`02ce0298…`, installed over) | `Transfer` with `Ma5GnU0H` = the installation's `DEVUUID`: `moved to a device claim (username)`. Restart, title: `AccountController: transfer claim bound this device to gumi user wrpXOKOl`, Facebook login 200 (`vid` at zero, `altvid` = the reservation), home screen "Ada" (`fbC-08`). **The reported path succeeds.** |

**End of the test**: the emulator plays "Ada", the advertising id is restored, and the emulator is stopped. A reservation from test 1 remains in the database (old advertising id of the emulator, to Ada), which expires after 24 h and takes no other account.

## 7. Limitations and open points

- **Password character set** (§ 5):
  - the client cannot send `"` `#` `'` `*` `,` `<` `>` `\`, which the page accepts;
  - to do on the server side (step 1, not touched here): reject these characters in the page, or at least point them out;
  - the page says "8-32 characters, no spaces".
- **Terms of use**: the page loads, but the server's `terms.htm` has no styling. Its black text stays invisible on the black background of the WebView. This is server content, not the client.
- **`--tls ca`**:
  - the page must stay on HTTP, with `BF_WEB_BASE_URL=http://<files host>`;
  - the default address (`http://` and `BF_PUBLIC_HOST`, the TLS port) does not answer on HTTP;
  - an HTTPS page would need a certificate recognised by the system store (docs/tls.md, § Limitations).
  - The combination has been built and checked, but not tested on the emulator.
- **Token in the Android log**: `BFWebView` (original Java code) writes the full address to logcat. Only adb or the system can read it. The token lives 15 minutes and is revoked on transfer.
- **Server message**: "leaves its account … unbound; only an admin can restore it" also appears when that account has a username, which is enough to recover it. It is only the log text.
- **Home screen dialog (step 3)**:
  - only the `HomeScene2` home screen is hooked. `AnotherHomeScene` (scene 42, the second page opened from the home screen) does not open it: the dialog waits for the return to `HomeScene2`;
  - outside the tutorial only (`isTutoPlaying`). A new player sees it on the first home screen after the tutorial if the last login response said "1". If a `MissionEnd` has reset it to "0" in the meantime, it waits for the next startup;
  - "once per session" means once per process: returning to the title screen without quitting the application does not bring it back.
- **Login type after a transfer on a fresh install**: the client then keeps the Facebook type (`enumGumiLiveLoginTypeFacebook` in `auth.xml`) and goes through `/accounts/facebook/login/` at each startup, which the server serves like the guest login (§ 6, fix of 2026-11-09). Nothing visible to the player; a server that does not serve this route blocks these clients.
- **Not tested**:
  - the **Details** button of the input screen, which opens in the browser the "transfer site" address of `url_mst`, unchanged;
  - step 3: Yes with the server stopped (the response path is the menu's, tested in step 2, with the mark in `HomeScene2`), and a new player finishing the tutorial on the emulator.

## 8. Language (`--language`): batch B1 of multilingual support

This patch lifts locks 1 and 2. No new data: in addition to English, the client shows the official Global translations (Spanish, Portuguese, Thai, Indonesian, Vietnamese), already in its files.

**Batch B3 (2026-11-13, § 8.7 and § 8.8)**: the same option also lifts lock 3. French has its column, the seventh value of the text files. It enters the phone language filter, and its button follows the server (`languageCheck.php`, which only offers it if it publishes the column: extension X13). The APK's `text_local.csv` has seven values, and the French images of the EU are added. Paragraphs 8.1 to 8.6 describe batch B1; what B3 changes there is stated in 8.7.

### 8.1 What the player sees

- **First launch** (no language setting saved): the phone language, if the client has a text column for it (es, pt, th, id, vi, en); otherwise English (French, German, Italian, Russian, Japanese, Chinese…). A phone in French therefore starts in English until batch B3, without a crash.
- Afterwards, the saved setting decides (`gamedata.xml`: `keycurrent_langugage`, `keytarget_langugage`), as in the original. A player who has already launched the game keeps their language (English): they change it through the options.
- **Options**: the "Video Recording" block (automatic battle recording, a dead feature) becomes the language block: title "Language Setting" and description from the original dictionary (`MENU_OPTION_LANG_TITLE`, `MENU_OPTION_LANG_DESC`, translated: "Ajustes de idioma", "Opções de idioma"…), a "Change" button (original textures `sub_m_option_btn1/2.png`, `change_btn_label1/2.png`).
- **Change** opens the original language screen (`OptionLangScene`, scene 90005), which requests `GET /bf/gme/languageCheck.php` (server, § 8.5):
  - French, Italian, German and Russian are always greyed out (§ 8.3, guard); touching them does nothing;
  - Spanish, Portuguese, Thai, Indonesian and Vietnamese are active if the server offers them (by default, yes);
  - English takes the place of the displayed language.
- Choosing a language: original confirmation ("Change the game display language to Spanish? (A small patch will be initiated)", translated), then the game closes. On the next launch, it is in the new language.
- The Thai button has no label: `lang_thai_btn_label1/2.png` is missing from the CDN dump (the server answers 404, without an error loop). It stays active.

### 8.2 Building the APK

```bash
scripts/tools.sh bash scripts/patch-apk.sh --accounts --language "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9960
scripts/tools.sh bash scripts/patch-apk.sh --accounts --language "Brave+Frontier_2.19.6.0_APKPure.apk" 192.0.2.42:9960
```

- **Output**: `data/out/bf-accounts-language-<host>.apk`; `bf-language-<host>.apk` without `--accounts`; `bf-tls-…-language-<host>.apk` with `--tls ca`. Same package, name and key as without the option: the APK installs over the existing one, data is kept.
- **What changes**: `libgame.so` only, the 13 patches of `scripts/language/patches.json`. Neither the manifest nor any asset.
- **Redoing the patches**: `scripts/language/language.s`, assembled by the accounts tool (§ 2), which now takes `--source` and writes `patches.json` next to the source:
  ```bash
  docker run --rm -v "$PWD:/repo" -w /repo bf-asm:accounts python -I scripts/accounts/assemble.py \
      --source scripts/language/language.s --apk "Brave+Frontier_2.19.6.0_APKPure.apk"
  ```
  Without `--source`, the tool processes `accounts.s` as before: `--verify` confirms that `scripts/accounts/patches.json` is unchanged.
- **Guarantees**: those of § 2, for both files (original bytes checked before any write, `patches.json` rejected if it no longer matches the SHA-256 of its source, no overlap between patches, including between `--accounts`, `--language`, the host and `--tls`, no branch of the binary to a modified site or to the free area, targets re-read by capstone).
- **Without `--language`, nothing changes.** Checked on 2026-11-13, fresh builds against the APKs of `data/out`: `bf-dev-10-0-2-2-9960` (`aec17d25…`), `bf-dev-192-0-2-42-9960` (`45c358d3…`), `bf-accounts-10-0-2-2-9960` (`02ce0298…`), `bf-accounts-192-0-2-42-9960` (`54e6ea06…`), `bf-tls-10-0-2-2-9443` (`--tls ca --files 10.0.2.2:9961`, `164007d7…`): byte-for-byte identical.
- **Reproducible**: two `--accounts --language` builds give the same APK.
- **APKs delivered on 2026-11-13** (`data/out`, not installed): `bf-accounts-language-10-0-2-2-9960.apk` (emulator to `bf-dev`, SHA-256 `b297826b75a1486d79a3f64e69dc2ded47cc2108cd6a39b0c8a6eca690a5df31`) and `bf-accounts-language-192-0-2-42-9960.apk` (phone to `bf-dev`, `8e3bf4af7c933c5c8ee036c90dd545b4e6e1c55cd15be6890e7ea192346541a6`). They differ from the tested APK (to `10.0.2.2:9970`) only by the host.

### 8.3 The `libgame.so` patches

Commented source: `scripts/language/language.s`.

| Address | Function | Before | After |
|---|---|---|---|
| `0x11be4b4` (6 instructions) | `LocalisationManager::loadFromDevice`, with no saved setting | builds the short string "en" in `[sp, #8]` | `device_language(this, sp + 8)`: the phone language, filtered. The original code that follows looks it up in the locale table and saves it (current and target language) |
| `0x177cddc`, `0x177cde4` | `OptionTopScene::setOptionInfo` | `adrp`/`add` to `MENU_OPTION_RECORD_TITLE` | to `MENU_OPTION_LANG_TITLE` (string of the added code); `GameScene::getText` takes a C string |
| `0x177d028`, `0x177d030` | same | to `MENU_OPTION_RECORD_DESC` | to `MENU_OPTION_LANG_DESC` |
| `0x177d510` | same | `bl SpriteSwitchButton::init` (ON/OFF switch 0x7568/0x7569) | `bl language_button` |
| `0x177227c`, `0x1772304`, `0x1772348`, `0x177238c` | `OptionLangScene::onCheckLanguageAvailResult` | `cset w1, eq` (button active if the key is 1) for fr, ru, it, de | `mov w1, wzr`: always greyed out |
| `0x1770c24` | `OptionLangScene::setLayoutControl` | `bl getCurrentLanguageEnum` | `bl getTargetLanguageEnum` (`0x11be9ec`) |
| `0x1770c38` | same | `bl getCurrentLanguageSuffix` | `bl getTargetLanguageSuffix` (`0xc7d830`) |
| `0x11d7040` to `0x11d72bd` | added code (637 bytes) | zeros | `device_language`, `language_button`, `string21`, six strings |

**Free area**: `0x11d703c` to `0x11d8030`, padding of another section of Cortex-A53 erratum 843419 fixes (4,084 zero bytes that nothing reaches), distinct from the one of `--accounts` (`0x14eb074`).

**`device_language(LocalisationManager*, std::string* out)`**:
1. `LocalisationManager::getDeviceLanugageCode()` (sic, `0x11bec20`, no caller in the original): JNI `BraveFrontierJNI.getDeviceLanguage()`, which returns `Locale.getDefault().getLanguage()` ("es", "fr"…). The locale table has these two-letter keys. Indonesian is "id" there; Java may return the old code "in": it becomes "id" (not tested on the emulator).
2. The key is looked up in the locale table (`__tree::__find_equal`, without insertion); missing: "en".
3. **Filter**: the language found must have a text column, en 3, es 9, br (Portuguese) 10, th 11, id 12, vi 13 (mask `0x3e08`); otherwise "en". The constructor's column table (`this+0x1a8`, `getTextLangIndex`) is not yet filled at this call (`loadFromDevice` is called by the constructor, just before): the filter has its own list, to be extended in batch B3.
4. The output is always a libc++ short string: `loadFromDevice` copies it byte by byte without ever freeing it.

**`language_button`**, in place of the call to `SpriteSwitchButton::init` of the recording switch:
1. button **0x7561**, the object that `OptionTopScene::touchBegan` already knows how to open (`changeSceneWithSceneID(90005)`, `0x1787ca8`), created like the reload buttons (`SpriteButton::initForChangeSprite`, same layer), midway between the ON and OFF positions;
2. then a tail call to `SpriteSwitchButton::init` with its original arguments, x coordinates at 32,768: the switch still exists (the scene uses it afterwards: `touchInvalid`, `getState`, `setVideoReplayMode`), off screen. The recording setting keeps its value. The caller's stack (arguments 9 to 16) is not touched.

**Why this block.** The layout `layout_menu_option.csv` still describes the language block (`lang_option_*`) at the exact place of the "Graphics Quality" block of the Global client (same frame, y = 623): the two overlap, the button would land between Low and High. The video recording block, for its part, serves a dead feature. The button stays the original one (0x7561) and opens the original screen.

**Why the target language in the screen.** The screen puts "English" in place of the *current* language (`+0x30`). That one only catches up with the *target* language (`+0x34`, the one you see: text column, fonts, images, `Accept-Language`) through `LocalisationManager::languageChangeComplete`, which `LoginScene::updateEvent` only calls at the end of a re-download of the tables as files (`FileLoader::isFinished`). Our server does not take this path: `Initialize` carries the tables (5.4 MB at each login). Seen on the emulator with the first patch: after Spanish then Portuguese, the screen still hid Spanish (no way back) and offered the displayed Portuguese. The screen therefore takes the target language; everything that is displayed already took it.

### 8.4 Tests on the emulator (2026-11-13)

Conditions: AVD `bf-test`, Android 16; test stack `bf-essai` (image of the working tree, copy of the `bf-dev` volumes, game on 9970); APK `bf-accounts-language-10-0-2-2-9970.apk` installed over the existing one, account "Ada". Phone language changed by `setprop persist.sys.locale <language>` then a restart of zygote (`adb root`). "First launch" without losing the account: game stopped, the two language keys removed from `shared_prefs/gamedata.xml` (owner, permissions and SELinux context restored), the rest intact (`auth.xml`, `DEVUUID.xml`): a working script outside the repository. Screenshots: `data/emu/screens/langue-*.png`. Server logs: `data/emu/langue-bfserver-1.txt` and `-2.txt`.

| # | Test | Result |
|---|---|---|
| 1 | Phone in Spanish, setting cleared | Title screen in Spanish ("Términos y condiciones", copyright), saved setting `9`/`9` (`P1-es-titre`). The very first launch after the zygote restart closed the game with a Java exception from Google services (`GoogleApiHandler`, version of `com.google.android.gms.version`), before the title (`es-02`); relaunched, never seen again |
| 2 | Home screen, menu, options | "Tareas del día", "Principiante", "Ajustes", "Calidad de gráficos" (`P1-es-accueil`, `P2-es-options`) |
| 3 | Language block | "Ajustes de idioma", "Cambia el idioma del juego", "Change" button (`P2-es-bloc-langue`) |
| 4 | Change | Language screen: Français, Italiano, Deutsch, русский greyed out; English in place of Spanish; Português, Bahasa Indonesia, tiếng Việt active; Thai without a label (`P3-es-ecran-langue`). `GET /bf/gme/languageCheck.php 200` |
| 5 | English, Yes | Confirmation in Spanish (`P3-es-confirmation-anglais`), the game closes; relaunched: title and home screen in English (`P4-en-titre`, `P4-en-apres-titre`) |
| 6 | Português, Yes | Relaunched: "Tarefas de hoje", "Configurações", "Opções de idioma" (`P6-pt-accueil`) |
| 7 | Back to Spanish, first patch | Impossible: the screen still showed English in place of Spanish (`P7-pt-ecran-langue`), current language stayed `9`. Patch of the screen (§ 8.3), APK reinstalled, data kept: Español present, English in place of Portuguese (`P8-pt-ecran-langue`); Español, Yes: game in Spanish (`P9-es-accueil`) |
| 8 | Spanish: unit list, unit page, battle, presents | List "Todas las unidades"; page "Piquero Lance", leader "Poder pétreo espiritual", BB "Brisa veloz"; battle up to `MissionEnd` (110340, server log), "Auto-batalla activada", "Recompensa por superar misión"; "Regalos" box (`E2`, `E3`, `E9`, `E12`, `E20`) |
| 9 | Phone in French, setting cleared | Title and home screen in English, setting `3`/`3`, no crash (`F1-fr-titre`) |
| 10 | Control, in English (phone in French) | Login, home screen, "Year-End Bonus Day 3" in AUTO up to `MissionEnd` (101600), "Quest Clear Reward" (`T5-en-combat2`, `T10`) |
| 11 | Phone in German, setting cleared | Title and home screen in English, setting `3`/`3`, no crash (`G1-de-titre`, `G2-de-accueil`) |
| 12 | Final APK (corrected guard, § 8.6), server `BF_LANGUAGES=fr,pt,ru,it,de,es,th,id,vi` (`fr`, `ru`, `it`, `de` at 1) | Français, Italiano, Deutsch, русский still greyed out; touching Français does nothing (`R4-ecran-garde`, `R5-touche-francais`). Español, Yes: game in Spanish (`R7-es-titre`, `R8-es-accueil`) |
| 13 | Logs | `adb logcat`: no "Fatal signal", no exception other than the one of test 1. Server: no error; warnings: the two Thai images missing, and the four languages without a column of test 12 |

**End of the test**: game language setting reset to `3`/`1`/`3` (values from the start), `persist.sys.locale` empty (configuration `en-rUS`, `system_locales` at `null`, as at the start), `bf-accounts-10-0-2-2-9960.apk` reinstalled (`02ce0298…`, checked after a restart), emulator shut down; `bf-essai` stack destroyed, test image and APK deleted.

### 8.5 The server: `languageCheck.php` (extension X12)

- `GET /bf/gme/languageCheck.php`: `{"fr":0,"pt":1,"ru":0,"it":0,"de":0,"es":1,"th":1,"id":1,"vi":1}` by default, the nine keys that `onCheckLanguageAvailResult` reads, as integers (`Json::Value::isInt`, then `== 1`). English has no key: always enabled.
- Set by `BF_LANGUAGES` ([s3.md](s3.md), list of variables); the C++ server does not serve this page (404) and no `bfdiff` scenario calls it ([intended-deviations.md](intended-deviations.md#x12-languages-of-the-patched-client-languagecheckphp-multilingual-batch-b1-2026-11-13)).
- Terms of use per language: the client takes them from `text_local.csv` (`TERMS_AND_CONDITIONS_URL`): `/bf/web/terms.htm` for English and Vietnamese, `/bf/web_th/`, `/bf/web_id/`, `/bf/web_es/`, `/bf/web_pt/` for the others. All five answer 200 on the test stack (`/bf/web_vi/terms.htm`, which the client never requests, answers 404).
- **Player language** (read in `Initialize` and `Accept-Language`, kept server side): **not done, left to batch B4.** The patched client sends the target language (`h7LYasNK`, `Accept-Language`: `GameScene::accessPhp` and `Utils::getCurrentLanguage` read `getTargetLanguageSuffix`); what the server receives has not been recorded (not seen).

### 8.6 Limits and open points

- **Guard fixed after the test.** The first test APK placed three of the four `mov w1, wzr` of the guard on the `cmp w0, #1` that precedes the `cset` (Russian, Italian, German): the `cset` then read flags left by `asInt`. The screen still greyed them out with the default server (tests 4 to 7), by luck. Fixed (sites `0x1772304`, `0x1772348`, `0x177238c`, original instructions reread with capstone: `cset w1, eq`), then checked with the server offering all four languages (test 12).
- **Current language frozen.** `languageChangeComplete` is never called with our server (§ 8.3): `isLanguageChanged()` stays true after a change. Effects: at every launch the client announces version 0 of all tables (`createVersionTag`), which the server ignores (same `Initialize`), and it clears the image cache at login. `TagString::parse` also reads the current language (effect not recorded). **Fixed in batch B3** (§ 8.7): the current language joins the target right after `Initialize`.
- **Thai**: button without a label (image missing from the dump); Thai itself was not chosen on the emulator (not seen). Indonesian and Vietnamese: not chosen (not seen).
- **Video recording**: the option is no longer reachable; its setting keeps its value.
- **Images with text**: buttons, banner strips and titles stay in English (CDN images, a single version); so do the names of recent quests and the texts of the server (daily tasks, gift messages).

### 8.7 Batch B3: the French column (2026-11-13)

Same `--language` option, same outputs (`bf-accounts-language-<host>.apk`). Data: the bundle from `scripts/language_fr.py` (batch B2), directory `data/game/couches/langue-fr-2026-11-13/`. Server side: extension X13 ([intended-deviations.md](intended-deviations.md#x13-client-texts-per-language-serverclient_textsjson-multilingual-batch-b3-2026-11-13)).

**What the player sees**:
- **First launch, phone in French**: the game starts in French (stored setting `6`/`6`). The phone is read before any exchange with the server: French passes the filter even if the server does not publish its column (the game then shows the English of the dictionaries, see below).
- **In French**: what the EU interface and the EU forum translated, the rest in English (§ 8.8: what stays in English).
- **Language screen**: the French button follows `languageCheck.php` (the server offers it only if it publishes the French column). Italian, German and Russian stay greyed out. As in B1, the displayed language gives its place to "English".

**Build**: as in § 8.2. `patch-apk.sh --language` now reads the `apk/` directory of the bundle (`BF_LANGUAGE_FR`, default `/data/game/couches/langue-fr-2026-11-13/apk`):
- `assets/text_local.csv` with seven values: 40 French values, English elsewhere;
- 5 images added: `assets/fr_agree_btn_label1.png`, `…2.png`, `fr_caption_tnc.png`, `fr_close_btn_label1.png`, `…2.png`. These are the images of the EU APK that have an `en_` equivalent in Global: `CommonUtils::getTextureForResourceLan` takes `<language>_<name>`, otherwise `en_<name>`.

**Guarantees** (`bfpatch.py`): `--language` and `--language-fr` go together. The supplied `text_local.csv` is rejected if it changes anything other than the seventh value, line by line:
- same key, the first six values of the APK;
- a short line is completed by v[k mod n];
- the seventh value can be empty only if the English one is;
- no CR or NUL.

The images must be PNGs whose `en_` equivalent exists. **Without `--language`, nothing changes**: rechecked on 2026-11-13 on the five APKs of `data/out`, byte-identical (`bf-dev-10-0-2-2-9960` `aec17d25…`, `bf-dev-192-0-2-42-9960` `45c358d3…`, `bf-accounts-10-0-2-2-9960` `02ce0298…`, `bf-accounts-192-0-2-42-9960` `54e6ea06…`, `bf-tls-10-0-2-2-9443` `164007d7…`). Two `--accounts --language` builds give the same APK.

**APKs delivered on 2026-11-13** (`data/out`, not installed):

| APK | Before (batch B1) | After (batch B3) |
|---|---|---|
| `bf-accounts-language-10-0-2-2-9960.apk` | `b297826b…` | `82294b851b86daad359e766b7c0b80b046869d94e0e11e989681ea09232a7696` |
| `bf-accounts-language-192-0-2-42-9960.apk` | `8e3bf4af…` | `2e88e9462dea65902dcaaf7c422010d7b651f8c4f6904344183af9753a3eea4b` |

**Rebuilt on 2026-11-14** with the bundle `langue-fr-2026-11-14` (translation of the menus and the interface). This bundle becomes the default of `BF_LANGUAGE_FR` (since 2026-12-06 there is no fixed default: unset, `patch-apk.sh` takes the newest bundle that holds `apk/text_local.csv`, `data/game/layers/language-fr-*` or `data/game/couches/langue-fr-*`); its `text_local.csv` has 254 French values instead of 40. The APKs are not installed.

| APK | Before (batch B3) | After (2026-11-14) |
|---|---|---|
| `bf-accounts-language-10-0-2-2-9960.apk` | `82294b85…` | `1c97188c95810d20ca4bc85f6bf2892907459ed4c32df6d3c406b2604081a815` |
| `bf-accounts-language-192-0-2-42-9960.apk` | `2e88e946…` | `c8004575f0152bb9ba35f7b2844506065281af4d0f3a580dc188b23a204826c7` |

Without `--language`, nothing changes: the new builds of `bf-accounts-10-0-2-2-9960` (`02ce0298…`), `bf-accounts-192-0-2-42-9960` (`54e6ea06…`) and `bf-dev-10-0-2-2-9960` (`aec17d25…`) are byte-identical to the APKs of `data/out`. Build and digests: a working script outside the repository, `construire.log`.

**The patches** (source: `scripts/language/language.s`, 15 patches, 741 bytes, assembled and reread as in § 8.2):

| Address | Function | Before | After |
|---|---|---|---|
| `0x11bef34` | `LocalisationManager::getTextLangIndex`, target language missing from the column table | `bl abort` | `b column_fr`: language 6 (French) returns index 6, the seventh value; any other missing language keeps `abort` |
| `0x11d70bc` | `device_language` (code added in B1) | mask `0x3e08` | mask `0x3e48`: French passes the phone-language filter |
| `0x177227c` | `OptionLangScene::onCheckLanguageAvailResult`, French | B1: `mov w1, wzr` (always greyed out) | original instruction (`cset w1, eq`): enabled only if `languageCheck.php` gives `"fr":1` |
| `0x174822c` | `LoginScene::updateEvent`, right after the `Initialize` response | `bl isLanguageChanged` (clear the in-memory image cache if the language changed) | `bl languageChangeComplete`: same response, and the current language joins the target, stored in the preferences |
| `0x1ed16e4` | `TagString::parse` (Thai word breaking if the language is 11) | `bl getCurrentLanguageEnum` | `bl getTargetLanguageEnum` (`0x11be9ec`) |
| `0x11d7214` to `0x11d722f` | added code | zeros | `column_fr` (7 instructions) |

**Why the client never crashes in French.**
1. **The `abort` of lock 3 is lifted for French only.** `getTextLangIndex` is the only function that turns the language into a column. Its two callers are `TextManager::loadCsv` (dictionaries and `text_local.csv`) and `loadCsvList(string)`. The other reads of the language that were reread lead to no `abort`:
   - the font (`UserFontSetting::getActiveFont`: Arial for Thai, Rodin otherwise);
   - the images (`fr_<name>`, otherwise `en_<name>`);
   - Thai word breaking (`TagString::parse`).
   
   The other readers of the suffix ("fr") were not reread one by one: the `Accept-Language` header, `StringLabelList`, `VideoTutorialScene`, the `LoginScene` statistic. Seen on the emulator: a whole session in French without a crash (title, home, menus, settings, unit pages, battle, gifts, language screen).
2. **A line without a seventh value gives English.** Read in `TextManager::loadCsv` (`0x1ed7900`):
   - the key is cut by `strtok`, but the values are searched `^` after `^` (`memchr`);
   - when a `^` is missing, the search restarts from the start of the value: the value of index k of a line with n values is v[k mod n];
   - a line with six values (dictionary from a server without X13) therefore gives English for index 6; an empty cell gives an empty text, without shifting the following ones.
   - **Seen on the emulator**: file removed from the server, the client still in French shows the English of the dictionaries.
3. **The APK's `text_local.csv` always has seven values.** 70 of its lines have only five values: without the seventh, index 6 would have given the second value (Thai).
4. **The server offers `fr` only if it serves the column** (X13), and it checks the templates of each text (`%d`, `<br>`…) against English.

**`TagString::parse` and the frozen current language** (open point of B1, § 8.6):
- `TagString::parse` reads the language only to break Thai words. With the frozen language, a switch from Thai to French would have applied this breaking to the French text, and a switch to Thai would not have applied it. Fixed: it reads the target language.
- The current language itself joins the target at the first login after a change.
- **Seen on the emulator**: after each change (English, Spanish, French), `keycurrent_langugage` holds the new language from login on.
- **Deduced from the code, not recorded**: `createVersionTag` reads only `isLanguageChanged`. The client should therefore no longer announce version 0 of all tables on later launches. The requests were not captured.
- **Not seen**: the effect of Thai word breaking (Thai was not chosen).

### 8.8 Tests on the emulator, batch B3 (2026-11-13)

**Conditions**:
- as in § 8.4: AVD `bf-test`, stack `bf-essai` (image of the working tree, copy of the `bf-dev` volumes, game on 9970);
- bundle `langue-fr-2026-11-13` imported through the stack's admin (Overlay › Import `client_texts.json`, then restart), `languageCheck.php` at `"fr":1`;
- account "Ada"; units 830378 (Dizzy) and 50757 (Krantz) given through the admin for test 3.

Screenshots: `data/emu/screens/langue-b3-*.png`. Server log: `data/emu/langue-b3-bfserver.txt`. Tools: a working directory outside the repository.

| # | Test | Result | Screenshots |
|---|---|---|---|
| 0 | Unpatched client, first test (dictionary versions around one million) | **The game was killed by the system** (`lowmemorykiller`: 2.8 GiB). It happened right after the two parts of `F_RESOURCE_MST`, before the first dictionary. Cause: the purge loop of `DictionaryFileUpdateCheck` (X13, "A dictionary's version stays close…"). Fixed server side, then replayed (test 1) | — |
| 1 | Unpatched client `bf-accounts-10-0-2-2-9970` (`920cec7b…`), server with the bundle | Redownload: "Downloading… 100 % (2/2)", then 103 `dictionary download` in the log. Login, daily wheel, home, unit page ("Pikeman Lance", "Earth Spirit's Power", "Flash Gale"), battle "Garden of Elgifs" on AUTO until `MissionEnd`, "Quest Clear Reward". All in English, no crash | `N4-apres-titre`, `N6-suite`, `N8-accueil`, `N10-fiche`, `N17-combat-auto`, `N19` |
| 2 | Patched client `bf-accounts-language-10-0-2-2-9970` (`728a011e…`), phone in `fr-FR`, setting cleared | Stored setting `6`/`6`. Title: "Conditions d'utilisation". Home: "L'énergie est pleine". Settings: "Réglages", "Son", "Volume musique", "Qualité Graphique", "Effets de combat", "Afficher détails de Brave Burst", "Sélectionner une équipe", "Réglage de langue". Language screen in French | `F1-fr-titre`, `F2-fr-apres-titre`, `F3-fr-accueil`, `F5-fr-options`, `F6-fr-options2`, `F8-fr-options4`, `L1-fr-ecran-langue` |
| 3 | Unit pages with the forum texts | 50757: "Krantz Héros glorieux", leader skill "Décret des cinq lumières" and its text, BB "Décret céleste d'hirondelle", "Niv.1", "Vide". 830378 "Dizzy": leader skill "Vierge du destin triple visage", whose text shows "+80 % à l'ATT et PV max. +30 % au taux de coup critique…". The forum wrote "+60 %"; the game's English says "80% boost to Atk, max HP, 30% boost to critical hit rate…": **numbers replaced**. Its BB "Brise-crâne" has its description in English (different structure) | `U3-fr-fiche-a`, `U4-fr-fiche-b`, `U6-dizzy-chef-80` |
| 4 | Options: French offered, then English, Spanish, French | In French, "English" takes the place of French (`L1`). English chosen, confirmation "…to Anglais?", relaunch in English. The screen then shows **French enabled**, Italiano, Deutsch and русский greyed out (`L9`). Then Español: relaunch in Spanish ("Tareas del día"). Then Français ("…a Francés?"): relaunch in French. Setting stored each time target = current after login (`3/3`, `9/9`, `6/6`) | `L4-fr-confirmation-anglais`, `L7-en-apres-titre`, `L9-en-ecran-langue`, `L12-es-apres-titre`, `L14-es-ecran-langue`, `L15-es-confirmation-fr`, `L17-fr-retour` |
| 5 | Battle, unit list, gifts, in French | List "Toutes les unités", "Trier". "Year-End Bonus Day 3": "Énergie", "Combats", "Groupe1", "Aucun", "Auto Battle Activé", "PV: 100%", until `MissionEnd` (log), then "Récompense de quête terminée", "Zel obtenu", "Karma obtenu", "EXP obtenue". Presents box: "Médailles de bravoure x120", "30j" | `U2-fr-liste`, `B3-fr-depart`, `B4-fr-combat`, `B8-fr-resultat`, `G2-fr-boite-cadeaux` |
| 6 | Without the bundle (Overlay › `server/client_texts.json` › Delete, restart) | `languageCheck.php`: `"fr":0`. The client still in French (`6/6`) launches without a crash: the title stays in French (the APK's `text_local.csv`), the dictionary texts switch to English ("Energy is full.", "Settings", "Language Setting"). After switching to English, **French greyed out**; touching it does nothing. The client went back to its original dictionaries without redownloading anything: it had kept them | `S1-fr-sans-lot-titre`, `S2-fr-sans-lot-apres-titre`, `S5-fr-sans-lot-bloc`, `S6-fr-sans-lot-ecran`, `S9-touche-francais-sans-lot` |
| 7 | Logs | `adb logcat` cleared before tests 1, 2 and 6, reread at the end of each: no "Fatal signal". The game closed only at the language confirmations, a closing intended by the client. Server: no error. Warnings: those of the Summoner's Journal, already there before, and the requested restart | — |

**Not seen**:
- the 5 French images of the APK ("accept" and "close" buttons, caption of the terms): they are used by the terms-of-use and first-launch windows, which an already linked account does not show;
- Thai, Indonesian and Vietnamese;
- a real phone.

**What stays in English when the game is in French** (seen on the screenshots):
- **images with text**, everywhere: menu buttons (Player Info, Links, Settings, Unit Guide, Help, Credits, Account…), Unit menu buttons (View Units, Fusion, Evolve Unit…), "TOUCH SCREEN", "LEADER", "NEW", "Close", "Rewards", "Receive", "Begin Quest", Vortex banner strips;
- **screens and labels the EU did not have, or whose English has changed since 2018**: "Today's Tasks" and its texts, "Clear User Data", "Adjust graphics quality", "Brave Burst Cut Ins", "Item Drops Display Limit", "Spark Number Display", "Display Information Each Turn", "Helper Squad", "Current Squad", "Downloadable Content", "Change Language Display of the Game,", "Favorited", "Total Sparks", "Total Critical Hits", "BC Drop Count", "HC Drop Count", "Expiring in", "Next Lv.", "Unit No.";
- **content without an official French text**: names and texts of quests and dungeons ("Year-End Bonus Day 3", its description), monsters ("Goblin C"), items, almost all units and skills ("Pikeman Lance", "Earth Spirit's Power"), and the discarded forum descriptions (Dizzy's BB);
- **the texts of our server**: daily tasks, gift messages ("Login Bonus Day 4", "Daily Raid Medals").

**End of the test**:
- the game's language setting at `3`/`1`/`3`, as at the start (`gamedata.xml` compared: identical language keys);
- `persist.sys.locale` empty and `system_locales` at `null`, as at the start;
- `bf-accounts-10-0-2-2-9960.apk` reinstalled (`02ce0298…`, checked after a restart); emulator shut down;
- stack `bf-essai` destroyed (`down -v`), test image and APK deleted.

## 9. Shop (`--shop`): batch B5 of the shop

Design: [web/shop.md](web/shop.md#9-the---shop-patch-option-a) § 9 (option a, decisions 8 and 12). Server side: the "#shop" branch (and "#boutique", sent by the APKs built before 2026-12-06) of `TransferCodeIssue`, extension X15, part B5 ([intended-deviations.md](intended-deviations.md)).

### 9.1 What the player sees

- **Menu › Shop › Gems**: the server's shop page (`/bf/web/shop`, batch B3, [web/shop.md](web/shop.md#6-the-player-page) § 6) opens in the game's WebView, like the Account page. **Close** closes it and returns to the Shop menu.
- The rest of the Shop menu does not change: Unit+, Item+, Friend+, Summoner items, bundles.
- A server that does not serve the page (`BF_SHOP=false`, or the C++ server): the message "Password must be 4-12 letters or numbers.", then the Shop menu stays.
- The other paths to the gem shop still lead to `ShopBuyCoinScene`, empty (decision 12): "Insufficient Gems" from bundles and other scenes, pending Google receipt (`ShopTopScene::updateEvent`, byte `+0x338`), missions.

### 9.2 Building the APK

```bash
scripts/tools.sh bash scripts/patch-apk.sh --accounts --language --shop "Brave+Frontier_2.19.6.0_APKPure.apk" 10.0.2.2:9960
scripts/tools.sh bash scripts/patch-apk.sh --accounts --shop "Brave+Frontier_2.19.6.0_APKPure.apk" 192.0.2.42:9960
```

- **Output**: `bf-accounts-shop-<host>.apk`, `bf-accounts-language-shop-<host>.apk` with `--language`, `bf-tls-accounts-…-shop-<host>.apk` with `--tls ca`. Same package, name and key as without the option: the APK installs over the existing one, the data is kept.
- **`--shop` requires `--accounts`** (decision 8): the added code calls `account_handle`, and the page authenticates with the token of the Account page. `patch-apk.sh` rejects the option on its own ("--shop requires --accounts", code 2), and so does `bfpatch.py`.
- **What changes**: `libgame.so` only, the 3 patches of `scripts/shop/patches.json` (276 bytes). No manifest, no asset.
- **Redoing the patches**: `scripts/shop/shop.s`, assembled by the accounts tool (§ 2), **after** `accounts.s` if it has changed (`@requires` directive, § 9.5):
  ```bash
  docker run --rm -v "$PWD:/repo" -w /repo bf-asm:accounts python -I scripts/accounts/assemble.py \
      --source scripts/shop/shop.s --apk "Brave+Frontier_2.19.6.0_APKPure.apk"
  ```

### 9.3 The patches of `libgame.so`

Each address of the plan (static study of batch 111) was re-read in the original lib before writing the code: tools and outputs in a working directory outside the repository (`verif_adresses.py`, `verif2.py` to `verif4.py`, `zones.py`, `out/*.txt`).

| Address | Function | Before | After |
|---|---|---|---|
| `0x1ad6738` (2 instructions) | `ShopTopScene::touchBegan`, object 1 (`buy_coin_btn`, the Gems button) | `mov w1, #0x2c1 ; b 0x1ad6890`: `changeSceneWithSceneID(705)`, then the epilogue | `bl shop_open ; b 0x1ad6898`: the epilogue, which returns 1 (touch handled) |
| `0x27cfbf0` (`.rela.dyn`, entry no. 100,569, offset `0x9656a0` in the file) | vtable of `ShopTopScene` (`_ZTV12ShopTopScene`, `0x27cf8d0`), entry `checkConnectResult` (address point `+0x10`, then `+0x310`) | `R_AARCH64_ABS64` to `GameScene::checkConnectResult` | `R_AARCH64_RELATIVE` to `shop_response` |
| `0x1360090` to `0x1360183` | added code (244 bytes, 61 instructions) | zeros | `shop_open`, `shop_response` |

What was checked:
- **The site**: `touchBegan` keeps `this` in `x19` from its prologue on (`0x1ad66e8`, `mov x19, x0`), without changing it afterwards; the Gems button plays `playOkSe` (`0x1ad6734`) before the site. No branch of the binary targets `0x1ad6738` or `0x1ad673c`: the `tbz` at `0x1ad672c` goes to `0x1ad6740`, the next object. The site has only two instructions before that object: `shop_open` therefore takes `this` from `x19` instead of `x0` (`x0` is lost after `playOkSe`).
- **The vtable**: the formula (address point `+0x10`, entry `+0x310`) does give back the `MenuTopScene` entry of § 3.4 (`0x278c380`). The `ShopTopScene` entry is an `R_AARCH64_ABS64` with no addend to `_ZN9GameScene18checkConnectResultEv`: `ShopTopScene` does not have its own version.
- **The object and the marker** (`+0x34c`):
  - `operator new(0x350)` at `0x1613e64` (`GameScene::getGameScene`, case 700) is the only call of the constructor (through its PLT, `0xc84f20`): no derived class;
  - the constructor (`0x1ad56b4`) writes `+0x338` (byte), `+0x33c` (word), `+0x340` (8 bytes) and `+0x348` (byte); `GameScene` ends at `0x338`;
  - no function of `ShopTopScene` accesses `0x349`…`0x34f`; in `GameScene` and `BaseScene`, the only access at `+0x348` is a vtable entry (`BaseScene::draw`, `ldr x8, [x8, #0x348]` on the vtable);
  - the typeinfo of `ShopTopScene` is used, outside its vtable, only by a `__dynamic_cast` in `DLCManagerComplementor::downloadBundleResourcesViaObjType` (a type test, with no member access).
- **The free area**: another of the 17 Cortex-A53 erratum 843419 areas of `.text` (`0x1360088` to `0x136107c`, 4,084 zero bytes): `b 0x136107c` at `0x136007c` jumps over it, and no other branch reaches it. `--accounts` keeps all of its own (`0x14eb074`), `--language` its own (`0x11d703c`). The area at `0x1013100` must be avoided: the `.text` word at `0x22c334c` reads as a branch into it (`0x1013a74`).

### 9.4 The added code

**`shop_open()`**, called by the Gems button, `this` in `x19`: the copy of `account_request` (§ 3.3), with the password "#shop" (before 2026-12-06: "#boutique", § 10) instead of the empty password.
1. Nothing if a request is already in progress (bit 5 of `+0x170`).
2. `UserInfo::setPassword("#shop")` and `setCodeExpireDate("")`. The string passed by value is a libc++ short string, built on the stack: byte 0 = `0x0a` (5 × 2), the 5 characters, the final zero (for "#boutique": `0x12`, 9 × 2, 9 characters). It does not touch the heap: nothing to free, even if `setPassword` empties it. The layout is the one the game builds itself ("scroll_area" in `ShopTopScene::touchEnded`).
3. The `--accounts` marker (`0x41434354`) at `ShopTopScene+0x34c`, and bit 12 of `+0x170` ("Connecting…" window).
4. `GameScene::accessPhp(new TransferCodeIssueRequest())`: the body reads the password from `UserInfo`, and `4WSu1irc` is "#shop".

**`shop_response(ShopTopScene*) -> bool`**, in place of `GameScene::checkConnectResult` in the vtable of `ShopTopScene`:
- **without marker**: tail call to `GameScene::checkConnectResult`, for the other requests of the menu (`BundleCategoryRefresh`, sent by `updateEvent` when a bundle category expires);
- **with marker**: `account_handle(this, 0x34c)` from `--accounts` (§ 3.3), which clears the marker and bit 12, shows any error through `GameScene::checkConnectResult`, and opens the received address (`http://` or `https://`) in the WebView, 320 × 464, before emptying the expiry date;
- in both cases of the second path, success or rejection, `UserInfo::setPassword("")` then removes "#shop" from `UserInfo`; the result of `account_handle` is returned.

**Network error**: as in § 3.4, the marker and the password stay set as long as no response has arrived; the game resends the same request after "Connection error", OK.

**Why "#shop"** (and "#boutique" before it): the client does not let `#` be typed (`filterText`, mode 4, § 5). No typed password can therefore equal it, and the rule for transfer passwords (4 to 12 letters or digits, `ValidTransferPassword`, the same in the C++: `AccountSecurity.hpp`) rejects it.

### 9.5 Guarantees

Those of § 2 and § 8.2 (original bytes checked before any write, `patches.json` rejected if it no longer matches the SHA-256 of its source, no overlap between patches, including between `--accounts`, `--language`, `--shop`, the host and `--tls`, no branch of the binary to a modified site or to the free area, targets re-read by capstone), plus:
- **`--shop` requires `--accounts`**: rejected by `patch-apk.sh` (code 2), by `bfpatch.py` (at the start, then again in `patch_lib`).
- **The `--accounts` code called is the right one**: the `@requires scripts/accounts/patches.json account_handle` directive of `shop.s` makes `assemble.py` read the address from the `patches.json` of `--accounts`, which must be up to date (SHA-256 of `accounts.s`), and record it in the `requires` field of `scripts/shop/patches.json`. `assemble.py` also checks that no patch of `shop.s` overlaps those of `accounts.s`. When applying, `bfpatch.py` again compares each recorded address with the one in the `patches.json` of `--accounts`: a `accounts.s` reassembled without `shop.s` is rejected ("… expects account_handle at 0x14eb228, …").
- **`assemble.py`** takes the new directive without changing the rest: `--verify` confirms `scripts/accounts/patches.json` (34 patches) and `scripts/language/patches.json` (15 patches) to the byte.
- **Tested** (2026-11-14, a working script outside the repository, `out/construire.log`): `--shop` alone and `--language --shop` rejected by `patch-apk.sh`; `bfpatch.py --shop` without `--accounts` rejected; a `shop.s` modified after assembly, rejected; a changed `account_handle` address in the `patches.json` of `--accounts`, rejected.
- **Without `--shop`, nothing changes.** Fresh builds of 2026-11-14, byte-identical to the APKs in `data/out`: `bf-accounts-language-10-0-2-2-9960` (`1c97188c…`), `bf-accounts-language-192-0-2-42-9960` (`c8004575…`), `bf-accounts-10-0-2-2-9960` (`02ce0298…`), `bf-accounts-192-0-2-42-9960` (`54e6ea06…`), `bf-dev-10-0-2-2-9960` (`aec17d25…`), `bf-tls-10-0-2-2-9443` (`--tls ca --files 10.0.2.2:9961`, `164007d7…`).
- **Reproducible**: two `--accounts --language --shop` builds give the same APK (`708a98fc…` for `10.0.2.2:9975`). `--tls ca --accounts --language --shop` also builds.
- **Re-read in the built APK**: the site, the 61 instructions of the added code and `.rela.dyn` entry no. 100,569 (`R_AARCH64_RELATIVE`, `0x1360130`), disassembled from the APK's `libgame.so` (`relire_apk.py`).

### 9.6 Tests

- **Go**: `TestTransferCodeIssueShopPage` (`internal/gme/handlers/boot`), see X15, part B5, of [intended-deviations.md](intended-deviations.md). `BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...`: green (66 packages); `vet` with no remarks; `gofmt` changes nothing in the touched packages.
- **Over HTTP, on the test stack** (`bf-b5`: image of the tree, tar-stream copy of the `bf-dev` volumes, its eight layers; a working script outside the repository, `b5-http.json`, replayed by `bfdiff` against the stack alone, responses decrypted in `out/http/`): new account, then `TransferCodeIssue` with the password "#boutique":
  - `BF_SHOP` enabled: `iyJH5k6p` = `http://bfserver:8080/bf/web/shop?t=<token>` (the host of the request), empty password; the page opens with this token (200, the test's offer);
  - `BF_SHOP=false`: rejection, command 2 (Retry), "Password must be 4-12 letters or numbers."; `/bf/web/shop` returns 404.
- **Emulator**: seen on 2026-11-14 (§ 9.7).

### 9.7 Tests on the emulator

On 2026-11-14, from 22:34 to 22:47.

**Conditions**:
- AVD `bf-test`, Android 16;
- stack `bf-b5` (a working script outside the repository): image of the working tree, tar-stream copies of the `bf-dev` volumes (database and overlay; `PRAGMA integrity_check`: ok), its eight layers, game on `10.0.2.2:9975`, admin on `127.0.0.1:9195`;
- an offer of the page channel created through the stack's admin (`b5_admin.py`, Playwright): "B5 Zel bag" ("Sac de zel B5"), 5,000 zel for 10 gems, limit 2 per player, always on sale;
- APK `bf-accounts-language-shop-10-0-2-2-9975.apk` (`708a98fc…`), installed over the `bf-dev` APK, data kept; account "Ada" (`u5Tq8Lm2`), game in English (setting `3`/`1`/`3`).

Screenshots: `data/web/screens/b5-ecran-*.png` (outside git); all of them: a working directory outside the repository. Game log: a working script outside the repository (tokens masked).

| # | Test | Result | Screenshots |
|---|---|---|---|
| 1 | Shop menu | Unchanged: Gems, Unit+, Item+, Friend+ (greyed out), Stamp | `05-menu-shop` |
| 2 | Gems | "Connecting…" window, then `TransferCodeIssue: shop page for user u5Tq8Lm2`, `BFWebView: Showing webview: http://10.0.2.2:9975/bf/web/shop?t=<token>`, `GET /bf/web/shop 200`. The page in the WebView: Gems 50, Zel 15,744, Karma 1,559, "B5 Zel bag", "Price: 10 Gems", "2 left for you" | `07-page-boutique` |
| 3 | Buy, then Confirm purchase | `shop.purchase.buy` in the audit log, `Shop: user u5Tq8Lm2 bought offer 1 x1 (page)`, 303 to the offers: "Purchase complete: B5 Zel bag", Gems 40, "1 left for you" | `08-confirmation`, `09-resultat` |
| 4 | The WebView's cross | Back to the Shop menu, intact (the header keeps 50 gems until the next response that carries `team_info`) | `10-retour-menu-shop` |
| 5 | Unit+, Expand, Yes | `ShopUse: unit box 400 -> 420 for 1 gem(s)`; header 39 gems; back to the Shop menu | `13-unit-plus-fait` |
| 6 | Item+, Expand, Yes | `ShopUse: item box 200 -> 220 for 1 gem(s)`; header 38 gems | `16-item-plus-fait` |
| 7 | Gems a second time, then Close on the page (`bfcall://closewebview`) | The page (Gems 38, "1 left for you"), then back to the Shop menu | `17-gems-deuxieme`, `18-close-page` |
| 8 | Home › presents › Present Box | At the top: "5000 Zel — Shop: B5 Zel bag"; Receive: `PresentReceipt: claimed present 174 (type 3, target  x5000)`, zel 15,744 → 20,744 | `21-coffre`, `22-coffre-recu` |
| 9 | Menu › Account | `TransferCodeIssue: account page for user u5Tq8Lm2`, the "Account: Ada" page, "Username: Ada_emu", its Shop button; Close | `24-page-account` |
| 10 | Stack restarted with `BF_SHOP=false`, Shop menu › Gems | "Password must be 4-12 letters or numbers." (`TransferCodeIssue … error`); OK: the Shop menu stays, without going through the gem shop | `27-gems-sans-boutique`, `28-ok-reste-shop` |
| 11 | Stack restarted with `BF_SHOP` enabled, Gems | The page again (Gems 38, Zel 20,744): the session survived the server restarts | `29-gems-apres-relance` |
| 12 | Logs | `adb logcat` cleared at the start: no "Fatal signal". Server: no error; warnings: those of the Summoner's Journal (already there), and the 404 of `/favicon.ico` requested by the WebView | — |

**End of the test**: game language setting `3`/`1`/`3` and `persist.sys.locale` empty, as at the start; `bf-accounts-10-0-2-2-9960.apk` reinstalled (`02ce0298…`, rechecked after a cold boot of the emulator); emulator shut down; stack `bf-b5` destroyed (`down -v`); image `bfserver:b5`, admin password and test APKs deleted (their hashes remain in `out/construire.log`).

**Not seen**: a real phone; the `--shop` client without `--language` (same `libgame.so` patch, built); `--tls ca --shop` (built, not tested); a network error during the Gems button request (response path shared with the Account button, tested in § 6); the C++ server (same rejection as `BF_SHOP=false`, according to its code).

### 9.8 Phone APK

`data/out/bf-accounts-language-shop-192-0-2-42-9960.apk` (`--accounts --language --shop`, to `192.0.2.42:9960`, the `bf-dev` server), built on 2026-11-14, not installed: SHA-256 `526872f300b0026d1203f6ab37f8af88ee41d3675091e12853288a6f700ef5d0`. It differs from the tested APK (to `10.0.2.2:9975`) only by the host. It needs a server that serves "#boutique": the code of this branch in `bf-dev`.

## 10. Contract 2 and the English names (2026-12-06)

The server and the patch sources moved to English names. What a client sees on the wire changes only where it says so; everything a client built before keeps working, with no end date.

### 10.1 Wire

- **Shop password**: the Gems button sends `#shop` (§ 9.4: the libc++ short string is byte 0 = `0x0a` (5 × 2), the 5 characters, the final zero; the instruction count of `shop_open` is unchanged). The server accepts `#shop` and `#boutique` for good: an APK built before 2026-12-06 keeps opening the shop. Like `#boutique`, `#shop` cannot be typed (`#`) and fails the transfer-password rule.
- **Push** (the client of the Gradle project, not this patch): the contract-2 registration `up2|…` and the English categories and tags; `up1` unchanged for good ([push-notifications.md](push-notifications.md) § 3.2 and § 3.4).

### 10.2 Patch sources

The renaming changes no byte of the patched library: `scripts/patch-apk.sh --accounts --language --shop` gave the same `libgame.so` before and after (§ 10.3), apart from the separate `#shop` change.

- **`patches.json` keys**: `patchs` → `patches`, `adresse` → `address`, `libelle` → `label` (the role of a patch), `requiert` → `requires`, `symboles` → `symbols` (with the other inner keys in English). `bfpatch.py` reads only the new keys: the `patches.json` files are versioned with their sources and regenerated together.
- **Directives and substitutions**: `@octets` → `@bytes`, `@requiert` → `@requires`, `{taille:NAME}` → `{size:NAME}`. `assemble.py` still accepts the old spellings, so an older `.s` file still assembles.
- **Symbols**: `compte_ouvrir` → `account_open`, `compte_demander` → `account_request`, `compte_reponse` → `account_response`, `compte_traiter` → `account_handle`, `compte_masquer` → `account_mask`, `rappel_maj` → `reminder_update`, `rappel_oui` → `reminder_yes`, `rappel_reponse` → `reminder_response`, `boutique_ouvrir` → `shop_open`, `boutique_reponse` → `shop_response`, `langue_appareil` → `device_language`, `bouton_langue` → `language_button`, `chaine21` → `string21`, `MARQUE` → `MARK`, `*_TOUCH_FIN` → `*_TOUCH_END`, and the local labels and strings (`t_mdp` → `t_password`, …). The sections above use the new names.
- **Roles** (the `"…"` of each `@site`, `@bytes`, `@reloc`), comments: in English.

### 10.3 Proofs (2026-12-06)

- **Renaming, byte for byte**: `bfpatch.py` with the arguments `patch-apk.sh` passes (`--accounts --language --shop`, host `10.0.2.2:9960`, package `sg.gumi.bravefrontdev`) on the original APK: the APK built from the scripts before the renaming (with only the `scripts/accounts`, `scripts/language`, `scripts/shop` directory names fixed in `bfpatch.py`, which still pointed to their French names) and the one built after are identical, file for file and to the byte (`libgame.so` SHA-256 `bc279810…`). `assemble.py --verify` confirms the three `patches.json`.
- **`#shop`**: the patched `libgame.so` then differs in 11 bytes, all in the five instructions at `0x13600b4` to `0x13600c7` (`movz x8, #0x230a ; movk x8, #0x6873, lsl #16 ; movk x8, #0x706f, lsl #32 ; movk x8, #0, lsl #48 ; mov x9, #0`). Server: `TestTransferCodeIssueShopPage` runs for `#shop` and `#boutique`, and refuses `#Shop`, ` #shop`, `#shop ` and `#shops`.
- **Not done**: the `#shop` APK on the emulator.
