package mcpadmin

// The tool workshop_kinds: the kinds of the workshop, in short; on request the form of one kind, a
// page or a section at a time (as gates does).

import (
	"context"
	"slices"
	"strings"

	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/workshop"
)

type workshopKindsInput struct {
	Kind    string `json:"kind,omitempty" jsonschema:"one kind (unit, item, token, ticket…), for the fields of its form; absent: the list of the kinds"`
	Section string `json:"section,omitempty" jsonschema:"with kind, keeps the fields of this part of the form: main, or a section the answer names (the recipe of an item, the Brave Burst of a unit…)"`
	Query   string `json:"query,omitempty" jsonschema:"with kind, keeps the fields whose name or label holds these words"`
	Limit   int    `json:"limit,omitempty" jsonschema:"with kind, number of fields at most (default 40, 200 at most)"`
	Offset  int    `json:"offset,omitempty" jsonschema:"with kind, number of fields to skip: the next_offset of the previous answer"`
}

const (
	fieldsDefault = 40
	// mainSection names the fields outside every section.
	mainSection = "main"
)

// kindLine is a kind in the list.
type kindLine struct {
	Kind   string   `json:"kind"`
	Label  i18n.Msg `json:"label"`
	Range  [2]int64 `json:"range"`
	Fields int      `json:"field_count"`
	Help   i18n.Msg `json:"help"`
}

type kindSection struct {
	ID     string `json:"section"`
	Title  string `json:"title,omitempty"`
	Fields int    `json:"field_count"`
	Help   string `json:"help,omitempty"`
}

type kindDetail struct {
	kindLine
	// Template: the field that names the content to start from.
	Template string        `json:"template_field,omitempty"`
	Required []string      `json:"required_fields"`
	Sections []kindSection `json:"sections"`
	listPage
	List []map[string]any `json:"fields"`
}

func kindLineOf(info workshop.KindInfo) kindLine {
	return kindLine{info.ID, info.Label, [2]int64{info.Lo, info.Hi}, len(info.Fields), info.Help}
}

func workshopKindDetail(info workshop.KindInfo, in workshopKindsInput) (kindDetail, error) {
	out := kindDetail{kindLine: kindLineOf(info), Template: info.ModelField, Required: []string{}, Sections: []kindSection{{ID: mainSection}}}
	for _, s := range info.Sections {
		out.Sections = append(out.Sections, kindSection{ID: s.ID, Title: s.Title.String(), Help: s.Hint.String()})
	}
	known := func(id string) int {
		return slices.IndexFunc(out.Sections, func(s kindSection) bool { return s.ID == id })
	}
	if in.Section != "" && known(in.Section) < 0 {
		var ids []string
		for _, s := range out.Sections {
			ids = append(ids, s.ID)
		}
		return out, refusal{"unknown section \"" + in.Section + "\" of the kind " + info.ID + ": " + strings.Join(ids, ", ")}
	}
	q := catalog.ParseQuery(in.Query)
	views := workshopFields(info)
	var keep []map[string]any
	for i, f := range info.Fields {
		section := f.Section
		if section == "" {
			section = mainSection
		}
		if at := known(section); at >= 0 {
			out.Sections[at].Fields++
		}
		if f.Required {
			out.Required = append(out.Required, f.Name)
		}
		if (in.Section == "" || in.Section == section) && matches(q, 0, f.Name, f.Label.String()) {
			keep = append(keep, views[i])
		}
	}
	out.List, out.listPage = paged(keep, in.Offset, clamp(in.Limit, fieldsDefault, linesMax), "fields")
	return out, nil
}

func (h *Handler) workshopKindsTool() tool {
	return add(h, spec{Name: "workshop_kinds", Title: "Workshop kinds", Scope: mcpkeys.ScopeWorkshopRead, Read: true, Idempotent: true,
		Desc: "The kinds of content the creation workshop makes (unit, item, event token, summon ticket, dungeon, mission…): id range, number of fields, what each becomes in the game. " +
			"With kind, the form of that kind: required_fields, its sections, and its fields (name, label, type, max_length, choices, selector, section, help), a page at a time; " +
			"section or query keeps some. A field is neither required nor read_only unless it says so."},
		func(_ context.Context, c *call, in workshopKindsInput) (any, error) {
			s, err := h.workshop()
			if err != nil {
				return nil, err
			}
			if in.Kind == "" {
				if in.Section != "" || in.Query != "" || in.Limit != 0 || in.Offset != 0 {
					return nil, refusal{"section, query, limit and offset go with kind"}
				}
				out := []kindLine{}
				for _, k := range s.Kinds() {
					out = append(out, kindLineOf(k.Info()))
				}
				return map[string]any{"kinds": out, "note": "call again with kind for the fields of its form"}, nil
			}
			c.target = in.Kind
			k, ok := s.Kind(in.Kind)
			if !ok {
				var ids []string
				for _, k := range s.Kinds() {
					ids = append(ids, k.Info().ID)
				}
				return nil, refusal{"unknown kind: " + in.Kind + " (" + strings.Join(ids, ", ") + ")"}
			}
			return workshopKindDetail(k.Info(), in)
		})
}
