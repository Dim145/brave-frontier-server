package forge

// Port of forge/JsonText.hpp: the small jsoncpp tools shared by the forge
// loaders.

import "strconv"

// compactJSON is compactJson(v): one line of JSON, UTF-8 as is, members in key
// order.
func compactJSON(v *jsonValue) string { return string(appendJSON(nil, v)) }

// valueText is valueText(v): an id or a key as text, "18060" for "18060" as for
// 18060 (labels, protected ids).
func valueText(v *jsonValue) string {
	if v.isString() {
		return v.s
	}
	if v.isUInt64() && !v.isInt64() {
		return strconv.FormatUint(v.asUInt64(), 10)
	}
	if v.isInt64() {
		return strconv.FormatInt(v.asInt64(), 10)
	}
	return compactJSON(v)
}

// wholeNumber is wholeNumber(v): an integer written as a number or as quoted text
// as in the base tables ("18060").
func wholeNumber(v *jsonValue) (int64, bool) {
	if v.isInt64() {
		return v.asInt64(), true
	}
	if !v.isString() {
		return 0, false
	}
	return fromCharsInt64Whole(v.s)
}

// fromCharsInt64Whole is std::from_chars(int64_t) in base 10 that must read the
// whole text ("-" allowed, neither "+" nor whitespace).
func fromCharsInt64Whole(s string) (int64, bool) {
	if s == "" || s[0] == '+' {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if (s[i] < '0' || s[i] > '9') && !(i == 0 && s[i] == '-') {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// fromCharsInt32Whole is std::from_chars(int32_t) that must read the whole text.
func fromCharsInt32Whole(s string) (int32, bool) {
	v, ok := fromCharsInt64Whole(s)
	if !ok || v < -2147483648 || v > 2147483647 {
		return 0, false
	}
	return int32(v), true
}

// fromCharsUint32Whole is std::from_chars(uint32_t) that must read the whole text
// (no sign).
func fromCharsUint32Whole(s string) (uint32, bool) {
	if s == "" || s[0] == '-' {
		return 0, false
	}
	v, ok := fromCharsInt64Whole(s)
	if !ok || v > 4294967295 {
		return 0, false
	}
	return uint32(v), true
}
