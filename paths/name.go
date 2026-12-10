package paths

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ProfileNameMax is the longest profile snapshot name accepted.
const ProfileNameMax = 64

// Lowercase only, so names never collide on case-insensitive filesystems,
// and an alphanumeric start, so a name is never ".", ".." or a dotfile.
var profileNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

var allDigits = regexp.MustCompile(`^[0-9]+$`)

// Device names Windows reserves, with or without an extension.
var windowsReservedNames = map[string]bool{
	"con": true, "nul": true, "prn": true, "aux": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true,
	"com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true,
	"lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true,
}

// CheckProfileName returns nil for a profile snapshot name that is safe as
// a file name on every platform and unambiguous in /profile's arguments:
// "all" and all-digit names are refused because /profile compare reads
// those as its row limit.
func CheckProfileName(name string) error {
	switch {
	case name == "":
		return errors.New("snapshot name is empty")
	case len(name) > ProfileNameMax:
		return fmt.Errorf("snapshot name is longer than %d characters", ProfileNameMax)
	case !profileNamePattern.MatchString(name):
		return errors.New("snapshot name must be lowercase letters, digits, _ . - and start with a letter or digit")
	case name == "all" || allDigits.MatchString(name):
		return errors.New(`snapshot name must not be a number or "all"`)
	}
	if base, _, _ := strings.Cut(name, "."); windowsReservedNames[base] {
		return fmt.Errorf("snapshot name %q is reserved on Windows", name)
	}
	return nil
}
