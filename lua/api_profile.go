package lua

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/mmcdole/rune/script"
)

// ProfileNameMax is the longest profile snapshot name accepted.
const ProfileNameMax = 64

// Lowercase only, so names never collide on case-insensitive filesystems,
// and an alphanumeric start, so a name is never ".", ".." or a dotfile.
var profileNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)

var profileAllDigits = regexp.MustCompile(`^[0-9]+$`)

// Device names Windows reserves, with or without an extension.
var windowsReservedProfileNames = map[string]bool{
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
	case name == "all" || profileAllDigits.MatchString(name):
		return errors.New(`snapshot name must not be a number or "all"`)
	}
	if base, _, _ := strings.Cut(name, "."); windowsReservedProfileNames[base] {
		return fmt.Errorf("snapshot name %q is reserved on Windows", name)
	}
	return nil
}

// registerProfileFuncs registers rune._profile.* primitives: the snapshot
// files under <state dir>/profiles. Go owns the files (name checks,
// atomic writes, listing); the public rune.profile API, what a snapshot
// holds, and how a loaded one is checked are Lua (profile.lua).
func (e *Engine) registerProfileFuncs() {
	e.vm.RegisterModule("rune._profile", map[string]script.GoFunc{
		// rune._profile.save(name, json): write the snapshot file,
		// replacing one of that name. Returns true, or nil + error message.
		"save": func(c *script.Call) error {
			if err := e.host.ProfileSave(c.Str(1), c.Str(2)); err != nil {
				return fail(c, err)
			}
			c.Return(true)
			return nil
		},

		// rune._profile.load(name): the file's JSON text, false when there
		// is no such snapshot, or nil + error message.
		"load": func(c *script.Call) error {
			raw, found, err := e.host.ProfileLoad(c.Str(1))
			if err != nil {
				return fail(c, err)
			}
			if !found {
				c.Return(false)
				return nil
			}
			c.Return(raw)
			return nil
		},

		// rune._profile.list(): the snapshot names on disk, sorted, or
		// nil + error message.
		"list": func(c *script.Call) error {
			names, err := e.host.ProfileList()
			if err != nil {
				return fail(c, err)
			}
			list := make([]any, len(names))
			for i, n := range names {
				list[i] = n
			}
			c.Return(script.Tree{V: list})
			return nil
		},

		// rune._profile.delete(name): true if a file was removed, false if
		// there was none, or nil + error message.
		"delete": func(c *script.Call) error {
			removed, err := e.host.ProfileDelete(c.Str(1))
			if err != nil {
				return fail(c, err)
			}
			c.Return(removed)
			return nil
		},
	}, nil)
}
