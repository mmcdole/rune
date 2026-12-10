package lua

import "github.com/mmcdole/rune/script"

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
