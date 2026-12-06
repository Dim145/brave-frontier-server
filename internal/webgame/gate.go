package webgame

// Contents of a gate: its units by rarity and their chance (the catalog: the unit's share of
// the weight in the pool, the server's pull). The client opens the page from the details of a
// gate with gachaInfo, which names the gate (study W0, § 3.3):
//
//	gachaInfo = base64(AES-128-ECB("<gate id>@<detail id>@<Unix time>", key "Zy3MDURw"))
//
// The key is a constant of the client: gachaInfo proves nothing, it only chooses the gate
// shown. Unreadable or missing: the list of gates (links "?gate=<id>").
//
// The fallback list follows the rule of the public site: what the game hides, it hides. A
// gate that is neither on the rail nor in the rotation (opened only by a ticket or a
// campaign), or that a window of rules.json closes, is not listed (GateRef.Hidden,
// catalog.GateState.Visible). Its page is still served to whoever names it: the player who
// opens it in the game, ticket in hand, arrives here with gachaInfo.

import (
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/crypto"
)

// gachaInfoKey is the key of CommonUtils::encodeCStringForBase64 for gachaInfo.
const gachaInfoKey = "Zy3MDURw"

// GateUnit is a unit of a gate.
type GateUnit struct {
	Name    string
	Rarity  int32
	Percent float64
}

// GateShare is the share of a rarity.
type GateShare struct {
	Rarity  int32
	Units   int
	Percent float64
}

// Gate is a gate and its pool (Units: descending rarity, then descending chance).
type Gate struct {
	ID     int32
	Title  string
	Shares []GateShare
	Units  []GateUnit
}

// GateRef is a gate of the list.
type GateRef struct {
	ID    int32
	Title string
	Units int
	// Hidden: the game does not show this gate right now (catalog.GateState.Visible false):
	// it is left out of the fallback list.
	Hidden bool
}

// GateFunc returns the gate id; false if it does not exist or has no pool.
type GateFunc func(id int32) (Gate, bool)

// GateListFunc returns the gates that have a pool, those the game hides marked Hidden.
type GateListFunc func() []GateRef

type gateGroup struct {
	Stars   int
	Count   int
	Percent float64
	Units   []GateUnit
}

type gateLink struct {
	Title, Href string
	Units       int
}

type gateView struct {
	Title  string
	Groups []gateGroup
	List   []gateLink // no recognized gate
}

// gateID returns the gate named by the request: our gate parameter, otherwise gachaInfo; 0
// if it is unreadable.
func gateID(q url.Values) int32 {
	digits := func(s string) int32 {
		if s = friendID(s); s == "" || len(s) > 9 {
			return 0
		}
		n, _ := strconv.Atoi(s)
		return int32(n)
	}
	if id := digits(q.Get("gate")); id != 0 {
		return id
	}
	info := q.Get("gachaInfo")
	if info == "" || len(info) > 512 {
		return 0
	}
	// The client does not encode the value: a "+" of the base64 arrives as a space.
	plain, err := crypto.DecryptECB(gachaInfoKey, strings.ReplaceAll(info, " ", "+"))
	if err != nil {
		return digits(info)
	}
	first, _, _ := strings.Cut(string(plain), "@")
	return digits(first)
}

// gateView returns the page for the request; nil without a source.
func (p *Pages) gateView(q url.Values, friend string) *gateView {
	if p.cfg.Gate == nil {
		return nil
	}
	if id := gateID(q); id != 0 {
		if g, ok := p.cfg.Gate(id); ok && len(g.Units) > 0 {
			v := &gateView{Title: g.Title}
			for _, s := range g.Shares {
				group := gateGroup{Stars: int(s.Rarity), Count: s.Units, Percent: s.Percent}
				for _, u := range g.Units {
					if u.Rarity == s.Rarity {
						group.Units = append(group.Units, u)
					}
				}
				v.Groups = append(v.Groups, group)
			}
			return v
		}
	}
	v := &gateView{}
	if p.cfg.GateList != nil {
		for _, g := range p.cfg.GateList() {
			if g.Hidden {
				continue // hidden in the game: hidden here too
			}
			v.List = append(v.List, gateLink{Title: g.Title, Units: g.Units,
				Href: self("gate", strconv.Itoa(int(g.ID)), "friendId", friend)})
		}
	}
	return v
}
