package cache

// Port of ServerCache::Setup (drogon/ServerCache.cpp): same loading order, same derived indexes,
// same logs (texts of the C++ server).

import (
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/config"
	"bfserver/internal/crypto"
	"bfserver/internal/packets"
	"bfserver/internal/storage"
	"bfserver/internal/util"
)

// kBonusFriendSlots: friends added to each row of UserLevelMst (rule of 2026-10-20: 10 -> 30 at
// level 1, 50 -> 70 from level 81).
const kBonusFriendSlots = 20

// kResetFeSkillGems: gem price of a reset of the SP enhancements (DefineMst
// reset_fe_skill_dia_count; 1 in the data).
const kResetFeSkillGems = 0

// Vortex bounds: land 99 groups the Vortex, Frontier Hunter (areas 1000000+), Frontier Gate
// (3000000+) and Grand Quest (5000000+); the Vortex is the bottom of the area range, plus the
// areas nested under a category.
const (
	kVortexLandID    = 99
	kVortexAreaIDMax = 200000
)

// kQuestSpecialIDFloor: above it, an id belongs to special or event content, not to the Grand
// Gaia quest line.
const kQuestSpecialIDFloor = 100000

// kTrialDungeonIDs: the trial dungeons (Trial of the Gods, Trial Test, Strategy Zone), all above
// kSpecialIdFloor.
var kTrialDungeonIDs = []int32{800051, 2000000, 2100000}

// Parade Garden, and the display_order meant to move it to the top of the Vortex list (sorted in
// DESCENDING order on the client side). The client draws its tile last all the same (emulator,
// 2026-12-12).
const (
	kParadeGardenAreaID    = 100600
	kParadeGardenDispOrder = 99999
)

// kBannerDir: directory of the area and dungeon banners, relative to the directory of
// config.json (the C++ server does a chdir there).
const kBannerDir = "./game_content/content/dungeon/"

// Options is what ServerCache::Setup finds elsewhere than in serverObj.
type Options struct {
	// BaseDir is the directory of config.json: the C++ server does a chdir there, and the
	// relative paths (mst_root, system_root, balance_root, kBannerDir) start from it.
	// Empty: the current directory.
	BaseDir string
	// BindHostname is GetDrogonBindHostname(), default of public_host.
	BindHostname string
	// Forge: hooks to forge/ (batch G); zero: no override.
	Forge ForgeHooks
	// Log: logger (slog.Default() if nil).
	Log *slog.Logger
	// Now: std::chrono::system_clock::now() (time.Now if nil).
	// TODO(G0): plug in gme's shared clock if it becomes adjustable.
	Now func() time.Time
	// Features: the response of featureCheck.php (BF_FEATURES), instead of
	// system_root/features.json; nil: the defaults, the C++ server's file
	// (config.DefaultFeaturesJSON).
	Features *packets.FeatureCheck
	// NoticeInfo: the announcement of Initialize and UserInfo (BF_NOTICE_ID, BF_NOTICE_URL),
	// instead of system_root/notice_info.json; nil: the one from the C++ server's file.
	NoticeInfo *packets.NoticeInfo
	// PlateScan: after startup, find in the background the Vortex banners with an empty time
	// frame (E57, vortex_plates.go; BF_VORTEX_COUNTDOWN).
	PlateScan bool
}

// setup holds the state of ServerCache::Setup.
type setup struct {
	c       *ServerCache
	opts    Options
	log     *slog.Logger
	forge   *ForgeHooks
	mstRoot string // mst_root as written (logs)
	mstDir  string // mst_root resolved (reads)
	// Go extension (X7, docs/intended-deviations.md): the "server" section, for archive_root.
	serverObj config.Value
}

func (s *setup) resolve(p string) string {
	if s.opts.BaseDir == "" || p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(s.opts.BaseDir, p)
}

func (s *setup) info(msg string)  { s.log.Info(msg) }
func (s *setup) warn(msg string)  { s.log.Warn(msg) }
func (s *setup) error(msg string) { s.log.Error(msg) }

// New returns an empty cache; Setup fills it.
func New() *ServerCache { return &ServerCache{} }

// localisedBanner is LocalisedBanner: the _EN banner when it exists on disk (or in the S3 bucket,
// internal/storage), otherwise the banner unchanged.
func (s *setup) localisedBanner(banner string) string {
	if !strings.HasSuffix(banner, ".png") {
		return banner
	}
	localised := banner[:len(banner)-4] + "_EN.png"
	if _, err := storage.Stat(s.resolve(kBannerDir + localised)); err == nil {
		return localised
	}
	return banner
}

// isDisplayableName is IsDisplayableName: no non-ASCII byte, and no three "?" in a row
// (Shift-JIS decoded as Latin).
func isDisplayableName(name string) bool {
	questionRun := 0
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if ch > 0x7F {
			return false
		}
		if ch == '?' {
			questionRun++
		} else {
			questionRun = 0
		}
		if questionRun >= 3 {
			return false
		}
	}
	return true
}

// vortexDayMaskFromBanner is VortexDayMaskFromBanner: bit 0 = Monday … bit 6 = Sunday, 0 without
// a day token (dungeon always open).
func vortexDayMaskFromBanner(banner string) uint8 {
	const prefix = "sp_quest_banner_"
	if !strings.HasPrefix(banner, prefix) {
		return 0
	}
	banner = banner[len(prefix):]
	days := []struct {
		token string
		mask  uint8
	}{
		{"monday", 1 << 0},
		{"tuesday", 1 << 1},
		{"wednesday", 1 << 2},
		{"thursday", 1 << 3},
		{"friday", 1 << 4},
		{"saturday", 1 << 5},
		{"sunday", 1 << 6},
		// The data has neither Saturday nor Sunday: the weekend is a single dungeon carrying
		// this token.
		{"weekend", 1<<5 | 1<<6},
	}
	for _, d := range days {
		if strings.HasPrefix(banner, d.token) {
			return d.mask
		}
	}
	return 0
}

func itoa(v int) string { return strconv.Itoa(v) }

// Setup fills the cache from the "server" section of the GimuServer plugin:
// ServerCache::Setup. An error corresponds to a C++ exception (the server does not start).
func (c *ServerCache) Setup(serverObj config.Value, opts Options) error {
	s := &setup{c: c, opts: opts, log: opts.Log, forge: &opts.Forge, serverObj: serverObj}
	if s.log == nil {
		s.log = slog.Default()
	}
	if s.opts.Now == nil {
		s.opts.Now = time.Now
	}
	return s.run(serverObj)
}

func (s *setup) run(serverObj config.Value) error {
	c := s.c
	mstRoot, err := config.IndexString(serverObj, "mst_root")
	if err != nil {
		return err
	}
	s.mstRoot, s.mstDir = mstRoot, s.resolve(mstRoot)
	// Not all the files read at startup are decoded MSTs: brave_slots is in system_root.
	// features and notice_info, which are settings, come from the environment
	// (Options.Features, Options.NoticeInfo).
	systemRoot, err := config.GetString(serverObj, "system_root", "./system")
	if err != nil {
		return err
	}
	systemDir := s.resolve(systemRoot)

	// fps_cap … balance_root: ServerConfig.
	if c.serverConfig, err = config.NewServerConfig(serverObj); err != nil {
		return err
	}
	if c.serverConfig.BalanceRoot != "" {
		s.info("balance: overlay root " + c.serverConfig.BalanceRoot)
	}
	// Each mst_root table goes through forge::LoadMst, which merges
	// <balance_root>/server/mst/<file> when an override exists.
	s.forge.setBalanceRoot(s.resolve(c.serverConfig.BalanceRoot))

	if err := s.buildDls(serverObj); err != nil {
		return err
	}

	// features.json of the C++ server: an operator setting (BF_FEATURES).
	if s.opts.Features != nil {
		c.feature = *s.opts.Features
	} else if c.feature, err = config.Features(""); err != nil {
		return err
	}
	if c.controlCenterRsp, err = util.LoadJSON[packets.SlotGameInfoR](util.JoinRoot(systemDir, "brave_slots.json")); err != nil {
		return err
	}

	if err := s.loadInitialize(); err != nil {
		return err
	}
	if err := s.loadUserInfo(); err != nil {
		return err
	}
	if err := s.loadUnits(); err != nil {
		return err
	}
	if err := s.loadTables(); err != nil {
		return err
	}
	if err := s.indexMissions(); err != nil {
		return err
	}
	if err := s.loadTables2(); err != nil {
		return err
	}
	if err := s.loadGeography(); err != nil {
		return err
	}
	return s.loadTail()
}

// buildDls builds the encrypted /dls response (SREE) once and for all.
func (s *setup) buildDls(serverObj config.Value) error {
	var dls packets.GameDls
	var err error
	// The listening address (0.0.0.0:9960 in a container) is not reachable by the client:
	// public_host names the host[:port] to announce, without a scheme.
	if dls.GameIP, err = config.GetString(serverObj, "public_host", s.opts.BindHostname); err != nil {
		return err
	}
	if dls.ResourceIP, err = config.GetString(serverObj, "resource_host", dls.GameIP); err != nil {
		return err
	}
	gameVersion, err := serverObj.Index("game_version")
	if err != nil {
		return err
	}
	version, err := gameVersion.AsUInt()
	if err != nil {
		return err
	}
	dls.Version = packets.I32Str(int32(version))
	dls.GumiliveIP = dls.GameIP + "/"
	if dls.BgImage, err = config.IndexString(serverObj, "wallpaper_banner"); err != nil {
		return err
	}

	sree, ok := buildSREE(s, packets.Marshal(&dls))
	if !ok {
		return fmt.Errorf("Cannot encrypt SREE cache json")
	}
	s.c.dls = string(packets.Marshal(&sree))
	return nil
}

// kMaxSreeBase64: the Android client copies SREE into a 512-byte buffer (__memcpy_chk); beyond
// that, the application stops dead.
const kMaxSreeBase64 = 512

// buildSREE is BfCrypt::BuildSREE: AES-128-CBC (PKCS#7 padding) then Base64, rejected beyond 512
// characters.
func buildSREE(s *setup, inputJSON []byte) (packets.Sree, bool) {
	sree := packets.Sree{Body: crypto.EncryptDLS(inputJSON)}
	if len(sree.Body) > kMaxSreeBase64 {
		s.error(fmt.Sprintf("SREE payload is %d base64 chars; the Android client aborts above %d. Shorten the hosts or wallpaper path.",
			len(sree.Body), kMaxSreeBase64))
		return packets.Sree{}, false
	}
	return sree, true
}

// loadInitialize: the cache of the Initialize response, up to sound_mst.
func (s *setup) loadInitialize() error {
	r := &s.c.initrsp
	var err error
	if r.LoginCampagin, err = loadMst[packets.LoginCampaignMst](s, "login_campaign_mst.json"); err != nil {
		return err
	}
	// "CAMPAIGN ENDS IN" equals start_date + total_days days minus now: the window is moved
	// forward by whole periods from the written start, so that it always ends in the future
	// (ticket #44). Computed at startup.
	if campaign := &r.LoginCampagin; campaign.TotalDays > 0 {
		period := int64(campaign.TotalDays) * 86400 * 1000
		now := s.opts.Now().UnixMilli()
		start := int64(campaign.StartDate)
		if start+period <= now {
			start += period * ((now - start) / period)
		}
		if start+period <= now {
			start += period
		}
		campaign.StartDate = packets.DatetimeUnix(start)
	}
	if r.LoginCampaignReward, err = loadMstCache[packets.LoginCampaignReward](s, "login_campaign_reward_mst.json", keyLoginCampaignReward); err != nil {
		return err
	}
	if r.Progression, err = loadMstCache[packets.UserLevelMst](s, "user_level_mst.json", keyUserLevelMst); err != nil {
		return err
	}
	// Rule of 2026-10-20: 20 more friends at each level, in the rows themselves, so that the
	// client, team_info and the server agree.
	for i := range r.Progression {
		r.Progression[i].FriendCount += kBonusFriendSlots
	}
	if r.Mst, err = loadMstCache[packets.VersionInfo](s, "version_info_mst.json", keyVersionInfo); err != nil {
		return err
	}
	if r.TownFacility, err = loadMstCache[packets.TownFacilityMst](s, "town_facility_mst.json", keyTownFacilityMst); err != nil {
		return err
	}
	if r.TownFacilityLv, err = loadMstCache[packets.TownFacilityLvMst](s, "town_facility_lv_mst.json", keyTownFacilityLvMst); err != nil {
		return err
	}
	if r.TownLocation, err = loadMstCache[packets.TownLocationMst](s, "town_location_mst.json", keyTownLocationMst); err != nil {
		return err
	}
	if r.TownLocationLv, err = loadMstCache[packets.TownLocationLvMst](s, "town_location_lv_mst.json", keyTownLocationLvMst); err != nil {
		return err
	}
	if r.DungeonKeys, err = loadMstCache[packets.DungeonKeyMst](s, "dungeon_key_mst.json", keyDungeonKeyMst); err != nil {
		return err
	}
	if r.ArenaRanks, err = loadMstCache[packets.ArenaRankMst](s, "arena_rank_mst.json", keyArenaRankMst); err != nil {
		return err
	}
	if r.GachaEffects, err = loadMstCache[packets.GachaEffectMst](s, "gacha_effect_mst.json", keyGachaEffectMst); err != nil {
		return err
	}
	if r.Gachas, err = loadMstCache[packets.GachaMst](s, "gacha_mst.json", keyGachaMst); err != nil {
		return err
	}
	if r.Npcs, err = loadMstCache[packets.NpcMst](s, "npc_mst.json", keyNpcMst); err != nil {
		return err
	}
	if r.BannerInfo, err = loadMstCache[packets.BannerInfoMst](s, "banner_info_mst.json", keyBannerInfoMst); err != nil {
		return err
	}
	if r.ExtraPassiveSkills, err = loadMstCache[packets.ExtraPassiveSkillMst](s, "extra_passive_skill_mst.json", keyExtraPassiveSkillMst); err != nil {
		return err
	}
	// notice_info.json of the C++ server: an operator setting (BF_NOTICE_ID, BF_NOTICE_URL).
	r.NoticeInfo = config.DefaultNoticeInfo()
	if s.opts.NoticeInfo != nil {
		r.NoticeInfo = *s.opts.NoticeInfo
	}
	if r.Defines, err = loadMst[packets.DefineMst](s, "defines_mst.json"); err != nil {
		return err
	}
	// Free SP reset (2026-10-20): the client reads this price in each Initialize and ShopUse
	// type 9 charges it.
	r.Defines.ResetFeSkillDiaCount = kResetFeSkillGems
	if r.VideoAdSlots, err = loadMst[packets.VideoAdsSlotGameInfo](s, "video_ad_slot_game_info_mst.json"); err != nil {
		return err
	}
	if r.ExpPattern, err = loadMstCache[packets.UnitExpPatternMst](s, "unit_exp_pattern_mst.json", keyUnitExpPatternMst); err != nil {
		return err
	}
	if r.Receipe, err = loadMstCache[packets.ReceipeMst](s, "recipe_mst.json", keyReceipeMst); err != nil {
		return err
	}
	if r.Trophy, err = loadMstCache[packets.TrophyMst](s, "trophy_mst.json", keyTrophyMst); err != nil {
		return err
	}
	if r.TrophyGroup, err = loadMstCache[packets.TrophyGroupMst](s, "trophy_group_mst.json", keyTrophyGroupMst); err != nil {
		return err
	}
	if r.TrophyGrade, err = loadMstCache[packets.TrophyGradeMst](s, "trophy_grade_mst.json", keyTrophyGradeMst); err != nil {
		return err
	}
	if r.Information, err = loadMstCache[packets.InformationMst](s, "information_mst.json", keyInformationMst); err != nil {
		return err
	}
	if r.Help, err = loadMstCache[packets.HelpMst](s, "help_mst.json", keyHelpMst); err != nil {
		return err
	}
	if r.HelpSub, err = loadMstCache[packets.HelpSubMst](s, "help_sub_mst.json", keyHelpSubMst); err != nil {
		return err
	}
	if r.URL, err = loadMstCache[packets.UrlMst](s, "url_mst.json", keyUrlMst); err != nil {
		return err
	}
	if r.Challenge, err = loadMstCache[packets.ChallengeMst](s, "challenge_mst.json", keyChallengeMst); err != nil {
		return err
	}

	// A Frontier Hunter event stays open: the 97 rows are real windows from 2014 to 2022, all
	// past. Only the last one is edited, open from 2015-01-01 to 2038-01-01.
	if n := len(r.Challenge); n > 0 {
		active := &r.Challenge[n-1]
		// Go extension (X7, docs/intended-deviations.md): server/frontier_hunter.json puts another row
		// in service; without a file, or with a rejected file, the last one, like the C++ server.
		if chosen := s.hunterEventOverride(r.Challenge); chosen != nil {
			active = chosen
			s.takeHunterRotation(r.Challenge) // extension X30: before the first one opens
		}
		const opened = packets.Datetime(1420070400 * 1000) // 2015-01-01
		const closes = packets.Datetime(2145916800 * 1000) // 2038-01-01
		active.StartData = opened
		active.EndData = closes
		active.CntStartData = opened
		active.CntEndData = closes
		active.RankStartData = opened
		active.RankEndData = closes
		s.c.activeChallengeID = int32(active.ID)
		s.info(fmt.Sprintf("ServerCache: Frontier Hunter event %d advertised as running (all 97 rows expired by 2022)", active.ID))
	}
	if r.ChallengeHr, err = loadMstCache[packets.ChallengeHrMst](s, "challenge_hr_mst.json", keyChallengeHrMst); err != nil {
		return err
	}
	if r.ChallengeMis, err = loadMstCache[packets.ChallengeMisMst](s, "chlng_mission_mst.json", keyChallengeMisMst); err != nil {
		return err
	}
	if r.ChallengeGrade, err = loadMstCache[packets.ChallengeGradeMst](s, "chlng_mission_grade_mst.json", keyChallengeGradeMst); err != nil {
		return err
	}
	if r.ChallengeReward, err = loadMstCache[packets.ChallengeRewardMst](s, "chlng_mission_reward_mst.json", keyChallengeRewardMst); err != nil {
		return err
	}
	if r.ChallengeItem, err = loadMstCache[packets.ChallengeItemMst](s, "chlng_mission_item_set_mst.json", keyChallengeItemMst); err != nil {
		return err
	}
	if r.ChallengeRankReward, err = loadMstCache[packets.ChallengeRankRewardMst](s, "challenge_rank_reward_mst.json", keyChallengeRankRewardMst); err != nil {
		return err
	}
	if r.ChallengeMvp, err = loadMstCache[packets.ChallengeMvpMst](s, "challenge_mvp_mst.json", keyChallengeMvpMst); err != nil {
		return err
	}
	if r.InteractiveBanner, err = loadMstCache[packets.InteractiveBannerInfoMst](s, "interactive_banner_info_mst.json", keyInteractiveBannerInfoMst); err != nil {
		return err
	}
	if r.Sound, err = loadMstCache[packets.SoundMst](s, "sound_mst.json", keySoundMst); err != nil {
		return err
	}
	return nil
}

// loadUserInfo: the cache of the UserInfo response.
func (s *setup) loadUserInfo() error {
	u := &s.c.userrsp
	var err error
	u.NoticeInfo = s.c.initrsp.NoticeInfo
	if u.VideoAdRegion, err = loadMstCache[packets.VideoAdRegion](s, "video_ad_region_mst.json", keyVideoAdRegion); err != nil {
		return err
	}
	if u.VideoAdInfo, err = loadMstCache[packets.VideoAdInfo](s, "video_ad_info_mst.json", keyVideoAdInfo); err != nil {
		return err
	}
	if u.ExcludedDungeonMissions, err = loadMstCache[packets.ExcludedDungeonMissionMst](s, "excluded_dungeon_mission_mst.json", keyExcludedDungeonMissionMst); err != nil {
		return err
	}
	if u.Gift, err = loadMstCache[packets.GiftItemMst](s, "gift_item_mst.json", keyGiftItemMst); err != nil {
		return err
	}
	if u.GeneralEvent, err = loadMstCache[packets.GeneralEventMst](s, "general_event_mst.json", keyGeneralEventMst); err != nil {
		return err
	}
	if u.FirstDesc, err = loadMstCache[packets.FirstDescMst](s, "first_desc_mst.json", keyFirstDescMst); err != nil {
		return err
	}
	if u.SummonTicketV2, err = loadMstCache[packets.SummonTicketV2Mst](s, "summon_ticket_v2_mst.json", keySummonTicketV2Mst); err != nil {
		return err
	}
	if u.ResummonGacha, err = loadMstCache[packets.ResummonGachaMst](s, "resummon_gacha_mst.json", keyResummonGachaMst); err != nil {
		return err
	}
	return nil
}

// loadUnits: unit_mst, homebrew units (unit_mst_homebrew.json) and balance overrides
// (<balance_root>/server/unit_mst.json).
func (s *setup) loadUnits() error {
	c := s.c
	var err error
	if c.unitMst, err = loadMstCache[packets.UnitMst](s, "unit_mst.json", keyUnitMst); err != nil {
		return err
	}

	// HOMEBREW UNITS: separate file, merged here. Absent is the normal case; a broken file is
	// logged and ignored.
	{
		overlay := s.mstRoot + "/unit_mst_homebrew.json"
		if isRegularFile(s.resolve(overlay)) {
			forged, err := util.LoadJSONWrapped[packets.UnitMst](s.resolve(overlay), keyUnitMst)
			if err != nil {
				s.error("homebrew unit overlay could not be read, continuing without it: " + loadErrorText(err, overlay, s.resolve(overlay)))
			} else {
				added, skipped := 0, 0
				for _, unit := range forged {
					// A homebrew id must not hide a shipped unit.
					if c.findUnit(int32(unit.ID)) >= 0 {
						s.warn(fmt.Sprintf("homebrew unit %d collides with a shipped unit; ignored", unit.ID))
						skipped++
						continue
					}
					c.unitMst = append(c.unitMst, unit)
					added++
				}
				s.info(fmt.Sprintf("homebrew units: %d added, %d ignored (%s)", added, skipped, overlay))
			}
		}
	}

	// BALANCE OVERRIDES: each row REPLACES the one with the same id; an id absent from the
	// table is ignored. The replaced rows are kept (unitMstBeforeBalance).
	if c.serverConfig.BalanceRoot != "" {
		overlay := c.serverConfig.BalanceRoot + "/server/unit_mst.json"
		if isRegularFile(s.resolve(overlay)) {
			tuned, err := util.LoadJSONWrapped[packets.UnitMst](s.resolve(overlay), keyUnitMst)
			if err != nil {
				s.error("balance: unit override file could not be read, continuing without it: " + loadErrorText(err, overlay, s.resolve(overlay)))
			} else {
				replaced, skipped := 0, 0
				for _, unit := range tuned {
					target := c.findUnit(int32(unit.ID))
					if target < 0 {
						s.warn(fmt.Sprintf("balance: unit %d is not in the unit table; override ignored", unit.ID))
						skipped++
						continue
					}
					// The first replacement keeps the original row.
					c.unitMstBeforeBalance.Emplace(int32(c.unitMst[target].ID), c.unitMst[target])
					c.unitMst[target] = unit
					replaced++
				}
				s.info(fmt.Sprintf("balance: %d unit row(s) overridden, %d ignored (%s)", replaced, skipped, overlay))
			}
		}
	}

	if c.itemMst, err = loadMstCache[packets.ItemMst](s, "item_mst.json", keyItemMst); err != nil {
		return err
	}
	return nil
}

// loadErrorText returns the text of a LoadJson error with the path written as in C++ (relative
// to the directory of config.json).
func loadErrorText(err error, shown, resolved string) string {
	return strings.ReplaceAll(err.Error(), resolved, shown)
}

func isRegularFile(path string) bool {
	st, err := storage.Stat(path)
	return err == nil && st.Mode().IsRegular()
}

// findUnit is std::find_if(unitMst, id): the index of the first row with this id, or -1.
func (c *ServerCache) findUnit(id int32) int {
	for i := range c.unitMst {
		if int32(c.unitMst[i].ID) == id {
			return i
		}
	}
	return -1
}
