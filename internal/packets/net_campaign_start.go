package packets

// Written by hand, outside the KDL schemas (intended deviation E46, docs/intended-deviations.md).
// This file is not generated: cmd/genpackets only compares the *_gen.go files.

// CampaignStartRunResp is the response of CampaignStart (6Y0gaPQN) without the ten master
// tables of the Grand Quest. Same keys, in the same order, as the first six of
// CampaignStartResp; the tables (as8G75gK, iyCP4N1h, aqb6LS9y, Ri1S0JQX, HUo5G8gz,
// hpGBs2R1, 27tgwCUN, 0sT4d2zV, x3kCNR4Y, Q83eyrJM) are no longer there.
//
// Why: the client chooses its mission BEFORE CampaignStart. CampaignInfo::setMissionMst
// (@0x12C6B2C) keeps a raw pointer, without retain, to an object of
// CampaignMissionMstList. A response that carries as8G75gK empties that list
// (CampaignMissionMstResponse::readParam @0x1424E80 calls removeAllObjects, which
// releases each mission) and recreates a new one: the pointer then designates a freed
// mission, which the allocator has often given to another. The run opened on the map
// of another mission, with no clickable point ("Otherworldly Visitors", mission 5200000,
// drawn with the points of 5000002). CampaignMissionGet, sent when the menu opens,
// before any choice, keeps the tables.
type CampaignStartRunResp struct {
	// Mission state list.
	Missions []CampaignMissionEntry `json:"2I9V0o6J"`
	// Party decks for the select screen.
	PartyDecks []CampaignStartDeckEntry `json:"hT95cq8K"`
	// The Grand Quest equipped loadout (user_campaign_state.eqp_items).
	EqpItems []CampaignItemEntry `json:"NjZ6ds1S"`
	// The Grand Quest reserve loadout (user_campaign_state.rsv_items).
	RsvItems []CampaignItemEntry `json:"5EByfWJ4"`
	// Mission-deck slots.
	MissionDecks []CampaignStartMissionDeckEntry `json:"Yusr3Zg5"`
	// Single-object event flags.
	EventInfo CampaignStartEventInfo `json:"RseDpY04"`
}

func (v *CampaignStartRunResp) appendJSON(b []byte) []byte {
	b = append(b, '{')
	b = append(b, "\"2I9V0o6J\":"...)
	b = appendSlice(b, v.Missions)
	b = append(b, ",\"hT95cq8K\":"...)
	b = appendSlice(b, v.PartyDecks)
	b = append(b, ",\"NjZ6ds1S\":"...)
	b = appendSlice(b, v.EqpItems)
	b = append(b, ",\"5EByfWJ4\":"...)
	b = appendSlice(b, v.RsvItems)
	b = append(b, ",\"Yusr3Zg5\":"...)
	b = appendSlice(b, v.MissionDecks)
	b = append(b, ",\"RseDpY04\":"...)
	b = v.EventInfo.appendJSON(b)
	return append(b, '}')
}

func (v *CampaignStartRunResp) decodeJSON(d *decoder) {
	if !d.objectStart() {
		return
	}
	var seen [1]uint64
	for first := true; ; {
		key, ok := d.nextKey(&first)
		if !ok {
			if d.missingKeys && d.err == nil && (seen[0]&0x3f != 0x3f) {
				d.missingKey()
			}
			return
		}
		switch string(key) {
		case "2I9V0o6J":
			decodeSlice(d, &v.Missions)
			seen[0] |= 1 << 0
		case "hT95cq8K":
			decodeSlice(d, &v.PartyDecks)
			seen[0] |= 1 << 1
		case "NjZ6ds1S":
			decodeSlice(d, &v.EqpItems)
			seen[0] |= 1 << 2
		case "5EByfWJ4":
			decodeSlice(d, &v.RsvItems)
			seen[0] |= 1 << 3
		case "Yusr3Zg5":
			decodeSlice(d, &v.MissionDecks)
			seen[0] |= 1 << 4
		case "RseDpY04":
			v.EventInfo.decodeJSON(d)
			seen[0] |= 1 << 5
		default:
			d.unknownKey()
		}
		d.endMember()
	}
}

// MarshalJSON writes like glaze (see Marshal).
func (v CampaignStartRunResp) MarshalJSON() ([]byte, error) { return v.appendJSON(nil), nil }

// UnmarshalJSON reads like glaze, unknown keys ignored (see Unmarshal).
func (v *CampaignStartRunResp) UnmarshalJSON(b []byte) error { return Unmarshal(b, v) }

// CampaignStartRunReq is the CampaignStart request as the client sends it
// (CampaignStartRequest::createBody @0x13B5C44), reduced to what deviation E46 reads: the
// player, the chosen mission (createBodyMissionInfo: 2I9V0o6J, one row) and the number of
// each composed squad (createBodySaveDataDeck: w5vHLT0q, one row per member).
// CampaignStartReq (KDL) only reads the player. The other keys are ignored.
type CampaignStartRunReq struct {
	// Login info identifying the current user; on the wire, an array of a single element.
	LoginInfo LoginInfoReq `json:"IKqx1Cn9"`
	// The chosen mission.
	Mission []CampaignMissionRef `json:"2I9V0o6J"`
	// The squad members: only the squad number is read.
	Members []CampaignStartMemberRef `json:"w5vHLT0q"`
}

func (v *CampaignStartRunReq) appendJSON(b []byte) []byte {
	b = append(b, '{')
	b = append(b, "\"IKqx1Cn9\":"...)
	b = appendSingle(b, &v.LoginInfo)
	b = append(b, ",\"2I9V0o6J\":"...)
	b = appendSlice(b, v.Mission)
	b = append(b, ",\"w5vHLT0q\":"...)
	b = appendSlice(b, v.Members)
	return append(b, '}')
}

func (v *CampaignStartRunReq) decodeJSON(d *decoder) {
	if !d.objectStart() {
		return
	}
	var seen [1]uint64
	for first := true; ; {
		key, ok := d.nextKey(&first)
		if !ok {
			if d.missingKeys && d.err == nil && (seen[0]&0x1 != 0x1) {
				d.missingKey()
			}
			return
		}
		switch string(key) {
		case "IKqx1Cn9":
			decodeSingle(d, &v.LoginInfo)
			seen[0] |= 1 << 0
		case "2I9V0o6J":
			decodeSlice(d, &v.Mission)
		case "w5vHLT0q":
			decodeSlice(d, &v.Members)
		default:
			d.unknownKey()
		}
		d.endMember()
	}
}

// MarshalJSON writes like glaze (see Marshal).
func (v CampaignStartRunReq) MarshalJSON() ([]byte, error) { return v.appendJSON(nil), nil }

// UnmarshalJSON reads like glaze, unknown keys ignored (see Unmarshal).
func (v *CampaignStartRunReq) UnmarshalJSON(b []byte) error { return Unmarshal(b, v) }

// CampaignStartMemberRef is a row of w5vHLT0q in the CampaignStart request, reduced to
// the number of its squad (0 to 3, 99 for the reserve).
type CampaignStartMemberRef struct {
	DeckNum I32Str `json:"zsiAn9P1"`
}

func (v *CampaignStartMemberRef) appendJSON(b []byte) []byte {
	b = append(b, '{')
	b = append(b, "\"zsiAn9P1\":"...)
	b = v.DeckNum.appendJSON(b)
	return append(b, '}')
}

func (v *CampaignStartMemberRef) decodeJSON(d *decoder) {
	if !d.objectStart() {
		return
	}
	for first := true; ; {
		key, ok := d.nextKey(&first)
		if !ok {
			return
		}
		switch string(key) {
		case "zsiAn9P1":
			v.DeckNum.decodeJSON(d)
		default:
			d.unknownKey()
		}
		d.endMember()
	}
}

// MarshalJSON writes like glaze (see Marshal).
func (v CampaignStartMemberRef) MarshalJSON() ([]byte, error) { return v.appendJSON(nil), nil }

// UnmarshalJSON reads like glaze, unknown keys ignored (see Unmarshal).
func (v *CampaignStartMemberRef) UnmarshalJSON(b []byte) error { return Unmarshal(b, v) }
