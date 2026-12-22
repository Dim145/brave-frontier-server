package diag

// The shop managed by the admin (docs/web/shop.md): whether an offer makes sense before it
// goes on sale, compared with what the other offers give for the same price, and what is wrong
// with the offers already there. Nothing is blocked here: internal/shop refuses what cannot be
// sold, this says what an administrator would regret.

import (
	"context"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/shop"
)

const (
	// generousFrom, stingyUnder: the ratio to the other offers from which a price is worth a look.
	generousFrom = 2.0
	stingyUnder  = 0.5
)

// OfferValue is what an offer gives for its price, next to the others.
type OfferValue struct {
	// Factor: how many times more of Reward this offer gives for one unit of Cost than the
	// median of the Compared other offers. 0: nothing to compare with.
	Factor   float64 `json:"factor,omitempty"`
	Compared int     `json:"compared"`
	Reward   Ref     `json:"reward,omitzero"` // type or type:id, and its name
	Cost     string  `json:"cost,omitempty"`  // type or type:id of the only line of the price
	// Resale is the zel the items received can be sold for in the game.
	Resale int64 `json:"resale_zel,omitempty"`
}

// OfferReview is an offer read by an attentive colleague.
type OfferReview struct {
	ID    int64      `json:"id,omitempty"` // 0: not saved yet
	Name  string     `json:"name"`
	State string     `json:"state,omitempty"`
	Value OfferValue `json:"value"`
	// Points are what to look at, the most serious first; empty: nothing to say.
	Points []Finding `json:"points"`
}

// shopBook is what the reviews of a moment share.
type shopBook struct {
	offers []shop.Offer
	cats   map[int64]shop.Category
}

func (s *Service) shopBook(ctx context.Context) (shopBook, error) {
	if s.cfg.DB == nil {
		return shopBook{}, errOff
	}
	sh := shop.New(shop.Options{DB: s.cfg.DB, Log: s.cfg.Log})
	offers, err := sh.Offers(ctx)
	if err != nil {
		return shopBook{}, err
	}
	cats, err := sh.Categories(ctx)
	if err != nil {
		return shopBook{}, err
	}
	b := shopBook{offers: offers, cats: make(map[int64]shop.Category, len(cats))}
	for _, c := range cats {
		b.cats[c.ID] = c
	}
	return b, nil
}

// OfferReview reviews an offer, saved (o.ID) or only typed, at instant at.
func (s *Service) OfferReview(ctx context.Context, o shop.Offer, at time.Time) (OfferReview, error) {
	b, err := s.shopBook(ctx)
	if err != nil {
		return OfferReview{}, err
	}
	return s.reviewOffer(b, o, at.Unix()), nil
}

// OfferReviewByID reviews a saved offer; ErrNotFound: there is none.
func (s *Service) OfferReviewByID(ctx context.Context, id int64, at time.Time) (OfferReview, error) {
	b, err := s.shopBook(ctx)
	if err != nil {
		return OfferReview{}, err
	}
	for _, o := range b.offers {
		if o.ID == id {
			return s.reviewOffer(b, o, at.Unix()), nil
		}
	}
	return OfferReview{}, ErrNotFound
}

// ShopReview reviews every offer that is not archived, in the order of the shop.
func (s *Service) ShopReview(ctx context.Context, at time.Time) ([]OfferReview, error) {
	b, err := s.shopBook(ctx)
	if err != nil {
		return nil, err
	}
	out := []OfferReview{}
	for _, o := range b.offers {
		if o.State != shop.StateArchived {
			out = append(out, s.reviewOffer(b, o, at.Unix()))
		}
	}
	return out, nil
}

func offerPath(id int64) string {
	if id == 0 {
		return "/shop/new"
	}
	return "/shop/offers/" + itoa(id)
}

func (s *Service) reviewOffer(b shopBook, o shop.Offer, now int64) OfferReview {
	r := OfferReview{ID: o.ID, Name: o.TitleEN, State: o.State, Points: []Finding{}}
	name := "The offer " + quoted(o.TitleEN, itoa(o.ID))
	edit := &Action{"edit_offer", "Fix the offer", offerPath(o.ID)}
	if o.ID != 0 {
		edit.Path += "/edit"
	}
	point := func(code string, sev Severity, f Facts, text string) *Finding {
		if o.ID != 0 {
			f.ID = itoa(o.ID)
		}
		f.Name = o.TitleEN
		r.Points = append(r.Points, Finding{Code: code, Severity: sev, Module: "shop", Text: name + text, Facts: f, Action: edit})
		return &r.Points[len(r.Points)-1]
	}

	// The content: what the game no longer knows, or what a sale would refuse.
	if _, problems := shop.CheckOfferInput(o.OfferInput); len(problems) > 0 {
		point("offer.invalid", Urgent, Facts{Count: int64(len(problems)), Reason: problems[0].Field, Message: problems[0].Msg.String()},
			" cannot be sold as it is: "+problems[0].Msg.String())
	}

	// The price.
	r.Value = s.offerValue(b, o)
	paid, back := int64(0), int64(0)
	if len(o.Cost) == 1 && o.Cost[0].ID == "" {
		paid = o.Cost[0].Count
		for _, l := range o.Rewards {
			if l.Type == o.Cost[0].Type {
				back += l.Count
			}
		}
		if o.Cost[0].Type == shop.CostZel {
			back += r.Value.Resale
		}
	}
	limited := func(open, closed Severity) Severity {
		if o.PlayerLimit > 0 {
			return closed
		}
		return open
	}
	switch {
	case len(o.Cost) == 0 && o.PlayerLimit == 0:
		point("offer.free_unlimited", Urgent, Facts{}, " is free and has no limit per player: anyone can take it again and again.")
	case len(o.Cost) == 0:
		point("offer.free", Info, Facts{Count: o.PlayerLimit}, " is free.")
	case paid > 0 && back > paid:
		f := Facts{Reason: o.Cost[0].Type, Count: back, Total: paid}
		text := " costs " + strconv.FormatInt(paid, 10) + " " + o.Cost[0].Type + " and gives " + strconv.FormatInt(back, 10) + " back"
		if o.Cost[0].Type == shop.CostZel && r.Value.Resale > 0 {
			text += ", counting the sale of its items"
		}
		point("offer.profit", limited(Urgent, Info), f, text+": players gain at each purchase.")
	case r.Value.Factor >= generousFrom:
		point("offer.generous", Soon, Facts{Factor: r.Value.Factor, Count: int64(r.Value.Compared), Items: []Ref{r.Value.Reward}, Reason: r.Value.Cost},
			" gives about "+factorText(r.Value.Factor)+" times more "+r.Value.Reward.Name+" for the same "+costNoun(r.Value.Cost)+" than the other offers.")
	case r.Value.Factor > 0 && r.Value.Factor <= stingyUnder && len(o.Rewards) == 1:
		point("offer.stingy", Info, Facts{Factor: r.Value.Factor, Count: int64(r.Value.Compared), Items: []Ref{r.Value.Reward}, Reason: r.Value.Cost},
			" gives about "+factorText(1/r.Value.Factor)+" times less "+r.Value.Reward.Name+" for the same "+costNoun(r.Value.Cost)+" than the other offers.")
	}

	// The dates.
	if !o.Always {
		last := int64(0)
		for _, p := range o.Periods {
			last = max(last, p.End)
		}
		switch {
		case last == 0:
			point("offer.no_period", Soon, Facts{}, " has no sale period: it cannot go on sale.")
		case last <= now:
			point("offer.over", Info, Facts{Until: Time(last)}, " is over since "+stamp(last)+".")
		}
	}

	// Where it shows.
	if cat, ok := b.cats[o.CategoryID]; ok && cat.State != shop.CategoryActive {
		f := point("offer.category_closed", Soon, Facts{Reason: cat.State, Items: []Ref{{ID: itoa(cat.ID), Name: cat.TitleEN}}},
			" does not show: its category "+quoted(cat.TitleEN, itoa(cat.ID))+" is closed.")
		f.Action = &Action{"open_category", "Open the category", "/shop/categories/" + itoa(cat.ID)}
	}
	if o.GlobalStock > 0 && o.Sold >= o.GlobalStock {
		point("offer.sold_out", Info, Facts{Count: o.Sold, Total: o.GlobalStock}, " is sold out ("+itoa(o.Sold)+" sold).")
	}
	if s.cfg.HasFile != nil && o.Channels != shop.ChannelPage && o.Channels != "" {
		var missing []string
		for _, img := range []string{o.Image, o.Icon} {
			if img != "" && !s.nativeImage(img) {
				missing = append(missing, img)
			}
		}
		if len(missing) > 0 {
			point("offer.image_missing", Soon, Facts{Paths: missing}, " uses an image the game does not have: "+listed(missing)+".")
		}
	}
	sortFindings(r.Points)
	return r
}

// nativeImage reports whether a picture of a native bundle is among the game files: the client
// keeps them by name, whatever the folder.
func (s *Service) nativeImage(img string) bool {
	base := shop.NativeImageName(img)
	return s.cfg.HasFile(strings.TrimPrefix(img, "/")) || s.cfg.HasFile("bundle/"+base) || s.cfg.HasFile("bundleshop/"+base)
}

// lineKey names what a line gives or takes: items, materials and spheres are the same thing.
func lineKey(l shop.Line) string {
	t := l.Type
	if t == "material" || t == "sphere" {
		t = "item"
	}
	if l.ID != "" {
		t += ":" + l.ID
	}
	return t
}

// rates returns how much of each content an offer gives for one unit of its price; ok only when
// the price is a single line.
func rates(o shop.Offer) (cost string, per map[string]float64, ok bool) {
	if len(o.Cost) != 1 || o.Cost[0].Count <= 0 {
		return "", nil, false
	}
	per = map[string]float64{}
	for _, l := range o.Rewards {
		per[lineKey(l)] += float64(l.Count) / float64(o.Cost[0].Count)
	}
	return lineKey(o.Cost[0]), per, true
}

func (s *Service) offerValue(b shopBook, o shop.Offer) OfferValue {
	v := OfferValue{}
	snap := s.cfg.Catalog()
	for _, l := range o.Rewards {
		if n, err := strconv.ParseInt(l.ID, 10, 32); err == nil && snap != nil && strings.HasPrefix(lineKey(l), "item:") {
			if it, ok := snap.Item(int32(n)); ok {
				v.Resale += int64(it.SellPrice) * l.Count
			}
		}
	}
	cost, mine, ok := rates(o)
	if !ok {
		return v
	}
	v.Cost = cost
	others := map[string][]float64{}
	for _, x := range b.offers {
		if x.ID == o.ID || x.State == shop.StateArchived {
			continue
		}
		if c, per, ok := rates(x); ok && c == cost {
			for k, n := range per {
				others[k] = append(others[k], n)
			}
		}
	}
	keys := make([]string, 0, len(mine))
	for k := range mine {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	far := -1.0
	for _, k := range keys {
		list := others[k]
		if len(list) == 0 || mine[k] <= 0 {
			continue
		}
		slices.Sort(list)
		mid := (list[(len(list)-1)/2] + list[len(list)/2]) / 2
		f := mine[k] / mid
		if d := math.Abs(math.Log(f)); d > far {
			far = d
			v.Factor, v.Compared, v.Reward = max(math.Round(f*10)/10, 0.1), len(list), Ref{ID: k, Name: s.contentName(k)}
		}
	}
	return v
}

// contentName names a line key in a sentence.
func (s *Service) contentName(key string) string {
	kind, id, _ := strings.Cut(key, ":")
	n, err := strconv.ParseInt(id, 10, 32)
	if snap := s.cfg.Catalog(); snap != nil && err == nil {
		switch kind {
		case "unit":
			if u, ok := snap.Unit(int32(n)); ok {
				return u.Name
			}
		case "item":
			if it, ok := snap.Item(int32(n)); ok {
				return it.Name
			}
		}
	}
	return strings.TrimSpace(strings.ReplaceAll(kind, "_", " ") + " " + id)
}

func costNoun(key string) string {
	kind, _, _ := strings.Cut(key, ":")
	return "number of " + strings.ReplaceAll(kind, "_", " ")
}

func factorText(f float64) string { return strconv.FormatFloat(math.Round(f*10)/10, 'f', -1, 64) }

// todoShop is the part of the queue about the shop: the offers on sale or about to be, and the
// drafts whose date has come.
func (s *Service) todoShop(ctx context.Context, now int64) ([]Finding, error) {
	b, err := s.shopBook(ctx)
	if err != nil {
		return nil, err
	}
	// The codes of the queue, and the points of a review they come from.
	codes := map[string]string{"offer.invalid": "shop.offer_invalid", "offer.free_unlimited": "shop.offer_free", "offer.profit": "shop.offer_profit",
		"offer.category_closed": "shop.offer_hidden", "offer.image_missing": "shop.offer_no_image", "offer.sold_out": "shop.offer_sold_out"}
	var out []Finding
	for _, o := range b.offers {
		open, next := saleAt(o, now)
		if o.State == shop.StateDraft && !o.Always && open.Start > 0 {
			out = append(out, Finding{Code: "shop.draft_not_on_sale", Severity: Soon, Module: "shop",
				Facts:  Facts{ID: itoa(o.ID), Name: o.TitleEN, At: Time(open.Start), Until: Time(open.End)},
				Text:   "The offer " + quoted(o.TitleEN, itoa(o.ID)) + " was to go on sale on " + stamp(open.Start) + " and is still a draft.",
				Action: &Action{"open_offer", "See the offer", offerPath(o.ID)}})
		}
		if o.State != shop.StateActive || !(o.Always || open.Start > 0 || next.Start > 0) {
			continue
		}
		for _, p := range s.reviewOffer(b, o, now).Points {
			code, ok := codes[p.Code]
			if !ok || p.Code == "offer.profit" && p.Severity != Urgent {
				continue
			}
			p.Code = code
			if p.Action.ID == "edit_offer" && code == "shop.offer_sold_out" {
				p.Action = &Action{"open_offer", "See the offer", offerPath(o.ID)}
			}
			out = append(out, p)
		}
	}
	return out, nil
}

// saleAt returns the period open at now and the next one; a zero Period: none.
func saleAt(o shop.Offer, now int64) (open, next shop.Period) {
	if p, ok := o.OpenPeriod(now); ok {
		open = p
	}
	if p, ok := o.NextPeriod(now); ok {
		next = p
	}
	return open, next
}
