package packets

// Written by hand, outside the KDL schemas (Go extension: player accounts, docs/accounts.md).
// This file is not generated: cmd/genpackets only compares the *_gen.go files.

// TransferAccountPageInfo is the IKqx1Cn9 node of the TransferCodeIssue response when it
// opens the "Account" page (empty password). Same three keys as TransferCodeIssuedInfo, the
// only ones the client reads (UserInfoResponse::readParam), but iyJH5k6p carries the
// absolute URL of the page instead of a date: the patched client reads this string
// (UserInfo::getCodeExpireDate) and opens it in its WebView.
type TransferAccountPageInfo struct {
	// setAccountID: empty, no code is issued.
	TransferCode string `json:"LZ2PfNm4"`
	// setPassword: empty, the echo of the request's empty password.
	Password string `json:"4WSu1irc"`
	// setCodeExpireDate: <base>/bf/web/account?t=<token>.
	URL string `json:"iyJH5k6p"`
}

func (v *TransferAccountPageInfo) appendJSON(b []byte) []byte {
	b = append(b, '{')
	b = append(b, "\"LZ2PfNm4\":"...)
	b = appendString(b, v.TransferCode)
	b = append(b, ",\"4WSu1irc\":"...)
	b = appendString(b, v.Password)
	b = append(b, ",\"iyJH5k6p\":"...)
	b = appendString(b, v.URL)
	return append(b, '}')
}

func (v *TransferAccountPageInfo) decodeJSON(d *decoder) {
	if !d.objectStart() {
		return
	}
	var seen [1]uint64
	for first := true; ; {
		key, ok := d.nextKey(&first)
		if !ok {
			if d.missingKeys && d.err == nil && (seen[0]&0x7 != 0x7) {
				d.missingKey()
			}
			return
		}
		switch string(key) {
		case "LZ2PfNm4":
			d.readString(&v.TransferCode)
			seen[0] |= 1 << 0
		case "4WSu1irc":
			d.readString(&v.Password)
			seen[0] |= 1 << 1
		case "iyJH5k6p":
			d.readString(&v.URL)
			seen[0] |= 1 << 2
		default:
			d.unknownKey()
		}
		d.endMember()
	}
}

// TransferAccountPageResp is the TransferCodeIssue response that opens the Account page,
// shaped like TransferCodeIssueResp.
type TransferAccountPageResp struct {
	// Signal key; echoed.
	SignalKey SignalKey `json:"6FrKacq7"`
	// The page, on the wire an array of a single element.
	Page TransferAccountPageInfo `json:"IKqx1Cn9"`
}

func (v *TransferAccountPageResp) appendJSON(b []byte) []byte {
	b = append(b, '{')
	b = append(b, "\"6FrKacq7\":"...)
	b = appendSingle(b, &v.SignalKey)
	b = append(b, ",\"IKqx1Cn9\":"...)
	b = appendSingle(b, &v.Page)
	return append(b, '}')
}

func (v *TransferAccountPageResp) decodeJSON(d *decoder) {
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
		case "6FrKacq7":
			decodeSingle(d, &v.SignalKey)
			seen[0] |= 1 << 0
		case "IKqx1Cn9":
			decodeSingle(d, &v.Page)
			seen[0] |= 1 << 1
		default:
			d.unknownKey()
		}
		d.endMember()
	}
}

// MarshalJSON writes like glaze (see Marshal).
func (v TransferAccountPageResp) MarshalJSON() ([]byte, error) { return v.appendJSON(nil), nil }

// UnmarshalJSON reads like glaze, unknown keys ignored (see Unmarshal).
func (v *TransferAccountPageResp) UnmarshalJSON(b []byte) error { return Unmarshal(b, v) }
