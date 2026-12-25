package diag

// The review of a gift campaign before (or after) it goes out.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/i18n"
)

const (
	// unusualFactor: a total this many times the usual one is worth a warning.
	unusualFactor = 5
	// pastCampaigns is how many sent campaigns the usual total is taken from.
	pastCampaigns = 20
	// seriesDates is how many coming dates of a series are listed.
	seriesDates = 4
)

// GiftTotal is one gift of the campaign, per player and for the whole audience.
type GiftTotal struct {
	Type      string `json:"type"` // admincore.GiftKind.Name
	ID        string `json:"id,omitempty"`
	Name      string `json:"name,omitempty"`
	PerPlayer int64  `json:"per_player"`
	Total     int64  `json:"total"`
	// Usual: the median total of the same gift in the campaigns already sent that gave it (Past
	// of them); 0: none did. Factor: Total over Usual.
	Usual  int64   `json:"usual,omitempty"`
	Past   int     `json:"past_campaigns,omitempty"`
	Factor float64 `json:"factor,omitempty"`
}

// CampaignReview is what a campaign will do.
type CampaignReview struct {
	ID    int64  `json:"id,omitempty"` // 0: not saved
	Title string `json:"title"`
	State string `json:"state"` // admincore.Campaign… ("draft" when not saved)
	// Audience: the players targeted now; Delivered: those already served.
	Audience  int64       `json:"audience"`
	Delivered int64       `json:"delivered"`
	Totals    []GiftTotal `json:"totals"`
	// Scheduled: the server will send it by itself at Dates[0]. Dates: the start, then the
	// following dates of a series.
	Scheduled bool      `json:"scheduled"`
	Repeat    string    `json:"repeat,omitempty"`
	Dates     []Time    `json:"dates,omitempty"`
	Findings  []Finding `json:"findings"`
}

// CampaignReview reviews campaign id at instant at; ErrNotFound if it does not exist.
func (s *Service) CampaignReview(ctx context.Context, id int64, at time.Time) (CampaignReview, error) {
	c, err := s.cfg.Core.Campaign(ctx, id)
	if errors.Is(err, admincore.ErrNoCampaign) {
		return CampaignReview{}, fmt.Errorf("campaign %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return CampaignReview{}, err
	}
	return s.review(ctx, c, at.Unix())
}

// CampaignInputReview reviews a campaign being written, not saved yet.
func (s *Service) CampaignInputReview(ctx context.Context, in admincore.CampaignInput, at time.Time) (CampaignReview, error) {
	return s.review(ctx, admincore.Campaign{CampaignInput: in, State: admincore.CampaignDraft}, at.Unix())
}

func (s *Service) review(ctx context.Context, c admincore.Campaign, now int64) (CampaignReview, error) {
	out := CampaignReview{ID: c.ID, Title: c.Title, State: c.State, Delivered: c.Delivered, Repeat: c.Repeat, Totals: []GiftTotal{}, Findings: []Finding{},
		Scheduled: c.State == admincore.CampaignScheduled && c.ScheduledAt > 0}
	path, id := "/gifts/new", ""
	if c.ID != 0 {
		id = itoa(c.ID)
		path = "/gifts/campaigns/" + id
	}
	open := c.State == admincore.CampaignDraft || c.State == admincore.CampaignScheduled
	add := func(code string, severity Severity, facts Facts, text, action, label string) {
		facts.ID, facts.Name = id, c.Title
		out.Findings = append(out.Findings, Finding{Code: code, Severity: severity, Module: "gifts", Text: text, Facts: facts, Action: &Action{action, label, path}})
	}

	preview, err := s.cfg.Core.PreviewCampaign(ctx, c.Target, 0)
	if err != nil {
		return out, err
	}
	out.Audience = int64(preview.Total)
	// A campaign already sent is measured on the players it served.
	players := out.Audience
	if !open {
		players = c.Delivered
	}
	if err := s.totals(ctx, &out, c, players); err != nil {
		return out, err
	}

	if open {
		if _, problems := admincore.CheckCampaign(c.CampaignInput); len(problems) > 0 {
			why := make([]string, 0, len(problems))
			for _, p := range problems {
				why = append(why, p.Msg.String())
			}
			add("campaign.invalid", Urgent, Facts{Count: int64(len(why)), Message: strings.Join(why, "; ")},
				"The campaign cannot be sent as it is: "+strings.Join(why, "; ")+".", "edit_campaign", "Fix the campaign")
		}
		if out.Audience == 0 {
			add("campaign.no_audience", Urgent, Facts{}, "The campaign targets nobody.", "edit_campaign", "Change the players")
		}
		if n := int64(len(preview.Unknown)); n > 0 {
			add("campaign.unknown_players", Soon, Facts{Count: n, Items: refsOf(preview.Unknown)},
				count(n, "player id")+" of the list match nobody: "+listed(preview.Unknown)+".", "edit_campaign", "Fix the list")
		}
		if n := int64(preview.French); n > 0 {
			who := count(n, "targeted player") + " with the game in French will read "
			switch {
			case c.TitleFR == "" && c.DescriptionFR == "":
				add("campaign.french_missing", Info, Facts{Count: n, Items: refsOf([]string{"title_fr", "description_fr"})},
					"There is no French version: "+who+"the title and the description in English.", "edit_campaign", "Write the French")
			case c.TitleFR == "":
				add("campaign.french_partial", Info, Facts{Count: n, Items: refsOf([]string{"title_fr"})},
					"The French title is missing: "+who+"the title of the notification in English.", "edit_campaign", "Write the French")
			case c.DescriptionFR == "":
				add("campaign.french_partial", Info, Facts{Count: n, Items: refsOf([]string{"description_fr"})},
					"The French description is missing: "+who+"the text of the Presents box in English.", "edit_campaign", "Write the French")
			}
		}
		for _, t := range out.Totals {
			if t.Factor >= unusualFactor {
				add("campaign.above_usual", Soon, Facts{Reason: t.Type, Count: t.Total, Total: t.Usual, Factor: t.Factor, Items: refsOf(nonEmpty(t.ID))},
					fmt.Sprintf("%d %s in all: %s times the usual total (%d, median of %s).", t.Total, giftName(t), trim(t.Factor), t.Usual, count(int64(t.Past), "past campaign")),
					"edit_campaign", "Check the quantity")
			}
		}
	}
	if c.ScheduledAt > 0 && open {
		out.Dates = append(out.Dates, Time(c.ScheduledAt))
		for next := c.ScheduledAt; c.Repeat != admincore.CampaignOnce && len(out.Dates) < seriesDates; {
			if next = admincore.NextOccurrence(next, c.Repeat, max(now, next)); next == 0 {
				break
			}
			out.Dates = append(out.Dates, Time(next))
		}
	}
	trouble, err := s.campaignTrouble(ctx, c, now)
	if err != nil {
		return out, err
	}
	if trouble != nil && c.ID != 0 {
		out.Findings = append(out.Findings, *trouble)
	}
	if c.State == admincore.CampaignDraft && c.ScheduledAt == 0 && c.ID != 0 {
		add("campaign.no_date", Info, Facts{}, "The draft has no date: it goes out only when someone sends it.", "open_campaign", "Send or schedule it")
	}
	if c.State == admincore.CampaignDraft && c.ScheduledAt > 0 && c.ScheduledAt <= now && c.ID == 0 {
		add("campaign.start_past", Urgent, Facts{At: Time(c.ScheduledAt)}, "The start date ("+stamp(c.ScheduledAt)+") has already passed.", "edit_campaign", "Change the date")
	}
	sortFindings(out.Findings)
	return out, nil
}

// totals fills the totals of the campaign for players players, compared with the past ones.
func (s *Service) totals(ctx context.Context, out *CampaignReview, c admincore.Campaign, players int64) error {
	key := func(r admincore.CampaignReward) string { return r.Type + "\x00" + r.ID }
	index := map[string]int{}
	for _, r := range c.Rewards {
		i, ok := index[key(r)]
		if !ok {
			i = len(out.Totals)
			index[key(r)] = i
			out.Totals = append(out.Totals, GiftTotal{Type: r.Type, ID: r.ID, Name: s.rewardName(r)})
		}
		out.Totals[i].PerPlayer = addSat(out.Totals[i].PerPlayer, r.Count)
	}
	past, err := s.cfg.Core.SentCampaigns(ctx, pastCampaigns)
	if err != nil {
		return err
	}
	usual := map[string][]int64{}
	for _, p := range past {
		if p.ID == c.ID || p.Delivered == 0 {
			continue
		}
		sum := map[string]int64{}
		for _, r := range p.Rewards {
			sum[key(r)] = addSat(sum[key(r)], mulSat(r.Count, p.Delivered))
		}
		for k, n := range sum {
			usual[k] = append(usual[k], n)
		}
	}
	for k, i := range index {
		t := &out.Totals[i]
		t.Total = mulSat(t.PerPlayer, players)
		if list := usual[k]; len(list) > 0 {
			slices.Sort(list)
			t.Usual, t.Past = list[len(list)/2], len(list)
			if t.Usual > 0 {
				t.Factor = math.Round(float64(t.Total)/float64(t.Usual)*10) / 10
			}
		}
	}
	return nil
}

func addSat(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func mulSat(a, b int64) int64 {
	if a > 0 && b > math.MaxInt64/a {
		return math.MaxInt64
	}
	return a * b
}

// rewardName is the name of what a gift gives, "" when its type says it all.
func (s *Service) rewardName(r admincore.CampaignReward) string {
	n, err := strconv.ParseInt(r.ID, 10, 32)
	if err != nil {
		return ""
	}
	cat := s.cfg.Catalog()
	switch r.Type {
	case "unit":
		return cat.UnitName(int32(n))
	case "item", "material", "sphere":
		return cat.ItemName(int32(n))
	case "event_token":
		return cat.TokenName(int32(n))
	case "dungeon_key":
		for _, k := range s.cfg.Keys() {
			if int64(k.ID) == n {
				return k.Name
			}
		}
	}
	return ""
}

func giftName(t GiftTotal) string {
	label := t.Type
	if k, ok := admincore.FindGiftKind(t.Type); ok {
		label = k.Label.In(i18n.Source)
	}
	if t.Name != "" || t.ID != "" {
		return label + " " + quoted(t.Name, t.ID)
	}
	return label
}

func trim(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func nonEmpty(id string) []string {
	if id == "" {
		return nil
	}
	return []string{id}
}

// refsOf turns ids into references, at most 50.
func refsOf(ids []string) []Ref {
	var out []Ref
	for _, id := range ids[:min(len(ids), 50)] {
		out = append(out, Ref{ID: id})
	}
	return out
}
