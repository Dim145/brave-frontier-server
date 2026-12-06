package util

// Conversions of the C/C++ library (glibc, libstdc++) used by the ported code: std::stoi,
// std::stol, std::stoul, std::stod (longest valid prefix, leading whitespace skipped,
// std::invalid_argument without a digit, std::out_of_range out of bounds), std::from_chars
// (neither whitespace nor "+"), and the character classes of the "C" locale.

import (
	"math"
	"strconv"
	"strings"
)

// IsSpace is std::isspace in the "C" locale: ' ', \t, \n, \v, \f, \r.
func IsSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r'
}

// IsDigit is std::isdigit.
func IsDigit(c byte) bool { return c >= '0' && c <= '9' }

// ToLower is std::tolower in the "C" locale (ASCII only).
func ToLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

// scanDigits reads whitespace, sign and decimal digits (strtol/strtoul). n is the number of
// bytes read (0: no conversion); over signals a value beyond 2^64-1.
func scanDigits(s string) (u uint64, n int, neg, over bool) {
	i := 0
	for i < len(s) && IsSpace(s[i]) {
		i++
	}
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}
	start := i
	for i < len(s) && IsDigit(s[i]) {
		d := uint64(s[i] - '0')
		if !over {
			if u > (math.MaxUint64-d)/10 {
				over = true
			} else {
				u = u*10 + d
			}
		}
		i++
	}
	if i == start {
		return 0, 0, false, false
	}
	return u, i, neg, over
}

// strtol10 is strtol(s, &end, 10): bounded value and erange on overflow.
func strtol10(s string) (v int64, n int, erange bool) {
	u, n, neg, over := scanDigits(s)
	if n == 0 {
		return 0, 0, false
	}
	switch {
	case !neg && (over || u > math.MaxInt64):
		return math.MaxInt64, n, true
	case neg && (over || u > 1<<63):
		return math.MinInt64, n, true
	case neg:
		return -int64(u), n, false
	}
	return int64(u), n, false
}

// Stoi is std::stoi(s); the error is the *Exception that libstdc++ throws (what() = "stoi").
func Stoi(s string) (int32, error) {
	v, n, erange := strtol10(s)
	if n == 0 {
		return 0, &Exception{Type: InvalidArgument, What: "stoi"}
	}
	if erange || v < math.MinInt32 || v > math.MaxInt32 {
		return 0, &Exception{Type: OutOfRange, What: "stoi"}
	}
	return int32(v), nil
}

// Stol is std::stol (long: 64 bits under Linux).
func Stol(s string) (int64, error) {
	v, n, erange := strtol10(s)
	if n == 0 {
		return 0, &Exception{Type: InvalidArgument, What: "stol"}
	}
	if erange {
		return 0, &Exception{Type: OutOfRange, What: "stol"}
	}
	return v, nil
}

// Stoul is std::stoul (unsigned long: 64 bits). A "-" is accepted and the value negated modulo
// 2^64, like strtoul.
func Stoul(s string) (uint64, error) {
	u, n, neg, over := scanDigits(s)
	if n == 0 {
		return 0, &Exception{Type: InvalidArgument, What: "stoul"}
	}
	if over {
		return 0, &Exception{Type: OutOfRange, What: "stoul"}
	}
	if neg {
		return -u, nil
	}
	return u, nil
}

// Stod is std::stod: glibc strtod on the longest valid prefix (decimal with exponent,
// hexadecimal, inf, nan).
func Stod(s string) (float64, error) {
	v, ok, erange := strtod(s, 64)
	if !ok {
		return 0, &Exception{Type: InvalidArgument, What: "stod"}
	}
	if erange {
		return 0, &Exception{Type: OutOfRange, What: "stod"}
	}
	return v, nil
}

// strtod: glibc strtod/strtof. erange: overflow, or a subnormal or zero result while the
// mantissa is not.
func strtod(s string, bitSize int) (v float64, ok, erange bool) {
	i := 0
	for i < len(s) && IsSpace(s[i]) {
		i++
	}
	neg := false
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}
	rest := s[i:]
	lower := strings.ToLower(rest[:min(len(rest), 8)])
	switch {
	case strings.HasPrefix(lower, "inf"):
		v = math.Inf(1)
		if neg {
			v = math.Inf(-1)
		}
		return v, true, false
	case strings.HasPrefix(lower, "nan"):
		v = math.NaN()
		if neg {
			v = math.Copysign(v, -1)
		}
		return v, true, false
	}

	var num string
	nonZero := false
	if len(rest) >= 2 && rest[0] == '0' && (rest[1] == 'x' || rest[1] == 'X') {
		j := 2
		digits := 0
		for j < len(rest) && isHex(rest[j]) {
			nonZero = nonZero || rest[j] != '0'
			j++
			digits++
		}
		if j < len(rest) && rest[j] == '.' {
			j++
			for j < len(rest) && isHex(rest[j]) {
				nonZero = nonZero || rest[j] != '0'
				j++
				digits++
			}
		}
		switch k := scanExponent(rest[j:], 'p', 'P'); {
		case digits == 0:
			num = "0"
		case k > 0:
			num = rest[:j+k]
		default:
			num = rest[:j] + "p0"
		}
	} else {
		j := 0
		digits := 0
		for j < len(rest) && IsDigit(rest[j]) {
			nonZero = nonZero || rest[j] != '0'
			j++
			digits++
		}
		if j < len(rest) && rest[j] == '.' {
			j++
			for j < len(rest) && IsDigit(rest[j]) {
				nonZero = nonZero || rest[j] != '0'
				j++
				digits++
			}
		}
		if digits == 0 {
			return 0, false, false
		}
		j += scanExponent(rest[j:], 'e', 'E')
		num = rest[:j]
	}

	f, err := strconv.ParseFloat(num, bitSize)
	if err != nil {
		if ne, isNum := err.(*strconv.NumError); !isNum || ne.Err != strconv.ErrRange {
			return 0, false, false
		}
		erange = true
	}
	if neg {
		f = -f
	}
	smallest := 0x1p-1022
	if bitSize == 32 {
		smallest = 0x1p-126
	}
	if nonZero && math.Abs(f) < smallest {
		erange = true
	}
	return f, true, erange
}

func scanExponent(s string, lo, up byte) int {
	if len(s) == 0 || (s[0] != lo && s[0] != up) {
		return 0
	}
	j := 1
	if j < len(s) && (s[j] == '+' || s[j] == '-') {
		j++
	}
	start := j
	for j < len(s) && IsDigit(s[j]) {
		j++
	}
	if j == start {
		return 0
	}
	return j
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// FromCharsError is the std::errc of std::from_chars.
type FromCharsError int

const (
	// FromCharsOK: errc{}.
	FromCharsOK FromCharsError = iota
	// FromCharsInvalid: errc::invalid_argument (no digit).
	FromCharsInvalid
	// FromCharsOutOfRange: errc::result_out_of_range (all digits read).
	FromCharsOutOfRange
)

// FromCharsUint32 is std::from_chars(first, last, uint32_t&) in base 10: neither whitespace nor
// sign; leading zeros allowed. n is the number of bytes read (ptr - first); on overflow, all
// digits are read and the value is not written (v is 0 here).
func FromCharsUint32(s string) (v uint32, n int, ec FromCharsError) {
	u, n, over := fromCharsDigits(s, math.MaxUint32)
	switch {
	case n == 0:
		return 0, 0, FromCharsInvalid
	case over:
		return 0, n, FromCharsOutOfRange
	}
	return uint32(u), n, FromCharsOK
}

// FromCharsInt32 is std::from_chars(first, last, int32_t&): a leading "-" is allowed, no "+".
func FromCharsInt32(s string) (v int32, n int, ec FromCharsError) {
	neg := len(s) > 0 && s[0] == '-'
	digits := s
	limit := uint64(math.MaxInt32)
	if neg {
		digits = s[1:]
		limit = uint64(math.MaxInt32) + 1
	}
	u, n, over := fromCharsDigits(digits, limit)
	switch {
	case n == 0:
		return 0, 0, FromCharsInvalid
	case neg:
		n++
	}
	if over {
		return 0, n, FromCharsOutOfRange
	}
	if neg {
		return int32(-int64(u)), n, FromCharsOK
	}
	return int32(u), n, FromCharsOK
}

func fromCharsDigits(s string, limit uint64) (u uint64, n int, over bool) {
	for n < len(s) && IsDigit(s[n]) {
		d := uint64(s[n] - '0')
		if !over {
			if u > (limit-d)/10 {
				over = true
			} else {
				u = u*10 + d
			}
		}
		n++
	}
	return u, n, over
}
