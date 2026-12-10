package paths

import (
	"strings"
	"testing"
)

func TestCheckProfileName(t *testing.T) {
	ok := []string{"base", "a", "0start", "run-2", "v1.2_x", "con2", "nul_", "comx", strings.Repeat("a", ProfileNameMax)}
	for _, name := range ok {
		if err := CheckProfileName(name); err != nil {
			t.Errorf("%q: unexpected error %v", name, err)
		}
	}
	bad := map[string]string{
		"":                                    "empty",
		strings.Repeat("a", ProfileNameMax+1): "longer than",
		"Base":                                "lowercase",
		".hidden":                             "start with",
		"-x":                                  "start with",
		"_x":                                  "start with",
		"..":                                  "start with",
		"a b":                                 "lowercase",
		"a/b":                                 "lowercase",
		`a\b`:                                 "lowercase",
		"all":                                 `"all"`,
		"12":                                  "number",
		"con":                                 "reserved on Windows",
		"nul.txt":                             "reserved on Windows",
		"com1":                                "reserved on Windows",
		"lpt9.x.y":                            "reserved on Windows",
	}
	for name, want := range bad {
		err := CheckProfileName(name)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v, want an error containing %q", name, err, want)
		}
	}
}
