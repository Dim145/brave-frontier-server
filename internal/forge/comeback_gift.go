package forge

// Extension X29 (docs/intended-deviations.md, docs/web/gifts.md): the comeback gift, set by
// <balance_root>/server/comeback_gift.json. A player who logs in again after a long absence
// finds gifts in their Presents box. The C++ server has nothing of the kind; without the file
// nothing changes: nothing is read beyond the file's date, nothing is logged, nothing is given.
//
//	{"format": 1, "enabled": true, "absent_days": 14, "text": "Welcome back, Summoner!",
//	 "gifts": [{"type": "gems", "count": 5}, {"type": "unit", "id": "60143", "count": 1}]}
//
// The file is read again when it changes (size, date, ETag: looked at by each UserInfo, the
// first request of a session). Strict reading, 16 KiB at most: "format", "enabled" and "gifts"
// are required; an unknown field or a field given twice is rejected. A rejected file keeps the
// settings taken before (none since the startup: no comeback gift).

import (
	"encoding/json"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"bfserver/internal/storage"
)

const (
	kMaxComebackBytes = 16 * 1024
	// ComebackGiftsMax is the number of gifts at most, as a gift campaign.
	ComebackGiftsMax = 12
	// ComebackTextRunes is the length of the gift text at most, as a gift campaign.
	ComebackTextRunes = 200
	// ComebackDaysMin and ComebackDaysMax bound absent_days: 2, a day without a login.
	ComebackDaysMin, ComebackDaysMax = 2, 365
	// ComebackDefaultDays is absent_days when the file leaves it out.
	ComebackDefaultDays = 14
	// ComebackDefaultText is the gift text when the file leaves it out.
	ComebackDefaultText = "Welcome back, Summoner! A gift for your return."
)

// ComebackGiftKind is a gift type: its name, its present_type, whether it needs a target id,
// its largest count. The same list as admincore.GiftKinds (a test checks it), without the
// labels: forge does not know the admin.
type ComebackGiftKind struct {
	Name    string
	Code    int32
	NeedsID bool
	Max     int64
}

// ComebackGiftKinds lists the gift types.
var ComebackGiftKinds = []ComebackGiftKind{
	{"zel", 3, false, 99999999}, {"item", 4, true, 9999}, {"material", 5, true, 9999}, {"unit", 6, true, 99},
	{"sphere", 7, true, 9999}, {"gems", 8, false, 9999}, {"dungeon_key", 9, true, 99}, {"karma", 11, false, 99999999},
	{"medal", 12, true, 9999}, {"summoner_sp", 17, false, 99999}, {"summoner_arm", 18, true, 1},
	{"summon_ticket", 8000, false, 99}, {"summon_ticket_v2", 8001, true, 99}, {"guild_tokens", 8002, false, 99999},
	{"event_token", 8004, true, 99999}, {"selector_ticket", 8005, true, 99},
}

// FindComebackGiftKind returns the gift type named name.
func FindComebackGiftKind(name string) (ComebackGiftKind, bool) {
	for _, k := range ComebackGiftKinds {
		if k.Name == name {
			return k, true
		}
	}
	return ComebackGiftKind{}, false
}

// ComebackGiftLine is a gift of the file.
type ComebackGiftLine struct {
	Type  string `json:"type"`
	ID    string `json:"id,omitempty"`
	Count int64  `json:"count"`
}

// ComebackGift is the settings of the file.
type ComebackGift struct {
	Enabled    bool
	AbsentDays int64
	Text       string
	Gifts      []ComebackGiftLine
}

// ComebackGiftKeys lists the fields of the file, in the order Marshal writes them.
func ComebackGiftKeys() []string {
	return []string{"format", "enabled", "absent_days", "text", "gifts"}
}

// ComebackGiftParse is the result of ParseComebackGift: the settings, or why the file is
// rejected.
type ComebackGiftParse struct {
	Gift  *ComebackGift
	Error string
}

// ParseComebackGift reads a comeback_gift.json strictly (see the top of the file). It checks
// the shape of each gift (type, id made of digits when the type needs one, count within the
// type's bounds); the admin also checks that the id names something the game knows
// (admincore.CheckGift) before writing.
func ParseComebackGift(text []byte) ComebackGiftParse {
	fail := func(msg string) ComebackGiftParse { return ComebackGiftParse{Error: msg} }
	fields, why := strictObject("comeback_gift.json", text, kMaxComebackBytes, ComebackGiftKeys())
	if why != "" {
		return fail(why)
	}
	if raw, ok := fields["format"]; !ok || string(raw) != "1" {
		return fail("format must be 1.")
	}
	g := ComebackGift{AbsentDays: ComebackDefaultDays, Text: ComebackDefaultText}
	raw, ok := fields["enabled"]
	if !ok {
		return fail("enabled is missing: true gives the comeback gift, false gives nothing.")
	}
	if err := json.Unmarshal(raw, &g.Enabled); err != nil {
		return fail("enabled must be true or false.")
	}
	if raw, ok := fields["absent_days"]; ok {
		n, err := strconv.ParseInt(string(raw), 10, 32)
		if err != nil || n < ComebackDaysMin || n > ComebackDaysMax {
			return fail("absent_days must be a whole number from " + strconv.Itoa(ComebackDaysMin) + " to " +
				strconv.Itoa(ComebackDaysMax) + ".")
		}
		g.AbsentDays = n
	}
	if raw, ok := fields["text"]; ok {
		if err := json.Unmarshal(raw, &g.Text); err != nil {
			return fail("text must be a text.")
		}
		if why := ComebackTextProblem(g.Text); why != "" {
			return fail("text: " + why)
		}
	}
	raw, ok = fields["gifts"]
	if !ok {
		return fail("gifts is missing: the list of the gifts, one at least.")
	}
	var lines []json.RawMessage
	if err := json.Unmarshal(raw, &lines); err != nil {
		return fail("gifts must be a list of gifts.")
	}
	if len(lines) == 0 || len(lines) > ComebackGiftsMax {
		return fail("gifts holds " + strconv.Itoa(len(lines)) + " gift(s); from 1 to " + strconv.Itoa(ComebackGiftsMax) + ".")
	}
	for i, line := range lines {
		at := "gifts[" + strconv.Itoa(i) + "]: "
		f, why := strictObject("gifts["+strconv.Itoa(i)+"]", line, kMaxComebackBytes, []string{"type", "id", "count"})
		if why != "" {
			return fail(at + why)
		}
		var gift ComebackGiftLine
		if raw, ok := f["type"]; !ok || json.Unmarshal(raw, &gift.Type) != nil {
			return fail(at + "type is missing.")
		}
		kind, ok := FindComebackGiftKind(gift.Type)
		if !ok {
			names := make([]string, 0, len(ComebackGiftKinds))
			for _, k := range ComebackGiftKinds {
				names = append(names, k.Name)
			}
			return fail(at + "unknown type " + strconv.Quote(gift.Type) + "; the types are " + strings.Join(names, ", ") + ".")
		}
		if raw, ok := f["id"]; ok && json.Unmarshal(raw, &gift.ID) != nil {
			return fail(at + "id must be a text.")
		}
		switch {
		case kind.NeedsID && (gift.ID == "" || strings.Trim(gift.ID, "0123456789") != "" || len(gift.ID) > 12):
			return fail(at + "the type " + kind.Name + " needs an id made of digits.")
		case !kind.NeedsID && gift.ID != "":
			return fail(at + "the type " + kind.Name + " has no id.")
		}
		gift.Count = 1
		if raw, ok := f["count"]; ok {
			n, err := strconv.ParseInt(string(raw), 10, 64)
			if err != nil || n < 1 || n > kind.Max {
				return fail(at + "count must be a whole number from 1 to " + strconv.FormatInt(kind.Max, 10) + " for " + kind.Name + ".")
			}
			gift.Count = n
		}
		g.Gifts = append(g.Gifts, gift)
	}
	return ComebackGiftParse{Gift: &g}
}

// ComebackTextProblem returns what is wrong with the gift text ("": nothing): 1 to 200
// characters, no control character.
func ComebackTextProblem(text string) string {
	if !utf8.ValidString(text) {
		return "not valid UTF-8."
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(text)); n == 0 || n > ComebackTextRunes {
		return "from 1 to " + strconv.Itoa(ComebackTextRunes) + " characters."
	}
	for _, r := range text {
		if unicode.IsControl(r) {
			return "no control character (line break, tab)."
		}
	}
	return ""
}

// Marshal writes the settings as a comeback_gift.json, every field present, one per line.
func (g ComebackGift) Marshal() []byte {
	gifts := g.Gifts
	if gifts == nil {
		gifts = []ComebackGiftLine{}
	}
	var b strings.Builder
	put := func(key string, v any, last bool) {
		j, _ := json.Marshal(v)
		b.WriteString("  " + strconv.Quote(key) + ": " + string(j))
		if !last {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString("{\n")
	put("format", 1, false)
	put("enabled", g.Enabled, false)
	put("absent_days", g.AbsentDays, false)
	put("text", g.Text, false)
	put("gifts", gifts, true)
	b.WriteString("}\n")
	return []byte(b.String())
}

// ComebackGiftStatus is what the server did with comeback_gift.json at its last look.
type ComebackGiftStatus struct {
	Present bool // the file exists
	Applied bool // its settings are in force
	Kept    bool // rejected, the settings taken before stay in force
	Sha256  string
	Error   string
}

var comebackState = struct {
	sync.Mutex
	file   liveFile
	gift   *ComebackGift // nil: no file taken, no comeback gift
	status ComebackGiftStatus
}{}

func refreshComebackGift() {
	l := &comebackState
	root := BalanceRoot()
	if root == "" {
		return
	}
	path := filepath.Join(root, "server", "comeback_gift.json")
	present, changed := l.file.changed(path)
	if !changed {
		return
	}
	if !present {
		if l.status.Present {
			logger().Info("forge: comeback_gift.json removed: no comeback gift")
		}
		l.gift, l.status = nil, ComebackGiftStatus{}
		return
	}
	status := ComebackGiftStatus{Present: true}
	b, err := storage.ReadFile(path)
	var p ComebackGiftParse
	if err != nil {
		p.Error = "The file could not be read: " + err.Error()
	} else {
		status.Sha256 = Sha256Hex(b)
		p = ParseComebackGift(b)
	}
	if p.Gift == nil {
		status.Error = p.Error
		status.Kept = l.gift != nil
		kept := " No comeback gift."
		if status.Kept {
			kept = " The settings taken before stay in force."
		}
		logger().Warn("forge: comeback_gift.json REJECTED: " + p.Error + kept)
		l.status = status
		return
	}
	status.Applied = true
	l.gift, l.status = p.Gift, status
	logger().Info("forge: comeback_gift.json taken: enabled " + strconv.FormatBool(p.Gift.Enabled) + ", absent_days " +
		strconv.FormatInt(p.Gift.AbsentDays, 10) + ", " + strconv.Itoa(len(p.Gift.Gifts)) + " gift(s)")
}

// GetComebackGift returns the settings in force, reading the file again if it changed; ok
// false: no file taken, or the gift disabled.
func GetComebackGift() (gift ComebackGift, ok bool) {
	comebackState.Lock()
	defer comebackState.Unlock()
	refreshComebackGift()
	if comebackState.gift == nil || !comebackState.gift.Enabled {
		return ComebackGift{}, false
	}
	return *comebackState.gift, true
}

// GetComebackGiftStatus returns what the server did with the file at its last look.
func GetComebackGiftStatus() ComebackGiftStatus {
	comebackState.Lock()
	defer comebackState.Unlock()
	refreshComebackGift()
	return comebackState.status
}
