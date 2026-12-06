package overlay

// The prices of the native expansions of the shop (docs/web/shop.md § 8 and § 11, batch
// B2): six keys of define_mst, written by an override in object mode of
// server/mst/defines_mst.json, modelled on the object of the login campaign (LoginWindow). The
// server reads the table at startup (internal/cache): Initialize serves the prices to the
// client, which displays them, and ShopUse (internal/gme/handlers/inventory/
// shop_use.go) recomputes them. A change therefore waits for the next startup, and the client
// sees it at the next Initialize.

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"bfserver/internal/i18n"
)

// PathDefinesMst is the override of define_mst (object mode).
const PathDefinesMst = "server/mst/defines_mst.json"

// ShopPrice is a native expansion price read from define_mst.
type ShopPrice struct {
	Key      string   // define_mst key (hash), for example "I73XkAQi"
	Name     string   // readable name, for example "unit_box_ext_count"
	Label    i18n.Msg // for example "Unit+: gems per step of 5 slots"
	Hint     i18n.Msg // a help sentence (what ShopUse does with it)
	Base     int64    // value of the image (without override)
	Value    int64    // value at the next startup (override included)
	Min, Max int64    // bounds allowed for input
}

// ShopPricesState holds the six prices as the next startup will read them.
type ShopPricesState struct {
	Prices     []ShopPrice // in order: Unit+, Item+, Friend+, energy, arena orbs, Colosseum tickets
	SHA        string      // hash of the override ("": absent)
	Overridden bool        // at least one of the six keys overridden
	Problem    i18n.Msg    // unreadable override (ErrForm): the values are those of the image
}

// shopPriceSpecs lists the six keys, in the order of the page. Bounds based on ShopUse:
//   - Unit+, Item+ and Friend+: a price of 0 would make ShopUse reject every expansion
//     (pricePerStep <= 0), while the client would show it as free: 1 at least;
//   - energy and arena orbs: 0 is a free refill, accepted (a negative price is rejected);
//   - Colosseum tickets: this is a number of tickets per gem, not a price; ShopUse
//     takes max(1, value) and caps the tickets at 99: from 1 to 99.
var shopPriceSpecs = []ShopPrice{
	{Key: "I73XkAQi", Name: "unit_box_ext_count", Label: tr.N("Unit+: gems per step of 5 slots"),
		Hint: tr.N("The client shows this price per step of 5 slots; ShopUse charges steps × price and grants 20 slots per step, up to the cap max_unit_count. 0 is not allowed: ShopUse would reject every expansion."),
		Min:  1, Max: 9999},
	{Key: "CA01vo2Q", Name: "item_box_ext_count", Label: tr.N("Item+: gems per step of 5 slots"),
		Hint: tr.N("The client shows this price per step of 5 slots; ShopUse charges steps × price and grants 20 slots per step, up to the cap max_warehouse_count. 0 is not allowed: ShopUse would reject every expansion."),
		Min:  1, Max: 9999},
	{Key: "3Ep5akHJ", Name: "friend_ext_count", Label: tr.N("Friend+: gems per step of 5 friend slots"),
		Hint: tr.N("ShopUse charges this price per step of 5 friend slots, within the add_friend_count of the level. 0 is not allowed: ShopUse would reject every expansion."),
		Min:  1, Max: 9999},
	{Key: "C8KkHGa7", Name: "action_point_heal_count", Label: tr.N("Energy: gems for a refill"),
		Hint: tr.N("The price of an energy refill (ShopUse types 1 and 10). 0: the refill is free."),
		Min:  0, Max: 9999},
	{Key: "sy9G24Su", Name: "fight_point_heal_count", Label: tr.N("Arena orbs: gems for a refill"),
		Hint: tr.N("The price of an arena orb refill (ShopUse type 4). 0: the refill is free."),
		Min:  0, Max: 9999},
	{Key: "OjAiNSoh", Name: "colosseum_shop_ticket", Label: tr.N("Colosseum: tickets per gem"),
		Hint: tr.N("A number of Colosseum tickets sold for one gem (ShopUse type 8), not a price; the tickets stay capped at 99."),
		Min:  1, Max: 99},
}

// findShopPrice finds the key among the six.
func findShopPrice(key string) (ShopPrice, bool) {
	for _, p := range shopPriceSpecs {
		if p.Key == key {
			return p, true
		}
	}
	return ShopPrice{}, false
}

// rowInt returns the integer value of col ("5", 5 or "5.0").
func rowInt(r Row, col string) (int64, bool) {
	text := strings.TrimSpace(r.Text(col))
	if n, err := strconv.ParseInt(text, 10, 64); err == nil {
		return n, true
	}
	if f, err := strconv.ParseFloat(text, 64); err == nil && f == float64(int64(f)) {
		return int64(f), true
	}
	return 0, false
}

// definesBaseRow returns the define_mst object of the image; the six keys are readable in it.
func (s *Service) definesBaseRow() (Row, error) {
	b, err := s.mstBase("defines_mst.json")
	if err != nil {
		return nil, err
	}
	row, err := decodeRow(b)
	if err != nil {
		return nil, fmt.Errorf("the image's defines_mst.json: %w", err)
	}
	for _, p := range shopPriceSpecs {
		if _, ok := rowInt(row, p.Key); !ok {
			return nil, fmt.Errorf("the image's defines_mst.json: %s (%s) missing or unreadable", p.Key, p.Name)
		}
	}
	return row, nil
}

// ShopPrices returns the six prices as the next startup will read them.
func (s *Service) ShopPrices() (ShopPricesState, error) {
	var st ShopPricesState
	base, err := s.definesBaseRow()
	if err != nil {
		return st, err
	}
	row := base
	var over map[string]any
	data, present, err := s.readFile(PathDefinesMst)
	if err != nil {
		return st, err
	}
	if present {
		st.SHA = sha(data)
		if f, err := parseObjectFile(PathDefinesMst, data); err != nil {
			st.Problem = errMsg(err)
		} else {
			over = f.Object
			row = base.Clone()
			for k, v := range f.Object {
				row[k] = v
			}
		}
	}
	for _, spec := range shopPriceSpecs {
		p := spec
		p.Base, _ = rowInt(base, p.Key)
		p.Value = p.Base
		if _, ok := over[p.Key]; ok {
			st.Overridden = true
			if v, ok := rowInt(row, p.Key); ok {
				p.Value = v
			} else if st.Problem.IsZero() {
				st.Problem = tr.M("%s: %s (%s) is not an integer", PathDefinesMst, p.Key, p.Name)
			}
		}
		st.Prices = append(st.Prices, p)
	}
	return st, nil
}

// ShopPricesChange returns the change of server/mst/defines_mst.json that writes values (hash
// key -> value): only the keys that differ from the image stay in the override, the other keys
// already overridden (outside the six) are kept as they are, a key of the six absent from
// values does not change; no key left: Delete. A key outside the six or a value out of
// bounds: error.
func (s *Service) ShopPricesChange(values map[string]int64, baseSHA string) (Change, error) {
	for k, v := range values {
		spec, ok := findShopPrice(k)
		if !ok {
			return Change{}, tr.Errorf("define_mst: %s is not a shop expansion price", k)
		}
		if v < spec.Min || v > spec.Max {
			return Change{}, tr.Errorf("%s: from %d to %d, not %d", spec.Label, spec.Min, spec.Max, v)
		}
	}
	base, err := s.definesBaseRow()
	if err != nil {
		return Change{}, err
	}
	data, present, err := s.readFile(PathDefinesMst)
	if err != nil {
		return Change{}, err
	}
	f := &objectFile{Format: json.RawMessage("1"), Table: "defines_mst.json", Object: map[string]any{}}
	if present {
		if f, err = parseObjectFile(PathDefinesMst, data); err != nil {
			return Change{}, err
		}
	}
	row := base.Clone()
	for _, spec := range shopPriceSpecs {
		v, ok := values[spec.Key]
		if !ok {
			continue
		}
		if err := row.Set(spec.Key, strconv.FormatInt(v, 10)); err != nil {
			return Change{}, err
		}
		if b, _ := rowInt(base, spec.Key); b == v {
			delete(f.Object, spec.Key)
		} else {
			f.Object[spec.Key] = row[spec.Key]
		}
	}
	if len(f.Object) == 0 {
		return Change{Path: PathDefinesMst, Delete: true, BaseSHA: baseSHA}, nil
	}
	out, err := encodeJSON(f)
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathDefinesMst, Content: out, BaseSHA: baseSHA}, nil
}
