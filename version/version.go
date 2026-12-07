// Package version is the single source of the client's identity.
// The network layer reports it over TTYPE/MNES, and the Lua engine
// exposes it as rune.version.
package version

import (
	"fmt"
	"strconv"
	"strings"
)

const Name = "Rune"

// Number is stamped by goreleaser at release time
// (-X github.com/mmcdole/rune/version.Number={{.Version}}).
// The in-repo default marks untagged builds.
var Number = "0.1.0-dev"

// Semver is a parsed stable release version (MAJOR.MINOR.PATCH).
type Semver struct {
	Major int
	Minor int
	Patch int
}

// String formats v without a leading "v".
func (v Semver) String() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
}

// NewerThan reports whether v is strictly greater than other.
func (v Semver) NewerThan(other Semver) bool {
	if v.Major != other.Major {
		return v.Major > other.Major
	}
	if v.Minor != other.Minor {
		return v.Minor > other.Minor
	}
	return v.Patch > other.Patch
}

// ParseStable parses a strict stable release version (optional leading "v"
// followed by three non-negative decimal integers, with no prerelease or build
// suffix). Development builds ("0.1.0-dev") and prereleases ("0.15.0-beta.1")
// return ok = false.
func ParseStable(s string) (Semver, bool) {
	s = strings.TrimPrefix(s, "v")
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Semver{}, false
	}
	var nums [3]int
	for i, part := range parts {
		if part == "" {
			return Semver{}, false
		}
		for j := 0; j < len(part); j++ {
			if part[j] < '0' || part[j] > '9' {
				return Semver{}, false
			}
		}
		n, err := strconv.Atoi(part)
		if err != nil {
			return Semver{}, false
		}
		nums[i] = n
	}
	return Semver{Major: nums[0], Minor: nums[1], Patch: nums[2]}, true
}

// IsNewer reports whether latest and current are both stable versions and
// latest is strictly newer than current.
func IsNewer(latest, current string) bool {
	l, lok := ParseStable(latest)
	c, cok := ParseStable(current)
	return lok && cok && l.NewerThan(c)
}
