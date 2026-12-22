package challenges

// Raids: the rooms open in the database and their state, a room (members, run, what keeps
// it open), the closing of an abandoned room (re-authentication, audit), the worlds and the
// missions per class.

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// roomsPerPage is the number of rooms per page.
const roomsPerPage = 15

// roomFilters are the list filters, in order.
var roomFilters = []struct {
	Key   string
	Label i18n.Msg
}{
	{"", tr.N("all##rooms")}, {admincore.RaidRoomRunning, tr.N("running")}, {admincore.RaidRoomLobby, tr.N("in the lobby")},
	{admincore.RaidRoomResult, tr.N("result to collect")}, {admincore.RaidRoomAbandoned, tr.N("abandoned")},
}

type filterLink struct {
	Href    string
	Label   i18n.Msg
	Count   int
	Current bool
}

type raidsView struct {
	Tabs      []tab
	Rooms     []admincore.RaidRoom
	Filters   []filterLink
	Filter    string
	Open      int // rooms open in the database
	Running   int
	Abandoned int
	Players   int // members present in the open rooms
	Truncated bool
	Pager     pager
	Worlds    []admincore.RaidWorldInfo
	Classes   []admincore.RaidClassInfo
	Missions  int
	Features  admincore.ChallengeFeatures
	CanWrite  bool
	// Origin is the summary of server/raids.json at startup (extension X8); OriginMissions are
	// the missions whose battle or drops come from the original capture.
	Origin         admincore.RaidOrigin
	OriginMissions int
	CanImport      bool // the account may open the import page
}

func (m *module) raids(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	rooms, truncated, err := m.core.RaidRooms(r.Context())
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	worlds, err := m.core.RaidWorlds(r.Context())
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	v := raidsView{Tabs: tabs(sectionChallenges, "/challenges/raids"), Open: len(rooms), Truncated: truncated, Worlds: worlds,
		Classes: admincore.RaidClasses(), Features: admincore.Features(), CanWrite: c.Account.Can(adminauth.PermPlayersWrite)}
	v.Origin = admincore.RaidOriginStatus()
	for _, cl := range v.Classes {
		v.Missions += len(cl.Missions)
		for _, mission := range cl.Missions {
			if mission.OriginRoute > 0 || len(mission.OriginBosses) > 0 || len(mission.DropBosses) > 0 {
				v.OriginMissions++
			}
		}
	}
	filter := r.URL.Query().Get("state")
	counts := map[string]int{}
	var shown []admincore.RaidRoom
	for _, room := range rooms {
		counts[room.State]++
		v.Players += room.Present()
		if filter == "" || room.State == filter {
			shown = append(shown, room)
		}
	}
	v.Running, v.Abandoned = counts[admincore.RaidRoomRunning], counts[admincore.RaidRoomAbandoned]
	known := false
	for _, f := range roomFilters {
		n := counts[f.Key]
		href := "/challenges/raids"
		if f.Key == "" {
			n = len(rooms)
		} else {
			href += "?state=" + url.QueryEscape(f.Key)
		}
		known = known || f.Key == filter
		v.Filters = append(v.Filters, filterLink{Href: href, Label: f.Label, Count: n, Current: f.Key == filter})
	}
	if !known {
		// An unknown filter shows nothing wrong: all the rooms.
		filter, shown = "", rooms
		v.Filters[0].Current = true
	}
	v.Filter = filter
	var from, to int
	v.Pager, from, to = paginate(len(shown), roomsPerPage, pageParam(r), func(page int) string {
		q := url.Values{}
		if filter != "" {
			q.Set("state", filter)
		}
		q.Set("page", strconv.Itoa(page))
		return "/challenges/raids?" + q.Encode()
	})
	v.Rooms, v.CanImport = shown[from:to], c.Opens("/import")
	p := m.page(r, c, sectionChallenges, "Raids", web.Crumb{Label: "Raids"})
	p.Data = v
	m.render(w, r, http.StatusOK, "raids", p)
}

type roomView struct {
	Tabs     []tab
	Room     admincore.RaidRoom
	CanWrite bool
	Reason   string
	Errors   errList
}

// roomOf returns the room of the URL; false (page written) if it does not exist.
func (m *module) roomOf(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (admincore.RaidRoom, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil && id > 0 {
		room, rerr := m.core.RaidRoom(r.Context(), id)
		if rerr == nil {
			return room, true
		}
		if admincore.AsError(rerr) == nil {
			m.fail(w, r, c, sectionChallenges, rerr)
			return room, false
		}
	}
	m.message(w, r, c, sectionChallenges, http.StatusNotFound, messageView{Icon: "swords", Title: c.T("Room not found"),
		Text: c.T("No raid room has this number."), Href: "/challenges/raids", Link: c.T("All the rooms")})
	return admincore.RaidRoom{}, false
}

func (m *module) renderRoom(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v roomView, problem string) {
	title := c.T("Raid room no. %d", v.Room.ID)
	p := m.page(r, c, sectionChallenges, title, web.Crumb{Label: "Raids", Href: "/challenges/raids"}, web.Crumb{Label: c.T("Room no. %d", v.Room.ID)})
	p.Problem = problem
	v.Tabs, v.CanWrite = tabs(sectionChallenges, "/challenges/raids"), c.Account.Can(adminauth.PermPlayersWrite)
	p.Data = v
	m.render(w, r, status, "room", p)
}

func (m *module) raidRoom(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	room, ok := m.roomOf(w, r, c)
	if !ok {
		return
	}
	m.renderRoom(w, r, c, http.StatusOK, roomView{Room: room}, "")
}

// closeRaidRoom closes an abandoned room. The rule is validated in the admincore
// transaction: an open run, a present member or a result to collect cause a rejection,
// without writing anything.
func (m *module) closeRaidRoom(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	room, ok := m.roomOf(w, r, c)
	if !ok {
		return
	}
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	_, err := m.core.CloseRaidRoom(r.Context(), actorOf(c), room.ID, reason)
	if err == nil {
		seeOther(w, r, "/challenges/raids/rooms/"+itoa(room.ID)+"?done=room")
		return
	}
	msg := refusal(c, err)
	if msg == "" {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	// The room as it is now (it may have changed since the page was opened).
	if cur, rerr := m.core.RaidRoom(r.Context(), room.ID); rerr == nil {
		room = cur
	}
	v := roomView{Room: room, Reason: reason}
	v.Errors.add("reason", msg)
	m.renderRoom(w, r, c, http.StatusConflict, v, refusedNotice(c))
}
