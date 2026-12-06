// "comptes" patch of the Brave Frontier Global 2.19.6.0 client (lib/arm64-v8a/libgame.so,
// SHA-256 076c8ed1…): steps 2 and 3 of player accounts (docs/accounts-client.md).
//
// ARM64 assembly source written for this project. scripts/accounts/assemble.py assembles it with
// keystone, checks each instruction with capstone, reads the original bytes in the lib and
// writes scripts/accounts/patches.json, which scripts/bfpatch.py --accounts applies.
// We call the game's functions (PLT entries or internal functions of the same binary); no
// byte is taken from another modified client.
//
// Directives specific to assemble.py (the rest is keystone assembly):
//   @sym NAME 0xADDRESS       external symbol (PLT entry, function, return point)
//   @site 0xADDRESS "role"   instructions that replace the original code at this address
//   @cave 0xSTART 0xEND "role"  added code (labels usable everywhere in the form {name})
//   @bytes 0xADDRESS "text" "role"  C string replaced by another one of the same length
//   @reloc 0xADDRESS {name} SYMBOL "role"  .rela.dyn R_AARCH64_ABS64 entry to SYMBOL (checked)
//                            -> R_AARCH64_RELATIVE to {name}
// In the instructions: {NAME} = address, {page:NAME} = 4 KiB page, {lo12:NAME} = low 12 bits,
// {size:NAME} = length of the .asciz string of label NAME, without the final zero.
// No conditional branch to a distant symbol (range ±1 MiB): keystone does not
// report the overflow; assemble.py checks every target.

// ---------------------------------------------------------------- game symbols (PLT)
@sym CHANGE_SCENE_BOOL  0xc52860   // GameScene::changeSceneWithSceneID(int, bool)
@sym OPERATOR_NEW       0xc4dbb0   // operator new(unsigned long)
@sym MEMCMP             0xc1dce0   // memcmp
@sym USERINFO_SHARED    0xc164c0   // UserInfo::shared()
@sym SET_PASSWORD       0xc20a90   // UserInfo::setPassword(std::string)
@sym SET_CODE_EXPIRE    0xc2f2b0   // UserInfo::setCodeExpireDate(std::string)
@sym TCI_REQUEST_CTOR   0xc767a0   // TransferCodeIssueRequest::TransferCodeIssueRequest()
@sym ACCESS_PHP         0xc38b60   // GameScene::accessPhp(RequestData*)
@sym PUSH_WEBVIEW       0xc0ddc0   // GameScene::pushWebViewScene(url, w, h, caption, frohunId, frohunInfo, gachaInfo, bool ×5)
@sym SET_INPUT_FLAG     0xc64ef0   // cocos2d::extension::CCEditBox::setInputFlag(EditBoxInputFlag)
@sym CHANGE_STRING      0xc2a5b0   // StringLabelList::changeString(std::string, bool)
@sym CHANGE_CONFIRM     0xc4acb0   // GameScene::changeConfirmScene(int, std::string const&): Yes/No window
@sym IS_TUTO_PLAYING    0xc13c80   // UserInfo::isTutoPlaying()
// internal functions (no PLT entry)
@sym CHECK_CONNECT      0x1615e30  // GameScene::checkConnectResult(): shows the error, if any, returns !error
@sym HOME_UPDATE_EVENT  0x16f0a70  // HomeScene2::updateEvent()
@sym HOME_CONFIRM_YES   0x16f5e04  // HomeScene2::confirmAnswerYes(int)
@sym HOME_CHECK_CONNECT 0x16f3388  // HomeScene2::checkConnectResult()
// return points
@sym TITLE_TOUCH_END    0x1b87a24  // TitleScene::touchBegan: common epilogue
@sym INPUT_TOUCH_END   0x1b8cbec  // TitleTransferCodeInputScene::touchBegan: common epilogue

// ---------------------------------------------------------------- title screen
// "support" button (touch object 11): instead of gumi's support page, the transfer input
// screen (scene 31, TitleTransferCodeInputScene), unreachable in the original.
// x19 = the TitleScene; playOkSe has just been played. Replaces SaveData::shared(),
// loadSupportURL() and the start of the address test.
@site 0x1b87c60 "TitleScene::touchBegan: support button -> transfer input (scene 31)"
    mov  x0, x19
    mov  w1, #31
    mov  w2, wzr
    bl   {CHANGE_SCENE_BOOL}
    b    {TITLE_TOUCH_END}

// Back (object 0x67): the original opens TitleInfoScene (scene 34), from which this screen was
// probably called in the past; we return to the title screen (scene 30), from which it is called here.
@site 0x1b8cb04 "TitleTransferCodeInputScene::touchBegan: Back -> title screen (scene 30)"
    mov  x0, x19
    mov  w1, #30
    mov  w2, wzr
    bl   {CHANGE_SCENE_BOOL}
    b    {INPUT_TOUCH_END}

// ---------------------------------------------------------------- input fields
// Both fields are created twice: setLayoutControl then onSceneVisible (which replaces them).
// Transfer ID (+0x370): 16 characters (username of 3 to 16, numeric code of 10), single-line
// text keyboard (mode 6, TYPE_CLASS_TEXT) without suggestions (flag 1, Sensitive:
// TYPE_TEXT_FLAG_NO_SUGGESTIONS). setInputFlag takes the place of setReturnType(0): the default
// return type of CCEditBox is already 0 (seen on the emulator: inputType 0x80001, imeOptions
// IME_ACTION_DONE as before; password: inputType 0x81).
@site 0x1b8b1fc "setLayoutControl: Transfer ID, 16 characters"
    mov  w1, #16
@site 0x1b8b208 "setLayoutControl: Transfer ID, setInputFlag(1) (no suggestions)"
    mov  w1, #1
    bl   {SET_INPUT_FLAG}
@site 0x1b8b214 "setLayoutControl: Transfer ID, text keyboard (mode 6)"
    mov  w1, #6
// Password (+0x388): 32 characters, masked in the Android input box (flag 0,
// Password: TYPE_TEXT_VARIATION_PASSWORD); w1 is already 0.
@site 0x1b8b670 "setLayoutControl: password, 32 characters"
    mov  w1, #32
@site 0x1b8b680 "setLayoutControl: password, setInputFlag(0) (masked)"
    bl   {SET_INPUT_FLAG}
@site 0x1b8c838 "onSceneVisible: Transfer ID, 16 characters"
    mov  w1, #16
@site 0x1b8c844 "onSceneVisible: Transfer ID, setInputFlag(1) (no suggestions)"
    mov  w1, #1
    bl   {SET_INPUT_FLAG}
@site 0x1b8c850 "onSceneVisible: Transfer ID, text keyboard (mode 6)"
    mov  w1, #6
@site 0x1b8c8e0 "onSceneVisible: password, 32 characters"
    mov  w1, #32
@site 0x1b8c8f0 "onSceneVisible: password, setInputFlag(0) (masked)"
    bl   {SET_INPUT_FLAG}
// Filter of each keystroke: TextInputUtils::filterText(text, length, 4). Mode 4 keeps
// letters, digits, '_', '-' and the ASCII symbols, except " # ' * , < > \ (the client writes the
// JSON of requests without escaping); it truncates to the given length.
@site 0x1b8c184 "editBoxTextChanged: Transfer ID filter at 16 characters"
    mov  w1, #16
@site 0x1b8c3b8 "editBoxTextChanged: password filter at 32 characters"
    mov  w1, #32
// The label shown under the password field (+0x398) shows the typed text: masked with
// '*' (account_mask), at each keystroke and on validation.
@site 0x1b8c508 "editBoxTextChanged: password shown masked"
    bl   {account_mask}
@site 0x1b8c720 "editBoxReturn: password shown masked"
    bl   {account_mask}
// Texts: the TRANSFER_CODE_INPUT_* keys are in no table loaded by TextManager
// (downloaded sgtext dictionaries and the APK's text_local.csv): the original would show the
// keys. Each call to GameScene::getText of these screens receives our text, in English like the
// game; getText returns its argument as is when the table does not know it. The keys stay
// intact (TRANSFER_CODE_INPUT_CODE and _PASSWORD are also used by OptionTransferCodeInputScene).
@site 0x1b8b04c "setLayoutControl: first field label “Username or Transfer ID”"
    adrp x1, {page:label}
    add  x1, x1, #{lo12:label}
@site 0x1b8b4c8 "setLayoutControl: password label “Password”"
    adrp x1, {page:t_password}
    add  x1, x1, #{lo12:t_password}
@site 0x1b8cc6c "touchBegan: error, empty first field"
    adrp x1, {page:t_empty_id}
    mov  w8, #1
    add  x1, x1, #{lo12:t_empty_id}
@site 0x1b8cce0 "touchBegan: error, empty password"
    adrp x1, {page:t_empty_password}
    mov  w8, #1
    add  x1, x1, #{lo12:t_empty_password}
@site 0x1b89ee8 "TitleTransferCodeConfirmScene::setLayoutControl: confirmation text"
    adrp x1, {page:t_confirm}
    add  x1, x1, #{lo12:t_confirm}
@site 0x1b8a024 "TitleTransferCodeConfirmScene::setLayoutControl: title of the account frame"
    adrp x1, {page:t_account}
    add  x1, x1, #{lo12:t_account}
@site 0x1b8d3c4 "TitleTransferCodeRequestScene::setLayoutControl: transfer done"
    adrp x1, {page:t_done}
    add  x1, x1, #{lo12:t_done}
// After a Transfer rejection (notice -4000) or notice 350, the original goes to scene 866
// (OptionTransferCodeInputScene, the input screen of the menu, outside a game): back to the
// title input (scene 31), as TitleTransferCodeConfirmScene already does.
@site 0x1b8d83c "TitleTransferCodeRequestScene::noticeOK: back to the title input (31, not 866)"
    mov  w1, #31

// ---------------------------------------------------------------- Transfer request
// Ma5GnU0H: the original puts CommonUtils::getDeviceID() there, a tail call to
// getDeviceAdvertisingID, i.e. the advertising id that 6K7LToCD already carries. On a
// phone whose advertising id is deleted (all zeros), a Transfer without a
// session (fresh install) then had nothing to reserve the device with, and the server
// rejected it. We put altvid there (Utils::getDeviceAltVid, same convention: string returned through
// x8, no argument), the install id that the next login also sends
// ("altvid"): the server reserves the device by it (docs/accounts.md § 2.6).
@sym GET_ALTVID         0xf2ef98   // Utils::getDeviceAltVid() (internal function)
@site 0x13adca0 "TransferRequest::createBody: Ma5GnU0H = altvid (instead of getDeviceID)"
    bl   {GET_ALTVID}

// ---------------------------------------------------------------- menu: Google Play -> Account
// The button (touch object 0x2717) stays in the same place; its textures change name (see
// @bytes below) and its action opens the Account page. isUserAuthenticated (Google Play
// Games) is no longer called: its result was not used. Whether the button is shown still depends
// on DefineMst::getVerifyFlg() != 1, like the other buttons of this row.
@site 0x175059c "MenuTopScene::setLayoutControl: no more call to GCHandler::isUserAuthenticated"
    nop
@site 0x1751448 "MenuTopScene::touchBegan: Account button -> account_open"
    mov  x0, x19
    bl   {account_open}
    nop
@bytes 0x23533d7 "menu_bf_account_btn1.png" "button texture (instead of menu_googleplay_btn1.png)"
@bytes 0x23533f0 "menu_bf_account_btn2.png" "pressed button texture (instead of menu_googleplay_btn2.png)"
// The response arrives through GameScene::update -> this->checkConnectResult() (vtable +0x310), then
// exitSceneConnect(). MenuTopScene has no version of its own: its vtable entry points to
// GameScene::checkConnectResult. We make it point to account_response, for MenuTopScene only.
@reloc 0x278c380 {account_response} _ZN9GameScene18checkConnectResultEv "vtable of MenuTopScene: checkConnectResult -> account_response"

// ---------------------------------------------------------------- home: "Secure your account?"
// Step 3. The Go server puts "1" in iyJH5k6p (UserInfo::m_codeExpireDate, which the original
// client stores without ever reading it) of the Initialize and UserInfo responses of a player without
// a username (docs/accounts.md, § 2.5). The home screen (HomeScene2, scenes 40 and 41) then opens a
// native Yes/No window, once per session: Yes opens the Account page like the menu button,
// No closes it. Three entries of the vtable of HomeScene2 (0x2783148), nothing else:
//   +0x3a8 updateEvent, called by GameScene::update on each frame outside a request;
//   +0x350 confirmAnswerYes(int), called by ConfirmScene::touchBegan for Yes;
//   +0x310 checkConnectResult, called by GameScene::update when a response arrives.
// No goes through HomeScene2::confirmAnswerNo(int), unchanged: it ignores our id
// (it only knows 0x13, 0x14 and 0x2714), then ConfirmScene withdraws.
@reloc 0x2783500 {reminder_update} _ZN10HomeScene211updateEventEv "vtable of HomeScene2: updateEvent -> reminder_update"
@reloc 0x27834a8 {reminder_yes} _ZN10HomeScene216confirmAnswerYesEi "vtable of HomeScene2: confirmAnswerYes -> reminder_yes"
@reloc 0x2783468 {reminder_response} _ZN10HomeScene218checkConnectResultEv "vtable of HomeScene2: checkConnectResult -> reminder_response"

// ---------------------------------------------------------------- added code
// Slot: zero padding of a Cortex-A53 erratum 843419 fix section,
// inserted by the linker (lld): at 0x14eb068, "b 0x14ec068" jumps over it,
// then a two-instruction fix; from 0x14eb074 to 0x14ec068 (next function,
// CampaignFieldInterruptScene::updateEvent), 4,084 zero bytes that nothing reaches.
//
// State, with no global variable and no modified ELF header: three 32-bit words in padding
// bytes (alignment), which the game's code neither reads nor writes.
// - MARK (0x41434354): "an Account request of this scene is waiting for its response".
//   - MenuTopScene, at +0x34c. The object is 0x350 bytes (operator new(0x350) in
//     GameScene::getGameScene); its last members are +0x340 (Google Play button) and +0x348
//     (one byte); no function of MenuTopScene accesses 0x349..0x34f.
//   - HomeScene2, at +0x52c. The object is 0x610 bytes; its last own member is an integer
//     at +0x528 (zeroed by the constructor), followed at +0x530 by an InteractiveBannerUserInterface
//     aligned on 8 (pointers) that runs to the end; no function of HomeScene2 accesses
//     0x52c..0x52f.
// - VU (0x56555052): "the home window was shown during this session", at +0x2dc
//   of the UserInfo object (UserInfo::shared, created once per process, 0x2e0 bytes). Its
//   last member is byte +0x2d8; no function of UserInfo, nor any access that follows a
//   call to UserInfo::shared, touches 0x2d9..0x2df. A new process (restart of
//   the app) has a new object: the window comes back.
// operator new does not zero the memory: a value equal by chance (1 chance in 2^32)
// would skip the window for a session, or tie a response to an Account request, which stays
// without effect without an expiry date that starts with http.
@cave 0x14eb080 0x14ec068 "added code: Account button, home screen window, response, password masking"

// account_open(MenuTopScene* x0): called by the Account button.
account_open:
    mov  w1, #0x34c                 // offset of the MARK in MenuTopScene
// account_request(GameScene* x0, w1 = offset of the MARK in the scene): empties the
// password and the expiry date of UserInfo, then sends a TransferCodeIssueRequest: without a
// password, the server answers with the address of the Account page in the expiry date
// (docs/accounts.md, § 2.1).
account_request:
    stp  x29, x30, [sp, #-0x40]!
    mov  x29, sp
    stp  x19, x20, [sp, #0x10]
    str  x21, [sp, #0x38]
    mov  x19, x0
    mov  w21, w1                    // x21: offset of the MARK
    ldr  w8, [x19, #0x170]          // GameScene flags
    tbnz w8, #5, arq_end             // bit 5: a request is already in progress
    bl   {USERINFO_SHARED}
    mov  x20, x0
    stp  xzr, xzr, [sp, #0x20]      // empty std::string (libc++: short form, size 0)
    str  xzr, [sp, #0x30]
    mov  x0, x20
    add  x1, sp, #0x20              // by-value parameter: address of the temporary
    bl   {SET_PASSWORD}             // UserInfo::setPassword("")
    mov  x0, x20
    add  x1, sp, #0x20
    bl   {SET_CODE_EXPIRE}          // UserInfo::setCodeExpireDate("")
    movz w8, #0x4354                // MARK
    movk w8, #0x4143, lsl #16
    str  w8, [x19, x21]
    ldr  w8, [x19, #0x170]
    orr  w8, w8, #0x1000            // bit 12: "connection" window during the request
    str  w8, [x19, #0x170]          // (like OptionTransferCodeIssueRequestScene::initConnect)
    mov  x0, #0x20
    bl   {OPERATOR_NEW}             // sizeof(TransferCodeIssueRequest)
    mov  x20, x0
    bl   {TCI_REQUEST_CTOR}
    mov  x0, x19
    mov  x1, x20
    bl   {ACCESS_PHP}               // the request now belongs to the HTTP connector
arq_end:
    ldr  x21, [sp, #0x38]
    ldp  x19, x20, [sp, #0x10]
    ldp  x29, x30, [sp], #0x40
    ret

// reminder_update(HomeScene2* x0): updateEvent entry of the vtable of HomeScene2. First
// HomeScene2::updateEvent, as is: the game's windows (daily login, campaigns…)
// come first. Then, if everything is met, the "Secure your account?" window:
// - not yet shown in this session (VU);
// - the server's signal: m_codeExpireDate is "1";
// - no tutorial in progress (UserInfo::isTutoPlaying);
// - the home screen at rest: no scene change or withdrawal (bits 1 and 2 of +0x170, next
//   scene at +0x1b0), no request (bits 5 and 12), and isTouchEnable(), the test with which
//   HomeScene2::updateEvent starts (false while another window is open).
// Otherwise, nothing: the attempt resumes on the next frame, and without a signal there is never a window.
reminder_update:
    stp  x29, x30, [sp, #-0x40]!
    mov  x29, sp
    stp  x19, x20, [sp, #0x10]
    mov  x19, x0
    bl   {HOME_UPDATE_EVENT}
    bl   {USERINFO_SHARED}
    mov  x20, x0
    ldr  w8, [x20, #0x2dc]
    movz w9, #0x5052                // VU
    movk w9, #0x5655, lsl #16
    cmp  w8, w9
    b.eq ru_end                     // already shown in this session
    ldrb w8, [x20, #0x138]          // m_codeExpireDate, libc++ short form:
    cmp  w8, #2                     //   byte 0 = size × 2: one character,
    b.ne ru_end
    ldrb w8, [x20, #0x139]          //   then the characters: "1"
    cmp  w8, #0x31
    b.ne ru_end
    ldr  w8, [x19, #0x170]
    mov  w9, #0x1026                // bits 1, 2, 5 and 12
    tst  w8, w9
    b.ne ru_end
    ldr  x8, [x19, #0x1b0]
    cbnz x8, ru_end
    mov  x0, x20
    bl   {IS_TUTO_PLAYING}
    tbnz w0, #0, ru_end
    ldr  x8, [x19]
    mov  x0, x19
    ldr  x8, [x8, #0x2f0]           // GameScene::isTouchEnable(), through the vtable like updateEvent
    blr  x8
    tbz  w0, #0, ru_end
    movz w8, #0x5052                // VU: once per session, set before opening
    movk w8, #0x5655, lsl #16
    str  w8, [x20, #0x2dc]
    // The text: a libc++ std::string in long form, on the stack, that points to our
    // string (capacity rounded to 16 with bit 0, size, address), like the one libc++
    // builds. changeConfirmScene receives it by const reference and copies it: it is
    // neither modified nor freed.
    adr  x9, t_reminder
    mov  x10, #{size:t_reminder}
    add  x8, x10, #0x10
    and  x8, x8, #0xfffffffffffffff0
    orr  x8, x8, #1
    stp  x8, x10, [sp, #0x20]
    str  x9, [sp, #0x30]
    mov  x0, x19
    mov  w1, #0x4153                // id of the window (reminder_yes)
    add  x2, sp, #0x20
    bl   {CHANGE_CONFIRM}           // ConfirmScene pushed on the home screen
ru_end:
    ldp  x19, x20, [sp, #0x10]
    ldp  x29, x30, [sp], #0x40
    ret

// reminder_yes(HomeScene2* x0, int w1): confirmAnswerYes entry of the vtable of HomeScene2,
// called by ConfirmScene::touchBegan (Yes) before it withdraws. Our window: the Account
// page, by the same path as the menu button (the MARK at +0x52c). The others:
// HomeScene2::confirmAnswerYes, tail call.
reminder_yes:
    mov  w9, #0x4153
    cmp  w1, w9
    b.eq ry_page
    b    {HOME_CONFIRM_YES}
ry_page:
    mov  w1, #0x52c
    b    account_request

// account_response(MenuTopScene* x0) -> bool: checkConnectResult entry of the vtable of
// MenuTopScene. Without MARK: GameScene::checkConnectResult, like the original (other requests
// made from the menu, for example the energy refill). With MARK: account_handle.
account_response:
    ldr  w9, [x0, #0x34c]
    movz w10, #0x4354
    movk w10, #0x4143, lsl #16
    cmp  w9, w10
    b.eq ars_menu
    b    {CHECK_CONNECT}            // tail call, x0 unchanged
ars_menu:
    mov  w1, #0x34c
    b    account_handle

// reminder_response(HomeScene2* x0) -> bool: checkConnectResult entry of the vtable of
// HomeScene2. Without MARK: HomeScene2::checkConnectResult (requests of the home screen). With
// MARK: the response to the request sent by reminder_yes. HomeScene2::checkConnectResult
// does not show the errors of the requests it does not know: account_handle calls
// GameScene::checkConnectResult, which shows them.
reminder_response:
    ldr  w9, [x0, #0x52c]
    movz w10, #0x4354
    movk w10, #0x4143, lsl #16
    cmp  w9, w10
    b.eq rr_home
    b    {HOME_CHECK_CONNECT}       // tail call, x0 unchanged
rr_home:
    mov  w1, #0x52c
// account_handle(GameScene* x0, w1 = offset of the MARK) -> bool: the response to
// account_request. Error: the usual message (checkResponseMessage), nothing else. Success:
// if the expiry date starts with http:// or https://, it is opened in the game's WebView
// (320 x 464, like the Credits), with no added parameter or caption, then emptied.
account_handle:
    sub  sp, sp, #0x90
    stp  x29, x30, [sp, #0x50]
    add  x29, sp, #0x50
    stp  x19, x20, [sp, #0x60]
    stp  x21, x22, [sp, #0x70]
    stp  x23, x24, [sp, #0x80]
    mov  x19, x0
    mov  w8, w1
    str  wzr, [x19, x8]             // MARK consumed
    ldr  w8, [x19, #0x170]
    and  w8, w8, #0xffffefff        // bit 12 back to its state before the request (initConnect clears it)
    str  w8, [x19, #0x170]
    mov  x0, x19
    bl   {CHECK_CONNECT}
    and  w21, w0, #1                // result returned to the caller
    cbz  w21, ah_end                // error: already shown
    bl   {USERINFO_SHARED}
    add  x20, x0, #0x138            // UserInfo::m_codeExpireDate (std::string, libc++)
    ldrb w8, [x20]
    tbnz w8, #0, ah_long
    lsr  x22, x8, #1                // short form: size = byte 0 / 2, data at +1
    add  x23, x20, #1
    b    ah_test
ah_long:
    ldr  x22, [x20, #8]             // long form: size at +8, data at +0x10
    ldr  x23, [x20, #0x10]
ah_test:
    cmp  x22, #7
    b.lo ah_end
    mov  x0, x23
    adr  x1, s_http
    mov  x2, #7
    bl   {MEMCMP}
    cbz  w0, ah_open
    cmp  x22, #8
    b.lo ah_end
    mov  x0, x23
    adr  x1, s_https
    mov  x2, #8
    bl   {MEMCMP}
    cbnz w0, ah_end
ah_open:
    // Empty caption: no image above the page (it has its own title). A caption
    // goes through BaseScene::requestFile, which downloads any image missing from the
    // downloaded files without looking at the APK's assets; an empty string is not requested.
    stp  xzr, xzr, [sp, #0x30]      // empty std::string: caption, frohunId, frohunInfo, gachaInfo
    str  xzr, [sp, #0x40]
    strb wzr, [sp]                  // stack: non-transparent background (ignored without parameters)
    strb wzr, [sp, #8]              //        WebViewScene (not NoticeDetailScene)
    mov  w8, #1
    strb w8, [sp, #0x10]            //        WebViewScene::setUrl(url, true)
    mov  x0, x19
    mov  x1, x20                    // the URL: the UserInfo string, emptied after the call
    add  x2, sp, #0x30
    add  x3, sp, #0x30
    add  x4, sp, #0x30
    add  x5, sp, #0x30
    mov  w6, wzr                    // setCaptionImgName("", false)
    mov  w7, wzr                    // no friendId or os added to the URL
    movz w8, #0x43a0, lsl #16       // 320.0f
    fmov s0, w8
    movz w8, #0x43e8, lsl #16       // 464.0f
    fmov s1, w8
    bl   {PUSH_WEBVIEW}
    bl   {USERINFO_SHARED}
    add  x1, sp, #0x30
    bl   {SET_CODE_EXPIRE}          // UserInfo::setCodeExpireDate(""): the URL and its token
ah_end:
    mov  w0, w21
    ldp  x23, x24, [sp, #0x80]
    ldp  x21, x22, [sp, #0x70]
    ldp  x19, x20, [sp, #0x60]
    ldp  x29, x30, [sp, #0x50]
    add  sp, sp, #0x90
    ret

// account_mask(StringLabelList* x0, std::string* x1, bool w2): replaces each byte of the
// string (a temporary copy of the typed text, destroyed by the caller) with '*', then
// StringLabelList::changeString(x0, x1, w2).
account_mask:
    ldrb w9, [x1]
    tbnz w9, #0, am_long
    lsr  x10, x9, #1
    add  x11, x1, #1
    b    am_loop
am_long:
    ldr  x10, [x1, #8]
    ldr  x11, [x1, #0x10]
am_loop:
    cbz  x10, am_end
    mov  w12, #0x2a                 // '*'
    strb w12, [x11], #1
    sub  x10, x10, #1
    b    am_loop
am_end:
    b    {CHANGE_STRING}            // tail call, x0, x1 and w2 unchanged

// strings (after the code: each instruction is 4 bytes); <br> and <center>: game tags
label:
    .asciz "Username or Transfer ID"
t_password:
    .asciz "Password"
t_empty_id:
    .asciz "<center>Enter your username or Transfer ID."
t_empty_password:
    .asciz "<center>Enter your password."
t_confirm:
    .asciz "Transfer the account below to this device?<br>Do not play on your previous device during the transfer."
t_account:
    .asciz "Account to transfer"
t_done:
    .asciz "Transfer complete.<br><br>Please restart the app to play this account on this device."
s_http:
    .asciz "http://"
s_https:
    .asciz "https://"
// the home window (step 3); <center>: centred title, like the game's windows
t_reminder:
    .asciz "<center>Secure your account?</center><br><br>Choose a username and password so you can get it back on a new phone later."
