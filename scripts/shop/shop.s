// "shop" patch of the Brave Frontier Global 2.19.6.0 client (lib/arm64-v8a/libgame.so,
// SHA-256 076c8ed1…): batch B5 of the shop (docs/web/shop.md § 9, option a;
// docs/accounts-client.md § 9). The Gems button of the Shop menu (ShopTopScene, scene 700) opens the
// server's shop page in the game's WebView, instead of the Google Play gem
// shop (ShopBuyCoinScene, scene 705), empty on a private server.
//
// Same path as the Account button of --accounts: a TransferCodeIssueRequest, but with the
// password "#shop" (the client cannot type "#" in a field: filterText, mode 4,
// docs/accounts-client.md § 5); the APKs built before 2026-12-06 send "#boutique", which the
// server keeps accepting. The Go server answers it with the address of the shop page,
// <base>/bf/web/shop?t=<token>, in the expiry date (iyJH5k6p), and account_handle of
// --accounts opens it. A server that does not know "#shop" (a Go server older than
// 2026-12-06, the C++ server, or BF_SHOP=false) rejects it like an invalid transfer password: the player sees the message, and the
// Shop menu stays there.
//
// --shop requires --accounts (shared code, and the page token): shop_response calls
// account_handle, whose address is read from scripts/accounts/patches.json (@requires);
// bfpatch.py compares it again when applying both.
//
// ARM64 assembly source written for this project, in the format of scripts/accounts/accounts.s
// (same directives, same tool):
//   docker run --rm -v "$PWD:/repo" -w /repo bf-asm:accounts python -I scripts/accounts/assemble.py \
//       --source scripts/shop/shop.s --apk "Brave+Frontier_2.19.6.0_APKPure.apk"
// writes scripts/shop/patches.json, which scripts/bfpatch.py --shop applies.
// @requires PATH NAME…: address NAME of the code added by another source, read from its
// patches.json (up to date), and recorded in the "requires" field of the written patches.json.

// ---------------------------------------------------------------- game symbols (PLT)
@sym OPERATOR_NEW       0xc4dbb0   // operator new(unsigned long)
@sym USERINFO_SHARED    0xc164c0   // UserInfo::shared()
@sym SET_PASSWORD       0xc20a90   // UserInfo::setPassword(std::string)
@sym SET_CODE_EXPIRE    0xc2f2b0   // UserInfo::setCodeExpireDate(std::string)
@sym TCI_REQUEST_CTOR   0xc767a0   // TransferCodeIssueRequest::TransferCodeIssueRequest()
@sym ACCESS_PHP         0xc38b60   // GameScene::accessPhp(RequestData*)
// internal functions (no PLT entry)
@sym CHECK_CONNECT      0x1615e30  // GameScene::checkConnectResult(): shows the error, if any, returns !error
// return point
@sym SHOP_TOUCH_END     0x1ad6898  // ShopTopScene::touchBegan: common epilogue (returns 1, touch handled)
// code added by --accounts (scripts/accounts/accounts.s)
@requires scripts/accounts/patches.json account_handle

// ---------------------------------------------------------------- Shop menu: Gems -> page
// ShopTopScene::touchBegan (0x1ad66d8): this is in x19 since the prologue (0x1ad66e8,
// "mov x19, x0"), never modified afterwards. Touch object 1 (buy_coin_btn, the Gems button):
// playOkSe has already been played (0x1ad6734); the original does "mov w1, #0x2c1 ; b 0x1ad6890",
// i.e. changeSceneWithSceneID(705), then the epilogue. We call shop_open (which reads this
// in x19), then the same epilogue. No branch targets 0x1ad6738 or 0x1ad673c (the tbz
// at 0x1ad672c goes to 0x1ad6740, the next object).
@site 0x1ad6738 "ShopTopScene::touchBegan: Gems button -> shop_open (instead of scene 705)"
    bl   {shop_open}
    b    {SHOP_TOUCH_END}
// The response arrives through GameScene::update -> this->checkConnectResult() (vtable +0x310), then
// exitSceneConnect(). ShopTopScene has no version of its own: the entry of its vtable
// (_ZTV12ShopTopScene at 0x27cf8d0, address point +0x10, entry +0x310 = 0x27cfbf0; .rela.dyn
// no. 100,569, offset 0x9656a0 in the file) points to GameScene::checkConnectResult. We
// make it point to shop_response, for ShopTopScene only. The other requests of the
// menu (BundleCategoryRefresh of updateEvent) keep GameScene::checkConnectResult.
@reloc 0x27cfbf0 {shop_response} _ZN9GameScene18checkConnectResultEv "vtable of ShopTopScene: checkConnectResult -> shop_response"

// ---------------------------------------------------------------- added code
// Slot: zero padding of a Cortex-A53 erratum 843419 fix section,
// like for --accounts and --language, but another one: at 0x136007c, "b 0x136107c" jumps
// over it, then a two-instruction fix; from 0x1360088 to 0x136107c (4,084 bytes),
// zeros that nothing reaches. --accounts keeps its whole area (0x14eb074), --language its own
// (0x11d703c).
//
// State: the MARK of --accounts (0x41434354), in the alignment padding of ShopTopScene,
// at +0x34c. The object is 0x350 bytes: operator new(0x350) at 0x1613e64 (GameScene::
// getGameScene, case 700), the only call to its constructor, so no derived class. Its own
// members: +0x338 (byte), +0x33c (word), +0x340 (8 bytes), +0x348 (byte), written by the
// constructor (0x1ad56b4); GameScene ends at 0x338. No function of ShopTopScene accesses
// 0x349..0x34f; elsewhere, its typeinfo is only used by a __dynamic_cast (DLCManagerComplementor,
// type test). operator new does not zero the memory: a value equal by chance
// (1 chance in 2^32) would send another response through account_handle, which calls
// GameScene::checkConnectResult anyway and opens nothing without an http expiry date.
@cave 0x1360090 0x136107c "added code: Gems button of the Shop menu -> shop page"

// shop_open(), called by the Gems button, this (ShopTopScene*) in x19: the copy of
// account_request of --accounts, with the password "#shop" instead of the empty password:
// 1. nothing if a request is already in progress (bit 5 of the GameScene flags, +0x170);
// 2. UserInfo::setPassword("#shop") and setCodeExpireDate("");
// 3. MARK at +0x34c, bit 12 at +0x170 ("connection" window);
// 4. GameScene::accessPhp(new TransferCodeIssueRequest()): the body reads the password from
//    UserInfo (4WSu1irc = "#shop").
// setPassword takes its string by value: the caller passes the address of a temporary and
// destroys it afterwards (Itanium ABI). Ours is a libc++ short string (byte 0 = size × 2,
// then the characters and the final zero, no heap): nothing to free, even if setPassword empties it.
shop_open:
    mov  x0, x19                    // the ShopTopScene (x19 of ShopTopScene::touchBegan)
    stp  x29, x30, [sp, #-0x40]!
    mov  x29, sp
    stp  x19, x20, [sp, #0x10]
    mov  x19, x0
    ldr  w8, [x19, #0x170]          // GameScene flags
    tbnz w8, #5, so_end             // bit 5: a request is already in progress
    bl   {USERINFO_SHARED}
    mov  x20, x0
    movz x8, #0x230a                // short std::string "#shop": 0x0a (5 × 2), '#',
    movk x8, #0x6873, lsl #16       //   's', 'h',
    movk x8, #0x706f, lsl #32       //   'o', 'p',
    movk x8, #0, lsl #48            //   the final zero (kept: the code keeps its layout)
    mov  x9, #0
    stp  x8, x9, [sp, #0x20]
    str  xzr, [sp, #0x30]
    mov  x0, x20
    add  x1, sp, #0x20              // by-value parameter: address of the temporary
    bl   {SET_PASSWORD}             // UserInfo::setPassword("#shop")
    stp  xzr, xzr, [sp, #0x20]      // empty std::string (short form, size 0)
    str  xzr, [sp, #0x30]
    mov  x0, x20
    add  x1, sp, #0x20
    bl   {SET_CODE_EXPIRE}          // UserInfo::setCodeExpireDate("")
    movz w8, #0x4354                // MARK, like --accounts
    movk w8, #0x4143, lsl #16
    str  w8, [x19, #0x34c]
    ldr  w8, [x19, #0x170]
    orr  w8, w8, #0x1000            // bit 12: "connection" window during the request
    str  w8, [x19, #0x170]
    mov  x0, #0x20
    bl   {OPERATOR_NEW}             // sizeof(TransferCodeIssueRequest)
    mov  x20, x0
    bl   {TCI_REQUEST_CTOR}
    mov  x0, x19
    mov  x1, x20
    bl   {ACCESS_PHP}               // the request now belongs to the HTTP connector
so_end:
    ldp  x19, x20, [sp, #0x10]
    ldp  x29, x30, [sp], #0x40
    ret

// shop_response(ShopTopScene* x0) -> bool: checkConnectResult entry of the vtable of
// ShopTopScene.
// - Without MARK: GameScene::checkConnectResult, tail call (the other requests of the menu).
// - With MARK: account_handle(this, 0x34c) of --accounts: MARK and bit 12 cleared, error,
//   if any, shown by GameScene::checkConnectResult (server rejection: "Password must
//   be 4-12 letters or numbers.", and the menu stays there); success: the received address (http:// or
//   https://) opened in the WebView (320 x 464), then the expiry date emptied. Then the
//   password "#shop" is removed from UserInfo (setPassword("")), success or error; we
//   return the result of account_handle.
shop_response:
    ldr  w9, [x0, #0x34c]
    movz w10, #0x4354
    movk w10, #0x4143, lsl #16
    cmp  w9, w10
    b.eq sr_shop
    b    {CHECK_CONNECT}            // tail call, x0 unchanged
sr_shop:
    stp  x29, x30, [sp, #-0x30]!
    mov  x29, sp
    str  x19, [sp, #0x10]
    mov  w1, #0x34c                 // offset of the MARK; x0 = this, unchanged
    bl   {account_handle}
    and  w19, w0, #1                // result returned to the caller
    bl   {USERINFO_SHARED}
    stp  xzr, xzr, [sp, #0x18]      // empty std::string
    str  xzr, [sp, #0x28]
    add  x1, sp, #0x18
    bl   {SET_PASSWORD}             // UserInfo::setPassword(""): no more "#shop"
    mov  w0, w19
    ldr  x19, [sp, #0x10]
    ldp  x29, x30, [sp], #0x30
    ret
