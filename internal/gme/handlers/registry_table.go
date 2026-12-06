package handlers

// The registration table of getHandler (gme/handlers/GmeControllerHandlers.cpp,
// commit JOPPE_SERVER_COMMIT): each REGISTER(id, func, key), in the C++ order, with its line.
// 221 ids for 188 handlers (GuildUnimplemented serves 37 of them).
//
// Do not edit by hand without the C++: TestRegistryMatchesCpp rereads
// GmeControllerHandlers.cpp and Handlers.hpp (when upstream/ is present) and
// TestRegistryKeysMatchProtocol compares the keys with internal/protocol.

// Entry is one REGISTER(id, func, key) line (struct GmeHandler: name, key).
type Entry struct {
	ID   string // GroupId (Hhgi79M1)
	Name string // handler name (#func), Register key
	Key  string // AES key of the request and of the response
}

var registry = [...]Entry{
	// Startup, home, units, items, tutorial.
	{"MfZyu1q9", "Initialize", "EmcshnQoDr20TZz1"},      // l.85
	{"Zw3WIoWu", "ChallengeArenaResetInfo", "KlwYMGF1"}, // l.86
	{"nJ3A7qFp", "BadgeInfo", "bGxX67KB"},               // l.87
	{"uYF93Mhc", "ControlCenterEnter", "d0k6LGUu"},      // l.88
	{"m2Ve9PkJ", "DeckEdit", "d7UuQsq8"},                // l.89
	{"2o4axPIC", "FriendGet", "EoYuZ2nbImhCU1c0"},       // l.90
	{"F7JvPk5H", "GachaAction", "bL9fipzaSy7xN2w1"},     // l.91
	{"Uo86DcRh", "GachaList", "8JbxFvuSaB2CK7Ln"},       // l.92
	{"k57TdKDj", "UnitSelectorGachaTicket", "1IJ8SaNk"}, // l.93
	{"NiYWKdzs", "HomeInfo", "f6uOewOD"},                // l.94
	{"vUQrAV65", "GetPlayerInfo", "7pW4xF9H"},           // l.99
	{"9TvyNR5H", "MissionEnd", "oINq0rfUFPx5MgmT"},      // l.100
	{"jE6Sp0q4", "MissionStart", "csiVLDKkxEwBfR70"},    // l.101
	{"p8B2i9rJ", "MissionContinue", "G3FwvQfy5hcxHMen"}, // l.106
	{"IP96ys7T", "MissionRestart", "0Zy3G9eD"},          // l.107
	{"ruoB7bD8", "ItemEdit", "DHEfRexCu0q5TAQm"},        // l.108
	{"0IXGiC9t", "ItemSphereEqp", "CZE56XAY"},           // l.109
	{"I8il6EiI", "ItemFavorite", "aRoIftRy"},            // l.110
	{"qDQerU74", "ItemSell", "73aFNjPu"},                // l.111
	{"4P5GELTF", "ItemMix", "AFqKIJ8Z4mHPB9xg"},         // l.112
	{"TA4MnZX8", "NgwordCheck", "r4Smw5TX"},             // l.113
	{"uV6yH5MX", "CreateUser", "4agnATy2DrJsWzQk"},      // l.114
	{"d36DaiJl", "TutorialSkip", "p3qD61db"},            // l.115
	{"T1nCVvx4", "TutorialUpdate", "7hqzmR3T"},          // l.116
	{"ynB7X5P9", "UpdateInfoLight", "7kH9NXwC"},         // l.117

	// Home screen polls (UpdateInfoLight.cpp).
	{"RUV94Dqz", "UpdateInfo", "hy0P9xjsGJ6MAgb2"},    // l.120
	{"68pTQAJv", "NoticeUpdate", "WHfcd53M"},          // l.121
	{"5fc8bf2c", "UserLoginCampaignInfo", "4eb7ce1b"}, // l.122

	// Guilds (pairs found in libgame.so by so_groupids.py).
	{"138ba8d4", "GuildInfo", "23gD81ia"},             // l.131
	{"3890ab5j", "GuildJoinedList", "820b38z5"},       // l.132
	{"38bSeq81", "GuildMemberGuildInfo", "h8TmR1bi"},  // l.135
	{"g298Da10", "GuildCreate", "G23Bd01d"},           // l.136
	{"ja5Enusw", "GuildRecomendedMember", "8upheqaC"}, // l.137
	{"ad81b8at", "GuildMemberUpdate", "2b1bDo2m"},     // l.138

	// Message box.
	{"rYSfaC4P", "InboxMessageManage", "0R9ZPaSf"}, // l.141

	// Rest of the guilds: GuildUnimplemented answers an empty body.
	{"W1Dgsfnz", "GuildUnimplemented", "eMfdsGVJ"}, // l.153
	{"J93ki3Bw", "GuildBoardInfo", "m83D19ib"},     // l.154
	{"X89bDai1", "GuildBoardPost", "Bi9Ralbq"},     // l.155
	{"38b67ie1", "GuildUnimplemented", "hG738a5b"}, // l.156
	{"bk30i39b", "GuildUnimplemented", "3bkb98a1"}, // l.157
	{"adk28bij", "GuildUnimplemented", "fgd3uu2b"}, // l.158
	{"yDDcC0vW", "GuildUnimplemented", "NOeugPyv"}, // l.159
	{"1D8bba8D", "GuildInviteManage", "bUd2bd0e"},  // l.160
	{"bfa2D1bp", "GuildJoin", "9b3abdk1"},          // l.161
	{"oRa3ztp8", "GuildUnimplemented", "pVg9L9Uw"}, // l.162
	{"dsRW32K", "GuildUnimplemented", "Afs43Dc4"},  // l.163
	{"9b98aKj1", "GuildUnimplemented", "b8dAl1ic"}, // l.164
	{"MTzXyuFL", "GuildUnimplemented", "MkV5xHDL"}, // l.165
	{"36jhZ9YZ", "GuildUnimplemented", "Zd3d2zGx"}, // l.166
	{"bka03Bi1", "GuildUnimplemented", "F91Dalb8"}, // l.167
	{"v87b3Diq", "GuildUnimplemented", "Da0m39b1"}, // l.168
	{"zGk5R8Dd", "GuildUnimplemented", "DRJQatky"}, // l.169
	{"Xdi3ebD9", "GuildUnimplemented", "TrDi19Bd"}, // l.170
	{"Ie01B83k", "GuildUnimplemented", "P93Db8q1"}, // l.171
	{"L3D9eK19", "GuildUnimplemented", "9Ur3Dkb3"}, // l.172
	{"Z3d9b0ew", "GuildUnimplemented", "Bd83Dakb"}, // l.173
	{"v83Diq7b", "GuildUnimplemented", "m39bDa01"}, // l.174
	{"d735ub8o", "GuildUnimplemented", "bk7eob01"}, // l.175
	{"fd54Sey", "GuildUnimplemented", "F32dfFS"},   // l.176
	{"W1Daxfnz", "GuildUnimplemented", "eMMfFDVJ"}, // l.177
	{"7di8aie9", "GuildUnimplemented", "yh8ak18b"}, // l.178
	{"U83BiqDw", "GuildUnimplemented", "Cv3DaI3W"}, // l.179
	{"83kBdiqD", "GuildUnimplemented", "93Di3Ge8"}, // l.180
	{"Q8Eib8Xv", "GuildUnimplemented", "UI3Da1B7"}, // l.181
	{"M2dD4b0A", "GuildUnimplemented", "I2ixn4Ac"}, // l.182
	{"26ZGiseY", "GuildUnimplemented", "00dU9t9M"}, // l.183
	{"ZZ9xaJoi", "GuildUnimplemented", "sdtfUs9y"}, // l.184
	{"2b9D01b4", "GuildRanking", "23Djab0e"},       // l.185
	{"7ekSBz2y", "GuildRankingDetail", "tWF58aK0"}, // l.186
	{"0Dl4rdsn", "GuildUnimplemented", "ndk4sS0s"}, // l.187
	{"aXPZmq9h", "GuildUnimplemented", "J90g7sZK"}, // l.188
	{"Xfpo7jE2", "GuildUnimplemented", "tVBMO5GW"}, // l.189
	{"R38ba9M3", "GuildSearch", "0D18dQn4"},        // l.190
	{"cXi7b58e", "GuildUnimplemented", "jK18btd0"}, // l.191
	{"38adiJeb", "GuildTrade", "ja3biAqb"},         // l.192
	{"92bDoqBi", "GuildUpdate", "w3Bne038"},        // l.193
	{"a38B82bG", "GuildUnimplemented", "7Ykwq038"}, // l.194
	{"38bad198", "GuildUnimplemented", "d38bHiqj"}, // l.195

	// Player info, units, town, events.
	{"cTZ3W2JG", "UserInfo", "ScJx6ywWEb0A3njT"},      // l.196
	{"2p9LHCNh", "UnitFavorite", "cb4ESLa1"},          // l.197
	{"0gUSE84e", "UnitEvo", "biHf01DxcrPou5Qt"},       // l.198
	{"nSQxNOeL", "FeSkillGet", "nZ2bVoWu"},            // l.199
	{"4Dk4spf9", "UnitOmniEvo", "4s3lsODp"},           // l.201
	{"Mw08CIg2", "UnitMix", "JnegC7RrN3FoW8dQ"},       // l.202
	{"Ri3uTq9b", "UnitSell", "92VqcGFWuPkmT60U"},      // l.203
	{"CuQ5oB8U", "TownUpdate", "w1eo2ZDJ"},            // l.204
	{"8v43tz7g", "TownFacilityUpdate", "rq7Yd1nG"},    // l.205
	{"f49als4D", "EventTokenInfo", "94lDsgh4"},        // l.206
	{"49zxdfl3", "EventExchangeInfo", "v2DfDSFl"},     // l.207
	{"SLf48fs0", "EventExchangePurchase", "Odiel30s"}, // l.208

	// World map.
	{"Zds63G5y", "AreaInfo", "YfAh7gqojdXEtFR1"}, // l.211

	// Campaign.
	{"6Y0gaPQN", "CampaignStart", "WM6yr4ej"},       // l.214
	{"RSm6p2d4", "CampaignMissionGet", "5jzXN7AH"},  // l.215
	{"C3a0VnQK", "CampaignDeckGet", "q2ZtYJ6P"},     // l.216
	{"h1RjcD3S", "CampaignBattleStart", "4CKoVAq0"}, // l.217
	{"pTNB6yw3", "CampaignBattleEnd", "t06HFsXP"},   // l.218
	{"5Imq3wC0", "CampaignReceipt", "4DAgP80B"},     // l.219
	{"jF9Kkro4", "CampaignEnd", "4X9tBSg8"},         // l.220
	{"D74TYRf1", "CampaignDeckEdit", "e2k4s6jc"},    // l.221
	{"W2VU91I7", "CampaignItemEdit", "2Jd10iwn"},    // l.222
	{"Utzc3oj5", "CampaignSave", "6xc3GhQF"},        // l.223
	{"Ht2jeWV8", "CampaignRestart", "vm7LYZz4"},     // l.224

	// Trial squads (Research Lab).
	{"gY63Zvy7", "TrialDeckGet", "5QuLx4DG"},  // l.229
	{"MbdL5D4K", "TrialDeckEdit", "Bb1T0qdC"}, // l.230

	// Exploration office, Frontier Gate.
	{"nUAW2B0a", "ChallengeBase", "uE5Tsv6P"},        // l.238
	{"2Kxi7rIB", "ChallengeRanking", "v1PzNE9f"},     // l.239
	{"m3fr7vxo", "ChallengeRankReward", "4BuRdgr2"},  // l.240
	{"jF3AS4cp", "ChallengeUserInfo", "Nst6MK5m"},    // l.244
	{"xe8tiSf4", "ShopUse", "qthMXTQSkz3KfH9R"},      // l.247
	{"M17pPotk", "FrontierGateInfo", "sochkegz"},     // l.248
	{"l3lkDBSc", "FrontierGateStart", "vYPCD34q"},    // l.249
	{"uiFIMUH6", "FrontierGateContinue", "ZiosS4cd"}, // l.251
	{"Ng73nFHJ", "FrontierGateSave", "4SdtoczN"},     // l.252
	{"cAJp7U4l", "FrontierGateEnd", "Vvpy7qZR"},      // l.253
	{"9pzHMBzq", "FrontierGateRetry", "njsKMqGT"},    // l.254
	{"v0m1FU0g", "FrontierGateRestart", "whb7Y2wX"},  // l.255

	// Gifts, Arena, Colosseum, friends.
	{"gLRIn74v", "FixGiftInfo", "15gTE9ft"},            // l.257
	{"ifYoPJ46", "GetGiftInfo", "6zHEYa9U"},            // l.261
	{"oim9TU1D", "ArenaInfo", "oqQxdFfa"},              // l.262
	{"zu6ifpy0", "ArenaStart", "bGjK4UH1"},             // l.264
	{"82ztj6Iy", "ArenaMatching", "Q53tUIBE"},          // l.265
	{"7f1rg92L", "ArenaBattleStart", "zaMR9o0d"},       // l.266
	{"NPyXDgV9", "ArenaBattleRestart", "sWofKGMl"},     // l.267
	{"oQNtKU51", "ArenaBattleEnd", "jkgWq1d0"},         // l.268
	{"eyg8sA32", "ArenaRetire", "93i8EbyM"},            // l.269
	{"xkd9H50w", "ArenaFriendList", "L3TDhrn2"},        // l.270
	{"rdZbaKBG", "ColosseumDeckEdit", "gY3YK5bD"},      // l.273
	{"ysP6qYcy", "ColosseumBattleStart", "iFIHAT5V"},   // l.274
	{"ohH9lfDE", "ColosseumBattleRestart", "j2bFgyri"}, // l.275
	{"fGDPoQI3", "ColosseumBattleEnd", "4V6oIoRC"},     // l.276
	{"AoBvG2YN", "ColosseumFriendList", "Wj5fH1HV"},    // l.277
	{"jv0dI88o", "ColosseumGetRewardInfo", "d7aPxZWw"}, // l.278
	{"PN5CVaWy", "ColosseumRewardReceipt", "YBgVBy5A"}, // l.279
	{"SfMN9w4p", "FriendDelete", "yWXI80UKQNBZFozw"},   // l.280
	{"WUNi08YL", "FriendApply", "gbpdAEZuv8IP40UF"},    // l.281
	{"aVqJrR08", "FriendGetAgree", "H4zJCK2jPeaskVdf"}, // l.284
	{"NYKBH4V6", "FriendAgree", "8PFVDiUIZyES2vzR"},    // l.285
	{"N5SQd7oA", "FriendRefuse", "fk8YaVy9puJbnLWv"},   // l.286
	{"umNt8M7i", "FriendSearch", "qa3sHuDgKxV5nI1F"},   // l.287
	{"mE5gUQOp", "FriendRandomSearch", "oK4VaDGF"},     // l.288
	{"ps6Vgx4R", "FriendFavorite", "XcE1CK6L"},         // l.289
	{"983D5Dii", "UserEnteredFeature", "Dr6pwV3i"},     // l.290
	{"29slks49", "UserGemShardInfo", "930sDd3i"},       // l.291
	{"29s22s49", "VideoAdSlotsClaimBonus", "93055d2i"}, // l.292

	// Grand Gaia entrance.
	{"BjAt1D6b", "DungeonEventUpdate", "k5EiNe9x"},     // l.295
	{"VRfsv4e3", "GetScenarioPlayingInfo", "Bh4WqR01"}, // l.296
	{"R38qvphm", "RaidUpScenarioInfo", "72EyFbW8"},     // l.297

	// Classic raids.
	{"jJZ01VQo", "RaidUserInfo", "SsQ26dVY"},             // l.302
	{"Cu94xU8j", "RaidAgreement", "Eh5a3yr9"},            // l.303
	{"H7GRp01L", "RaidWorloInfo", "5JxFp0tD"},            // l.304
	{"Xe2UB3A8", "RaidRoomFriendGet", "9WN8oYBx"},        // l.305
	{"CWeTY8BQ", "RaidQuickStart", "HsVofOJJ"},           // l.306
	{"bv9xt3m6", "RaidRoonItemEdit", "9mKud8kc"},         // l.307
	{"XTban70i", "RaidUpDateCash", "H5d6B2pi"},           // l.308
	{"jqi71nWu", "RaidExit", "PD4ke3Ii"},                 // l.309
	{"H8N1R0TE", "RaidRoomDissolve", "q7dbw29J"},         // l.310
	{"0VxE6kTW", "RaidRoomInfo", "cUrw7K6W"},             // l.311
	{"2qDW9NBU", "RaidMissionStart", "kY5y1zBj"},         // l.314
	{"BqF2x3EC", "RaidMissionInfo", "6SyFs0Du"},          // l.315
	{"Argz1U6B", "RaidMissionInfoLight", "1hJrYxs7"},     // l.316
	{"8UiQj0uF", "RaidMissionBattleStart", "1Jhavqb7"},   // l.317
	{"5Ko2BjPA", "RaidMissionBattleEnd", "gi6B0m2p"},     // l.318
	{"La24KGAp", "RaidMissionBattleRestart", "ecJRzX16"}, // l.319
	{"7geDL5Vb", "RaidUpdateProgress", "7DkVMG8Y"},       // l.320
	{"9QdRVwB1", "RaidMissionHarvest", "b1ScyFv9"},       // l.321
	{"o03kCtb1", "RaidMissionUseItem", "Ys8ro9Sq"},       // l.322
	{"SaN7v13E", "RaidLimitedUseItem", "btR9Jkw7"},       // l.323
	{"vgin9Mf1", "RaidMissionEnd", "95ULkowE"},           // l.324
	{"a12v0RcA", "RaidMissionExit", "14GMJFIN"},          // l.325
	{"8iQL3IKA", "RaidMissionSelect", "ZBex5ju9"},        // l.326
	{"YF9UQpn6", "RaidRoomList", "c0Qf94Ir"},             // l.330
	{"52H0dkjv", "RaidUpDataRoomInfo", "9KdeuMX8"},       // l.331
	{"yZReG75i", "RaidEnter", "N0Azw6ob"},                // l.332
	{"vmdA2GD8", "RaidUpDataUserReady", "esR7NZL9"},      // l.333
	{"Xbgen5J8", "RaidRoomKick", "FrX0T2QJ"},             // l.334
	{"81zkMjfN", "RaidGetPlayerInfo", "V7M6Bph4"},        // l.335
	{"dYIy6Eu8", "RaidSendChat", "x2Fm1LSt"},             // l.336
	{"k5pMN68B", "RaidGetChatLog", "cy0oLna7"},           // l.337
	{"4igfcyIm", "RaidUpdateBlackList", "XIgQ4UHm"},      // l.338
	{"u59zdKCi", "RaidFriendRemove", "0HJ9ShKp"},         // l.339
	{"u59zdKCw", "RaidFrlendSelect", "0HJ9ShKg"},         // l.340
	{"I7nVUv0h", "RaidCampRestStart", "qy27SYu9"},        // l.343
	{"diIe8ux7", "RaidCampRestGet", "G5uind2r"},          // l.344
	{"f9Dh4djx", "RaidCampRestEnd", "0TCX6S4R"},          // l.345
	{"DZLI83hx", "RaidItemEdit", "3Lxpf5KE"},             // l.346
	{"K17JUYR2", "RaidItemMix", "c6wBM9sH"},              // l.347
	{"N43JmIf2", "RaidItemDelete", "jvm3q24f"},           // l.348
	{"4zJ0WmTX", "RaidShopUse", "RSvU7dh6"},              // l.349

	// Presents box, achievements.
	{"nhjvB52R", "PresentList", "6F9sMzBxEv8jXpau"},      // l.358
	{"bV5xa0ZW", "PresentReceipt", "X2QFqAKfomPIg3rG"},   // l.359
	{"YPBU7MD8", "GetAchievementInfo", "AKjzyZ81"},       // l.365
	{"uq69mTtR", "AchievementRewardReceive", "cbE74zBZ"}, // l.369
	{"m9LiF6P2", "AchievementTrade", "0IWC9LVq"},         // l.370
	{"dx5qvm7L", "AchievementAccept", "g9N1y7bc"},        // l.371
	{"vsaXI4M0", "AchievementDeliver", "2Lj5hIEG"},       // l.372

	// Dual Brave Burst.
	{"0EtanubR", "DbbBond", "Tr7dR4dR"},       // l.412
	{"tr5rOwro", "UnitBondBoost", "fus9A2ut"}, // l.415

	// Banners, notices.
	{"a5k36D28", "BannerClick", "a63Ghbi2"},      // l.420
	{"5s4aVWfc", "NoticeList", "miMBpUZ3"},       // l.421
	{"cuKwx5rF", "NoticeReadUpdate", "o2rhxCmg"}, // l.422

	// Brave Points, permits, events, chronology.
	{"m7g0Ekb5", "DailyTaskUserInfo", "Hd8c3Y6"},      // l.427
	{"oP3bn47e", "DailyTaskClaimReward", "ut0j9h3K"},  // l.430
	{"1MJT6L3W", "UpdatePermitPlaceInfo", "3zip5Htw"}, // l.431
	{"rCB7ZI8x", "UpdateEventInfo", "L1o4eGbi"},       // l.432
	{"5o8ZlDGX", "Chronology", "SNrhAG29"},            // l.433

	// Dungeon keys (Vortex).
	{"1mr9UsYz", "GetDistributeDungeonKeyInfo", "r0ZA3pn5"}, // l.438
	{"WCJE0xe2", "DungeonKeyReceipt", "V4pfQo5C"},           // l.439
	{"aGT5S6qZ", "DungeonKeyUse", "3rPx6tTw"},               // l.440

	// Rewards menu.
	{"vChFp73J", "SlotAction", "hm9X6BQj"},      // l.448
	{"pAJ2Xesw", "MysteryBoxList", "DaswA3rE"},  // l.449
	{"2paswUpR", "MysteryBoxClaim", "kadRadU5"}, // l.450
	{"4aClzokO", "DailyLogin", "stI81haQ"},      // l.451

	// Summoner avatar, Summoner's Journal.
	{"ZJYkXcHo", "UserSummonerInfoEdit", "lyR0us9b"},            // l.459
	{"nv4d3O7F", "SummonerMix", "vM65bAB4"},                     // l.460
	{"qWkYyw5i", "SummonerSkillGet", "mrXjLLJB"},                // l.461
	{"32Gwida0", "SummonerJournalInfo", "66B2pDki"},             // l.463
	{"2y48D13d", "SummonerJournalTaskRewards", "7nm3Dqe9"},      // l.464
	{"3a83iY3r", "SummonerJournalMilestoneRewards", "98Tw0ubW"}, // l.465

	// Account transfer codes.
	{"LK9e0WyX", "TransferCodeIssue", "B6siV3AT"}, // l.472
	{"Fn1UzTo3", "TransferCodeCheck", "A6QiFT7D"}, // l.473
	{"I9DyF2aU", "Transfer", "2hp90fZ1"},          // l.474
}
