package db

// Conversions of the C/C++ library (glibc, libstdc++) that
// drogon::orm::Field::as<T>() depends on: std::stoi, std::stol, std::stoul, std::stod,
// std::stof, and std::to_string(double), which produces the text of REAL
// columns. They read the longest valid prefix ("12abc" gives 12) and
// throw std::invalid_argument without any digit, std::out_of_range out of
// limits (errno == ERANGE, or outside int for stoi).

import (
	"math"
	"strconv"
	"strings"
)

// strtol10 is strtol(s, &end, 10). n is the number of bytes read (0: no
// conversion); erange reports an overflow (bounded value).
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
		return -int64(u), n, false // u == 1<<63 gives MinInt64
	}
	return int64(u), n, false
}

// strtoul10 is strtoul(s, &end, 10). A minus sign is accepted and the value
// is negated modulo 2^64 ("-1" gives 18446744073709551615).
func strtoul10(s string) (v uint64, n int, erange bool) {
	u, n, neg, over := scanDigits(s)
	if n == 0 {
		return 0, 0, false
	}
	if over {
		return math.MaxUint64, n, true
	}
	if neg {
		return -u, n, false
	}
	return u, n, false
}

// scanDigits reads blanks, sign and decimal digits. over reports a value
// beyond 2^64-1.
func scanDigits(s string) (u uint64, n int, neg, over bool) {
	i := 0
	for i < len(s) && cIsSpace(s[i]) {
		i++
	}
	if i < len(s) && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}
	start := i
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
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

// stoi is std::stoi.
func stoi(s string) (int32, error) {
	v, n, erange := strtol10(s)
	if n == 0 {
		return 0, &ConvError{Func: "stoi", Value: s}
	}
	if erange || v < math.MinInt32 || v > math.MaxInt32 {
		return 0, &ConvError{Func: "stoi", Value: s, OutOfRange: true}
	}
	return int32(v), nil
}

// stol is std::stol (long is 64 bits on Linux).
func stol(s string) (int64, error) {
	v, n, erange := strtol10(s)
	if n == 0 {
		return 0, &ConvError{Func: "stol", Value: s}
	}
	if erange {
		return 0, &ConvError{Func: "stol", Value: s, OutOfRange: true}
	}
	return v, nil
}

// stoul is std::stoul (unsigned long is 64 bits on Linux).
func stoul(s string) (uint64, error) {
	v, n, erange := strtoul10(s)
	if n == 0 {
		return 0, &ConvError{Func: "stoul", Value: s}
	}
	if erange {
		return 0, &ConvError{Func: "stoul", Value: s, OutOfRange: true}
	}
	return v, nil
}

// stod is std::stod.
func stod(s string) (float64, error) {
	v, ok, erange := strtod(s, 64)
	if !ok {
		return 0, &ConvError{Func: "stod", Value: s}
	}
	if erange {
		return 0, &ConvError{Func: "stod", Value: s, OutOfRange: true}
	}
	return v, nil
}

// stof is std::stof.
func stof(s string) (float32, error) {
	v, ok, erange := strtod(s, 32)
	if !ok {
		return 0, &ConvError{Func: "stof", Value: s}
	}
	if erange {
		return 0, &ConvError{Func: "stof", Value: s, OutOfRange: true}
	}
	return float32(v), nil
}

// strtod is glibc's strtod/strtof on the longest valid prefix:
// decimal with exponent, hexadecimal (0x…p…), inf, infinity, nan, nan(…).
// erange: overflow (±HUGE_VAL) or result too small (subnormal or
// zero while the mantissa is not).
func strtod(s string, bitSize int) (v float64, ok, erange bool) {
	i := 0
	for i < len(s) && cIsSpace(s[i]) {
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

	var num string // accepted prefix, without the sign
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
			num = "0" // only the "0" is read
		case k > 0:
			num = rest[:j+k]
		default:
			num = rest[:j] + "p0" // strconv requires the binary exponent
		}
	} else {
		j := 0
		digits := 0
		for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
			nonZero = nonZero || rest[j] != '0'
			j++
			digits++
		}
		if j < len(rest) && rest[j] == '.' {
			j++
			for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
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
	smallest := 0x1p-1022 // smallest normal number
	if bitSize == 32 {
		smallest = 0x1p-126
	}
	if nonZero && math.Abs(f) < smallest {
		erange = true
	}
	return f, true, erange
}

// scanExponent reads an exponent (e±digits or p±digits); 0 if digits are
// missing, in which case the exponent is not consumed.
func scanExponent(s string, lo, up byte) int {
	if len(s) == 0 || (s[0] != lo && s[0] != up) {
		return 0
	}
	j := 1
	if j < len(s) && (s[j] == '+' || s[j] == '-') {
		j++
	}
	start := j
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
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

// cToStringDouble is std::to_string(double), that is glibc's printf("%f"):
// six decimals, round half to even, "inf" and "nan" in lower case.
func cToStringDouble(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "inf"
	case math.IsInf(f, -1):
		return "-inf"
	case math.IsNaN(f):
		if math.Signbit(f) {
			return "-nan"
		}
		return "nan"
	}
	return strconv.FormatFloat(f, 'f', 6, 64)
}
