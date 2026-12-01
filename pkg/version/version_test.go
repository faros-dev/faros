package version

import "testing"

func TestReleases(t *testing.T) {
	if p, ok := Release("v0.0.16-3-gabc1234-dirty"); !ok || p != [3]int{0, 0, 16} {
		t.Errorf("Release = %v, %t", p, ok)
	}
	if _, ok := Release("dev"); ok {
		t.Error("dev is a release")
	}
	if _, ok := Release("v99999999999.0.0"); ok {
		t.Error("an absurd version is a release")
	}
	tests := []struct {
		a, b  string
		older bool
	}{
		{"v0.0.15", "v0.0.16", true},
		{"v0.0.16", "v0.0.16", false},
		{"v0.1.0", "v0.0.16", false},
		{"dev", "v0.0.16", false},
		{"v0.0.15", "dev", false},
	}
	for _, tc := range tests {
		if got := Older(tc.a, tc.b); got != tc.older {
			t.Errorf("Older(%q, %q) = %t", tc.a, tc.b, got)
		}
	}
	want := [3]int{0, 0, 16}
	for v, ok := range map[string]bool{"v0.0.15": false, "v0.0.16": true, "v0.0.16-3-gabc1234": true, "v0.1.0": true, "dev": true, "v99999999999.0.0": true} {
		if got := AtLeast(v, want); got != ok {
			t.Errorf("AtLeast(%q) = %t", v, got)
		}
	}
}
