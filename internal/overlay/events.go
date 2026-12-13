package overlay

// The "events and login" domain (batch W8, docs/web/events.md): the rotation of featured
// events (server/archive/event_rotation.json, whole file), the Bazaar
// (server/archive/event_exchange.json, records and deletions), the login calendar
// (server/archive/login_campaign.json, whole file), the campaign object
// (server/mst/login_campaign_mst.json, object mode) and its icons
// (server/mst/login_campaign_reward_mst.json, rows mode), read as the next startup will read
// them (the image, plus the overlay as it is written), and the changes the forms prepare.
// Everything then goes through Validate and Write.
//
// The domain's own effects are added to the preview: events added or removed, missions that
// pay and offers per event, Bazaar offers, calendar days.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"

	"bfserver/internal/gme/events"
	"bfserver/internal/i18n"
)

// Files of the domain.
const (
	PathEventRotation = "server/archive/event_rotation.json"
	PathEventExchange = "server/archive/event_exchange.json"
	PathLoginCampaign = "server/archive/login_campaign.json"
	PathLoginMst      = "server/mst/login_campaign_mst.json"
	PathLoginIcons    = "server/mst/login_campaign_reward_mst.json"
)

// Columns of login_campaign_mst (one object) and of login_campaign_reward_mst.
const (
	ColLoginID    = "H1Dkq93v"
	ColLoginStart = "qA7M9EjP"
	ColLoginTotal = "1adb38d5"
	ColLoginImage = "b38adb8i"
	ColLoginDay   = "n0He37p1"
)

// EventPaths returns the event files; LoginPaths returns those of the login calendar.
func EventPaths() []string { return []string{PathEventRotation, PathEventExchange} }
func LoginPaths() []string { return []string{PathLoginCampaign, PathLoginMst, PathLoginIcons} }

// strictJSON decodes a single JSON value, unknown keys rejected.
func strictJSON(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return tr.Errorf("text follows the JSON value")
	}
	return nil
}

// ---- Event rotation ---------------------------------------------------------------------

// EventOffer is a Bazaar offer (the game's ExchangeOffer). In the rotation pool, token_id is
// always the event's token.
type EventOffer struct {
	ID         string `json:"id"`
	TokenID    int32  `json:"token_id"`
	Name       string `json:"name"`
	Price      int32  `json:"price"`
	Limit      int32  `json:"limit"`
	RewardType int32  `json:"reward_type"`
	TargetID   int32  `json:"target_id"`
	Quantity   int32  `json:"quantity"`
	Source     string `json:"source,omitempty"`
	ExtraSkill int32  `json:"extra_skill,omitempty"`
}

// UnmarshalJSON: like the game, quantity is 1 when it is missing; unknown key rejected.
func (o *EventOffer) UnmarshalJSON(b []byte) error {
	type plain EventOffer
	p := plain{Quantity: 1}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return err
	}
	*o = EventOffer(p)
	return nil
}

// EventPayout: finishing Mission pays Amount of the token; Mode: each, daily or run.
type EventPayout struct {
	Mission uint32 `json:"mission"`
	Amount  int32  `json:"amount"`
	Mode    string `json:"mode"`
}

// RotationEvent is an event of the pool.
type RotationEvent struct {
	Name    string        `json:"name"`
	Token   int32         `json:"token"`
	Payouts []EventPayout `json:"payouts"`
	Offers  []EventOffer  `json:"offers"`
}

// EventRotationFile is event_rotation.json as the file writes it. The order of the pool is
// the calendar.
type EventRotationFile struct {
	About        string          `json:"about"`
	FirstWeek    string          `json:"first_week"`
	GraceSeconds int64           `json:"grace_seconds"`
	Pool         []RotationEvent `json:"pool"`
}

// EventRotationState is the rotation to modify.
type EventRotationState struct {
	Rotation EventRotationFile
	// FromOverlay: the overlay's override (otherwise the image's file); SHA: its digest
	// ("": absent); Problem: the override cannot be read.
	FromOverlay bool
	SHA         string
	Problem     i18n.Msg
}

// EventRotation returns the rotation as it is written: the override if it can be read,
// otherwise the image's file.
func (s *Service) EventRotation() (EventRotationState, error) {
	var st EventRotationState
	data, present, err := s.readFile(PathEventRotation)
	if err != nil {
		return st, err
	}
	if present {
		st.SHA = sha(data)
		var r EventRotationFile
		if strictJSON(data, &r) == nil {
			st.Rotation, st.FromOverlay = r, true
			return st, nil
		}
		st.Problem = tr.N("the override of the rotation cannot be read")
	}
	img := s.archiveBase("event_rotation.json")
	if img == nil {
		return st, errors.New("the image's event_rotation.json is missing")
	}
	if err := strictJSON(img, &st.Rotation); err != nil {
		return st, fmt.Errorf("the image's event_rotation.json: %w", err)
	}
	return st, nil
}

// normalize: lists never nil, token_id of each offer = the event's token.
func (r *EventRotationFile) normalize() {
	if r.Pool == nil {
		r.Pool = []RotationEvent{}
	}
	for i := range r.Pool {
		e := &r.Pool[i]
		if e.Payouts == nil {
			e.Payouts = []EventPayout{}
		}
		if e.Offers == nil {
			e.Offers = []EventOffer{}
		}
		for j := range e.Offers {
			e.Offers[j].TokenID = e.Token
		}
	}
}

// EventRotationChange returns the overlay's event_rotation.json file that writes r.
func (s *Service) EventRotationChange(r EventRotationFile, baseSHA string) (Change, error) {
	r.Pool = slices.Clone(r.Pool)
	r.normalize()
	out, err := encodeJSON(r)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathEventRotation, Content: out, BaseSHA: baseSHA}, nil
}

// EventWeeks returns the featured event of weeks from to from+weeks-1 according to r (false if
// the rotation cannot turn: first_week is not a Monday).
func EventWeeks(r EventRotationFile, from int64, weeks int) ([]events.OverlayEventWeek, bool) {
	r.normalize()
	b, err := json.Marshal(r)
	if err != nil {
		return nil, false
	}
	return events.OverlayEventSchedule(b, from, weeks)
}

// ---- Bazaar -----------------------------------------------------------------------------

// States of a Bazaar offer at the next startup.
const (
	OfferImage    = "image"    // the image's offer, as is
	OfferReplaced = "replaced" // the image's offer, replaced by the overlay
	OfferAdded    = "added"    // added by the overlay
	OfferRemoved  = "removed"  // the image's offer, removed by the overlay (delete)
)

// BazaarOffer is an offer and where it comes from.
type BazaarOffer struct {
	EventOffer
	State string
}

// Bazaar is event_exchange.json as the next startup will read it: the image's offers
// (replaced, removed or not), then those the overlay adds.
type Bazaar struct {
	Offers  []BazaarOffer
	SHA     string   // digest of the override ("": absent)
	Problem i18n.Msg // the forms cannot read the override: the image alone
	Unread  []string // records of the override that the forms do not read
}

// Offer returns the offer with id id.
func (b *Bazaar) Offer(id string) (BazaarOffer, bool) {
	for _, o := range b.Offers {
		if o.ID == id {
			return o, true
		}
	}
	return BazaarOffer{}, false
}

// Live returns the offers served at the next startup (without the removed ones).
func (b *Bazaar) Live() []EventOffer {
	var out []EventOffer
	for _, o := range b.Offers {
		if o.State != OfferRemoved {
			out = append(out, o.EventOffer)
		}
	}
	return out
}

type exchangeFile struct {
	Format  json.RawMessage   `json:"format"`
	File    string            `json:"file"`
	Records []json.RawMessage `json:"records"`
	Delete  []json.RawMessage `json:"delete,omitempty"`
}

func parseExchangeFile(b []byte) (*exchangeFile, error) {
	var f exchangeFile
	if err := strictJSON(b, &f); err != nil || f.Records == nil {
		return nil, &ErrForm{PathEventExchange, tr.N("the file is not a readable override by records")}
	}
	return &f, nil
}

// rawID returns the id of a raw record ("" if it has none).
func rawID(raw json.RawMessage) string {
	var head struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(raw, &head) != nil || head.ID == nil {
		return ""
	}
	return rawText(head.ID)
}

func (s *Service) exchangeBase() ([]EventOffer, error) {
	img := s.archiveBase("event_exchange.json")
	if img == nil {
		return nil, errors.New("the image's event_exchange.json is missing")
	}
	var base []EventOffer
	if err := strictJSON(img, &base); err != nil {
		return nil, fmt.Errorf("the image's event_exchange.json: %w", err)
	}
	return base, nil
}

// Bazaar returns the Bazaar as it is written.
func (s *Service) Bazaar() (*Bazaar, error) {
	data, present, err := s.readFile(PathEventExchange)
	if err != nil {
		return nil, err
	}
	if !present {
		data = nil
	}
	return s.bazaarOf(data)
}

// bazaarOf returns the Bazaar for the override data (nil: none).
func (s *Service) bazaarOf(data []byte) (*Bazaar, error) {
	base, err := s.exchangeBase()
	if err != nil {
		return nil, err
	}
	b := &Bazaar{}
	inBase := map[string]bool{}
	for _, o := range base {
		inBase[o.ID] = true
	}
	repl, del := map[string]EventOffer{}, map[string]bool{}
	var added []EventOffer
	if data != nil {
		b.SHA = sha(data)
		f, err := parseExchangeFile(data)
		if err != nil {
			b.Problem = errMsg(err)
		} else {
			seen := map[string]bool{}
			for i, raw := range f.Records {
				var o EventOffer
				if json.Unmarshal(raw, &o) != nil || o.ID == "" {
					id := rawID(raw)
					if id == "" {
						id = "#" + strconv.Itoa(i+1)
					}
					b.Unread = append(b.Unread, id)
					continue
				}
				if seen[o.ID] {
					continue
				}
				seen[o.ID] = true
				if inBase[o.ID] {
					repl[o.ID] = o
				} else {
					added = append(added, o)
				}
			}
			for _, d := range f.Delete {
				del[rawText(d)] = true
			}
		}
	}
	for _, o := range base {
		if r, ok := repl[o.ID]; ok {
			b.Offers = append(b.Offers, BazaarOffer{r, OfferReplaced})
		} else if del[o.ID] {
			b.Offers = append(b.Offers, BazaarOffer{o, OfferRemoved})
		} else {
			b.Offers = append(b.Offers, BazaarOffer{o, OfferImage})
		}
	}
	for _, o := range added {
		b.Offers = append(b.Offers, BazaarOffer{o, OfferAdded})
	}
	return b, nil
}

// BazaarEdit is what a form changes in the Bazaar.
type BazaarEdit struct {
	// Upsert: offers replaced or added, by their id.
	Upsert []EventOffer
	// Remove: ids removed from the Bazaar (an offer added by the overlay leaves the file;
	// an offer of the image goes into delete).
	Remove []string
	// Revert: ids returned to the image (record and removal leave the overlay).
	Revert []string
}

// BazaarChange returns the change of server/archive/event_exchange.json that applies e; the
// other records are kept as they are.
func (s *Service) BazaarChange(e BazaarEdit, baseSHA string) (Change, error) {
	data, present, err := s.readFile(PathEventExchange)
	if err != nil {
		return Change{}, err
	}
	f := &exchangeFile{Format: json.RawMessage("1"), File: "event_exchange.json", Records: []json.RawMessage{}}
	if present {
		if f, err = parseExchangeFile(data); err != nil {
			return Change{}, err
		}
	}
	base, err := s.exchangeBase()
	if err != nil {
		return Change{}, err
	}
	inBase := map[string]bool{}
	for _, o := range base {
		inBase[o.ID] = true
	}
	dropRecord := func(id string) {
		f.Records = slices.DeleteFunc(f.Records, func(x json.RawMessage) bool { return rawID(x) == id })
	}
	dropDelete := func(id string) {
		f.Delete = slices.DeleteFunc(f.Delete, func(d json.RawMessage) bool { return rawText(d) == id })
	}
	for _, o := range e.Upsert {
		raw, err := marshal(o)
		if err != nil {
			return Change{}, err
		}
		if i := slices.IndexFunc(f.Records, func(x json.RawMessage) bool { return rawID(x) == o.ID }); i >= 0 {
			f.Records[i] = raw
		} else {
			f.Records = append(f.Records, raw)
		}
		dropDelete(o.ID)
	}
	for _, id := range e.Remove {
		dropRecord(id)
		if inBase[id] && !slices.ContainsFunc(f.Delete, func(d json.RawMessage) bool { return rawText(d) == id }) {
			quoted, _ := json.Marshal(id)
			f.Delete = append(f.Delete, quoted)
		}
	}
	for _, id := range e.Revert {
		dropRecord(id)
		dropDelete(id)
	}
	if len(f.Records) == 0 && len(f.Delete) == 0 {
		return Change{Path: PathEventExchange, Delete: true, BaseSHA: baseSHA}, nil
	}
	out, err := encodeJSON(f)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathEventExchange, Content: out, BaseSHA: baseSHA}, nil
}

// ---- Login calendar ---------------------------------------------------------------------

// LoginPrize is the prize of a day (kind: gem, zel, karma, honor, unit, item, ticket,
// selector, token).
type LoginPrize struct {
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	ID    int32  `json:"id"`
	Count int32  `json:"count"`
}

// LoginDay is a cell of the calendar.
type LoginDay struct {
	Day     int32        `json:"day"`
	Rewards []LoginPrize `json:"rewards"`
}

// loginCalendarObject is the override's form with a repeat mode (Go extension X26).
type loginCalendarObject struct {
	Format int        `json:"format"`
	Repeat string     `json:"repeat"`
	Days   []LoginDay `json:"days"`
}

// parseLoginCalendar reads a calendar file: an array of days (the image's form, which
// stops at the last day) or the object of extension X26.
func parseLoginCalendar(b []byte) ([]LoginDay, string, error) {
	if t := bytes.TrimSpace(b); len(t) > 0 && t[0] == '{' {
		var o loginCalendarObject
		if err := strictJSON(b, &o); err != nil {
			return nil, "", err
		}
		return o.Days, o.Repeat, nil
	}
	var days []LoginDay
	if err := strictJSON(b, &days); err != nil {
		return nil, "", err
	}
	return days, events.RepeatStop, nil
}

// RepeatLabel names a repeat mode of the calendar (extension X26).
func RepeatLabel(mode string) i18n.Msg {
	switch mode {
	case events.RepeatLoop:
		return tr.N("starts again at day 1 after the last day")
	case events.RepeatWeekly:
		return tr.N("starts again at day 1 every Monday")
	case events.RepeatMonthly:
		return tr.N("starts again at day 1 on the 1st of each month")
	}
	return tr.N("stops at the last day")
}

// LoginCalendarState is the calendar to modify.
type LoginCalendarState struct {
	Days []LoginDay
	// Repeat: what the calendar does after its last day (events.RepeatStop, the default,
	// or loop, weekly, monthly: extension X26).
	Repeat      string
	FromOverlay bool
	SHA         string
	Problem     i18n.Msg
}

// LoginCalendar returns the calendar as it is written: the override if it can be read,
// otherwise the image's file.
func (s *Service) LoginCalendar() (LoginCalendarState, error) {
	var st LoginCalendarState
	data, present, err := s.readFile(PathLoginCampaign)
	if err != nil {
		return st, err
	}
	if present {
		st.SHA = sha(data)
		if days, repeat, err := parseLoginCalendar(data); err == nil {
			st.Days, st.Repeat, st.FromOverlay = days, repeat, true
			return st, nil
		}
		st.Problem = tr.N("the override of the calendar cannot be read")
	}
	img := s.archiveBase("login_campaign.json")
	if img == nil {
		return st, errors.New("the image's login_campaign.json is missing")
	}
	if err := strictJSON(img, &st.Days); err != nil {
		return st, fmt.Errorf("the image's login_campaign.json: %w", err)
	}
	st.Repeat = events.RepeatStop
	return st, nil
}

// LoginCalendarChange returns the overlay's login_campaign.json file that writes days and
// what follows the last one: the image's form (an array) when the calendar stops there,
// otherwise the object of extension X26.
func (s *Service) LoginCalendarChange(days []LoginDay, repeat, baseSHA string) (Change, error) {
	days = slices.Clone(days)
	if days == nil {
		days = []LoginDay{}
	}
	for i := range days {
		if days[i].Rewards == nil {
			days[i].Rewards = []LoginPrize{}
		}
	}
	var file any = days
	if repeat != "" && repeat != events.RepeatStop {
		file = loginCalendarObject{Format: 1, Repeat: repeat, Days: days}
	}
	out, err := encodeJSON(file)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathLoginCampaign, Content: out, BaseSHA: baseSHA}, nil
}

// LoginWindow is the login_campaign_mst object: the displayed window ("CAMPAIGN ENDS IN")
// and the banner.
type LoginWindow struct {
	Start     int64 // start_date, Unix seconds
	TotalDays int32 // total_days: the length of the displayed window, in days
	Image     string
}

// LoginWindowState is the object to modify; Base: the image's one.
type LoginWindowState struct {
	Window     LoginWindow
	Base       LoginWindow
	Campaign   string // campaign id (login_campaign_mst)
	Overridden bool   // the overlay changes at least one key
	SHA        string
	Problem    i18n.Msg
}

type objectFile struct {
	Format json.RawMessage `json:"format"`
	Table  string          `json:"table"`
	Object map[string]any  `json:"object"`
}

func parseObjectFile(p string, b []byte) (*objectFile, error) {
	var f objectFile
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(&f); err != nil || f.Object == nil {
		return nil, &ErrForm{p, tr.N("the file is not a readable override in object mode")}
	}
	return &f, nil
}

func (s *Service) loginBaseRow() (Row, error) {
	b, err := s.mstBase("login_campaign_mst.json")
	if err != nil {
		return nil, err
	}
	row, err := decodeRow(b)
	if err != nil {
		return nil, fmt.Errorf("the image's login_campaign_mst.json: %w", err)
	}
	return row, nil
}

func windowOf(row Row) LoginWindow {
	start, _ := strconv.ParseInt(row.Text(ColLoginStart), 10, 64)
	total, _ := strconv.ParseInt(row.Text(ColLoginTotal), 10, 32)
	return LoginWindow{Start: start, TotalDays: int32(total), Image: row.Text(ColLoginImage)}
}

// LoginWindow returns the campaign object as the next startup will read it.
func (s *Service) LoginWindow() (LoginWindowState, error) {
	var st LoginWindowState
	base, err := s.loginBaseRow()
	if err != nil {
		return st, err
	}
	st.Base, st.Campaign = windowOf(base), base.Text(ColLoginID)
	st.Window = st.Base
	data, present, err := s.readFile(PathLoginMst)
	if err != nil || !present {
		return st, err
	}
	st.SHA = sha(data)
	f, err := parseObjectFile(PathLoginMst, data)
	if err != nil {
		st.Problem = errMsg(err)
		return st, nil
	}
	row := base.Clone()
	for k, v := range f.Object {
		row[k] = v
	}
	st.Window, st.Campaign, st.Overridden = windowOf(row), row.Text(ColLoginID), len(f.Object) > 0
	return st, nil
}

// LoginWindowChange returns the change of server/mst/login_campaign_mst.json that writes w:
// only the keys that differ from the image; none left: the override is deleted.
func (s *Service) LoginWindowChange(w LoginWindow, baseSHA string) (Change, error) {
	base, err := s.loginBaseRow()
	if err != nil {
		return Change{}, err
	}
	data, present, err := s.readFile(PathLoginMst)
	if err != nil {
		return Change{}, err
	}
	f := &objectFile{Format: json.RawMessage("1"), Table: "login_campaign_mst.json", Object: map[string]any{}}
	if present {
		if f, err = parseObjectFile(PathLoginMst, data); err != nil {
			return Change{}, err
		}
	}
	row := base.Clone()
	if err := errors.Join(row.Set(ColLoginStart, strconv.FormatInt(w.Start, 10)),
		row.Set(ColLoginTotal, strconv.Itoa(int(w.TotalDays))), row.Set(ColLoginImage, w.Image)); err != nil {
		return Change{}, err
	}
	for _, col := range []string{ColLoginStart, ColLoginTotal, ColLoginImage} {
		if row.Text(col) == base.Text(col) {
			delete(f.Object, col)
		} else {
			f.Object[col] = row[col]
		}
	}
	if len(f.Object) == 0 {
		return Change{Path: PathLoginMst, Delete: true, BaseSHA: baseSHA}, nil
	}
	out, err := encodeJSON(f)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathLoginMst, Content: out, BaseSHA: baseSHA}, nil
}

// LoginIcon is the icon of a day (login_campaign_reward_mst).
type LoginIcon struct {
	Day   int32
	Image string
}

// LoginIconsState is the campaign's icons at the next startup.
type LoginIconsState struct {
	Icons   []LoginIcon
	SHA     string
	Problem i18n.Msg
}

func iconKey(r Row) string { return r.Text(ColLoginID) + "/" + r.Text(ColLoginDay) }

// deleteKey returns the key of a delete entry ([campaign, day]).
func deleteKey(raw json.RawMessage) string {
	var parts []json.RawMessage
	if json.Unmarshal(raw, &parts) != nil || len(parts) != 2 {
		return ""
	}
	return rawText(parts[0]) + "/" + rawText(parts[1])
}

// loginIconRows returns the image's rows and the override (nil: absent or unreadable).
func (s *Service) loginIconRows() (base []Row, f *mstRowsFile, shaText string, problem i18n.Msg, err error) {
	if base, err = s.mstBaseRows("login_campaign_reward_mst.json"); err != nil {
		return
	}
	data, present, rerr := s.readFile(PathLoginIcons)
	if rerr != nil || !present {
		return base, nil, "", i18n.Msg{}, rerr
	}
	shaText = sha(data)
	if f, err = parseRowsFile(PathLoginIcons, data); err != nil {
		return base, nil, shaText, errMsg(err), nil
	}
	return base, f, shaText, i18n.Msg{}, nil
}

// LoginIcons returns the icons of the campaign campaign, by day.
func (s *Service) LoginIcons(campaign string) (LoginIconsState, error) {
	var st LoginIconsState
	base, f, shaText, problem, err := s.loginIconRows()
	if err != nil {
		return st, err
	}
	st.SHA, st.Problem = shaText, problem
	rows := map[string]Row{}
	var order []string
	for _, r := range base {
		if _, dup := rows[iconKey(r)]; !dup {
			order = append(order, iconKey(r))
		}
		rows[iconKey(r)] = r
	}
	if f != nil {
		for _, d := range f.Delete {
			delete(rows, deleteKey(d))
		}
		for _, raw := range f.Rows {
			r, err := decodeRow(raw)
			if err != nil {
				continue
			}
			if _, known := rows[iconKey(r)]; !known && !slices.Contains(order, iconKey(r)) {
				order = append(order, iconKey(r))
			}
			rows[iconKey(r)] = r
		}
	}
	for _, k := range order {
		r, ok := rows[k]
		if !ok || r.Text(ColLoginID) != campaign {
			continue
		}
		day, err := strconv.ParseInt(r.Text(ColLoginDay), 10, 32)
		if err != nil {
			continue
		}
		st.Icons = append(st.Icons, LoginIcon{Day: int32(day), Image: r.Text(ColLoginImage)})
	}
	sort.SliceStable(st.Icons, func(i, j int) bool { return st.Icons[i].Day < st.Icons[j].Day })
	return st, nil
}

// LoginIconsChange returns the change of server/mst/login_campaign_reward_mst.json that makes
// icons the icons of the campaign campaign: rows that differ from the image or are added to
// it (rows), rows of the image that are absent (delete); the other campaigns are kept.
func (s *Service) LoginIconsChange(campaign string, icons []LoginIcon, baseSHA string) (Change, error) {
	base, f, _, problem, err := s.loginIconRows()
	if err != nil {
		return Change{}, err
	}
	if !problem.IsZero() {
		return Change{}, &ErrForm{PathLoginIcons, tr.N("the file is not in rows mode")}
	}
	if len(base) == 0 {
		return Change{}, errors.New("the image's login_campaign_reward_mst.json has no row")
	}
	if f == nil {
		f = &mstRowsFile{Format: json.RawMessage("1"), Table: "login_campaign_reward_mst.json"}
	}
	inBase := map[string]Row{}
	for _, r := range base {
		inBase[iconKey(r)] = r
	}
	keyOfRaw := func(raw json.RawMessage) string {
		r, err := decodeRow(raw)
		if err != nil {
			return ""
		}
		return iconKey(r)
	}
	mine := func(k string) bool { return len(k) > len(campaign) && k[:len(campaign)+1] == campaign+"/" }
	// What the overlay said about this campaign is redone; the rest is kept.
	f.Rows = slices.DeleteFunc(f.Rows, func(x json.RawMessage) bool { return mine(keyOfRaw(x)) })
	f.Delete = slices.DeleteFunc(f.Delete, func(d json.RawMessage) bool { return mine(deleteKey(d)) })
	wanted := map[string]bool{}
	for _, ic := range icons {
		row := base[0].Clone()
		if err := errors.Join(row.Set(ColLoginID, campaign), row.Set(ColLoginDay, strconv.Itoa(int(ic.Day))),
			row.Set(ColLoginImage, ic.Image)); err != nil {
			return Change{}, err
		}
		k := iconKey(row)
		if wanted[k] {
			return Change{}, tr.Errorf("day %d has two icons", ic.Day)
		}
		wanted[k] = true
		if b, ok := inBase[k]; ok && rowsEqual(b, row) {
			continue
		}
		raw, err := marshal(row)
		if err != nil {
			return Change{}, err
		}
		f.Rows = append(f.Rows, raw)
	}
	for _, r := range base {
		if k := iconKey(r); mine(k) && !wanted[k] {
			entry, _ := json.Marshal([]any{r[ColLoginID], r[ColLoginDay]})
			f.Delete = append(f.Delete, entry)
		}
	}
	if len(f.Rows) == 0 && len(f.Delete) == 0 {
		return Change{Path: PathLoginIcons, Delete: true, BaseSHA: baseSHA}, nil
	}
	if f.Rows == nil {
		f.Rows = []json.RawMessage{}
	}
	out, err := encodeJSON(f)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathLoginIcons, Content: out, BaseSHA: baseSHA}, nil
}

// ---- Effects specific to the domain -----------------------------------------------------

func init() { domainEffects = append(domainEffects, eventDomainEffects) }

// eventDomainEffects returns the pool's events (added, removed, missions that pay, offers),
// the Bazaar offers, the calendar days.
func eventDomainEffects(s *Service, spec Spec, cur, next *env) []i18n.Msg {
	switch spec.Path {
	case PathEventRotation:
		return capEffects(s.eventPoolEffects(cur, next))
	case PathEventExchange:
		return s.bazaarEffects(cur, next)
	case PathLoginCampaign:
		return s.loginEffects(cur, next)
	}
	return nil
}

func (s *Service) eventPool(e *env) (map[int32]RotationEvent, bool) {
	var r EventRotationFile
	if strictJSON(s.rotationText(e, PathEventRotation, "event_rotation.json"), &r) != nil {
		return nil, false
	}
	out := map[int32]RotationEvent{}
	for _, ev := range r.Pool {
		out[ev.Token] = ev
	}
	return out, true
}

func (s *Service) eventPoolEffects(cur, next *env) []i18n.Msg {
	before, ok1 := s.eventPool(cur)
	after, ok2 := s.eventPool(next)
	if !ok1 || !ok2 {
		return nil
	}
	tokens := make([]int32, 0, len(before)+len(after))
	for t := range before {
		tokens = append(tokens, t)
	}
	for t := range after {
		if _, ok := before[t]; !ok {
			tokens = append(tokens, t)
		}
	}
	slices.Sort(tokens)
	var out []i18n.Msg
	for _, t := range tokens {
		b, inB := before[t]
		a, inA := after[t]
		switch {
		case !inB:
			out = append(out, tr.M("Event \"%s\" (token %d) added to the pool: %d paying mission(s), %d offer(s).",
				a.Name, t, len(a.Payouts), len(a.Offers)))
		case !inA:
			out = append(out, tr.M("Event \"%s\" (token %d) removed from the pool: its token is no longer paid and its Bazaar stays closed.", b.Name, t))
		case b.Name != a.Name || len(b.Payouts) != len(a.Payouts) || len(b.Offers) != len(a.Offers):
			out = append(out, tr.M("Event \"%s\" (token %d): name \"%s\", paying missions %d → %d, offers %d → %d.",
				b.Name, t, a.Name, len(b.Payouts), len(a.Payouts), len(b.Offers), len(a.Offers)))
		}
	}
	return out
}

func (s *Service) bazaarLive(e *env) (int, bool) {
	spec, _ := Lookup(PathEventExchange)
	var data []byte
	if v := e.verdict(spec); v.Status == VerdictOK || v.Status == VerdictPartial {
		data = e.readOpt(PathEventExchange)
	}
	b, err := s.bazaarOf(data)
	if err != nil {
		return 0, false
	}
	return len(b.Live()), true
}

func (s *Service) bazaarEffects(cur, next *env) []i18n.Msg {
	before, ok1 := s.bazaarLive(cur)
	after, ok2 := s.bazaarLive(next)
	if !ok1 || !ok2 {
		return nil
	}
	return []i18n.Msg{tr.M("Offers of the permanent Bazaar (excluding the Bazaars of featured events): %d → %d.", before, after)}
}

func (s *Service) loginEffects(cur, next *env) []i18n.Msg {
	read := func(e *env) (int, string, bool) {
		days, repeat, err := parseLoginCalendar(s.rotationText(e, PathLoginCampaign, "login_campaign.json"))
		return len(days), repeat, err == nil
	}
	before, repeatBefore, ok1 := read(cur)
	after, repeatAfter, ok2 := read(next)
	if !ok1 || !ok2 {
		return nil
	}
	out := []i18n.Msg{tr.M("Calendar days: %d → %d.", before, after)}
	if repeatBefore != repeatAfter {
		out = append(out, tr.M("Calendar cycle: %s → %s (extension X26).", RepeatLabel(repeatBefore), RepeatLabel(repeatAfter)))
	}
	if after < before {
		out = append(out, tr.N("A player whose box is past the last day stays there: nothing more is paid to them."))
	}
	return out
}
