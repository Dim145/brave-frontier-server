package packets

import "strconv"

// AiParam is a parameter of an AI condition on the monster itself
// (SelfCondition.parameter), an intended deviation from the C++ (extension X11,
// docs/intended-deviations.md).
//
// The KDL makes it a u32::int: a bare number. The client, however, keeps the parameter
// as a string (AIMst::getActTermList @0x1306550 splits "type:param" on ":" and
// passes the second piece to AITerm::setParam) and some terms read several of them
// ("turn_act:2,4", "flg_tmp_cntup_under:1,2"). AiParam therefore reads:
//
//   - a bare number, exactly like U32Int (same errors): today's files
//     read and write byte for byte as before;
//   - or a text of comma-separated numbers ("2,4", "1,0,300000"),
//     written as is into the condition string sent to the client.
//
// The value is kept as text; "" is 0. A text that is a single integer
// is written as a bare number.
type AiParam string

// String returns the parameter as it goes into the condition string.
func (v AiParam) String() string {
	if v == "" {
		return "0"
	}
	return string(v)
}

// plainU32 reports whether the parameter is a 32-bit unsigned integer written without a
// leading zero.
func (v AiParam) plainU32() bool {
	n, err := strconv.ParseUint(v.String(), 10, 32)
	return err == nil && strconv.FormatUint(n, 10) == v.String()
}

// ValidAiParamText accepts digits separated by commas, with no empty piece.
func ValidAiParamText(s string) bool {
	if s == "" {
		return false
	}
	digits := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			digits++
		case c == ',' && digits > 0 && i+1 < len(s):
			digits = 0
		default:
			return false
		}
	}
	return digits > 0
}

func (v AiParam) appendJSON(b []byte) []byte {
	if v.plainU32() {
		return append(b, v.String()...)
	}
	return appendString(b, string(v))
}

func (v *AiParam) decodeJSON(d *decoder) {
	if d.err != nil {
		return
	}
	if d.cur() == '"' {
		var s string
		d.readString(&s)
		if d.err == nil && !ValidAiParamText(s) {
			d.fail(errParseNumber)
			return
		}
		*v = AiParam(s)
		return
	}
	var n uint32
	if !d.atoiU32(&n) {
		d.fail(errParseNumber)
		return
	}
	*v = AiParam(strconv.FormatUint(uint64(n), 10))
}

// MarshalJSON writes a bare number, or the text in quotes.
func (v AiParam) MarshalJSON() ([]byte, error) { return v.appendJSON(nil), nil }

// UnmarshalJSON reads a bare number or a text "a,b" (see AiParam).
func (v *AiParam) UnmarshalJSON(b []byte) error { return Unmarshal(b, v) }
