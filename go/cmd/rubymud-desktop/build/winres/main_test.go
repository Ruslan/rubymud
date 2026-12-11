package main

import "testing"

func TestNumericVersion(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want [4]uint16
	}{
		{"v0.4.0", [4]uint16{0, 4, 0, 0}},
		{"0.4.1", [4]uint16{0, 4, 1, 0}},
		{"v0.4.0-3-gabc1234", [4]uint16{0, 4, 0, 3}},
		{"v0.4.0-3-gabc1234-dirty", [4]uint16{0, 4, 0, 3}},
		{"v1.2", [4]uint16{1, 2, 0, 0}},
		{"dev-abc1234", [4]uint16{}},
		{"abc1234", [4]uint16{}},
		{"dev", [4]uint16{}},
		{"1234abc", [4]uint16{}},
		{"v0.4.0.2", [4]uint16{0, 4, 0, 2}},
		{"v0.4.0-dirty", [4]uint16{0, 4, 0, 0}},
		{"v0.4.0-rc1", [4]uint16{0, 4, 0, 0}},
	} {
		if got := numericVersion(tc.in); got != tc.want {
			t.Errorf("numericVersion(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
