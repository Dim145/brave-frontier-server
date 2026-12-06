package catalog

import "strconv"

// Item is an item of item_mst.
type Item struct {
	ID          int32
	Name        string
	Type        int32 // item_type
	Rarity      int32
	MaxStack    int32
	SellPrice   int32
	Description string
	thumbnail   string // item_mst.thumbnail (file under content/item/)
}

// Thumb returns the thumbnail, relative to content/ ("" without a declared thumbnail).
func (it Item) Thumb() string {
	if it.thumbnail == "" {
		return ""
	}
	return "item/" + it.thumbnail
}

func (s *Snapshot) buildItems(src Sources) {
	s.itemIdx = map[int32]int{}
	for _, row := range src.Items {
		id := int32(row.ID)
		if id == 0 {
			continue
		}
		if _, seen := s.itemIdx[id]; seen {
			continue
		}
		s.itemIdx[id] = len(s.items)
		s.items = append(s.items, Item{ID: id, Name: row.Name, Type: int32(row.ItemType), Rarity: int32(row.Rarity),
			MaxStack: int32(row.MaxStack), SellPrice: int32(row.SellPrice), Description: row.Description,
			thumbnail: row.Thumbnail})
	}
}

// Items returns all the items, in item_mst order.
func (s *Snapshot) Items() []Item { return s.items }

// Item returns an item by its id.
func (s *Snapshot) Item(id int32) (Item, bool) {
	i, ok := s.itemIdx[id]
	if !ok {
		return Item{}, false
	}
	return s.items[i], true
}

// ItemName returns the name of an item, "#<id>" if it is unknown.
func (s *Snapshot) ItemName(id int32) string {
	if it, ok := s.Item(id); ok && it.Name != "" {
		return it.Name
	}
	return "#" + strconv.Itoa(int(id))
}
