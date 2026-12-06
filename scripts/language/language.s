// "langue" patch of the Brave Frontier Global 2.19.6.0 client (lib/arm64-v8a/libgame.so,
// SHA-256 076c8ed1…): batch B1 of multilanguage (docs/notes/multilangue-etude.md § 8.2,
// docs/accounts-client.md § 8). It wakes up the language choice that the client carries dormant:
//   - lock 1: with no saved setting, the phone's language (original code of the client) instead
//     of "en", filtered: a language with no text column becomes English;
//   - lock 2: the original button 0x7561 (OptionTopScene::touchBegan already opens scene
//     90005, OptionLangScene), created in the "Video Recording" block of the options, which becomes the
//     "Language Setting" block (original texts MENU_OPTION_LANG_*);
//   - guard: the language screen always greys out Russian, Italian and German, which have no
//     text column, whatever the server says.
// Batch B3 (docs/accounts-client.md § 8.7):
//   - lock 3: French (language 6) reads the seventh value of the text files (index 6)
//     instead of calling abort; it enters the phone-language filter, and its button
//     follows languageCheck.php (the French guard is removed);
//   - the current language joins the target language at the first login after a change
//     (LoginScene), and TagString::parse reads the target language.
//
// ARM64 assembly source written for this project, in the format of scripts/accounts/accounts.s
// (same directives, same tool):
//   docker run --rm -v "$PWD:/repo" -w /repo bf-asm:accounts python -I scripts/accounts/assemble.py \
//       --source scripts/language/language.s --apk "Brave+Frontier_2.19.6.0_APKPure.apk"
// writes scripts/language/patches.json, which scripts/bfpatch.py --language applies.

// ---------------------------------------------------------------- game symbols
@sym FIND_EQUAL         0xc43990   // __tree<string, LocalisationManager::lanEnumToSuffixMap>::__find_equal<string>(parent&, key&): returns the link to the node (null: absent), without inserting anything
@sym OPERATOR_DELETE    0xc52840   // operator delete(void*)
@sym GET_TEXTURE        0xc74ab0   // BaseScene::getTextureForResource(std::string const&)
@sym INIT_CHANGE_SPRITE 0xc0adb0   // SpriteButton::initForChangeSprite(int layer, float x, float y, int id, CCTexture2D* ×4)
@sym SWITCH_INIT        0xc825d0   // SpriteSwitchButton::init(int, int, float, float, int, string ×4, float, float, int, string ×4)
@sym TARGET_SUFFIX      0xc7d830   // LocalisationManager::getTargetLanguageSuffix(): string returned through x8
@sym ABORT              0xc6d410   // abort()
@sym CHANGE_COMPLETE    0xc3c4b0   // LocalisationManager::languageChangeComplete(): current language := target, saved (SaveData); returns true if they differed
// internal functions (no PLT entry)
@sym DEVICE_LANG        0x11bec20  // LocalisationManager::getDeviceLanugageCode() (sic): JNI BraveFrontierJNI.getDeviceLanguage(), i.e. Locale.getDefault().getLanguage(); string returned through x8. No caller in the original
@sym TARGET_ENUM        0x11be9ec  // LocalisationManager::getTargetLanguageEnum(): ldr w0, [x0, #0x34]

// ---------------------------------------------------------------- lock 1: the phone's language
// LocalisationManager::loadFromDevice, with no saved setting (first launch, or data
// cleared): the original builds the short string "en" in [sp, #8], then looks it up in
// the locale table (map<string, …> at this+0) and saves the language found (current and
// target). Instead we put the phone's language, already filtered, in the same short string:
// the rest (lookup, abort if absent, save) stays the original one. The call happens in
// the constructor of LocalisationManager, before the column table is filled
// (this+0x1a8): the filter therefore has its own list (device_language).
@site 0x11be4b4 "LocalisationManager::loadFromDevice: the phone's language (filtered) instead of “en”"
    mov  x0, x19
    add  x1, sp, #8
    bl   {device_language}
    nop
    nop
    nop

// ---------------------------------------------------------------- lock 2: the button
// The "Video Recording" block of the options (automatic recording of battles, dead
// feature) becomes the language block: original title and description from the dictionary
// (MENU_OPTION_LANG_TITLE "Language Setting", MENU_OPTION_LANG_DESC), translated into th, id, vi,
// es, pt. The place that layout_menu_option.csv describes for the language block (lang_option_*,
// y = 623) is that of the "Graphics Quality" block of the Global client: the two overlap.
// GameScene::getText(char const*) takes the key as a C string: only the address changes.
@site 0x177cddc "OptionTopScene::setOptionInfo: title of the recording block -> MENU_OPTION_LANG_TITLE (page)"
    adrp x1, {page:t_title}
@site 0x177cde4 "OptionTopScene::setOptionInfo: title of the recording block -> MENU_OPTION_LANG_TITLE"
    add  x1, x1, #{lo12:t_title}
@site 0x177d028 "OptionTopScene::setOptionInfo: description of the recording block -> MENU_OPTION_LANG_DESC (page)"
    adrp x1, {page:t_desc}
@site 0x177d030 "OptionTopScene::setOptionInfo: description of the recording block -> MENU_OPTION_LANG_DESC"
    add  x1, x1, #{lo12:t_desc}
// The ON/OFF switch (SpriteSwitchButton 0x7568/0x7569) is always created, because the scene
// uses it afterwards (touchInvalid, getState, setVideoReplayMode): language_button first creates the
// language button, then calls SpriteSwitchButton::init with its original arguments, except
// the x coordinate of both halves, sent off screen.
@site 0x177d510 "OptionTopScene::setOptionInfo: language button 0x7561, then the recording switch off screen"
    bl   {language_button}

// ---------------------------------------------------------------- guard of the language screen
// OptionLangScene::onCheckLanguageAvailResult enables a button if languageCheck.php gives 1.
// Russian, Italian and German have no text column: choosing them would make
// getTextLangIndex call abort at each launch. Their button stays greyed out, as if the server
// had answered 0 (setIsEnable(false), the state given by setLayoutControl). French (batch B3)
// has its column: its button follows the server (original instruction at 0x177227c, cset w1, eq),
// which only offers it if it publishes the French column (extension X13).
@site 0x1772304 "OptionLangScene::onCheckLanguageAvailResult: Russian always greyed out"
    mov  w1, wzr
@site 0x1772348 "OptionLangScene::onCheckLanguageAvailResult: Italian always greyed out"
    mov  w1, wzr
@site 0x177238c "OptionLangScene::onCheckLanguageAvailResult: German always greyed out"
    mov  w1, wzr

// The screen puts the "English" button in place of the current language (+0x30). The latter only
// joins the target language (+0x34, the one you see: text column, fonts, images,
// Accept-Language) through LocalisationManager::languageChangeComplete, which LoginScene
// only calls at the end of a re-download of the tables as files (FileLoader), a path that
// our server does not take: Initialize carries the tables. Seen on the emulator: after
// Spanish then Portuguese, the screen still hid Spanish (no way back) and
// offered the displayed Portuguese. The screen therefore takes the target language.
@site 0x1770c24 "OptionLangScene::setLayoutControl: target language instead of the current language (number)"
    bl   {TARGET_ENUM}
@site 0x1770c38 "OptionLangScene::setLayoutControl: target language instead of the current language (button suffix replaced by English)"
    bl   {TARGET_SUFFIX}

// ---------------------------------------------------------------- lock 3: French column
// LocalisationManager::getTextLangIndex (0x11beee4) looks up the target language (this+0x34) in the
// column table (map<int,int>, root at this+0x1a8: en 0, th 1, id 2, vi 3, es 4, br 5)
// and calls abort if it is not there. Instead of abort: French (6) takes the seventh
// value of each line (index 6); any other absent language keeps abort, as before.
// Read in TextManager::loadCsv (0x1ed7900, sgtext dictionaries and text_local.csv): the value
// of index n is looked for "^" after "^", and when a "^" is missing the search restarts from the
// start of the line. A line with six values (dictionary of a server that does not publish the
// French column) therefore gives, for index 6, the first value: English. Never a
// crash, never an empty cell for such a line.
@site 0x11bef34 "LocalisationManager::getTextLangIndex: French takes the seventh value instead of abort"
    b    {column_fr}

// ---------------------------------------------------------------- the current language
// The current language (+0x30) only joins the target (+0x34) through languageChangeComplete, called
// by LoginScene::updateEvent at the end of a re-download as files (FileLoader), a path that
// our server does not take (Initialize carries the tables). It therefore stayed frozen after a
// change: version 0 announced for all tables at each launch (createVersionTag),
// in-memory image cache emptied at each login, TagString::parse on the old language.
// Here, right after the Initialize response (DownloadMstFileList::saveVersion, setInitialUnits),
// the original asks isLanguageChanged() to empty that cache; instead we call
// languageChangeComplete(), which gives the same answer (true if the two languages differed) and
// aligns the current language on the target, saved in the preferences. The cache is emptied as
// before at that launch; at the next ones, the two languages are equal.
@site 0x174822c "LoginScene::updateEvent: languageChangeComplete instead of isLanguageChanged after Initialize"
    bl   {CHANGE_COMPLETE}

// TagString::parse applies Thai word breaking (CommonUtils::dictionaryWordBreak) when
// the current language is 11: it now reads the target language, that of the displayed texts.
@site 0x1ed16e4 "TagString::parse: target language instead of the current language (Thai word breaking)"
    bl   {TARGET_ENUM}

// ---------------------------------------------------------------- added code
// Free area: padding of a Cortex-A53 erratum 843419 fix section (4,084
// zero bytes from 0x11d703c to 0x11d8030, which nothing reaches), like the one of --accounts
// (0x14eb074), which stays free for it.
@cave 0x11d7040 0x11d8030 "added code (language, batches B1 and B3 of the multilanguage work)"

// device_language(LocalisationManager* this, std::string* out): writes into *out (24
// bytes) a libc++ short string, the phone's language if the locale table
// knows it and if its language has a text column, "en" otherwise.
//   - getDeviceLanugageCode returns Locale.getLanguage(): "es", "pt", "fr"…; the table has
//     these two-letter keys. Indonesian is called "id" there; Java may return the old code "in": translated.
//   - text columns (constructor, 0x11bde0c and following): en 3, th 11, id 12, vi 13,
//     es 9, br 10 (Portuguese), and French 6 since batch B3 (column_fr), hence the mask
//     0x3e48. Russian (5), German (7), Italian (8), Japanese (0) and Chinese
//     become English. The phone is read before any exchange with the server: a
//     phone in French starts in French; against a server that does not publish the French
//     column, the downloaded dictionaries show in English (column_fr) and the language
//     screen greys out French.
// A long string (more than 22 characters) is never a key: freed, then "en". The
// output is always short: loadFromDevice copies it byte by byte, without freeing it.
device_language:
    sub  sp, sp, #0x50
    stp  x29, x30, [sp, #0x40]
    add  x29, sp, #0x40
    stp  x19, x20, [sp, #0x30]
    mov  x19, x0
    mov  x20, x1
    stp  xzr, xzr, [sp, #0x10]
    str  xzr, [sp, #0x20]
    add  x8, sp, #0x10
    bl   {DEVICE_LANG}
    ldrb w8, [sp, #0x10]
    tbnz w8, #0, l_en
    lsr  w9, w8, #1
    cbz  w9, l_en
    cmp  w9, #2
    b.ne l_search
    ldurh w10, [sp, #0x11]
    mov  w11, #0x6e69
    cmp  w10, w11
    b.ne l_search
    mov  w11, #0x6469
    sturh w11, [sp, #0x11]
l_search:
    mov  x0, x19
    add  x1, sp, #8
    add  x2, sp, #0x10
    bl   {FIND_EQUAL}
    ldr  x8, [x0]
    cbz  x8, l_en
    ldr  w9, [x8, #0x38]
    cmp  w9, #13
    b.hi l_en
    mov  w10, #0x3e48
    lsr  w10, w10, w9
    tbz  w10, #0, l_en
    ldp  x8, x9, [sp, #0x10]
    ldr  x10, [sp, #0x20]
    stp  x8, x9, [x20]
    str  x10, [x20, #0x10]
    b    l_end
l_en:
    ldrb w8, [sp, #0x10]
    tbz  w8, #0, l_en_short
    ldr  x0, [sp, #0x20]
    bl   {OPERATOR_DELETE}
l_en_short:
    stp  xzr, xzr, [x20]
    str  xzr, [x20, #0x10]
    mov  w8, #4
    strb w8, [x20]
    mov  w9, #0x6e65
    sturh w9, [x20, #1]
l_end:
    ldp  x19, x20, [sp, #0x30]
    ldp  x29, x30, [sp, #0x40]
    add  sp, sp, #0x50
    ret

// language_button: in place of the call to SpriteSwitchButton::init of the recording
// switch. Receives its arguments: x0 the switch, w1 the layer (that of the other
// buttons of the options), s0/s1 the place of ON, s2/s3 that of OFF, others on the stack of the
// caller, which we do not touch.
//   1. Button 0x7561, like the refill buttons (SpriteButton::initForChangeSprite):
//      background sub_m_option_btn1/2.png, label change_btn_label1/2.png ("Change", listed for
//      scene 863 in resourceMap, so downloaded with the options), midway between ON and OFF.
//   2. Tail call of SpriteSwitchButton::init, original arguments, x coordinates at 32,768.
language_button:
    sub  sp, sp, #0xf0
    stp  x29, x30, [sp, #0xe0]
    add  x29, sp, #0xe0
    stp  x0, x1, [sp]
    stp  x2, x3, [sp, #0x10]
    stp  x4, x5, [sp, #0x20]
    stp  x6, x7, [sp, #0x30]
    stp  s0, s1, [sp, #0x40]
    stp  s2, s3, [sp, #0x48]
    stp  x19, x20, [sp, #0x50]
    stp  x21, x22, [sp, #0x60]
    add  x0, sp, #0x70
    adrp x1, {page:t_background1}
    add  x1, x1, #{lo12:t_background1}
    bl   {string21}
    add  x0, sp, #0x88
    adrp x1, {page:t_label1}
    add  x1, x1, #{lo12:t_label1}
    bl   {string21}
    add  x0, sp, #0xa0
    adrp x1, {page:t_background2}
    add  x1, x1, #{lo12:t_background2}
    bl   {string21}
    add  x0, sp, #0xb8
    adrp x1, {page:t_label2}
    add  x1, x1, #{lo12:t_label2}
    bl   {string21}
    add  x0, sp, #0x70
    bl   {GET_TEXTURE}
    mov  x19, x0
    add  x0, sp, #0x88
    bl   {GET_TEXTURE}
    mov  x20, x0
    add  x0, sp, #0xa0
    bl   {GET_TEXTURE}
    mov  x21, x0
    add  x0, sp, #0xb8
    bl   {GET_TEXTURE}
    mov  x5, x0
    ldp  s0, s1, [sp, #0x40]
    ldr  s2, [sp, #0x48]
    fadd s0, s0, s2
    fmov s3, #0.5
    fmul s0, s0, s3
    ldr  w0, [sp, #8]
    mov  w1, #0x7561
    mov  x2, x19
    mov  x3, x20
    mov  x4, x21
    bl   {INIT_CHANGE_SPRITE}
    ldp  x0, x1, [sp]
    ldp  x2, x3, [sp, #0x10]
    ldp  x4, x5, [sp, #0x20]
    ldp  x6, x7, [sp, #0x30]
    ldp  s0, s1, [sp, #0x40]
    ldp  s2, s3, [sp, #0x48]
    movz w9, #0x4700, lsl #16
    fmov s0, w9
    fmov s2, w9
    ldp  x19, x20, [sp, #0x50]
    ldp  x21, x22, [sp, #0x60]
    ldp  x29, x30, [sp, #0xe0]
    add  sp, sp, #0xf0
    b    {SWITCH_INIT}

// column_fr: the end of getTextLangIndex when the target language is not in the column
// table (the "bl abort" at 0x11bef34). x0 is still this; the stack holds the frame of
// getTextLangIndex (stp x29, x30, [sp, #-0x10]!), which we undo like its epilogue.
column_fr:
    ldr  w9, [x0, #0x34]
    cmp  w9, #6
    b.ne l_abort
    mov  w0, #6
    ldp  x29, x30, [sp], #0x10
    ret
l_abort:
    bl   {ABORT}

// string21(std::string* x0, char const* x1): libc++ short string (byte 0 = size × 2,
// text from byte 1) of a 21-character text.
string21:
    stp  xzr, xzr, [x0]
    str  xzr, [x0, #0x10]
    mov  w9, #42
    strb w9, [x0]
    ldr  q0, [x1]
    ldur x9, [x1, #13]
    stur q0, [x0, #1]
    stur x9, [x0, #14]
    ret

// strings
t_title:
    .asciz "MENU_OPTION_LANG_TITLE"
t_desc:
    .asciz "MENU_OPTION_LANG_DESC"
t_background1:
    .asciz "sub_m_option_btn1.png"
t_label1:
    .asciz "change_btn_label1.png"
t_background2:
    .asciz "sub_m_option_btn2.png"
t_label2:
    .asciz "change_btn_label2.png"
