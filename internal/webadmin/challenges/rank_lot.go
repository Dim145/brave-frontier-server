package challenges

// The reward of a rank row in the form: its picture, the picker of its kind and the other
// kinds one can give, as on the login calendar.

import (
	"unicode"

	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/webadmin"
)

// rankKinds are the reward types offered first: the Hunter Rank (10), or a present that the
// Presents box pays; rankMoreKinds are the others.
var (
	rankKinds     = []int64{10, 8, 3, 11, 6, 4, 5, 7, 8000}
	rankMoreKinds = []int64{12, 17, 9, 18, 8001, 8002, 8004, 8005}
)

// lotPicks is the picker of the kinds that name something of the game, and its question.
var lotPicks = map[int64]struct {
	pick string
	ask  i18n.Msg
}{
	4: {"items", tr.N("Which item?")}, 5: {"items:2", tr.N("Which material?")}, 6: {"units", tr.N("Which unit?")},
	7: {"items:3", tr.N("Which sphere?")}, 9: {"keys", tr.N("Which key?")}, 12: {"medals", tr.N("Which medal?")},
	18: {"arms", tr.N("Which weapon?")}, 8001: {"tickets", tr.N("Which ticket?")}, 8004: {"tokens", tr.N("Which token?")},
	8005: {"selectors", tr.N("Which selector ticket?")},
}

type lotFamily struct {
	Type      int64
	Label     string
	Src, Icon string
}

type lotForm struct {
	Type, Target, Count string // as entered
	Kind, Name, Note    string
	Src, Icon           string
	Pick, Ask           string
	Families, More      []lotFamily
}

func (m *module) lotForm(c *webadmin.Ctx, f *rankForm) *lotForm {
	v := &lotForm{Type: f.Type, Target: f.Target, Count: f.Count, Icon: "gift"}
	typ, _ := wholeNumber(f.Type)
	id, _ := wholeNumber(f.Target)
	if kind, ok := presentKinds[typ]; ok {
		v.Kind = capital(c.Text(kind))
		art := m.lotView(c, diag.HunterPrize{Type: typ, ID: id, Count: 1})
		v.Src, v.Icon = art.Src, art.Icon
	} else {
		v.Kind = c.T("Type %s", f.Type)
	}
	if p, ok := lotPicks[typ]; ok {
		v.Pick, v.Ask = p.pick, c.Text(p.ask)
		if id == 0 {
			v.Target = ""
		} else {
			v.Name = presentLabel(c.Lang, m.catalog(), typ, itoa(id), 1)
		}
	} else if typ == 10 {
		v.Note = c.T("The quantity is the number of ranks earned.")
	}
	family := func(kinds []int64) (out []lotFamily) {
		for _, k := range kinds {
			art := kindArt[k]
			out = append(out, lotFamily{Type: k, Label: capital(c.Text(presentKinds[k])), Src: m.picture(art.rel), Icon: art.icon})
		}
		return out
	}
	v.Families, v.More = family(rankKinds), family(rankMoreKinds)
	return v
}

// capital writes the first letter of s as a capital.
func capital(s string) string {
	r := []rune(s)
	if len(r) > 0 {
		r[0] = unicode.ToUpper(r[0])
	}
	return string(r)
}
