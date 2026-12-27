package packets

// Written by hand, outside the KDL schemas (intended deviation E62). This file is not
// generated: cmd/genpackets only compares the *_gen.go files.

// HomeInfoLightResp is HomeInfoResp without the list of units (4ceMWH6k): the client then
// keeps the units it holds, with the favorites and the artworks it has not sent yet. The key
// must be absent, not empty: GameResponseParser::parseBodyTag resets the favorites as soon as
// it reads the key.
type HomeInfoLightResp struct {
	TeamInfo      UserTeamInfo        `json:"fEi17cnx" kdl:"team_info"`
	EnergyRecover DefineEnergyRecover `json:"VkoZ5t3K" kdl:"energy_recover"`
}

func (v *HomeInfoLightResp) appendJSON(b []byte) []byte {
	b = append(b, "{\"fEi17cnx\":"...)
	b = appendSingle(b, &v.TeamInfo)
	b = append(b, ",\"VkoZ5t3K\":"...)
	b = v.EnergyRecover.appendJSON(b)
	return append(b, '}')
}

func (v *HomeInfoLightResp) decodeJSON(d *decoder) {
	if !d.objectStart() {
		return
	}
	for first := true; ; {
		key, ok := d.nextKey(&first)
		if !ok {
			return
		}
		switch string(key) {
		case "fEi17cnx":
			decodeSingle(d, &v.TeamInfo)
		case "VkoZ5t3K":
			v.EnergyRecover.decodeJSON(d)
		default:
			d.unknownKey()
		}
		d.endMember()
	}
}

// MarshalJSON writes like glaze (see Marshal).
func (v HomeInfoLightResp) MarshalJSON() ([]byte, error) { return v.appendJSON(nil), nil }

// UnmarshalJSON reads like glaze, unknown keys ignored (see Unmarshal).
func (v *HomeInfoLightResp) UnmarshalJSON(b []byte) error { return Unmarshal(b, v) }
