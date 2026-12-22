# Shop managed from the admin (batch 111: study and design; batch B1: database and purchase; batch B2: admin; batch B3: player page; batch B4: native bundles; batch B5: `--shop` patch)

**Status (2026-11-14):**
- **design approved** by the user, with all the recommendations of § 12; implementation in five batches (§ 13);
- **batch B1 done**: the `14112026_Shop` migration (§ 4) and the `internal/shop` package (model, validation, availability, purchase, replay, refund, statistics). Its API, on which B2 and B3 build, is in [§ 14](#14-service-api-batch-b1);
- **batch B2 done**: the "Shop" module of the admin (offers, categories, statistics, purchase log and CSV export, refund in sensitive mode, prices of native expansions) and the "Shop purchases" tab of a player's record ([§ 11](#11-the-admin)). The service is created in `cmd/bfserver/shop.go` (`shopService`), for B3 and B4 too;
- **batch B3 done**: the player page `/bf/web/shop`, opened by a "Shop" link on the Account page (option c), behind the `BF_SHOP` switch ([§ 6](#6-the-player-page)), and the gift texts in French (language pack `langue-fr-2026-11-14d`);
- **batch B4 done**: the native bundles of the Shop menu (option d, [§ 7](#7-the-native-channel-bundles)): the three blocks in `UserInfo`, `HomeInfo` and the responses of the two requests, `BundlePurchase` and `BundleCategoryRefresh` served by `BF_SHOP`; with no native offer open, the game's responses do not change. Seen on the emulator, original `--accounts` client and `--accounts --language` client;
- **batch B5 done**: the client's `--shop` patch (option a, [§ 9](#9-the---shop-patch-option-a)): the Gems button of the Shop menu opens the player page, through a `TransferCodeIssue` with the password "#shop" ("#boutique" in the builds before 2026-12-06) that the server serves when the page is served (`BF_SHOP`); `--shop` requires `--accounts`, and without the option the APKs do not change. Seen on the emulator, `--accounts --language --shop` client.

The maintainer's request (2026-11-14):
- the administrators manage the shop from the web admin, without Google Play;
- it sells expansions, units, resources and gems;
- each offer has a price (possibly free), a per-player limit, an optional global stock and availability periods;
- if possible without patching the APK.

**What the study changes to the question.** The Global 2.19.6.0 client has a **native "bundles" shop, paid in gems, without Google Play**:
- it is the list of category images under the buttons of the Shop menu;
- our server does not fill it, and neither does the C++ server;
- the server can open it **without any patch, for all clients**, including the unpatched development APK.

The gem shop (`ShopBuyCoinScene`), on the other hand, depends on Google Play, and no simulation is possible on the maintainer's phone (§ 1.3).

**Recommendation** (details in § 12):
1. A shop in the database, managed from the admin, sold through two channels:
   - the **native channel**: the bundles of the Shop menu, for offers paid in gems or free, without a patch;
   - the **player page**: an in-game web page, for everything else (cost in zel, karma, items, units; gem purchase; quantities).
2. The page is first opened **without a new patch**: a link on the Account page (option c). Then the **`--shop`** patch makes the Gems button of the Shop menu open the page (option a).
3. **No native gem list fed by the server** (option b): it costs the most, and it is the most fragile.

Sources of the study:
- tools and outputs: a working directory outside the repository (`dis.py`, `xrefn.py`, `scene.py`, `vtref.py`, `fn.sh`, `out/*.txt`, and `java/` for the smali);
- binary: original arm64 `libgame.so` (`data/tls-analysis/libgame.so`), in the `bf-asm:accounts` image;
- Java part: apktool's smali (`data/comptes-etude/orig/smali`);
- texts: the decoded `sgtext_en_338` dictionary.

No test on the emulator or on `bf-dev` in this step: what requires one is marked **"to be confirmed on screen"**.

---

## 1. Study of the client

### 1.1 The Shop menu (`ShopTopScene`, scene 700)

Layout `layout_shop_topV2.csv`, loaded by `ShopTopScene::initialize` (`0x1ad580c`). `setLayoutControl` (`0x1ad5b40`) creates the buttons from the names in the layout. `touchBegan` (`0x1ad66d8`) maps them to a scene through `changeSceneWithSceneID`. The scene → class mapping comes from the jump table of `GameScene::getGameScene` (`scene.py`).

| Name in the layout | Object | Texture | Scene | Class | What it does |
|---|---|---|---|---|---|
| `buy_coin_btn` | 1 | `shop_top_gem_btn_1/2.png` | 705 | `ShopBuyCoinScene` | Gem shop (§ 1.2). Empty on our server |
| `unit_box_ext_btn` | 3 | `shop_top_unt_btn_*` | 702 | `ShopUnitBoxExtScene` | Unit+: `ShopUse` type 2 |
| `item_box_ext_btn` | 4 | `shop_top_itm_btn_*` | 703 | `ShopItemBoxExtScene` | Item+: `ShopUse` type 3 |
| `hel_fight_btn` | 7 | `shop_top_frd_btn_*` | 713 | `ShopFriendExtScene` | Friend+: `ShopUse` type 7. Button greyed out if `UserLevelMst::getAddFriendCnt() <= 0` |
| `buy_stamp_btn` | 8 if `UserState::getEp3ModeFlg()`, otherwise 6 | `shop_top_buy_itm_btn_*`, otherwise `shop_top_stmp_btn_*` | 716, otherwise 711 | `ShopSummonerItemBuyListScene`, otherwise `ShopBuyStampScene` | Summoner items (`shop_item_mst`, `ShopUse` type 11, not handled by the server); otherwise stickers |
| `bundle_list` (area `scroll_area`) | one image per category | `BundlePacksCategoryInfo::getCategoryImage()` | 35965 (`0x8c7d`) | outside the jump table; according to the code, the bundle list of a category (`BundlePurchaseScene`) | **Bundles** (§ 1.4, option d) |
| back | `-0x7d0` | — | last home scene | — | — |

Remarks:
- `touchBegan` still handles objects 2 (scene 701, `ShopHelActionScene`, energy) and 5 (708, `ShopHelFightScene`, orbs), but `setLayoutControl` does not create them: they are not in the Global menu. To be confirmed on screen.
- **Pending receipt.** If `UserInfo::getPurchaseFixFlg()` is 0 and a Google receipt is kept in the keychain (`getpurchaseReceipt`), `initialize` shows `BUY_COIN_PURCHASE_RESTART_MSG` (notice `0x64`).
- **Expired categories.** `ShopTopScene::updateEvent` (`0x1ad65d4`) compares the end date of each category with the time, then sends `BundleCategoryRefreshRequest` (`swarOb4u`).
- `ShopTopScene::initConnect` sends nothing: the bundles must already be loaded when entering the menu.

**Expansion prices.** The client reads them in `define_mst` (block `VkoZ5t3K` of `Initialize`). The server recomputes them from the same values (`theCache().InitializeResp().Defines`) and only logs the price announced by the client (`03UGMHxF`).

| `ShopUse` | `define_mst` key (hash) | Value served | Effect on the server side (`internal/gme/handlers/inventory/shop_use.go`) |
|---|---|---|---|
| 1, 10 energy | `action_point_heal_count` (`C8KkHGa7`) | 1 | energy to the maximum |
| 2 Unit+ | `unit_box_ext_count` (`I73XkAQi`) | 1 gem per step | +20 slots per step (`kSlotsPerGemStep`), cap `max_unit_count` 4000 |
| 3 Item+ | `item_box_ext_count` (`CA01vo2Q`) | 1 | +20 slots, cap 3200 |
| 4 Arena orbs | `fight_point_heal_count` (`sy9G24Su`) | 1 | orbs to the maximum |
| 5 Frontier Hunter orbs | hard-coded | 1 | orbs to the cap |
| 7 Friend+ | `friend_ext_count` (`3Ep5akHJ`) | 1 per 5 slots | bounded by the level's `add_friend_count` |
| 8 Colosseum tickets | `colosseum_shop_ticket` (`OjAiNSoh`) | 5 tickets per gem | cap 99 |
| 9 skill reset | `reset_fe_skill_dia_count` | forced to 0 | — |
| 12 Summoner's gender | hard-coded | 1 | — |

**What the server answers today (Go and C++):**
- `ShopUse` (`xe8tiSf4`): handled for the types above. Types 6, 11 and 103 answer `{}`.
- `UserGemShardInfo` (`29slks49`, sent when entering the gem shop): `{}`.
- No handler for `BuyCoinStart` (`kJs6CQq1`), `BuyCoin` (`9o3q7SjN`), `SetPurchaseInfo` (`u06y2UE4`), `BundlePurchase` (`D3gyT3b3`), `BundlePurchaseIap` (`kD298bt6`), `BundleCategoryRefresh` (`swarOb4u`) or `MultiGachaIapPurchaseIap` (`jk17biw9`). Response: `ReturnToGame` and "This feature isn't available on this server yet. Returning to Home." (`gme_controller_handlers.go`, `!found` branch). The C++ server answers the same and notes its plan in a comment (`GmeControllerHandlers.cpp`, "TODO(IAP)" block): free purchases through `BundlePurchase` and the `7itHlDro` and `K72eC4nz` groups.
- No purchase block is sent: neither `vW75Pgpw` (gem packs), nor `7itHlDro`, `K72eC4nz` or `yT8fs6jL` (bundles). `4W6EhXLS` (`UserPurchaseInfo`) goes out empty in `UserInfo`.

### 1.2 The gem shop (`ShopBuyCoinScene`, scene 705)

**The list of packs comes from the server.**
- The `vW75Pgpw` block carries `PurchaseMstResponse` entries (`readParam` at `0x13ea82c`, list emptied then filled). Fields:

  | Key | Field |
  |---|---|
  | `3nZrT1bC` | id |
  | `g6F5TeZX` | reference name |
  | `wXTxs50z` | Google product id |
  | `Rs7bCE3t` | amount (float) |
  | `SWdq7R3o` | gems |
  | `92uj7oXB` | bonus gems |
  | `qp37xTDh` | description |

- Like all blocks, it can come in any response: `GameResponseParser::getResponseObject` (`0x1392568`) picks the parser from the key.
- `PurchaseMstList::addObject` declares each product to the Java part: `BraveFrontierStoreAssets.AddCurrencyPack(productId)`. **No product id is hard-coded** in the client.
- `ShopBuyCoinScene::setCoinList` (`0x1abe21c`) shows the localised Google Play price. Without it, it shows `PRICE_UNIT` ("USD$") followed by the amount.
- On entry, `initConnect` sends `UserGemShardInfo`, and `initialize` calls `PaymentUtil::updatePackPrice`.

**Billing API.** **Play Billing 3.0.0** library:
- evidence: `BuildConfig.VERSION_NAME`, `billing.properties`, and the `com.google.android.play.billingclient.version` metadata of the manifest;
- the manifest requests the `com.android.vending.BILLING` permission and declares `ProxyBillingActivity`; it has no `<queries>`;
- `BillingClientImpl.startConnection` binds the service through the `com.android.vending.billing.InAppBillingService.BIND` intent, restricted by `setPackage("com.android.vending")`, then checks `serviceInfo.packageName == "com.android.vending"`;
- there is no check of the Play Store's signature;
- the `IInAppBillingService` AIDL is present, but it is only used by the library; the old Soomla code (`BillingServiceV3`) is dead.

Java classes (smali):

| Class | Role |
|---|---|
| `sg/gumi/util/GooglePlayBilling` | `initialize`. `SyncItemPricesAndPurchasesThread`: `querySkuDetailsAsync`, `inapp` products. `RequestPurchase(sku)`: `launchBillingFlow`. `onPurchasesUpdated` consumes the purchase **before any verification** (`consumeAsync`), then calls `StoreController.onPurchaseStateChange(originalJson, signature, sku)`. No `acknowledge`, no `queryPurchases` at startup |
| `com/soomla/store/StoreController` | Facade called by the native code: `storeOpening`, `storeClosing`, `syncItemPricesAndPurchases`, `buyGoogleMarketItem(String)`, `getPackPriceForProductID(String)` |
| `sg/gumi/bravefrontier/BraveFrontierJNI` | Native callback `purchaseStateChangedCallback(String, String, String)`: the receipt JSON, the signature and the product, empty on failure. Implemented at `0x11640a4` |

The native code calls these methods through `PaymentUtil`:
- `storeOpening` at `0x1ab4f3c`;
- `paymentRequest` at `0x1ab502c` (through `buyGoogleMarketItem`);
- `getPackPriceForProductID` at `0x1ab54a8`.

The callback arrives in `PaymentUtil::onPurchaseStateChanged` (`0x1ab55f4`), which stores the receipt in `UserInfo` (receipt, signature, product, result flag), then saves it in the keychain (`SaveData::saveKeyChain`). **The client verifies no signature**: the Soomla public key is a dummy (`PO#SU#SO#GU`) and never read.

**The purchase, on the native side.** It is the state machine of `ShopBuyCoinScene::updateEvent` (`0x1ac14a4`):
1. Tap a pack, then confirm (`0x834`, `BUY_COIN_CONFIRM_MSG`: "Do you want to buy %s for %s?").
2. `ShopBuyCoinStartScene`: "Initiating purchase" and **`BuyCoinStartRequest`** (`kJs6CQq1`, through `accessPurchasePhp`), then, depending on the case, `GetUserInfoRequest`.
3. `ShopBuyCoinStoreKitScene`: "Processing purchase" and `PaymentUtil::paymentRequest(billingID)`. The Google Play flow runs, then the scene waits for the callback. When the delay runs out (counter `0x384`), it goes through `PURCHASE_ERROR_FIRST`, `_SECOND`, `_THIRD` and `_GIVEUP`.
4. `callBackStoreKit` (`0x1ac2afc`): if a receipt is present, **`GumiLiveManager::marketGoogle(reçu, signature, paquet…)`** has it verified by the GumiLive API `wallet/android_verify_receipt_and_topup/` (`0xf68028`). The result comes back through `onGumiLiveReceiptVerificationComplete` (`0x1ac0b78`): `BUY_COIN_END_MESSAGE` on success, otherwise `BUY_COIN_PURCHASE_RECEIPT_NG`.
5. There is another path through **`BuyCoinRequest`** (`9o3q7SjN`, `/actionSymbol/jKm85va7.php`), with `ShopBuyCoinEndScene` and the `B6KhoZ1P` response (`BuyCoinInfo::getPurchaseState`), for resuming and the mission screens. Its fields:

   | Key | Content |
   |---|---|
   | `R93Xmtnk` | the receipt in base64 |
   | `swfHMaeb` | the signature |
   | `3ub9EdW2` | the status |
   | `Ek5fF7s6` | the result |

   Which of the two paths serves the ordinary purchase is **to be confirmed on screen**; the code points to GumiLive.

Neither the GumiLive route nor these requests exist on our server.

### 1.3 Simulating Google Play without a patch: impossible on the maintainer's phone

1. **The service can only be `com.android.vending`.** The intent is restricted by `setPackage`, then the package name is checked. On a non-rooted phone:
   - the Play Store is a system application signed by Google;
   - Android refuses to install another package with the same name and another signature (`INSTALL_FAILED_UPDATE_INCOMPATIBLE`);
   - even disabled or uninstalled for the user (`pm uninstall --user 0`), the system package keeps its name and its signature.

   No other application can therefore answer. `ProxyBillingActivity` only receives the `PendingIntent` provided by this service: there is no other entry point.
2. **The real Play Store knows no product for our package** (`sg.gumi.bravefrontdev`, signed by us). `querySkuDetails` returns nothing, hence `setSkuDetails(null)`. When a pack is tapped, `BillingFlowParams.build()` throws "SKU cannot be null."; `StoreController$2` swallows it. The native code receives no callback, and the player sees the error messages after the delay.
3. Without `<queries>` (target API 30), Android 11 and later may even hide the Play Store from the application [assumed; to be confirmed in logcat, tag `BillingClient`].

**Conditions under which it would be possible:**
- a device **without the Play Store** (AVD "Google APIs", ROM without GApps) on which a fake `com.android.vending` is installed. It implements `IInAppBillingService` (`getSkuDetails`, `getBuyIntentExtraParams`, `consumePurchase`…) and an activity that returns `RESPONSE_CODE=0`, `INAPP_PURCHASE_DATA` and `INAPP_DATA_SIGNATURE`. Nothing is verified on the client side, and the server would do the verification its own way;
- or a rooted phone.

This is not the case of the maintainer's phone.

### 1.4 The smallest patches, compared, and an option without a patch

**(d) The native bundles, without a patch.** This is the discovery of the study. The client has a whole shop paid in gems:

1. **The Shop menu** shows the categories received in `7itHlDro` (`BundlePacksCategoryInfoResponse`, `0xe20c00`):

   | Key | Field |
   |---|---|
   | `T2bifltU` | id |
   | `In7lGGLn` | image |
   | `2r4EoNt4` | order |
   | `fru8e2rL` | list of bundles |
   | `qA7M9EjP` | start (`StrToLong`) |
   | `SzV0Nps7` | end (`StrToLong`) |

2. **The list of a category and the detail of a bundle** (scenes 35965 and 35966, roles deduced from the code: `BundlePurchaseScene::touchBegan` leads to the second, which returns to the first) read `K72eC4nz` (`BundlePacksInfoResponse`, `0xe2042c`):

   | Key | Field |
   |---|---|
   | `j10diyl9` | id |
   | `23L78yG5` | name |
   | `b5z9dFdk` | description |
   | `XuJL4pc5` | order |
   | `qA7M9EjP` | start, in the `%Y-%m-%d %H:%M:%S` format |
   | `SzV0Nps7` | end, same format |
   | `v7xaO3qi` | timer at the top |
   | `h1g93csR` | **cost in gems** |
   | `l8DijpA5` | image |
   | `u5W8kvoT` | icon |
   | `u3bDi9sT` | time limit |
   | `uK391dP3` | **remaining purchases** |
   | `wXTxs50z` | Google product (**empty: gem path**) |
   | `Ku193P3d` | target id |
   | `2kd932d9` | target image |

   They also read `yT8fs6jL` (`BundlePacksItemsInfoResponse`, `0xe21468`):

   | Key | Field |
   |---|---|
   | `j10diyl9` | bundle |
   | `h0K7wjeH` | type |
   | `kixHbe54` | id |
   | `ad3c72d9` | quantity |
   | `2kd649bD` | parameter |
   | `b63Hk2lT` | subscription |

   The three parsers start by emptying their list: the last response wins.
3. **The content types displayed** (`BundlePurchaseInfoScene::getBundleItemName`, `0xe2636c`) are those of the gifts:

   | Code | Content |
   |---|---|
   | 2 | friend points |
   | 3 | zel |
   | 4, 5, 7 | item, material, sphere |
   | 6 and 15 | unit |
   | 8 | gems |
   | 9 | key |
   | 8000, 8001 | summon tickets |
   | 8005 | selector ticket |

   Karma (11) is not among them: to be confirmed on screen.
4. **The purchase** (`BundlePurchaseInfoScene::touchBegan`, `0xe27330`), in order:
   1. No remaining purchases: "The selected bundle is sold out!".
   2. Expired: "This selected bundle has expired.".
   3. Google product filled in: Google Play path. Otherwise, the client compares `UserTeamInfo::getBraveCoin()` with the cost:
      - not enough gems: "Insufficient Gems", then Yes opens the gem shop;
      - otherwise: "Do you want to buy this bundle for %d Gems?".
   4. Then `BundlePurchaseConnectScene` sends **`BundlePurchaseRequest`** (`D3gyT3b3`, key `a8pE3x39`), with the `K72eC4nz` group and `j10diyl9` = the chosen bundle.
   5. On success: "Bundle Purchase Successful. View your Presents Box to receive your purchased bundle items.", with a **Presents** button and a Close button.

   **The original game therefore delivered bundles to the Presents box.** All these texts are in `sgtext_en`.
5. On the server side, the three blocks must be sent and `BundlePurchase` and `BundleCategoryRefresh` handled. **Nothing in the APK.**

| | (a) Gems button to a web page | (b) native gem list + purchase on our server | (c) section of the Account page | (d) native bundles |
|---|---|---|---|---|
| Patch | small, in `libgame.so` (§ 9) | Java (`GooglePlayBilling.RequestPurchase` returns a fake receipt) **and** server (packs `vW75Pgpw`, `BuyCoinStart`, GumiLive `wallet/android_verify_receipt_and_topup/` or `BuyCoin`) | none | **none** |
| Clients served | `--accounts --shop` | patched APK | `--accounts` | **all** |
| What is sold | everything | only gems, against a "price" shown in USD$ or as text | everything | any gift content, paid in gems or free |
| Compound costs (zel, units…) | yes | no | yes | no (gems only) |
| Entry | Gems button of the Shop menu | Gems button | Menu → Account → Shop | images of the Shop menu |
| Risks | WebView 320 × 464; delayed refresh (§ 1.5) | Google state machine: delays, resume from the keychain on every Shop entry; purchase consumed before verification | entry not very visible | images the client cannot find (§ 7); dates and time zone (§ 7) |
| Cost | ~25 instructions, 1 relocation, 1 code site, and a server branch | the highest | the lowest (server only) | medium (server only) |

### 1.5 After a purchase made outside the native screen

**The WebView sends nothing back to the game.** `callBraveMethodFromHtml` only knows `bfcall://closewebview`. The client only sees the changes at the next response that carries the state:

| What changes | Where the client reads it | Responses that refresh it |
|---|---|---|
| gems, zel, karma, capacities, number of gifts (`EfinBo65`) | `team_info` (`fEi17cnx`) | `UpdateInfoLight`, `HomeInfo`, `UserInfo`, `ShopUse`, `PresentReceipt`, `BundlePurchase` (to be written)… |
| units (full list `4ceMWH6k`) | `UserInfo`, `HomeInfo` | `PresentReceipt` pushes the added units |
| items (item storage `9wjrh74P`) | `UserInfo` | `PresentReceipt` |
| Presents box | `PresentListRequest` | at **each opening** of the box (`PresentTopScene::initConnect`, `0x193b384`) |

**Who sends these requests** (calls found in the code):
- `UpdateInfoLight`: `HomeScene2::updateEvent`, `AnotherHomeScene`, the area and dungeon selection screens, the campaign and trial home screens;
- `HomeInfo`: `HomeScene2::updateEvent`, the guild;
- `UserInfo` (`GetUserInfoRequest`): `LoginScene`, **`ArenaTopScene::initConnect`** (on entering the Arena; condition to be confirmed), `HomeScene2` after a discovery scene, `ShopBuyCoinStartScene`, `BundlePurchaseInfoStartScene`.
- `HomeScene2` holds a request queue (`std::deque<HomeScene2::REQUEST_ID>` at `+0x468`: 0 `NoticeUpdate`, 1 `UpdateInfo`, 2 `HomeInfo`). `HomeInfo` enters it once per `HomeScene2` object, when the connection is free. Its flag, the byte `+0x4da`, is reset to zero by the constructor (`0x16e84c0`). Yet each entry into the home screen creates a new object (`accounts-client.md` § 6): **so `HomeInfo` is sent at each entry into the home screen**. Read in the code; the exact order of the requests is to be confirmed on screen, through the server log.

What we draw from it:
- **Gems, zel and karma**: the header keeps the old value after the page is closed, until the next `team_info`. Returning to the home screen refreshes it. To be confirmed on screen.
- **Units and items**: only the Presents box makes them arrive immediately and cleanly. `PresentReceipt` returns `team_info`, the new units and the item storage, and the client checks the free space at the moment of claiming. **The Presents box is the safe channel for delivery.** The original game's texts also send the player to their box after a bundle.
- **A unit consumed as payment** stays displayed until the next full list, that is, the return to the home screen (`HomeInfo`) or `UserInfo`. An action on it in the meantime would be rejected by the server. The page tells the player (§ 6).

---

## 2. Design principles

- **A single shop in the database**, two channels. Each offer says whether it is sold on the page, natively, or both. A native offer has only a gem cost, or no cost.
- **Everything purchased goes to the Presents box.** It is the same path as the W10 gifts: `gme.AddUserPresent`, with the types and bounds of `admincore.GiftKinds` and `checkGift`. Expansions are applied directly (§ 3).
- **The cost is debited in the same transaction as the delivery.** The SQL guards prevent selling beyond the stock or the limit, even with two devices.
- **Empty overlay = ISO**: without an active offer, no response changes (§ 10).
- **No Google Play**: no receipt, no sum of money. The word "price" means what the offer costs in the game.

## 3. The model of an offer

| Field | Meaning |
|---|---|
| state | draft, active, paused, archived. Only an active offer, within one of its periods, is sold |
| channels | `page`, `natif`, or both |
| category | section of the page, and category of the Shop menu natively (image, order) |
| title, text | in English and in French. The player sees their language (X14), otherwise English. Natively: name `23L78yG5`, description `b5z9dFdk` |
| image | page: unit or item thumbnail deduced from the contents, or uploaded image (`internal/storage`). Native: a file name the client can load (§ 7) |
| **what is received** | 1 to 12 lines `{type, id, quantité, param}`: unit (with its possible extra skill), item, material, sphere, zel, karma, gems, key, medal, Summoner points, weapon, tickets, guild or event tokens, selector ticket (the 16 types of `GiftKinds`), plus **expansion** (`unit_box`, `item_box`, `friend`), applied directly within the caps of `ShopUse` |
| **the cost** | 0 to 6 lines; no line means free. Gems, zel, karma, item (id and count, taken from the item storage), **specific unit** (MST id and count, which the player chooses on the page), guild tokens, event tokens (id) |
| per-player limit | optional. Renewal: never, each period (default), each day or each week (server time) |
| multiple purchase | maximum quantity per purchase on the page (1 by default). Always 1 natively |
| global stock | optional: number of purchases across all players, and sales counter |
| periods | one or more windows `[début, fin)`. "Always" is checked explicitly |
| minimum level | optional (decision 11) |
| Sandbox mode | excluded by default; a checkbox admits it, offer by offer (like the target of the W10 gifts) |
| order | sorting within the category |
| version | increases with each modification. A purchase prepared on an outdated version is rejected (§ 5) |

**Validation rules**, checked on save and on each purchase:
- unit from the archive and known to the client (E24, `forge.ClientLacksUnit`); item from `item_mst`;
- quantities bounded like the gifts;
- the gems received must not take the player above 9,999 (`admincore.MaxGems`), counting the gems already pending in their box;
- **native channel**: gem cost only, or free; contents limited to the types the client can display (§ 1.4); image filled in;
- a unit cost exists only on the page.

**The units that can be consumed.** The guards are redone in the transaction:
- not in a squad nor in a saved team (`user_decks`);
- not a favourite (`user_units.favorite_flg`);
- not the unit shown to friends;
- same MST id as the cost requires.

Equipped spheres return to the item storage, as in `UnitSell` (`internal/gme/handlers/unit/unit_sell.go`).

## 4. The database

**Extension migration `14112026_Shop`** (batch B1), in `internal/db/migration_extensions.go`:
- the tables are declared in `extensionTables`;
- SQL in the SQLite dialect only, translated for PostgreSQL by `internal/db`;
- the key is declared like that of `admin_gift_campaigns`.

```sql
CREATE TABLE IF NOT EXISTS shop_categories(
  id INTEGER PRIMARY KEY, title_en TEXT NOT NULL, title_fr TEXT NOT NULL DEFAULT '',
  image TEXT NOT NULL DEFAULT '', sort_order INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL DEFAULT 'draft',            -- draft, active, archived
  created_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS shop_offers(
  id INTEGER PRIMARY KEY, category_id INTEGER NOT NULL DEFAULT 0,
  state TEXT NOT NULL DEFAULT 'draft',            -- draft, active, paused, archived
  channels TEXT NOT NULL DEFAULT 'page',          -- page, native, page+native
  title_en TEXT NOT NULL, title_fr TEXT NOT NULL DEFAULT '',
  text_en TEXT NOT NULL DEFAULT '', text_fr TEXT NOT NULL DEFAULT '',
  image TEXT NOT NULL DEFAULT '', icon TEXT NOT NULL DEFAULT '',
  rewards_json TEXT NOT NULL, cost_json TEXT NOT NULL DEFAULT '[]',
  player_limit INTEGER,                           -- NULL: no limit
  limit_reset TEXT NOT NULL DEFAULT 'period',     -- never, period, daily, weekly
  max_per_purchase INTEGER NOT NULL DEFAULT 1,
  global_stock INTEGER,                           -- NULL: no stock
  sold INTEGER NOT NULL DEFAULT 0,                -- in quantity units, refunds deducted
  min_level INTEGER NOT NULL DEFAULT 0, sandbox INTEGER NOT NULL DEFAULT 0,
  always_open INTEGER NOT NULL DEFAULT 0,         -- "always" checked
  sort_order INTEGER NOT NULL DEFAULT 0, version INTEGER NOT NULL DEFAULT 1,
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS shop_offer_periods(
  offer_id INTEGER NOT NULL, starts_at INTEGER NOT NULL, ends_at INTEGER NOT NULL,
  PRIMARY KEY(offer_id, starts_at));
CREATE TABLE IF NOT EXISTS shop_player_counts(
  offer_id INTEGER NOT NULL, user_id TEXT NOT NULL, window_key INTEGER NOT NULL,
  count INTEGER NOT NULL, PRIMARY KEY(offer_id, user_id, window_key));
CREATE TABLE IF NOT EXISTS shop_purchases(
  id INTEGER PRIMARY KEY, offer_id INTEGER NOT NULL, offer_version INTEGER NOT NULL,
  user_id TEXT NOT NULL, quantity INTEGER NOT NULL, window_key INTEGER NOT NULL,
  channel TEXT NOT NULL, request_key TEXT NOT NULL,
  cost_json TEXT NOT NULL, rewards_json TEXT NOT NULL,      -- totals frozen at purchase
  consumed_units TEXT NOT NULL DEFAULT '',                  -- JSON of the units given
  present_ids TEXT NOT NULL DEFAULT '',                     -- "12,13"
  state TEXT NOT NULL DEFAULT 'done',                       -- done, refunded
  created_at INTEGER NOT NULL,
  refunded_at INTEGER NOT NULL DEFAULT 0, refunded_by TEXT NOT NULL DEFAULT '',
  refund_present_ids TEXT NOT NULL DEFAULT '',
  UNIQUE(user_id, request_key));
CREATE INDEX IF NOT EXISTS shop_purchases_offer ON shop_purchases(offer_id, created_at);
CREATE INDEX IF NOT EXISTS shop_purchases_user ON shop_purchases(user_id, created_at);
```

- **`window_key`**: the start of the period for an "each period" limit, the day or the week (server time zone, `TZ`; Paris time before 2026-11-21) for a daily or weekly limit, 0 for "never" (and for "each period" on an "always" offer).
- **Dates**: in Unix seconds (UTC). The admin shows them in server time.
- **Table separate from the Bazaar**: `user_exchange_purchases` (table of the C++ server) has no periods, no stock, no frozen cost (§ 8).
- **Export and deletion of a player** (`internal/admincore/players_export.go`): `shop_player_counts` and `shop_purchases` are exported; on deletion, the counters go, the purchases stay (trace; the sales count depends on them).

## 5. The purchase: transaction, concurrency, replay

The `internal/shop` package contains a single purchase function, called by the page (§ 6) as well as by the native handler (§ 7). It fits in **one transaction**, opened by `gme.NewTransaction` and `KTakeWriteLock`:

1. **Replay**: if `(user_id, request_key)` already exists in `shop_purchases`, the original purchase is returned as is, without debiting anything. The page sends a single-use token. The native side sends `client_id` (`RequestTag`: the same on a resend, a new one for each new request, as for `MissionStart`).
2. **Reloading the offer**: active, channel allowed, a period open now, and version equal to that of the page. Otherwise: "The offer has changed".
3. **Global stock**: `UPDATE shop_offers SET sold = sold + $q WHERE id = $id AND state = 'active' AND (global_stock IS NULL OR sold + $q <= global_stock) RETURNING sold`. No row: "Sold out".
4. **Per-player limit**: `INSERT INTO shop_player_counts … ON CONFLICT(offer_id, user_id, window_key) DO UPDATE SET count = count + $q WHERE shop_player_counts.count + $q <= $limite RETURNING count`. This is the Bazaar's pattern (`PurchaseExchange`).
5. **Debit** of each cost line, with a guard and a check of the number of modified rows:
   - currencies (`user_info`): `… SET zel = zel - $n WHERE user_id = $u AND zel >= $n`;
   - items (`user_items`): the same principle;
   - units: deletion of the chosen `user_unit_id`, with the guards of § 3 in the `WHERE`; exactly the expected number is required.
6. **Delivery**: `gme.AddUserPresent` for each received line (multiplied by the quantity). The gift text: "Shop: <title>", translated on display (X14). Expansions are applied directly, within the caps of `ShopUse`.
7. **Trace**: a `shop_purchases` row (frozen cost and contents, consumed units, created gifts) and a server log line ("Shop: user … bought offer …").

An error at any step cancels everything (`tx.Rollback`), and nothing is debited. The single database connection serialises the transactions (`internal/db/README.md`); the SQL guards do the rest. These are the same protections as deviations E15 to E19, with race tests of the same kind (§ 10).

**Messages to the player**, in their language:
- sold out;
- limit reached (with the renewal date);
- not enough <currency>;
- unit protected or missing;
- outside the period;
- the offer has changed;
- too many gems (cap 9,999).

## 6. The player page

**Done** (batch B3, 2026-11-14). Code: `internal/server/shop_page.go` (page, routes, thumbnails), the link in `internal/server/account_page.go`, `shop.Service.PageCatalog` (`internal/shop/catalog.go`), the texts in `internal/web/i18n/{en,fr}.json` (keys `shop.*`, `account.shop`), the switch in `cmd/bfserver/settings.go` and `shop.go` (`shopPageService`).

| Request | Effect |
|---|---|
| `GET /bf/web/shop?t=<jeton>` | the offers of the token's player; with `a=<achat>` (and `r=1`), the result of a purchase at the top |
| `POST /bf/web/shop/confirm` | `t`, `o` (the offer), `v` (the displayed version), `q` (the quantity): the confirmation page |
| `POST /bf/web/shop/buy` | `t`, `o`, `v`, `q`, `k` (replay token), `u` (checked units, one per field): the purchase, then **303** to `../shop?a=<achat>&t=<jeton>` |
| `GET /bf/web/shop/img/unit/<id>.png`, `…/img/item/<id>.png` | the thumbnail of a unit (`unit/img/unit_ills_thum_<id>.png`) or of an item (`item_mst.thumbnail`), read from the game content (`internal/content`, disk or bucket); 404 with no body if it is missing. Served here and not through `/content/`, which a proxy in front of `BF_WEB_BASE_URL` may not relay |

Each path also exists in the `//bf/web/shop…` form of the in-game pages. The page's addresses are relative: it works under a prefix of `BF_WEB_BASE_URL`. A proxy in front of it must relay `/bf/web/shop` and its subpaths, like `/bf/web/account`.

- **Access (option c)**: on the Account page, a "Shop" button ("Boutique" in French), link `shop?t=<jeton>`, above Close. Absent if `BF_SHOP` is disabled or if the Account page has expired. Option (a), the Gems button of the Shop menu, is done by the `--shop` patch (§ 9, batch B5).
- **Authentication: the Account page token, passed on as is** by the link and then by each form (hidden field `t`), as on the Account page (`playeraccount.PageUser`; 15 minutes; revoked on transfer). Deriving it would bring nothing: it proves the same player, in the same WebView, for the same duration. A new token at each display of the Account page would also drop the oldest ones (5 live per player), and so the Account page itself. Never in a log: the HTTP log writes only the path, these routes are not dumped (`BF_EXTRA_LOG_DIR`), the page loads nothing external (`Referrer-Policy: no-referrer`); it only appears in the page address (link, 303 redirect) and its forms. Unknown or expired token: **403**, "This page has expired. Close it, then reopen the shop from the menu." (in English: the player is not known).
- **No script**, like the Account page: the Account page's stylesheet plus its own, allowed by its digest; CSP `default-src 'none'; style-src 'sha256-…'; img-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'`; `no-store`, `X-Frame-Options: DENY`, `nosniff`, `no-referrer`. A column of 420 px at most, readable at 320 × 464 (WebView): no horizontal scrolling (browser test). Categories as collapsible sections (`<details>`, all open up to three, otherwise the first), in the service's order; "Other offers" for the offers without a category.
- **Contents**: the balance (gems, zel, karma), then for each offer:
  - the thumbnail: the first unit, or the first item (material, sphere), of the contents for which the game has the image; otherwise none;
  - the title and the text in the player's language (fallback to English), the contents ("Fencer Vargas ×1", "1,000 Zel", "+20 unit slots"), the price ("Price: 50 Gems", or "Free");
  - what remains: "N more for you" (per-player limit), "N more in stock" (global stock); the end of the sale ("On sale until …", server time with its abbreviation); the renewal of the limit ("Your limit renews on …");
  - **the reason for a block**, in place of the "Buy" button: the service's text (`Refusal.Text`) for sold out, limit reached (with its renewal date) and the level ("Reach level 60 to buy this offer."); "On sale from … to …" for an upcoming sale. The service provides them through **`PageCatalog`** (compatible addition of batch B3: the page catalogue, plus the offers blocked by the level or upcoming; `Catalog` does not change, the native side never sees them). An offer from a past period, from a closed category or excluded from Sandbox mode is not shown;
  - a quantity to choose (list from 1 to the smaller of the quantity per purchase and what remains) when the offer allows more than one.
- **Confirmation** (`Prepare`): what the player receives and what they pay (totals, quantity included); for a unit cost, one checkbox per allowed unit (outside squads and saved teams, neither favourite nor bound), "Fencer Vargas · Lv. 12 · ★2", the weakest first, with the reminder that the units given stay displayed in the game until the return to the home screen; a **new replay token** (`NewRequestKey`, field `k`); the reloaded **version** (field `v`). If the version has changed since the offers were displayed: "This offer has changed since the shop was opened: check it before confirming." A rejection by the service (balance, limit, stock…) is displayed as is (`Refusal.Text`), without a "Confirm" button. An unknown offer leads back to the offers, with the rejection.
- **Purchase** (`Buy`): successful, or already done with this token (`Replayed`), **303** to the offers with the result: "Purchase complete: <title>.", the contents, then "Your purchase is waiting for you in your Vault (Presents box)."; depending on the purchase: "Your gems, zel and karma update in the game when you return to the home screen." (currency cost), the reminder about the units given, the one about the added slots, and for a replay "This purchase was already done: nothing was debited a second time.". A result is shown only to the player who made the purchase. Rejected: the confirmation again, with the service's rejection as is, the offer reloaded (new version), a new replay token and the checked units kept.
- **Language** (X14): that of the token's player (`gme.PlayerLanguage`, then `web.PickLang`), otherwise English. The French uses "vous", like the Account page and the translated game texts: the service's rejections too (batch B3, § 14.2). Unit names through the catalogue, in the column of the language in service (X13); item names in English.
- **Gift text**: "Shop: <title>", the title in the player's language at purchase time (`shop.GiftText`); "Shop refund: <title>" for a refund. The language batch `data/game/couches/langue-fr-2026-11-14d/` (14c plus the patterns `Shop: {x}` → « Boutique : {x} » and `Shop refund: {x}` → « Remboursement de la boutique : {x} », section `server`) shows them in French in the Presents box (`PresentList`), the title as is.
- **Switch `BF_SHOP`** (default `true`): disabled, none of these routes (`/bf/web/shop` follows the C++ server's path: 404) and no link on the Account page. The shop admin stays open. **bfdiff is not affected**: no scenario requests `/bf/web/account` or `/bf/web/shop` (nor sends `TransferCodeIssue` with an empty password); the regression settings do not need to disable it.

**Tests (batch B3)**:
- **Go**: `TestShopPageSwitch`, `TestShopPageRender`, `TestShopPageBuy`, `TestShopImages` (`internal/server`: switch and link, headers and CSP, language, remainders, blocks, expired token, `//` form, confirmation, free purchase, in gems with quantity, with checked units (rejection without a unit, unit in a squad), replay, changed version, service rejection, result reserved to the player, gift text in French, thumbnails); `TestPageCatalog`, `TestRefusalTexts` (`internal/shop`); `TestSettingsShop` (`cmd/bfserver`); `TestClientTextsLikeBoot` (`internal/overlay`, batch 14d in a real startup: 219 server texts, 14c plus two; « Shop: Pack de départ » → « Boutique : Pack de départ »).
- **Browser** (`docker/e2e/b3.py`, image `bf-e2e:1.55.0`, stack `-p bf-b3`, never `bf-dev`): the B2 admin creates three offers; the test player (`docker/e2e/seeds/b3.py`: TB3A in French, two Vargas, a page token set in the database) opens the Account page in a 320 × 464 window, follows "Boutique", buys the free offer, the gem offer, the offer paid with a Vargas (rejection with no box checked, then purchase); limit reached, replay, no horizontal scrolling, axe-core, CSP applied (stylesheet and thumbnail); the admin sees the three purchases and their pending gifts.
  ```bash
  export BF_TAG=b3 BF_WEB_ADMIN_PORT=9183 BF_WEB_ADMIN_PASSWORD='…'
  C=(docker compose -p bf-b3 -f docker/dev/compose.yaml -f docker/dev/compose.web.yaml)
  "${C[@]}" up -d --build --wait bfserver && "${C[@]}" stop bfserver
  docker run --rm -i -v bf-b3_bfdb:/data/db --entrypoint python3 bf-e2e:1.55.0 -I - /data/db/gme.sqlite < docker/e2e/seeds/b3.py
  docker run --rm -v bf-b3_bfdb:/data/db alpine:3.23 chown -R 65532:65532 /data/db && "${C[@]}" up -d --wait bfserver
  BF_E2E_SCRIPT=docker/e2e/b3.py BF_E2E_ADMIN_PASSWORD="$BF_WEB_ADMIN_PASSWORD" \
      BF_E2E_OUT="$PWD/data/web/screens/b3-<time>" scripts/web-e2e.sh bf-b3_default
  "${C[@]}" down -v
  ```
  Result of 2026-11-14: **0 failures**, in three runs on a fresh stack (the last on the final code: `data/web/screens/b3-2019`, outside git). In the database: three gifts « Shop: Cadeau gratuit E2E », « Shop: Vargas contre des gemmes E2E », « Shop: Échange d'unité E2E »; 450 gems; one Vargas fewer.
- **Emulator: seen on 2026-11-14** (20:25 to 20:35). Stack `bf-b3e`: image of the tree, tar-stream copies of the `bf-dev` volumes, its seven layers, the batch `langue-fr-2026-11-14d` placed in the copy's overlay (log: 219 server texts). Three offers created through the admin: a free one, « Sac de zel » (5,000 zel for 10 gems) and « Échange d'unité » (300 karma for a Burst Frog). Client `--accounts --language` pointed at the stack, game in French, account "Ada". Screenshots in `data/web/screens/b3-ecran-*.png` (outside git):
  - Menu › Account: the page in French and its « Boutique » button (`b3-ecran-06-…`);
  - the shop in the WebView, readable, nothing overflows; it scrolls (`-07-`, `-12-`);
  - the gem purchase: confirmation, then the 303 redirect and the result, 40 gems on the page (`-08-`, `-09-`);
  - the game's counter: still 50 gems in the menu after the page is closed, 40 on returning to the home screen (`HomeInfo`) (`-10a-`, `-10-`);
  - the purchase paid with a unit: two Burst Frogs offered, one checked, the result; the unit list goes from 13 to 12 on returning to the home screen (`-13-` to `-17-`). The displayed capacity goes from 406 to 405: this is the C++ server's rule, which does not count fusion units in the space taken (`AddUnitCount` = 400 plus the slots of the free materials, `gme.GetTeamInfo`); the shop does not touch it;
  - the Presents box: « Boutique : Sac de zel » and « Boutique : Échange d'unité », in French, the title kept as is; "Receive" on the zel: 15,744 → 20,744 (`-18-`, `-19-`);
  - `Fatal signal`: 0; server log: no errors.

## 7. The native channel (bundles)

**Done** (batch B4, 2026-11-14), without a patch, for all clients. Code:
- `internal/shop/native.go`: `NativeBlocks` (a player's three blocks), `BuyNative` (buying a bundle), `NativeBundleID` and `ParseNativeBundleID`, `NativeImageName`, `NativeIcon`; `internal/shop/native_images.go`: the verified images. Compatible additions to the API of § 14: nothing else changes;
- `internal/packets/net_bundles.go`: the three blocks, written by hand (no KDL schema describes them);
- `internal/gme/handlers/extensions.go`: the requests an extension serves outside the C++ server's table (`RegisterExtension`), and `InjectNativeBundles`;
- `internal/gme/handlers/shop/bundles.go`: `BundlePurchase`, `BundleCategoryRefresh`, `Enable`; `UserInfo` and `HomeInfo` (`internal/gme/handlers/boot`) add the blocks;
- `cmd/bfserver/shop.go` (`enableNativeShop`): everything opens with `BF_SHOP`; startup log: "boutique : canal natif ouvert".

**What the server sends**: the blocks `7itHlDro`, `K72eC4nz` and `yT8fs6jL` of the player's native catalogue (`Catalog(…, ChannelNative)`: active category, active offer of the native channel, open period or "always", level, Sandbox mode). A sold-out offer or one at its limit stays there, with 0 purchases left.
- They go out in `UserInfo` (login), `HomeInfo` (**every entry into the home screen**: a change made in the admin is seen on returning to the home screen; seen on screen), and the responses to `BundlePurchase` and `BundleCategoryRefresh`. Log: `Shop: native bundles sent joueur=… categories=… bundles=…`.
- The client's three parsers are shared by all responses (`GameResponseParser::getResponseObject`, then `parseBodyTag`). Each one clears its list at the **first key of the first object** and adds an object at its **last key** (`readParam(objet, clé, nom, valeur, dernière)`): an empty array clears nothing. The blocks are added at the end of the object, after the original response.
- **No native offer open: no block.** The response stays the one from before, byte for byte (test `TestNativeISO`). The client then keeps what it had received until the game is relaunched; a purchase of a bundle that has disappeared is rejected by the server.

| Client field | Value | Read by the client |
|---|---|---|
| category `T2bifltU` | category id | string, then `StrToInt` |
| category `In7lGGLn` | **file name** of the image (`banner_EvoMat.png`) | `getTextureForResource(nom)`: the client stores its files flat, by name (`files/` of the package). A path (`/bundleshop/…`) is not found there: empty image, invisible category (seen on screen, fixed) |
| category `2r4EoNt4`, `fru8e2rL` | order; bundle ids, "2001,4001" | `splitInt` on "," |
| category `qA7M9EjP`, `SzV0Nps7` | start (the earliest of the offers), end = **now + 1 year** | Unix seconds (`StrToLong`). `ShopTopScene::updateEvent` sends `BundleCategoryRefresh` every 2 s as long as an end is past by the phone's clock, and nothing can remove a category (above): so a category's end is never that of its offers |
| bundle `j10diyl9` | **offer × 1,000 + version mod 1,000** (below) | `StrToInt` (int32), sent back as is by `BundlePurchaseRequest` |
| `23L78yG5`, `b5z9dFdk`, `XuJL4pc5` | title, text (language of the request, otherwise the player's, X14), order | — |
| `h1g93csR` | gems of the cost (0: free) | compared with `UserTeamInfo::getBraveCoin()`: "Insufficient Gems" |
| `uK391dP3` | `Left` of the service (player and stock), **999** without a limit | 0: "The selected bundle is sold out!" |
| `u3bDi9sT` | seconds until the end of the period (1 year for "always") | the "Limited Time" timer; 0 or less: "expired" (`getTimeLeft() <= 0`). **Neither 0 nor -1**: the bundle would be expired |
| `qA7M9EjP`, `SzV0Nps7` of the bundle | start and end, `%Y-%m-%d %H:%M:%S`, **Paris time plus the offset of the server's time zone** (since 2026-11-21, intended deviation E44) | `getTimeLeft` recomputes `mktime(fin) − horloge du client`. The up-to-date client (module `heure`) sets its clock to the server's wall-clock time (time + offset, read by `getServerTimeZone.php`): the date goes out shifted by as much, and the timer is right on a phone on Paris time (off by the time difference elsewhere). A client without the module keeps the original game's clock, time − 8 h (`SERVER_TIME − 0x7080`, a "PST" time): its timer counts 8 h + offset too many. Before 2026-11-21, the date went out 8 h earlier, right for that old client alone (seen on screen: without this offset, "365D 07H" instead of "364D 23H") |
| `v7xaO3qi`, `Ku193P3d`, `2kd932d9` | 0, empty, empty | `v7xaO3qi`: timer at the top (not tested); the other two are read nowhere in the scenes examined |
| `wXTxs50z` | **always empty** | otherwise, Google Play path |
| `l8DijpA5` | file name of the offer's image | read by none of the scenes examined |
| `u5W8kvoT` | file name of the icon, `chest_thum.png` by default | `BundlePurchaseScene::downloadFiles` requests it under `/bundle/`; drawn **at its own size** in the list |
| `yT8fs6jL` | per content item: bundle, type (gift code), id (0 without id), quantity, parameter (a unit's skill), subscription 0 | the client's names and thumbnails ("Zel x30000", "Green Grass x10") |

**The offer's version: in the bundle id.** The client sends back only `j10diyl9` (`BundlePurchaseRequest::createBody`), and it showed the player the price and the content of a precise version ("Do you want to buy this bundle for 5 Gems?"). Reloading the version at purchase time would make them pay a price, or receive a content, they did not see. `BuyNative` reloads the offer: if the version is equal modulo 1,000, the purchase is made on the version on sale (`Buy` checks it again under the lock); otherwise, version 0, which `Buy` rejects (`offer_changed`) **after** having recognised a replay (a resend returns the original purchase even if the offer has changed since). 1,000 versions: a discrepancy goes unnoticed only after exactly 1,000 changes between display and purchase; offer ids go up to 2,147,482 (`MaxNativeOfferID`).

**`BundlePurchase`** (`D3gyT3b3`, key `a8pE3x39`):
- `K72eC4nz[0].j10diyl9` (string or number), the player by `IKqx1Cn9`; `BuyNative`: `Buy`, native channel, quantity 1, replay token `NativeRequestKey(RequestTag)` = `native:<client_id>`. The `client_id` (`aV6cLn3v`) is the same when a request is resent and changes with each request (corpus capture: 141662, 1717008, 2094712…, increasing; on the emulator: 34461029, 37540576); empty: rejected (`bad_request`). The token is kept forever (`UNIQUE(user_id, request_key)`): two purchases by a player on the same `client_id`, in different launches of the game, would count as one (the second would return the first); not observed, the value varying widely from one launch to the next.
- **Successful**, or resend of a purchase already made: `{"fEi17cnx":[team_info], <the three blocks>}`. The header immediately shows the debited gems and the number of gifts; the client displays "Bundle Purchase Successful", buttons Presents (the Presents box) and Close.
- **Rejected by the server** (sold out or limit reached in the meantime, gems spent elsewhere, offer changed, closed, outside the period, too many gems…): `RefuseToHome` with the service's text (`Refusal.Text`) in the language of the request, otherwise the player's. The client shows the message ("L'offre a changé : vérifiez-la de nouveau.", seen on screen), then returns to the home screen, where `HomeInfo` sends the updated list.
- The rejections that **the client can show by itself**, without a request: "sold out" (`uK391dP3` = 0), "expired" (timer at 0), "Insufficient Gems" (header below the cost; "Yes" opens the native gem shop, empty: § 9, limitation).
- **An invalid request** is never "Something went wrong": a body without a player (`Missing user_id`), a player missing from the database or who is not the one of the connection give the service's `player_not_found` rejection ("Unknown player. Reopen the shop from the game.", "Joueur inconnu. Rouvrez la boutique depuis le jeu."), an unreadable or unknown bundle id `offer_not_found` ("This offer is no longer on sale."), in the language of the request, with a return to the home screen. An unknown or expired session keeps the response of all requests ("Your session has expired. Please restart the game."); only a database error remains a server error.

**`BundleCategoryRefresh`** (`swarOb4u`, key `GeJa9uTe`): the three blocks; `{}` with no offer open for the player. With a category end one year away, the client only sends it with a clock far ahead.

**The extension requests.** The `getHandler` table must stay the C++ server's (`TestRegistryMatchesCpp`). The two requests live in `extensionRegistry` (`internal/gme/handlers/extensions.go`), with their key from `internal/protocol`: `getHandler` only sees them if registered (`RegisterExtension`, at startup by `Enable`), **served at that moment** (their condition, reloaded on each request) and with the exact id (no routing by hash). Otherwise, they follow the C++ server's path: id missing from the table, ReturnToGame, "This feature isn't available on this server yet. Returning to Home.", same logs (`Unsupported request D3gyT3b3 — no handler registered`), same dump (`unsupported`).

**Identical to the C++ by construction: the two requests are served only if a native offer is on sale.** Their condition is `Service.NativeOpen`: an active offer, sold on the native channel, from an active category, within one of its periods (or "always"), for at least one player (the minimum level and Sandbox mode, specific to each player, do not count). Without such an offer, `BundlePurchase` and `BundleCategoryRefresh` respond like the C++ server, byte for byte, even with `BF_SHOP` enabled; also if the database does not answer this read.
- **Why this rule**, rather than "served as soon as `BF_SHOP` is enabled": the `bfdiff` scenario `frame` (`data/diff/frame-f.json`, batch F, step 30) sends a `BundlePurchaseRequest` with only the connection (gumi, token), without a player or a bundle, and expects the C++ server's response; the first version of batch B4 answered it with "Something went wrong" (check of 2026-11-14, `data/diff/w11/final-l119-225919`). The `bfdiff` databases have no offer: the rule makes this step identical without disabling `BF_SHOP`. It is also the rule for the blocks (no block with no offer open for the player): without a native offer, the server serves nothing more than the C++ server.
- **A native offer that has disappeared** (suspended, archived, period over) while a client still keeps its list: if no native offer is on sale any more, its purchase gets the C++ server's response ("This feature isn't available…", return to the home screen); otherwise the service's rejection.
- **`BF_SHOP=false`**: no blocks, no requests, no page; every response is the C++ server's, byte for byte. No other switch is needed.

**The images (V1, decision 9): those the client already has.** The client has all the game's content, downloaded at first launch and stored flat (`files/`: `banner_limitedtimebundle_2020.png`, `chest_thum.png`…). The server sends only the file name (`NativeImageName`): the admin can enter the content path, which can be checked in the dump. List verified on 2026-11-14 in the dump (`data/game/assets/content`) and in the emulator client's files:
- **categories** (`In7lGGLn`, 600 × 150): the **115 banners `bundleshop/banner_*.png`**, those of the original game's bundle categories (`banner_EvoMat.png`, `banner_SummonTicket.png`, `banner_limitedtimebundle_2020.png`, `banner_dbbresources_2020.png`, `banner_bundle_2022_Fire.png`…). Full list: `shop.NativeCategoryImages`;
- **bundle icons** (`u5W8kvoT`): **`chest_thum.png`** and **`chest_thum_target.png`** (102 × 102, `bundle/`). The other images of `bundle/` (`bundle_consecutive.png`, `bundle_homecoming.png`, `bundle_nonpaying.png`, `bundle_returnplayer.png` at 486 × 356, `header_bundle*.png`) are **mock-ups** from the original game, drawn at their own size over the list (seen on screen: "Image / Consecutive Bundle / TIME LEFT"): to be avoided. List: `shop.NativeIcons`;
- the admin offers them (choice lists of the fields "Image" of a category, "Image" and "Icon" of an offer); another name is still allowed. **V2** (our own images, served by the file server) is not done: a name unknown to the client is only looked up locally, and nothing has been tried to download it.

**Tests (batch B4)**:
- **Go, fix of 2026-11-14 (23:00)**: `TestFrameBundlePurchase` (`internal/gme/handlers/shop`, through the dispatcher, encrypted requests): step 30 of the `frame` scenario, `BF_SHOP` enabled, without an offer, with a page-only offer, a native offer in draft, from a category in draft, then archived category: the C++ server's response byte for byte and its log, for `BundlePurchase` and `BundleCategoryRefresh`; a native offer on sale: the same request rejected cleanly (English, French), unreadable body (session, never "Something went wrong"), unreadable or unknown bundle, player who is not the one of the connection, then the normal purchase; `TestNativeOpen` (`internal/shop`: empty shop, page only, category in draft, offer on sale even if restricted to level 999, period over, suspended); `TestExtensions` (false condition: the C++ behaviour, handler not called).
- **Go**: `TestNativeBundleID`, `TestNativeBlocks` (empty, page only, category in draft, per player and level, language, periods, remaining counts, version, archived category), `TestBuyNative` (debit, gifts, replay even after a change of the offer, limit, without `client_id`, gems, unknown or unreadable bundle, version, channel, outside the period) in `internal/shop`; `TestNativeISO` (`HomeInfo` identical byte for byte, channel closed, open without an offer, with a page-only offer, then with the blocks, in French), `TestUserInfoNativeBundlesISO` (`internal/gme/handlers/boot`, oracle cache: `UserInfo` identical byte for byte, channel open without an offer then closed again; with an offer, the same followed by the blocks) and `TestBundleHandlers` (purchase, `team_info` and blocks, replay byte for byte, rejections in English and French, version, unknown bundle or bundle as a number, gems, unknown player, refresh) in `internal/gme/handlers/shop`; `TestExtensions` (closed: the C++ server's response byte for byte; open: body, key, tag; no hashing) and `TestInjectNativeBundles` (exact JSON of the three blocks) in `internal/gme/handlers`.
- **Checks**: `BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...` green (66 packages), `vet` and `gofmt` clean; **PostgreSQL** (own container and network, `bf-b4-pg`, `bf-b4-net`): `-tags bfpgtest` green on `internal/shop`, `internal/gme/handlers`, `internal/gme/handlers/shop`, `internal/gme/handlers/boot` and `internal/webadmin/shop`, and the inventory (`./internal/db -run Postgres`). No new SQL query.
- **Emulator: seen on 2026-11-14** (22:03 to 22:33), stack `bf-b4` (image of the tree, copies of the `bf-dev` volumes by tar stream, its eight layers; admin on 9192, game on 9972), one category (`banner_limitedtimebundle_2020.png`) and two bundles created through the stack's admin ("Welcome gift", free: 20,000 zel and a summon ticket; "Material pack": 30,000 zel and 10 Green Grass for 5 gems; limit 1). Screenshots `data/web/screens/b4-ecran-*.png` (outside git):
  - original client patched with `--accounts` only (English): the "Limited Time Bundle" banner in the Shop menu (`-01-`); the "Bundle Packs" list, icons, "Packs Left:1", "Limited Time:364D 23H…" (`-02-`); the "Bundle Contents" detail (Zel x30000, Green Grass x10, 5 gems, Buy) (`-03-`); "Do you want to buy this bundle for 5 Gems?" (`-04-`); "Bundle Purchase Successful", **50 → 45 gems** in the header (`-05-`); Presents: "Green Grass x10" and "30000 Zel", "Shop: Material pack" (`-06-`); Receive: zel 15,744 → 45,744 (`-07-`); back to the list: "Packs Left:0" (`-08-`), Buy: "**The selected bundle is sold out!**", without a request (`-09-`); the free one bought (`-10-`, `-11-`);
  - client `--accounts --language`, game in French: names and texts in French, "Packs restants", "Durée limitée" (`-12-`); "Le pack sélectionné est épuisé !" (`-13-`); timer stable after the recomputation by the server's time (`-14-`); two more bundles created through the admin: the icon `bundle_consecutive.png`, a mock-up drawn over the list (`-15-`, removed from the offered images); "**Gemmes insuffisantes** — Acheter des gemmes ?" (`-16-`); "Achat du pack réussi" (`-17-`); the Chest: "Boutique : Lot du soir", "Boutique : Welcome gift" (`-18-`); the offer changed through the admin while the client keeps the old list: "**L'offre a changé : vérifiez-la de nouveau.**", then the home screen and the updated list (`-19-`);
  - in the database: three `native` purchases, tokens `native:34461029`…; `Fatal signal`: 0; server log: no error.
- **Not seen**: "expired" on tap (a period that ends while the player is watching), `BundleCategoryRefresh` sent by the client, `v7xaO3qi` (timer at the top), a phone outside Paris time, a unit as native content.

## 8. Links with what exists

- **Native expansions** (Unit+, Item+, Friend+, energy, orbs, Colosseum tickets):
  - we **keep them native**: the client computes and shows the price itself, and `ShopUse` recomputes it;
  - new page `/shop/expansions`: it changes the six keys of `define_mst` through the overlay (`server/mst/defines_mst.json`, W9 mechanism: validation, version, audit);
  - the server must be restarted, and the client sees the price at the next `Initialize`;
  - no limit and no period for them: the client has no notion of them;
  - a shop offer can also give an expansion (§ 3), with a limit and periods.
- **The Bazaar** (`event_exchange.json`, editor `/events/bazaar`, table `user_exchange_purchases`):
  - it stays separate: it is the economy of event tokens;
  - the shop takes over its limit scheme (guarded upsert);
  - it accepts event tokens as a cost (§ 3).
  - Note: X9, cited by the request, refers to the units published to the client, not to the Bazaar.
- **W10 gifts**:
  - the same kinds, the same bounds and the same validation (`GiftKinds`, `checkGift`);
  - the same delivery (`gme.AddUserPresent`);
  - the same withdrawal of unclaimed gifts for a refund (like `WithdrawCampaign`).
- **Account page and in-game pages (X1, X3)**: the page token, and `TransferCodeIssue` for the patch.
- **Language (X14)**: the page, the gift texts and the names of the native bundles.
- **E24**: no unit unknown to the client.
- **Player record** (`players.md`): new section "Shop purchases" (date, offer, cost, contents, gifts claimed or not).

## 9. The `--shop` patch (option a)

**Done** (batch B5, 2026-11-14). Details of the patch, its checks and its guarantees: [accounts-client.md](../accounts-client.md#9-shop---shop-batch-b5-of-the-shop) § 9. Server side: X15, part B5, of [intended-deviations.md](../intended-deviations.md).

**Effect**: the Gems button of the Shop menu opens the shop page (§ 6) in the WebView, instead of `ShopBuyCoinScene`. The rest of the menu does not change: the expansions and the bundles stay native. Close closes the page and returns to the Shop menu.

**Build**: `scripts/tools.sh bash scripts/patch-apk.sh --accounts [--language] --shop "<apk>" <host>`, output `bf-accounts[-language]-shop-<host>.apk`.
- `--shop` **requires `--accounts`** (decision 8), which provides the shared code and the page token: on its own, it is rejected by `patch-apk.sh` (code 2) and by `bfpatch.py`.
- **Without `--shop`, nothing changes**: six fresh builds (`--accounts`, `--accounts --language`, no option, `--tls ca`, on both hosts) are byte-identical to the APKs of `data/out`.

**The `libgame.so` patches**: source `scripts/shop/shop.s`, assembled by `scripts/accounts/assemble.py --source`, into `scripts/shop/patches.json` (3 patches, 276 bytes). Each address of the plan was re-read in the original lib before use (a working directory outside the repository); all were right.

| Address | Change |
|---|---|
| `0x1ad6738` (`ShopTopScene::touchBegan`, item 1) | `mov w1, #0x2c1 ; b 0x1ad6890` (`changeSceneWithSceneID(705)`) becomes `bl shop_open ; b 0x1ad6898` (the epilogue, which returns 1). The site has only two instructions before the next item (`0x1ad6740`, target of a `tbz`): `shop_open` takes `this` from `x19`, where the prologue put it (`0x1ad66e8`) |
| vtable `_ZTV12ShopTopScene` (`0x27cf8d0`), entry `checkConnectResult`: `0x27cfbf0` (`.rela.dyn` no. 100,569, offset `0x9656a0`) | relocation `R_AARCH64_ABS64` to `GameScene::checkConnectResult` → `R_AARCH64_RELATIVE` to `shop_response`. `ShopTopScene` has no version of its own, like `MenuTopScene` |
| `0x1360090` to `0x1360183`, in another Cortex-A53 erratum area (`0x1360088` to `0x136107c`) | `shop_open` and `shop_response`: 61 instructions (244 bytes). The `--accounts` area stays entirely for `--accounts`. These bytes stay zero without the option |

**The added code:**
- **`shop_open`**: a copy of `account_request` (40 instructions) that sets **`#shop`** as the password (`#boutique` in the builds before 2026-12-06; the server accepts both for good) (`UserInfo::setPassword`, a libc++ short string built on the stack) instead of the empty string, and sets the mark.
  - **Mark**: `ShopTopScene+0x34c`. The object is `0x350` bytes (`operator new(0x350)` at `0x1613e64`, case 700 of `getGameScene`, the only call of the constructor: no derived class). Its own members end at byte `+0x348` (constructor `0x1ad56b4`): `0x349`…`0x34f` is padding, as in `MenuTopScene`. Check redone on all functions: no function of `ShopTopScene` accesses it, `GameScene` ends at `0x338`, and the class typeinfo is used elsewhere only for a type test (`__dynamic_cast`).
- **`shop_response`** (21 instructions):
  - with the mark: `account_handle(this, 0x34c)` from `--accounts`, which opens the WebView or shows the rejection; then the password is cleared, in both cases;
  - without the mark: tail call of `GameScene::checkConnectResult` (the other requests of the menu, such as `BundleCategoryRefresh`).
- The address of `account_handle` comes from the `patches.json` of `--accounts` (directive `@requires`, added to `assemble.py`); `bfpatch.py` compares it again when applying both.

**Server side** (`issueCode` and `issueShopPage`, `internal/gme/handlers/boot/transfer.go`; `playeraccount.ShopPassword`, `SetShopPage`, `ShopPageURL`, `internal/playeraccount/shop.go`): a `TransferCodeIssue` whose password is `#shop` (`ShopPassword`) or `#boutique` (`ShopPasswordLegacy`, the clients built before 2026-12-06) receives, **when the shop page is served** (`BF_SHOP` and a database: `server.Deps.Shop`, declared at startup by `cmd/bfserver/main.go`), a fresh Account page token and the address `<base>/bf/web/shop?t=<token>`, in the Account page response (the password stays empty there).
- The branch is tested right after the session (without a session: "Please restart the game…", as before), and before the empty password. No code issued, no issuance counted; the tokens are those of the Account page (five live per player, 15 minutes). Log: `TransferCodeIssue: shop page for user <id>`.
- The client cannot type `#` in an input field (`filterText`, mode 4, `accounts-client.md` § 5). A real transfer password therefore cannot be `#shop` or `#boutique`.
- **Page not served** (`BF_SHOP=false`, or no database): **today's rejection**, as batch B5 plans, and not the Account page that this plan proposed: `issueCode` rejects `#shop` and `#boutique` through `account.ValidTransferPassword` (4 to 12 letters or digits), with "Password must be 4-12 letters or numbers." (`RefuseToRetry`). No transfer password is set, nothing is written; the player sees this message and stays in the Shop menu. It is also the response of the C++ server, which applies the same rule (`AccountSecurity.hpp`, `ValidTransferPassword`): the switch turned off keeps the server identical to the C++.
- **bfdiff does not compare this path**: no scenario of `cmd/bfdiff/scenarios/` sends `#shop` or `#boutique` (`TransferCodeIssue` passwords: `ab`, `pass1234`, `faux`, `motdepasse9`, `1234`). The regression settings need not disable `BF_SHOP`.

**Limits:**
- The other paths to the gem shop ("Insufficient Gems → Buy Gems?" from many scenes, bundles, missions, pending Google receipt) still lead to `ShopBuyCoinScene`, empty (decision 12).
- Redirecting them (for example `ShopBuyCoinScene::onSceneVisible` opening the page) would be a V2 of the patch.
- As for the page through Account (§ 1.5): gems, zel and karma update in the header on return to the home screen.

**Tests (batch B5)**:
- **Go**: `TestTransferCodeIssueShopPage` (`internal/gme/handlers/boot`): page not served (today's rejection, nothing in the database); page served (exact address, player token valid 15 minutes, no code and no issuance counted, empty password in the response); tokens shared with the Account page; empty password and real password unchanged; neighbouring passwords (`#Shop`, `#Boutique`, `#boutique `…) rejected; base of the address; without a usable host; without a session.
- **Patch**: guarantees of `accounts-client.md` § 9.5 (a working script outside the repository).
- **Over HTTP**, stack `bf-b5` (copy of `bf-dev`, eight layers, image of the tree; one offer of the page channel created through its admin): "#boutique" (the password of that build) returns the page address, which opens with its token (200); with `BF_SHOP=false`, the rejection (command 2, "Password must be 4-12 letters or numbers.") and the page in 404.
- **Emulator: seen on 2026-11-14** (22:34 to 22:47; stack `bf-b5`, client `--accounts --language --shop`, account "Ada"): Menu › Shop › Gems opens the page; a purchase (50 → 40 gems); the gift "Shop: B5 Zel bag" received (15,744 → 20,744 zel); return to the Shop menu (WebView cross, and the page's Close); Unit+ and Item+ bought (`ShopUse`); the Account page; with `BF_SHOP=false`, the rejection message then the Shop menu intact. `Fatal signal`: 0. Details and screenshots: [accounts-client.md](../accounts-client.md#97-tests-on-the-emulator) § 9.7.

## 10. Extension X15, switches and tests

**X15: shop managed by the admin** (the next number of `docs/intended-deviations.md`; update its header, which still says "X1 to X13"):
- **Where**: `internal/shop`, `internal/gme/handlers/shop`, `internal/webadmin/shop`, the route `/bf/web/shop`, the `#shop` branch of `TransferCodeIssue` (also `#boutique`), the migration `<date>_Shop`.
- **New behaviour**:
  - the bundle blocks in `UserInfo` (and `HomeInfo`) when a native offer is open;
  - `BundlePurchase` and `BundleCategoryRefresh` handled, instead of "feature unavailable";
  - the player page.
- **Original client**: it can show everything without a patch (§ 1.4).
- **Identical to the C++ kept**: `BF_SHOP=false`, or no native offer on sale. No block sent, and both requests follow the path of the C++ server byte for byte: not registered with `BF_SHOP=false`; registered but not served without a native offer on sale (condition `NativeOpen`, re-read on each request, § 7). The page (batch B3) is in 404 only with `BF_SHOP=false`; without an active offer, it says "Aucune offre pour le moment.". Neither it nor the Account page link touches a response compared by bfdiff (§ 6).

**Tests:**
- **Go** (`BF_GO_COPY=1 scripts/go.sh test ./cmd/... ./internal/...`):
  - validation of an offer;
  - purchase: free, composite cost, limit (per period, day, week), stock, periods, stale version, gem cap, protected units;
  - replay: the same `request_key` debits only once;
  - **races**: two simultaneous purchases of the last offer in stock; two devices of the same player at the limit. Same method as E15 to E19;
  - native handlers: encoding of the three blocks, rejections;
  - page: token, language, redirection, single-use token;
  - admin: routes, rights, audit;
  - migration: `TestMigrateExtensionsOnExistingBase` and the inventory schema.
- **PostgreSQL**: the same tests with `BF_DB_DRIVER=postgres` (`RETURNING`, `ON CONFLICT … DO UPDATE … WHERE`).
- **Web end to end** (`scripts/web-e2e.sh`): the admin creates an offer; the player buys it on the page; the gift is in their box. On a `-p bf-<batch>` stack, never on `bf-dev`.
- **Emulator**, for everything that is "to be confirmed on screen":
  1. category image in the Shop menu;
  2. list and detail, texts, timer and time zone;
  3. purchase with gems, "Presents", claiming a unit;
  4. sold out, limit, expired, insufficient gems;
  5. page through Account;
  6. `--shop`: the Gems button opens the page;
  7. gems and units seen after a purchase on the page, with return to the home screen;
  8. unpatched client: the bundles work.
- **bfdiff**: **0 differences** expected, `BF_SHOP` disabled or at its default. The `frame` scenario (`data/diff/frame-f.json`, batch F, step 30) **does send `BundlePurchase`** (`D3gyT3b3`, the only connection in the body); no other sends `D3gyT3b3` or `swarOb4u`. Their databases have no native offer: both requests follow the path of the C++ server there (§ 7, `TestFrameBundlePurchase`). The first version of batch B4 served these requests as soon as `BF_SHOP` was active and answered "Something went wrong" at this step (check of 2026-11-14): fixed.

## 11. The admin

**Done** (batch B2, 2026-11-14).

Module `internal/webadmin/shop`, registered by `cmd/bfserver/web_shop.go`: Game menu, entry "Shop", after the gifts.
- The pages work without scripts, like the gifts: the confirmations (`data-confirm`) and the unit or item pickers (`/search/units`, `/search/items`) are only enhancements; without scripts, you type the id.
- **Language**: the interface is in English by default, French available, like the whole admin (`docs/web.md`). Offer and category texts are entered in English and in French. "Dry run" shows both. The player texts (`internal/web/i18n`) are the business of the player page (B3).

**The service in `cmd/bfserver`** (for B3 and B4):
- `cmd/bfserver/shop.go` holds `shopService(d *db.DB, log *slog.Logger) *shop.Service`. It creates one service per database on the first call, then always returns the same one: admin (`web_shop.go`), player tab (`web_players.go`), player page and upcoming native channel.
- For B3: done differently. The player page is served by `internal/server` (like the Account page, and not by the in-game pages, which have their own switch): `server.Deps.Shop`, filled by `shopPageService(cfg, base, journal)` (`shop.go`), nil when `BF_SHOP` disables it.
- The service opens no route and reads no variable. The `BF_SHOP` switch (§ 6) is left to B3.

The pages follow the redesign of the admin of December 2026: a new offer starts from an intention, every
page says in one sentence what it is about to do, and a write ends on a receipt and what to do next.

**The shop** (`GET /shop`) shows the sections (the categories of the model) and their offers in the
order the players see, each offer as a card: picture, content, price, state, dates, sales, and the
first thing that is wrong with it. The tabs are addresses: `?filter=on-sale`, `soon` (starts or ends
within three days), `problems`, `upcoming`, `draft`, `suspended`, `ended`, `archive`; without a filter,
everything except the archived offers. The arrows (`POST /shop/offers/{id}/order` and
`/shop/categories/{id}/order`, `direction=up|down`) move by one place, without script: `shop.MoveOffer`
and `shop.MoveCategory` renumber the neighbours in one transaction and do not change the version of an
offer, so an open form stays valid.

**An offer by intention** (`GET /shop/new`):
- `?model=` `starter`, `weekly`, `event`, `comeback` or `single` fills the form with an example;
  `?from=<id>` copies an offer (without its sales); `?dates=` `weekend`, `week`, `twoweeks` or `month`
  sets one period from now; `?category=<id>` files it in a section.
- What the player receives and pays are rows: `lot<N>_type`, `_id` (a name or an id), `_n`, `_p` (the
  extra skill of a unit), and `cost<N>_…`. The buttons are submissions, so they work without script:
  `op=add:<type>`, `remove:<N>`, `addcost:<type>`, `removecost:<N>`, `dates:<period>`; nothing is written.
- `op=check` validates, `op=save` writes a draft (or the changes), `op=sell` writes it and puts it on sale.
  A closed section refuses `sell` unless its box is ticked (`open_category=1`), which opens it too. If the
  offer is saved and cannot be put on sale, its page says why.
- Beside the form: the offer read back in a sentence and the page as the player's phone shows it. `sell.js`
  (served at `/shop/sell.js`) refreshes both while typing; it is optional.
- **Is the price sane?** `diag.OfferReview` ([diagnostics.md](diagnostics.md#shop_review-does-this-offer-make-sense))
  compares it with the other offers that give the same thing for the same currency, and with what the content
  gives back. It informs; it does not refuse.

**A refund** says what goes back to the player and what leaves their Presents box before the password is
asked. A purchase that cannot be refunded says why, and proposes a gift of the same price, already
filled in (`/players/{id}/give`).

| Route | Right | Role |
|---|---|---|
| `GET /shop` | view | The shop in the order of the players, tabs and problems (above) |
| `GET /shop/new`, `POST` | `content.write` | New offer from a model (`?model=`), another offer (`?from=`, `&dates=`) or nothing (above); `?category=<id>` chooses its section. The problems of the service are attached to their fields and what was typed stays |
| `GET /shop/offers/{id}` | view | The offer: receipt and what to do next after a write (announce it, with the text already written), state, sentence, contents and price with their pictures, points to fix, phone preview, statistics, sales per day, last 20 purchases, settings and log |
| `GET`, `POST /shop/offers/{id}/edit` | `content.write` | The version read goes into the form. A change made in the meantime gives **409** ("changed in the meantime"): nothing is written, the inputs stay. Stock below sales: 409 on the field. An active offer keeps a period or "always". An archived offer redirects to its record |
| `POST /shop/offers/{id}/{activate,suspend,archive,duplicate}` | `content.write` | Selling and pausing are done at once and undone from the receipt; archiving is confirmed by a dialog. A state that does not allow it: 409. The copy is a draft (the page copies through `/shop/new?from=` instead) |
| `POST /shop/offers/{id}/order`, `POST /shop/categories/{id}/order` | `content.write` | One place up or down |
| `GET`, `POST /shop/categories`; `GET`, `POST /shop/categories/{id}`; `POST /shop/categories/{id}/{activate,draft,archive}` | view; `content.write` | Sections: titles, banner, order, state (draft, live, archived), offers of each. The lead says whether players see the section; "Sell something in this section" opens `/shop/new?category=<id>` |
| `GET /shop/purchases` | view | Purchases as sentences ("Kaelis bought Starter pack for 50 gems"): quick filters, then offer, player, state, from, to (server time); 50 per page |
| `GET /shop/purchases/export` | `players.export`, sensitive mode | CSV, same filters, 10,000 rows at most: purchase, date (UTC, RFC 3339), player, offer, title, version, channel, quantity, cost, contents, units given, gifts, state, refund. Cells that look like a formula are neutralised, as in the log export |
| `GET /shop/purchases/{id}` | view | One purchase: player, offer and version, cost, contents, units given, gifts (claimed, pending or withdrawn, according to `admincore.ListGifts`), gifts of the refund |
| `POST /shop/purchases/{id}/refund` | `players.write`, **sensitive mode** (`Mux.Sensitive`) | `shop.Refund` (§ 14.5), after the page has said what goes back and what is taken back; mandatory reason (500 characters), written to the audit log. 409 if the purchase is already refunded, if a gift is claimed or if an expansion is applied |
| `GET /shop/statistics` | view | Over a range of days (30 by default, server time): one sentence on the balance of gems, then purchases, gems spent and gems delivered, per offer and per day (`DailyStats`); shortcuts for 7, 30 and 90 days |
| `GET`, `POST /shop/expansions` | view; `content.write` | "Slots and energy": the prices of the native expansions (below) |
| `GET /players/{id}/shop` | view | "Shop purchases" tab of a player's record ("Players" module): the last 100 purchases, what was paid and received in words, their state and what became of their gifts (picked up, waiting, taken back) |

- **Rights** (existing roles, `internal/adminauth/roles.go`):
  - the reader sees everything, except the CSV export;
  - the editor creates, modifies and sells (`content.write`), exports (`players.export`) and refunds (`players.write`);
  - the owner can do everything.
- **Audit**: written by the service, in the transaction of the write, and its rejections too (stale version, state, stock). A form that validation rejects does not reach the service: nothing is written or audited, as for the gifts.
  - `shop.offer.{create,update,activate,pause,archive,duplicate}`, target `offer`;
  - `shop.category.{create,update,state}`, target `category`;
  - `shop.purchase.refund`, target the player, the reason in `after`;
  - the native prices: the overlay line (`overlay.write`, or `overlay.delete` for the return to the image), with the summary "boutique.agrandissements : …".
  - Player purchases are not admin actions: they go into `shop_purchases` and into the server log, with the `shop.purchase.buy` line in the player's name (§ 14.4).
- **Times**: periods are entered and shown in server time (`TZ`, `gme.LocalZone`), like the other dates of the admin, with the browser's local time. The hour that is missing or repeated at a clock change is read as `time.Date` reads it.
- **Statistics**, in tables:
  - per offer: purchases, quantity, distinct buyers, refunds, total debited and delivered per key, units given, gifts claimed, pending or withdrawn, remaining stock; then the sales per day;
  - for the whole shop: purchases, gems spent and gems delivered per day, and the summary of each offer over the range (10,000 purchases at most, flagged beyond).

**Native expansions** (§ 8, decision 7): done, it was simple.
- `internal/overlay/shop_prices.go`: `ShopPrices()` and `ShopPricesChange(values, baseSHA)`, modelled on the login campaign window.
  - Override in object mode of `server/mst/defines_mst.json`, reduced to the keys that differ from the image.
  - The other keys already overridden are kept. No key left: the override is removed.
- The six keys and their bounds, according to `shop_use.go`:

  | Expansion | Key | Bounds | Remark |
  |---|---|---|---|
  | Unit+ | `I73XkAQi` | 1 to 9,999 | at 0, ShopUse would reject every purchase, while the client would show it as free |
  | Item+ | `CA01vo2Q` | 1 to 9,999 | same |
  | Friend+ | `3Ep5akHJ` | 1 to 9,999 | same |
  | energy | `C8KkHGa7` | 0 to 9,999 | at 0, the refill is free |
  | arena orbs | `sy9G24Su` | 0 to 9,999 | same |
  | Colosseum tickets | `OjAiNSoh` | 1 to 99 | tickets per gem, not a price |

- The page offers "Check" (dry-run validation of the overlay), "Save the prices" (version kept, audit) and "Back to the original prices". Its receipt undoes the last write, as in [gifts.md](gifts.md#settings).
- The form carries the fingerprint of the override: a write made in the meantime gives 409.
- The effect comes **at the next startup**: the cache reads `defines_mst.json` at startup. The client sees the price at the next `Initialize`, and ShopUse recomputes it from the same table.

**Tests (batch B2)**:
- **Go**, `BF_GO_COPY=1 scripts/go.sh test ./internal/webadmin/shop/`:
  - `TestOfferPages`: list, filters, form, validation shown and attached to the fields (including decision 10), "dry run" without writing, preview in English and in French, draft, activation, duplication, suspension, archiving, rejected state (409), unknown action (404), audit;
  - `TestSell`: model, rows added and removed without script, a name in place of an id, weekend, closed section opened with the offer, receipt, copy, order;
  - `TestShopProblems`: the sanity of a price, the tab of the problems;
  - `TestStaleVersion`: stale version (409, inputs kept, nothing written), stock equal to sales, active offer without a period;
  - `TestCategories`: categories, and a native offer that requires a category with an image;
  - `TestPurchasesExportRefund`: log, filters, statistics, record, CSV export (formula neutralised); refund in sensitive mode (re-entry required beyond 10 minutes), mandatory reason, audit with the reason, second refund rejected;
  - `TestRights`: reader and editor, route by route;
  - `TestPrices`: out-of-bounds prices, check, write, reload, conflict, return to the image, audit;
  - `TestBudgets`: 61 offers and 3,000 purchases; each page is under 11 KiB compressed and under 25 ms (safeguards: 60 KiB, 2 s).
- Elsewhere: `internal/webadmin/players` (`TestShopTab`) and `internal/overlay` (`TestShopPrices`: real write, then reload as the cache will do it at startup).
- **PostgreSQL**, with a container and a network of its own (`bf-b2-pg`, `bf-b2-net`):
  - `-tags bfpgtest` on `internal/shop`, `internal/webadmin/shop`, `internal/webadmin/players`, `internal/overlay` and `cmd/bfserver`: green;
  - inventory (`./internal/db -run Postgres`): 1,337 queries checked.
- **Browser** (`docker/e2e/b2.py`, image `bf-e2e:1.55.0`), on a separate stack (`-p bf-b2`, admin on `127.0.0.1:9182`), never `bf-dev`:
  ```bash
  export BF_TAG=b2 BF_WEB_ADMIN_PORT=9182 BF_WEB_ADMIN_PASSWORD='…'
  C="docker compose -p bf-b2 -f docker/dev/compose.yaml -f docker/dev/compose.web.yaml"
  $C up -d --build --wait bfserver && $C stop bfserver
  docker run --rm -i -v bf-b2_bfdb:/data/db bf-e2e:1.55.0 python3 - /data/db/gme.sqlite < docker/e2e/seeds/b2.py
  docker run --rm -v bf-b2_bfdb:/data/db alpine:3.23 chown -R 65532:65532 /data/db && $C up -d --wait bfserver
  BF_E2E_SCRIPT=docker/e2e/b2.py BF_E2E_ONLY=before BF_E2E_ADMIN_PASSWORD="$BF_WEB_ADMIN_PASSWORD" \
      BF_E2E_OUT="$PWD/data/web/screens/b2-<date>-avant" scripts/web-e2e.sh bf-b2_default
  # purchases through the service API (Go test, tag bfe2e), server stopped
  $C stop bfserver
  BF_GO_COPY=1 GO_DOCKER_ARGS="-v bf-b2_bfdb:/data/db -e BF_E2E_DB=/data/db/gme.sqlite -e BF_E2E_BUYS=TB2A:1,TB2B:1" \
      scripts/go.sh test -tags bfe2e -run TestE2EBuy -v ./internal/webadmin/shop/
  docker run --rm -v bf-b2_bfdb:/data/db alpine:3.23 chown -R 65532:65532 /data/db && $C up -d --wait bfserver
  BF_E2E_SCRIPT=docker/e2e/b2.py BF_E2E_ONLY=after BF_E2E_ADMIN_PASSWORD="$BF_WEB_ADMIN_PASSWORD" \
      BF_E2E_OUT="$PWD/data/web/screens/b2-<date>-apres" scripts/web-e2e.sh bf-b2_default
  $C down -v
  ```
  - First phase: category created then activated; offer entered, validated as a dry run (preview in English and in French), saved, activated, duplicated; the copy modified (version 1 → 2), activated then suspended; list and filters; empty statistics; Unit+ price checked then written to the overlay; pages at 1280, 768 and 375 px without horizontal scrolling; axe-core.
  - In between: `TestE2EBuy` has TB2A and TB2B buy offer 1 through `shop.Service` (`Prepare`, then `Buy`).
  - Second phase: statistics and record with the purchases, log (2 purchases), filter by player, CSV export (header and one row for TB2A), refund of TB2A's purchase (reason, dialog), "Shop" tab of the player's record, audit log line.
  - Result of 2026-11-14: **0 failures** in each of the two phases, in two runs (screenshots in `data/web/screens/b2-1914-*` and `b2-1940-*`, outside git; the second plays the procedure above as is, fresh stack included). The sign-in had just been done: sensitive mode did not ask for the password again (the re-entry is checked by the Go test).

## 12. Decisions to submit to the user

| # | Question | Recommendation |
|---|---|---|
| 1 | Channels and order of implementation | **Native bundles (d) and page through Account (c) first**, without a patch; then `--shop` (a). **No (b)** |
| 2 | Delivery | **Everything through the Presents box** (units, items, currencies, gems). Only expansions apply directly |
| 3 | Gems received beyond 9,999 | **Reject the purchase** (counting the gems pending in the box), rather than lose the excess on claim |
| 4 | Renewal of the per-player limit | the four possible modes; **"each period" by default** |
| 5 | Units as a cost | **Yes, on the page only**, with the guards of § 3 and the confirmation page; never in native |
| 6 | Refund | **Only if nothing has been claimed**: gifts withdrawn, costs returned as gifts. Consumed units are not returned (they would come back at level 1) |
| 7 | Native expansions | **Keep them native**, prices editable through the overlay; sales with a limit go through a shop offer |
| 8 | `--shop` without `--accounts` | **Rejected**: the page token and the shared code come from `--accounts` |
| 9 | Images of the native bundles | **V1: images the client already has**; our own images after a test of the on-screen download |
| 10 | Gems for zel or karma | **Allowed, offer by offer, with a mandatory per-player limit**, to avoid converting zel farming into gems endlessly |
| 11 | Restricted visibility of an offer (minimum level, new players) | **Sandbox mode excluded**, like W10, and minimum level in V1; the other filters later |
| 12 | Other paths to the empty gem shop | **Left as they are in V1**; patch of `ShopBuyCoinScene` in V2 if usage calls for it |
| 13 | Gift text | "Shop: <title>", translated, like the admin gifts |

## 13. Implementation estimate

| Batch | Content | Order of magnitude |
|---|---|---|
| B1 | migration, `internal/shop` (model, validation, purchase, replay), tests, including races and PostgreSQL | ~1,500 lines, tests included |
| B2 | admin: pages, categories, statistics, audit, expansions, player record, e2e | ~1,500 lines, templates included |
| B3 | player page, link from Account, i18n in en and fr, e2e | ~800 lines |
| B4 | native channel: packets, blocks, `BundlePurchase`, `BundleCategoryRefresh`, X15, bfdiff, **emulator** | ~700 lines and one emulator session |
| B5 | `--shop` patch (assembly, `patches.json`, `patch-apk.sh`, padding check, server branch); emulator, then phone | ~150 lines of assembly and script, and one emulator session |

Total: **five batches, about 4,500 lines**, i.e. 10 to 14 development hours plus 2 to 3 emulator hours. B1 must come first. B2 and B3 can be done in parallel. B4 and B5 depend on B1, and their on-screen tests run on a separate stack, never on `bf-dev`.

## 14. Service API (batch B1)

Package **`internal/shop`**. One service per database: `shop.New(shop.Options{DB: d, Now: nil, Log: logger})` (`Now` nil: `time.Now`). It serves no page; B2, B3 and B4 call it. All functions take a `context.Context`.

### 14.1 Model

- **`Line{Type, ID, Count, Param}`**: a "what you receive" or "cost" line. In a purchase, the lines are the **totals**, quantity included.
  - Content (`RewardTypes()`): the 16 names of `admincore.GiftKinds` (`zel`, `item`, `material`, `unit`, `sphere`, `gems`, `dungeon_key`, `karma`, `medal`, `summoner_sp`, `summoner_arm`, `summon_ticket`, `summon_ticket_v2`, `guild_tokens`, `event_token`, `selector_ticket`), with their bounds; `Param`: the skill carried by a unit. Plus the expansions `unit_box`, `item_box` (1 to 1,000 slots) and `friend` (1 to 100), without `ID`.
  - Cost (`CostKinds`): `gems` (≤ 9,999), `zel`, `karma` (≤ 99,999,999), `item` (`ID` from `item_mst`, ≤ 9,999), `unit` (species `ID`, ≤ 10), `guild_tokens` and `event_token` (token `ID`, ≤ 99,999). No line: free. A duplicate line is rejected.
- **`OfferInput`** (input): `CategoryID` (0: none, page only), `Channels` (`ChannelPage` by default, `ChannelNative`, `ChannelBoth`), `TitleEN` (required, 80 characters), `TitleFR`, `TextEN`, `TextFR` (1,000), `Image`, `Icon` (plain file names), `Rewards` (1 to 12), `Cost` (0 to 6), `PlayerLimit` (0: none), `LimitReset` (`ResetPeriod` by default, `ResetNever`, `ResetDaily`, `ResetWeekly`), `MaxPerPurchase` (1 to 10, 1 by default), `GlobalStock` (0: none), `MinLevel`, `Sandbox` (true: allowed), `Always` or `Periods` (`[]Period{Start, End}`, at most 50, no overlap), `SortOrder`.
- **`Offer`**: `ID`, `OfferInput`, `State` (`StateDraft`, `StateActive`, `StatePaused`, `StateArchived`), `Sold`, `Version`, `CreatedBy`, `CreatedAt`, `UpdatedAt`. Methods: `Title(lang)`, `Text(lang)`, `HasChannel(ch)`, `OpenPeriod(now)`, `NextPeriod(now)`, `WindowKey(now)`, `RenewsAt(now)`.
- **`Category`**: `ID`, `TitleEN`, `TitleFR`, `Image`, `SortOrder`, `State` (`CategoryDraft`, `CategoryActive`, `CategoryArchived`). Only an active category shows its offers.

**Validation** (`CheckOfferInput(in)` without the database, `Service.CheckOffer(ctx, in)` with the category): returns the normalized input and `FieldProblem{Field, Msg}` values (fields `title_en`, `title_fr`, `text_en`, `text_fr`, `channels`, `image`, `icon`, `category`, `reward-<n>`, `cost-<n>`, `player_limit`, `limit_reset`, `max_per_purchase`, `global_stock`, `min_level`, `periods`, `period-<n>`, `sort_order`; messages in French). Rejected:
- what `admincore.CheckGift` rejects: unknown type, quantity out of bounds, `id` missing or superfluous, **unit missing from the archive or unknown to the client (E24, `forge.ClientLacksUnit`)**, **item missing from `item_mst`**, skill outside a unit; as a cost, item missing from `item_mst` and unit missing from the archive;
- **native channel**: cost in gems only or free; content limited to the types the client displays (zel, item, material, unit, sphere, gems, key, tickets 8000, 8001, 8005; no karma, no medal, no expansion…); image required; a category, not archived, with an image;
- gems received × maximum quantity beyond 9,999 (the offer would never sell); more than 100 gifts per purchase;
- **decision 10**: gems for zel or karma without a per-player limit;
- quantity per purchase beyond the per-player limit; "always" and periods at the same time; empty or overlapping period.

To **sell** (activation, edit of an active offer), a period or "always" is also needed. The same rules are rechecked on **each purchase** (`invalid_offer` if the offer no longer passes them, for example a unit that has become unknown).

### 14.2 For the player page (B3) and the native channel (B4)

| Function | Role |
|---|---|
| `Player(ctx, userID) (PlayerState, error)` | balances (gems, zel, karma, guild tokens), level, Sandbox, purchased slots, language (`gme.PlayerLanguage`) |
| `Catalog(ctx, userID, channel) (Catalog, error)` | the offers **open** to this player on this channel, by `Section{Category, Offers}` (categories by order then id; "no category", id 0, last and on the page only). `Catalog.Empty()`: no open offer (nothing to send in native) |
| `Prepare(ctx, userID, offerID, quantity, channel) (Quote, error)` | prepares the confirmation page: `Quote{View, Player, Quantity, Cost, Rewards, Units}` (totals; for each cost in units, the **allowed** units, weakest first). If the purchase cannot happen now, the error is a `*Refusal` and the `Quote` is filled as much as possible. Writes nothing |
| `Buy(ctx, BuyRequest) (Purchase, error)` | the purchase (§ 14.4) |

- **Open**: active offer, active category (or none), channel allowed, an open period (or "always"), level ≥ `MinLevel`, and not in Sandbox mode unless `Sandbox` is checked. A sold-out offer or one at its limit stays in the catalog, with `Blocked`.
- **`OfferView`**: the `Offer`, plus `Period` (the open period), `Bought` (the player's purchases in the window), `PlayerLeft`, `StockLeft`, `Left` (the smallest; `Unlimited` = -1 without a limit), `RenewsAt` (start of the next window, 0: never), `Blocked` (`*Refusal`: sold out or limit reached; nil: purchasable subject to the cost). For native (B4): `uK391dP3` = `Left` (999 if `Unlimited`), `h1g93csR` = gems of the cost, dates = `Period` (§ 7: `NativeBlocks`).
- **`BuyRequest`**: `UserID`, `OfferID`, **`Version`** (the one shown to the player: `Quote.View.Version`; another one is rejected), `Quantity` (0: 1; always 1 in native), `Channel` (`ChannelPage` or `ChannelNative`), **`RequestKey`** (replay token), `Units` (the chosen `user_unit_id` values, page only).
- **Replay tokens**: the page puts `NewRequestKey()` (128 bits) in each confirmation page; **this is not the page token** (authentication), which must never serve as a `RequestKey`. Native: `NativeRequestKey(RequestTag)` = `native:<RequestTag>`. `ValidRequestKey`: 1 to 128 printable ASCII characters, no space.
- **`Purchase`**: `ID`, `OfferID`, `OfferVersion`, `UserID`, `Quantity`, `WindowKey`, `Channel`, `RequestKey`, `Cost` and `Rewards` (totals), `ConsumedUnits` (`user_unit_id`, species, level, Omni), `PresentIDs`, `State`, `CreatedAt`, `RefundedAt`, `RefundedBy`, `RefundPresentIDs`, **`Replayed`** (true: token already used, the original purchase is returned, nothing is debited), `Applied()` (expansions applied).

**Rejections shown to the player**: `*shop.Refusal{Code, What, N, RenewsAt, Detail}`, `shop.AsRefusal(err)`, `(*Refusal).Text(lang)` ("en", otherwise "fr"; formal "vous", like the Account page and the translated game texts: the informal "tu" of batch B1 became the formal "vous" in batch B3, which also elides « Pas assez d'unités. », « d'objets. »), `FormatDate(lang, unix)` (server time followed by its abbreviation, « 16/01/2027 à 00:00 CET »).

| Code | When | Text (fr) |
|---|---|---|
| `bad_request` | malformed replay token, unknown channel, units in native | Requête invalide. |
| `player_not_found` | unknown player | Joueur inconnu. Rouvrez la boutique depuis le jeu. |
| `offer_not_found`, `offer_closed` | unknown offer, not active, category closed | Cette offre n'est plus en vente. |
| `out_of_period` | outside its periods | Cette offre n'est pas en vente en ce moment. |
| `offer_changed` | `Version` different from the one on sale | L'offre a changé : vérifiez-la de nouveau. |
| `wrong_channel` | not sold on this channel | Cette offre ne se vend pas ici. |
| `level_too_low` (`N`) | minimum level | Atteignez le niveau N pour acheter cette offre. |
| `sandbox` | player in Sandbox mode, offer that does not allow it | Cette offre n'est pas disponible en mode Sandbox. |
| `bad_quantity` (`N`: maximum) | quantity outside 1…`MaxPerPurchase` (1 in native) | Choisissez une quantité entre 1 et N. |
| `sold_out` | global stock | Épuisé. |
| `limit_reached` (`RenewsAt`) | per-player limit | Limite d'achat atteinte. Elle se renouvelle le JJ/MM/AAAA à HH:MM. |
| `not_enough` (`What`: `gems`, `zel`, `karma`, `item`, `unit`, `guild_tokens`, `event_token`) | insufficient balance, items, tokens or free units | Pas assez de gemmes. |
| `unit_choice` (`N`: expected) | not exactly the requested number, duplicate unit or unit of another species | Choisissez exactement N unité(s) à donner. |
| `unit_protected` | unit in a squad or in a saved team (including the unit shown to friends, leader of the active squad), trial or Grand Quest unit, favorite, bonded (DBB), or missing | Une unité choisie est protégée (escouade, favorite, lien) ou n'existe plus. |
| `too_many_gems` | balance after debit + gems pending in the box + gems of the purchase > 9,999 (decision 3) | Vous dépasseriez 9 999 gemmes (cadeaux en attente dans votre Coffre compris). |
| `expansion_cap` (`What`) | expansion beyond the cap of `ShopUse` | Cette capacité est déjà au maximum. |
| `invalid_offer` | the offer no longer passes validation | Cette offre ne peut pas être vendue pour l'instant. |

### 14.3 For the admin (B2)

`actor` is an `admincore.Actor` (`admincore.AdminActor(id, login, ip)`). Rejections are `*admincore.Error` values (stable codes, messages in French: `admincore.AsError`); each write and each rejection goes to the audit log, inside the transaction for a write.

| Function | Role | Audit |
|---|---|---|
| `CheckOffer(ctx, in)` | "validate as a dry run": normalized input and problems | — |
| `SaveOffer(ctx, actor, id, version, in) (Offer, error)` | `id` 0: a draft (version 1). Otherwise edits a non-archived offer: `version` must be the one the administrator edited (`stale_version`), then +1; an active offer stays sellable (`bad_offer`); the stock does not go below the sales (`stock_below_sold`); validation rejection: `bad_offer` (first problem) | `shop.offer.create`, `.modification` |
| `SetOfferState(ctx, actor, id, state)` | `StateActive` (from draft or paused; valid and sellable offer), `StatePaused` (from active), `StateArchived` (final); otherwise `offer_state`; unknown state: `bad_state` | `.activation`, `.suspension`, `.archivage` |
| `DuplicateOffer(ctx, actor, id)` | a new draft, copy of the content (sales 0, version 1) | `.duplication` |
| `Offer(ctx, id)`, `Offers(ctx)` | one offer (`offer_not_found`), all offers | — |
| `CheckCategory(in)`, `SaveCategory(ctx, actor, id, in)`, `SetCategoryState(ctx, actor, id, state)`, `Category(ctx, id)`, `Categories(ctx)` | categories: `CategoryInput{TitleEN, TitleFR, Image, SortOrder}`; created as drafts | `shop.category.create`, `.modification`, `.etat` |
| `Refund(ctx, actor, purchaseID, reason) (Purchase, error)` | the refund (§ 14.5); `players.write` permission and sensitive mode on the B2 side | `shop.purchase.refund` (target: the player) |
| `Purchase(ctx, id)`, `Purchases(ctx, PurchaseFilter)`, `CountPurchases(ctx, f)` | the purchase log, newest to oldest; filter `{OfferID, UserID, State, From, To, Limit (50, ≤ 10 000), Offset}` | — |
| `OfferStats(ctx, id) (OfferStats, error)` | purchases, quantity, distinct buyers, refunds, total debited (`Spent`) and delivered (`Given`) by key (`gems`, `item:<id>`…), consumed units, gifts claimed, pending or gone, sales and remaining stock | — |
| `DailyStats(ctx, from, to) ([]DayStats, error)` | per day (server time zone): purchases, gems spent, gems delivered | — |

### 14.4 The purchase (`Buy`)

A single transaction, opened by `gme.NewTransaction` (the game's write lock first); a rejection or an error rolls everything back, nothing is debited:
1. **replay**: `(user_id, request_key)` already in `shop_purchases` → the original purchase, `Replayed`;
2. the player and the offer **reloaded under the lock**: open (§ 14.2), equal `Version`, quantity allowed, validation redone;
3. **stock**: `UPDATE shop_offers SET sold = sold + q … AND (global_stock IS NULL OR sold + q <= global_stock) RETURNING sold`;
4. **per-player limit**: the Bazaar's guarded upsert on `shop_player_counts`, window `WindowKey(now)`;
5. **debit** of each cost, guarded (`… AND gems >= q RETURNING …`, likewise zel, karma, guild tokens, `user_items`, `user_event_tokens`); **units**: each chosen `user_unit_id` is reloaded with the guards, the spheres it carries go back to item storage (`gme.ReturnEquippedSpheres`, like `UnitSell`), then the `DELETE` redoes the guards and must touch one row;
6. **expansions** applied directly: `max_unit_count` up to `Defines.max_unit_count` − 400, `max_warehouse_count` up to `Defines.max_warehouse_count`, `max_friend_count` up to the level's `add_friend_count` (the caps of `ShopUse`);
7. **gem cap** (decision 3);
8. **delivery** by `gme.AddUserPresent`: one gift per line (one unit per gift; the other types in bundles of their bound). Text: `GiftText` = "Shop: <title>", the title in the player's language (`player_languages`, X14), 200 characters; "Shop:" is translated on display like the other gift texts (`PresentList`, `server` section of `server/client_texts.json`: patterns `Shop: {x}` and `Shop refund: {x}`, added in batch B3 in `langue-fr-2026-11-14d`, the title kept as is);
9. **trace**: a `shop_purchases` row (cost, content, units, gifts), an audit row **`shop.purchase.buy`** (actor `player`: `audit.ActorPlayer`, target the player, without the replay token) and a server log line (`Shop: user … bought offer …`). A rejection only goes to the server log (`Shop: user … refused for offer …`).

The single connection serializes the transactions; the SQL guards do the rest (race tests, § 14.6).

### 14.5 The refund (`Refund`)

Only if nothing has been claimed (decision 6):
- rejections: `purchase_not_found`, `already_refunded`, `expansion_applied` (an expansion is applied directly: it cannot be taken back), `already_claimed` (a gift of the purchase has been claimed), `player_not_found` (player deleted);
- the gifts still in the box are removed (a gift already removed by hand does not block);
- each cost comes back as a gift, text `RefundText` = "Shop refund: <title>": gems (8), zel (3), karma (11), guild tokens (8002), event token (8004), item (4, 5 or 7 depending on `item_type`); **consumed units are not given back**;
- the stock (`sold`) and the player's limit in the purchase's window are given back;
- the purchase becomes `refunded` (`refunded_at`, `refunded_by`, `refund_present_ids`).

### 14.6 Tests (batch B1)

`internal/shop` (`BF_GO_COPY=1 scripts/go.sh test ./internal/shop/...`):
- `TestCheckOfferInput` (each validation rejection: 43 rejections and 2 valid offers), `TestCheckOfferAgainstGameData` (unknown unit and item, oracle tables), `TestWindows` (day and week, tests placed in the `Europe/Paris` time zone, DST change), `TestParisRule` (the Paris time of the native bundles, computed by the European Union rule; compared with `Europe/Paris` half hour by half hour from 2026 to 2030), `TestRefusalTexts`;
- `TestOfferAdministration` (states, version, stock, categories, audit), `TestAvailability` (periods, category, channel, level, Sandbox, suspension, empty catalog);
- `TestBuyCosts` (each cost and each shortfall), `TestBuyDeliveries` (gifts, text in English and in French, gem cap with the pending gifts, audit), `TestBuyExpansions` (the three expansions and their caps), `TestBuyWithUnits` (guards, count, species, spheres given back), `TestLimitsAndStock` (four renewals, stock), `TestStaleVersion`, `TestReplay`, `TestRefund`, `TestStats`;
- **races** (`TestRaceLastStock`, `TestRaceTwoDevices`, `TestRaceSameKey`, 30 tests each, same method as E15 to E19): last offer in stock for two players, two devices of the same player at the limit, the same token sent twice. Without the stock or limit guard, the first two fail from the first test (checked by removing the guard);
- PostgreSQL: the same with `-tags bfpgtest`; `TestPostgresInventory` checks the 55 queries of the package.

### 14.7 What is left for the next batches

- **B2**: done (§ 11). Rest of B2, left for later: uploading an offer image for the page (`internal/storage`, § 3); today, the image field is a file name.
- **B3**: done (§ 6). The page shows the thumbnail deduced from the content, served under `/bf/web/shop/img/`. **Uploading is not done**: it is not simple, because the `image` field is also used by the native shop (a file the client can load, mandatory in native) and an offer sold on both channels would want two. It needs a separate column (migration, for example `page_image`), a multipart upload in the B2 form (`Mux.Upload`), a storage slot (`internal/storage`, under `BF_BASE_DIR`, so in the bucket in s3), checks (PNG or JPEG type read from the file, size, dimensions) and a route `/bf/web/shop/img/offer/<hash>`, of the same family as the thumbnails.
- **B4**: done (§ 7). Compatible additions to the API, nothing else changes: `Service.NativeBlocks(ctx, userID, lang) (packets.BundleBlocks, error)` (the three blocks from `Catalog(…, ChannelNative)`; empty with no open offer or for an unknown player), `Service.BuyNative(ctx, userID, bundleID, requestTag) (Purchase, error)` (`Buy` with `ChannelNative`, quantity 1, `NativeRequestKey(requestTag)`, the version carried by the bundle id), `NativeBundleID`, `ParseNativeBundleID`, `NativeImageName`, `NativeIcon`, the constants `NativeVersions`, `MaxNativeOfferID`, `NativeHorizon`, `NativeClockShift` (removed on 2026-11-21, E44), `DefaultNativeIcon`, `UnlimitedNativeRemaining`, and the lists `NativeCategoryImages`, `NativeIcons`. Native dates: § 7 (Paris time minus 8 h; since 2026-11-21, plus the offset of the server's time zone, E44).
- **B5**: done (§ 9). The service has not changed: the Gems button opens the player's page (B3) with a token from the Account page (`playeraccount.ShopPageURL`); the phone remains (APK prepared, `accounts-client.md` § 9.8).
- The service is created in `cmd/bfserver/shop.go` by batch B2: `shopService(base, journal)`, one per database, the same for all; B3 and B4 call it where they build their pages and their handlers.

## Appendix: addresses found (original arm64 `libgame.so`)

| Address | Function |
|---|---|
| `0x1ad580c`, `0x1ad5b40`, `0x1ad66d8`, `0x1ad68a8`, `0x1ad65d4` | `ShopTopScene::initialize`, `setLayoutControl`, `touchBegan`, `touchEnded`, `updateEvent` |
| `0x1ad56b4` | `ShopTopScene::ShopTopScene` (members `+0x338`…`+0x348`); object `0x350` (`0x1613e64`) |
| `0x1abc2c4`, `0x1abc340`, `0x1abe21c`, `0x1ac14a4`, `0x1ac1d64`, `0x1ac2afc`, `0x1ac0b78` | `ShopBuyCoinScene::initConnect`, `initialize`, `setCoinList`, `updateEvent`, `touchBegan`, `callBackStoreKit`, `onGumiLiveReceiptVerificationComplete` |
| `0x1ac2c98`, `0x1ac3290`, `0x1abb5dc` | `ShopBuyCoinStartScene::initialize` (`BuyCoinStart`), `ShopBuyCoinStoreKitScene::initialize` (`paymentRequest`), `ShopBuyCoinEndScene::initialize` (`BuyCoin`) |
| `0x1392568` | `GameResponseParser::getResponseObject`: `vW75Pgpw` PurchaseMst, `R5E9odPZ` PurchaseGpMst, `4W6EhXLS` UserPurchaseInfo, `B6KhoZ1P` BuyCoinInfo, `K72eC4nz`, `yT8fs6jL`, `7itHlDro` (bundles), `s9d3lksS` UserGemShardInfo |
| `0x13ea82c` | `PurchaseMstResponse::readParam` |
| `0xe2042c`, `0xe20c00`, `0xe21468` | `readParam` of the bundles, categories and contents |
| `0xe27330`, `0xe2636c`, `0xe202d8`, `0xe211d8` | `BundlePurchaseInfoScene::touchBegan`, `getBundleItemName`, `BundlePurchaseRequest::createBody`, `BundlePurchaseConnectScene::updateEvent` |
| `0x1ab4f3c`, `0x1ab502c`, `0x1ab54a8`, `0x1ab55f4`, `0x11640a4` | `PaymentUtil::storeOpening`, `paymentRequest`, `getPackPriceForProductID`, `onPurchaseStateChanged`; JNI callback |
| `0x193b384` | `PresentTopScene::initConnect` (`PresentListRequest`) |
