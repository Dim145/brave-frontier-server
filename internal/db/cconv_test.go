package db

import (
	"math"
	"testing"
)

func TestStoi(t *testing.T) {
	ok := map[string]int32{
		"42": 42, "-7": -7, "+3": 3, "  12abc": 12, "\t\n9": 9, "007": 7,
		"2147483647": 2147483647, "-2147483648": -2147483648, "3.700000": 3,
	}
	for s, want := range ok {
		if got, err := stoi(s); err != nil || got != want {
			t.Errorf("stoi(%q) = %d, %v", s, got, err)
		}
	}
	invalid := []string{"", "abc", " ", "-", "+x", "x10"}
	for _, s := range invalid {
		if _, err := stoi(s); err == nil || err.(*ConvError).OutOfRange {
			t.Errorf("stoi(%q): %v, expected invalid_argument", s, err)
		}
	}
	for _, s := range []string{"2147483648", "-2147483649", "99999999999999999999"} {
		if _, err := stoi(s); err == nil || !err.(*ConvError).OutOfRange {
			t.Errorf("stoi(%q): %v, expected out_of_range", s, err)
		}
	}
}

func TestStolStoul(t *testing.T) {
	if v, err := stol("-9223372036854775808"); err != nil || v != math.MinInt64 {
		t.Errorf("stol(min) = %d, %v", v, err)
	}
	if _, err := stol("9223372036854775808"); err == nil || !err.(*ConvError).OutOfRange {
		t.Errorf("stol(max+1): %v", err)
	}
	cases := map[string]uint64{
		"-1":                    math.MaxUint64,
		"18446744073709551615":  math.MaxUint64,
		"-18446744073709551615": 1,
		"5000000000":            5000000000,
	}
	for s, want := range cases {
		if got, err := stoul(s); err != nil || got != want {
			t.Errorf("stoul(%q) = %d, %v", s, got, err)
		}
	}
	for _, s := range []string{"18446744073709551616", "-18446744073709551616"} {
		if _, err := stoul(s); err == nil || !err.(*ConvError).OutOfRange {
			t.Errorf("stoul(%q): %v, expected out_of_range", s, err)
		}
	}
}

func TestStod(t *testing.T) {
	ok := map[string]float64{
		"1.5": 1.5, "  -2.25x": -2.25, "1e3": 1000, "1e": 1, ".5": 0.5, "5.": 5,
		"0x10": 16, "0x1p-1": 0.5, "0x": 0, "1.500000": 1.5, "100000000000000000000.000000": 1e20,
	}
	for s, want := range ok {
		if got, err := stod(s); err != nil || got != want {
			t.Errorf("stod(%q) = %v, %v", s, got, err)
		}
	}
	if v, err := stod("inf"); err != nil || !math.IsInf(v, 1) {
		t.Errorf("stod(inf) = %v, %v", v, err)
	}
	if v, err := stod("-Infinity"); err != nil || !math.IsInf(v, -1) {
		t.Errorf("stod(-Infinity) = %v, %v", v, err)
	}
	if v, err := stod("nan(123)"); err != nil || !math.IsNaN(v) {
		t.Errorf("stod(nan) = %v, %v", v, err)
	}
	for _, s := range []string{"", ".", "e5", "abc", "-"} {
		if _, err := stod(s); err == nil || err.(*ConvError).OutOfRange {
			t.Errorf("stod(%q): %v, expected invalid_argument", s, err)
		}
	}
	for _, s := range []string{"1e400", "-1e400", "1e-400", "4e-320"} {
		if _, err := stod(s); err == nil || !err.(*ConvError).OutOfRange {
			t.Errorf("stod(%q): %v, expected out_of_range", s, err)
		}
	}
	if _, err := stod("0.0e-400"); err != nil {
		t.Errorf("stod(exact zero): %v", err)
	}
	if _, err := stof("1e39"); err == nil || !err.(*ConvError).OutOfRange {
		t.Errorf("stof(1e39): %v", err)
	}
}

// std::to_string(double): printf("%f").
func TestToStringDouble(t *testing.T) {
	cases := []struct {
		f    float64
		want string
	}{
		{0, "0.000000"},
		{1.5, "1.500000"},
		{-0.5, "-0.500000"},
		{0.1234567, "0.123457"},
		{0.0078125, "0.007812"}, // exact tie: round half to even
		{1e20, "100000000000000000000.000000"},
		{123456789.123456789, "123456789.123457"},
		{math.Inf(1), "inf"},
		{math.Inf(-1), "-inf"},
		{math.Copysign(0, -1), "-0.000000"},
	}
	for _, c := range cases {
		if got := cToStringDouble(c.f); got != c.want {
			t.Errorf("to_string(%v) = %q, expected %q", c.f, got, c.want)
		}
	}
	if got := cToStringDouble(math.NaN()); got != "nan" {
		t.Errorf("to_string(NaN) = %q", got)
	}
}
