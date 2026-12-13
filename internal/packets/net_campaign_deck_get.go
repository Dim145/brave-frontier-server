package packets

// Written by hand, outside the KDL schemas (intended deviation E53, docs/intended-deviations.md).
// This file is not generated: cmd/genpackets only compares the *_gen.go files.

// CampaignDeckGetRunResp is the response of CampaignDeckGet (C3a0VnQK): the members of
// CampaignDeckGetResp (w5vHLT0q), then the same squads under hT95cq8K, in the layout of
// the squads of CampaignStart.
//
// Why: the "Edit Squad" screen of the Grand Quest (CampaignPartyScene) draws the squads of
// CampaignPartyDeckList. Only a response that carries hT95cq8K fills that list
// (GameResponseParser::getResponseObject @0x139474C picks CampaignPartyDeckListResponse by
// key; CampaignPartyDeckListResponse::readParam @0x1425E58 empties it, then adds each
// member to the squad of its number). The screen sends CampaignDeckGet when its list is
// empty (CampaignPartyScene::initConnect @0x1532CB8), which is the case on the first
// mission chosen since the game started (CampaignInfo::setMissionMst @0x12C6B2C empties it
// whenever the mission changes). The C++ server answered with w5vHLT0q only, which fills
// the list of the map squads (CampaignMissionPartyDeckInfoResponse). The list stayed empty;
// CampaignPartyScene::initialize (@0x1532E0C) then compared its size with the number of
// squads of the mission, emptied it and copied the active squad of the home screen into
// squad 1 (copyActiveDeck @0x15337B4): squads 2 and 3 came back empty.
type CampaignDeckGetRunResp struct {
	// Campaign deck members, for the squads on the map.
	Members []CampaignDeckMember `json:"w5vHLT0q"`
	// The same squads, for the "Edit Squad" screen.
	PartyDecks []CampaignStartDeckEntry `json:"hT95cq8K"`
}

func (v *CampaignDeckGetRunResp) appendJSON(b []byte) []byte {
	b = append(b, '{')
	b = append(b, "\"w5vHLT0q\":"...)
	b = appendSlice(b, v.Members)
	b = append(b, ",\"hT95cq8K\":"...)
	b = appendSlice(b, v.PartyDecks)
	return append(b, '}')
}

func (v *CampaignDeckGetRunResp) decodeJSON(d *decoder) {
	if !d.objectStart() {
		return
	}
	var seen [1]uint64
	for first := true; ; {
		key, ok := d.nextKey(&first)
		if !ok {
			if d.missingKeys && d.err == nil && (seen[0]&0x3 != 0x3) {
				d.missingKey()
			}
			return
		}
		switch string(key) {
		case "w5vHLT0q":
			decodeSlice(d, &v.Members)
			seen[0] |= 1 << 0
		case "hT95cq8K":
			decodeSlice(d, &v.PartyDecks)
			seen[0] |= 1 << 1
		default:
			d.unknownKey()
		}
		d.endMember()
	}
}

// MarshalJSON writes like glaze (see Marshal).
func (v CampaignDeckGetRunResp) MarshalJSON() ([]byte, error) { return v.appendJSON(nil), nil }

// UnmarshalJSON reads like glaze, unknown keys ignored (see Unmarshal).
func (v *CampaignDeckGetRunResp) UnmarshalJSON(b []byte) error { return Unmarshal(b, v) }
