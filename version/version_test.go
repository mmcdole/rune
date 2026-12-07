package version

import "testing"

func TestParseStable(t *testing.T) {
	valid := []struct {
		in   string
		want Semver
		str  string
	}{
		{"0.0.0", Semver{0, 0, 0}, "0.0.0"},
		{"0.14.0", Semver{0, 14, 0}, "0.14.0"},
		{"v0.14.0", Semver{0, 14, 0}, "0.14.0"},
		{"1.2.3", Semver{1, 2, 3}, "1.2.3"},
		{"v10.20.30", Semver{10, 20, 30}, "10.20.30"},
	}
	for _, tc := range valid {
		got, ok := ParseStable(tc.in)
		if !ok || got != tc.want || got.String() != tc.str {
			t.Errorf("ParseStable(%q) = (%v, %v), want (%v, true)", tc.in, got, ok, tc.want)
		}
	}

	invalid := []string{
		"",
		"v",
		"0.1.0-dev",
		"v0.15.0-beta.1",
		"0.15.0+meta",
		"0.14",
		"0.14.0.1",
		"vv0.14.0",
		"0.14.x",
		"-1.0.0",
		"0.-1.0",
		"0.14.0 ",
		" 0.14.0",
	}
	for _, in := range invalid {
		if got, ok := ParseStable(in); ok {
			t.Errorf("ParseStable(%q) = (%v, true), want ok=false", in, got)
		}
	}
}

func TestIsNewer(t *testing.T) {
	tests := []struct {
		latest  string
		current string
		want    bool
	}{
		{"0.15.0", "0.14.0", true},
		{"v0.15.0", "0.14.0", true},
		{"0.14.1", "0.14.0", true},
		{"1.0.0", "0.99.9", true},
		{"0.14.0", "0.14.0", false},
		{"v0.14.0", "0.14.0", false},
		{"0.13.9", "0.14.0", false},
		{"0.15.0", "0.1.0-dev", false},
		{"0.15.0-beta.1", "0.14.0", false},
		{"not-a-version", "0.14.0", false},
		{"0.15.0", "not-a-version", false},
	}
	for _, tc := range tests {
		if got := IsNewer(tc.latest, tc.current); got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v, want %v", tc.latest, tc.current, got, tc.want)
		}
	}
}
