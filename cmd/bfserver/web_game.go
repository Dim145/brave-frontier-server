package main

// In-game pages (batch W11, docs/web/in-game-pages.md): what internal/webgame reads from the
// server. Editable texts (web_content, batch W9), Frontier Hunter event and its rewards
// (challenge_* tables of Initialize), Brave Slots pay table (archive brave_slots.json),
// gates and rates (catalog of batch W2). Read-only: nothing here changes a game response.

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/db"
	"bfserver/internal/gme"
	"bfserver/internal/gme/challenge"
	"bfserver/internal/gme/summon"
	"bfserver/internal/packets"
	"bfserver/internal/util"
	"bfserver/internal/web"
	"bfserver/internal/webadmin/news"
	"bfserver/internal/webgame"
)

// gamePagesConfig returns the configuration of the in-game pages (served page and admin
// preview: the same).
func gamePagesConfig(eng *web.Engine, d *db.DB, cfg settings, log *slog.Logger) webgame.Config {
	return webgame.Config{Engine: eng, News: gameNews, Log: log, Texts: gameTexts(d, log), Hunter: gameHunter,
		Slots: gameSlots(resolveDir(cfg.BaseDir, cfg.ArchiveRoot), log), Gate: gameGate, GateList: gameGateList,
		Language: gameLanguage(d, log, gameTextsTTL, time.Now)}
}

// gameTexts returns the text in service of a web_content key in a language; database
// unavailable: the default text.
func gameTexts(d *db.DB, log *slog.Logger) webgame.TextFunc {
	return cachedTexts(readGameTexts(d, log), gameTextsTTL, time.Now)
}

// gameLanguage returns the language of the player who opens an in-game page (batch B4,
// X14). The WebView carries neither session nor cookie; the client puts the player's Friend
// ID in the address of most pages (friendId, friend_id or player_id:
// docs/web/in-game-pages.md), and the server keeps the language of each player (Initialize,
// gme.PlayerLanguage). terms.htm opens under the folder of the game language
// (/bf/web_es/…) when it is not English, French or Vietnamese. Without either: ""
// (English). Each Friend ID is kept ttl, like the texts: a loop on a page does not make one
// SQL query per request.
func gameLanguage(d *db.DB, log *slog.Logger, ttl time.Duration, now func() time.Time) webgame.LanguageFunc {
	type cached struct {
		lang string
		at   time.Time
	}
	var mu sync.Mutex
	kept := map[string]cached{}
	return func(r *http.Request) string {
		q := r.URL.Query()
		id := ""
		for _, k := range []string{"friendId", "friend_id", "player_id"} {
			if v := strings.TrimSpace(q.Get(k)); v != "" && len(v) <= 20 && strings.Trim(v, "0123456789") == "" {
				id = v
				break
			}
		}
		if id == "" {
			for _, l := range []string{"th", "id", "es", "pt"} {
				if strings.HasSuffix(r.URL.Path, "/bf/web_"+l+"/terms.htm") {
					return l
				}
			}
			return ""
		}
		t := now()
		mu.Lock()
		c, hit := kept[id]
		mu.Unlock()
		if hit && !t.Before(c.at) && t.Sub(c.at) < ttl {
			return c.lang
		}
		lang := ""
		if d != nil {
			func() {
				defer func() {
					if recover() != nil {
						lang = ""
					}
				}()
				l, err := gme.PlayerLanguageByFriendID(r.Context(), d, id)
				if err != nil {
					log.Warn("in-game pages: player language unreadable, using English", "error", err)
					return
				}
				lang = l
			}()
		}
		mu.Lock()
		if !hit && len(kept) >= maxGameLanguages {
			// Full: the stale entries go, then everything if it still is. A table that would
			// refuse to insert would make every page reread the database (batch 128, review
			// 5-07).
			for k, e := range kept {
				if t.Before(e.at) || t.Sub(e.at) >= ttl {
					delete(kept, k)
				}
			}
			if len(kept) >= maxGameLanguages {
				clear(kept)
			}
		}
		kept[id] = cached{lang: lang, at: t}
		mu.Unlock()
		return lang
	}
}

// maxGameLanguages is the maximum number of Friend IDs that gameLanguage keeps.
const maxGameLanguages = 4096

// gameTextsTTL is how long a text read from the database is served again to the in-game
// pages.
const gameTextsTTL = 30 * time.Second

// freshTextsKey marks the context of an admin request (preview): the text is reread from
// the database, to show at once what has just been saved.
type freshTextsKey struct{}

// freshTexts returns the context of an admin preview.
func freshTexts(ctx context.Context) context.Context {
	return context.WithValue(ctx, freshTextsKey{}, true)
}

// cachedTexts keeps each text ttl: the in-game pages are anonymous and not rate-limited,
// and each one reads four or five texts. Without this cache, a loop on a page would make as
// many SQL queries, on the connection the game uses (plan § 3.12).
func cachedTexts(read webgame.TextFunc, ttl time.Duration, now func() time.Time) webgame.TextFunc {
	type cached struct {
		title, body string
		ok          bool
		at          time.Time
	}
	var mu sync.Mutex
	kept := map[string]cached{}
	return func(ctx context.Context, key, lang string) (string, string, bool) {
		if ctx.Value(freshTextsKey{}) != nil {
			return read(ctx, key, lang)
		}
		t := now()
		ck := lang + " " + key
		mu.Lock()
		c, hit := kept[ck]
		mu.Unlock()
		if hit && !t.Before(c.at) && t.Sub(c.at) < ttl {
			return c.title, c.body, c.ok
		}
		title, body, ok := read(ctx, key, lang)
		mu.Lock()
		if hit || len(kept) < 256 { // the keys are those of the pages: the bound only serves as a guard
			kept[ck] = cached{title: title, body: body, ok: ok, at: t}
		}
		mu.Unlock()
		return title, body, ok
	}
}

// readGameTexts reads from the database, without a cache. A language that web_content does
// not know has no text (false): the page then takes English.
func readGameTexts(d *db.DB, log *slog.Logger) webgame.TextFunc {
	texts := news.NewTexts(d, nil)
	return func(ctx context.Context, key, lang string) (title, body string, ok bool) {
		defer func() {
			if recover() != nil {
				title, body, ok = news.DefaultText(key, lang)
			}
		}()
		t, found, err := texts.Get(ctx, key, lang)
		if err != nil {
			log.Warn("in-game pages: text unreadable, using default text", "key", key, "lang", lang, "error", err)
			return news.DefaultText(key, lang)
		}
		return t.Title, t.Body, found
	}
}

// gameReward returns a reward named by the catalog.
func gameReward(cat *catalog.Snapshot, typ, id, count int32) webgame.Reward {
	r := webgame.Reward{Type: typ, Count: int64(count)}
	switch typ {
	case 6:
		r.Name = cat.UnitName(id)
		if u, ok := cat.Unit(id); ok {
			r.Stars = u.Rarity
		}
	case 4, 5, 7:
		r.Name = cat.ItemName(id)
	case 9:
		r.Name = "Dungeon key"
	case 12:
		r.Name = "Medal"
	case 17:
		r.Name = "Summoner SP"
	case 8000, 8001:
		r.Name = "Summon ticket"
	case 8002:
		r.Name = "Guild tokens"
	case 8004:
		r.Name = "Event tokens"
	}
	return r
}

// gameHunter returns the Frontier Hunter event eventID (0 or unknown: the current one) and
// its tables, as Initialize sends them.
func gameHunter(eventID int32, now time.Time) (webgame.Hunter, bool) {
	c := cache.Instance()
	if c == nil {
		return webgame.Hunter{}, false
	}
	init := c.InitializeResp()
	active := c.ChallengeForWeek(gme.GameWeekAt(now.Unix())) // the week's event (rotation, X30)
	id := active
	if eventID != 0 {
		for _, ev := range init.Challenge {
			if int32(ev.ID) == eventID {
				id = eventID
			}
		}
	}
	if id == 0 {
		return webgame.Hunter{}, false
	}
	h := webgame.Hunter{EventID: id, Running: id == active}
	if h.Running {
		cycle := challenge.Frohun.CycleAt(now.Unix())
		h.WeekStart, h.WeekEnd = challenge.Frohun.CycleStartsAt(cycle), challenge.Frohun.CycleStartsAt(cycle+1)
	}
	cat := catalog.Current()
	quests := map[int32]bool{}
	for _, mis := range init.ChallengeMis {
		if int32(mis.ID) != id {
			continue
		}
		q := webgame.HunterQuest{ID: int32(mis.MissionID)}
		if m, ok := cat.Mission(q.ID); ok {
			q.Name = m.Name
		}
		quests[q.ID] = true
		h.Quests = append(h.Quests, q)
	}
	for _, row := range init.ChallengeRankReward {
		if int32(row.FronhunID) == id {
			h.Rank = append(h.Rank, webgame.HunterRankRow{Board: int32(row.RankType), Min: int32(row.RankMin), Max: int32(row.RankMax),
				Reward: gameReward(cat, int32(row.RewardType), int32(row.TargetID), int32(row.TargetCnt)), Note: row.Commentm})
		}
	}
	for _, row := range init.ChallengeReward {
		if quests[int32(row.MissionID)] {
			h.Points = append(h.Points, webgame.HunterPointRow{Quest: int32(row.MissionID), Points: int64(int32(row.PointStart)),
				Reward: gameReward(cat, int32(row.RewardType), int32(row.TargetID), int32(row.TargetCnt))})
		}
	}
	for _, hr := range init.ChallengeHr {
		h.Ladder = append(h.Ladder, webgame.HunterLadderRow{Rank: int32(hr.ID),
			Reward: gameReward(cat, int32(hr.PresentTyp), int32(hr.TargetID), int32(hr.TargetCnt))})
	}
	for _, mvp := range init.ChallengeMvp {
		if int32(mvp.ID) == id {
			h.Boards = append(h.Boards, webgame.HunterBoard{Board: int32(mvp.RankType), Quest: int32(mvp.MissionID)})
		}
	}
	return h, true
}

// gameSlots returns the Brave Slots pay table, read once from the archive
// (internal/storage), with the server's filter (summon.LoadBraveSlotArchive: only the
// prizes that the client window can draw are pulled).
func gameSlots(archiveRoot string, log *slog.Logger) webgame.SlotsFunc {
	var once sync.Once
	var prizes []packets.BraveSlotPrize
	return func() (webgame.Slots, bool) {
		once.Do(func() {
			if archiveRoot == "" {
				return
			}
			list, err := util.LoadJSONSlice[packets.BraveSlotPrize](util.JoinRoot(archiveRoot, "brave_slots.json"))
			if err != nil {
				log.Warn("in-game pages: Brave Slots table unreadable", "error", err)
				return
			}
			for _, p := range list {
				switch uint32(p.PresentType) {
				case 4, 5, 6, 7, 12:
					prizes = append(prizes, p)
				}
			}
		})
		if len(prizes) == 0 {
			return webgame.Slots{}, false
		}
		cat := catalog.Current()
		s := webgame.Slots{Cost: summon.KBraveSlotPullCost, Daily: summon.KBraveSlotDailyGift, Seed: summon.KBraveSlotSeedMedals}
		for _, p := range prizes {
			prize := webgame.SlotPrize{Name: p.Description, Count: int64(uint32(p.TargetCnt)), Weight: uint32(p.Weight)}
			if tier, err := strconv.Atoi(p.PrizeRank); err == nil {
				prize.Tier = int32(tier)
			}
			id := int32(uint32(p.TargetID))
			switch uint32(p.PresentType) {
			case 6:
				if u, ok := cat.Unit(id); ok && u.Name != "" {
					prize.Name, prize.Stars = u.Name, u.Rarity
				}
			case 4, 5, 7:
				if it, ok := cat.Item(id); ok && it.Name != "" {
					prize.Name = it.Name
				}
			default:
				prize.Count = 1 // the description of a medal already states its count
			}
			s.Prizes = append(s.Prizes, prize)
		}
		return s, true
	}
}

// gameGate returns a gate and its rates (catalog: the weight share of each unit).
func gameGate(id int32) (webgame.Gate, bool) {
	snap := catalog.Current()
	g, ok := snap.Gate(id)
	if !ok || len(g.Pool) == 0 {
		return webgame.Gate{}, false
	}
	// Closed by a rules.json window (a scheduled release): the game and the public site hide
	// it, the page too (batch 128, review 5-05). A ticket gate stays served.
	if snap.GateState(id, time.Now()).Closed {
		return webgame.Gate{}, false
	}
	out := webgame.Gate{ID: g.ID, Title: g.Title}
	for _, s := range g.ByRarity {
		out.Shares = append(out.Shares, webgame.GateShare{Rarity: s.Rarity, Units: s.Units, Percent: s.Percent})
	}
	for _, u := range g.Pool {
		name := u.Name
		if name == "" {
			name = "#" + strconv.Itoa(int(u.UnitID))
		}
		out.Units = append(out.Units, webgame.GateUnit{Name: name, Rarity: u.Rarity, Percent: u.Percent})
	}
	return out, true
}

// gameGateList returns the gates that have a pool; Hidden: those the game hides at this
// instant (neither on the rail nor in rotation, or closed by a rules.json window), which
// the fallback list of the page does not show.
func gameGateList() []webgame.GateRef {
	var out []webgame.GateRef
	cat, now := catalog.Current(), time.Now()
	for _, g := range cat.Gates() {
		if len(g.Pool) > 0 {
			out = append(out, webgame.GateRef{ID: g.ID, Title: g.Title, Units: len(g.Pool), Hidden: !cat.GateState(g.ID, now).Visible()})
		}
	}
	return out
}
