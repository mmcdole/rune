// Package version is the single source of the client's identity.
// The network layer reports it over TTYPE/MNES, and the Lua engine
// exposes it as rune.version.
package version

import (
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
)

const Name = "Rune"

// Number is set by the linker for release and Makefile builds.
// Plain go install builds get their version from the main module.
var Number string

func init() {
	info, _ := debug.ReadBuildInfo()
	Number = resolveNumber(Number, info)
}

func resolveNumber(stamp string, info *debug.BuildInfo) string {
	if stamp != "" {
		return stamp
	}
	if info == nil || info.Main.Version == "" || info.Main.Version == "(devel)" {
		return "dev"
	}
	return strings.TrimPrefix(info.Main.Version, "v")
}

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
// suffix). Development builds ("dev") and prereleases ("0.15.0-beta.1")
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
