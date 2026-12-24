package pgtypes

import "testing"

func TestIsBuiltin(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{
		{"money", true},
		{"_int4", true},
		{`money\`, false},
		{`money"; BEGIN NULL; END'`, false},
		{"text", true},
		{"int4", true},
		{"regconfig", true},
		{"void", true},
		{"Text", false},
		{"status", false},
		{"shop.state", false},
		{`money"'$x$`, false},
	} {
		if got := IsBuiltin(tc.name); got != tc.want {
			t.Errorf("IsBuiltin(%q) = %t, want %t", tc.name, got, tc.want)
		}
	}
}
