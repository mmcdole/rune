package lua

import (
	"github.com/mmcdole/rune/script"
)

// registerStoreFuncs registers rune._store.* and rune._worlds.* (durable,
// disk-backed) and rune._session.* (in-memory, kept across /reload)
// primitives. The public APIs are defined in Lua (base.lua, connection.lua).
func (e *Engine) registerStoreFuncs() {
	e.vm.RegisterModule("rune._store", jsonStoreFuncs(e.host.Store), nil)
	e.vm.RegisterModule("rune._worlds", jsonStoreFuncs(e.host.Worlds), nil)

	e.vm.RegisterModule("rune._session", map[string]script.GoFunc{
		// rune._session.set(key, value): store a string
		"set": func(c *script.Call) error {
			key := c.Str(1)
			value := c.Str(2)
			e.sessionStore[key] = value
			return nil
		},

		// rune._session.get(key): returns the string, or nil if unset
		"get": func(c *script.Call) error {
			key := c.Str(1)
			if v, ok := e.sessionStore[key]; ok {
				c.Return(v)
			} else {
				c.Return(nil)
			}
			return nil
		},

		// rune._session.delete(key): remove a key
		"delete": func(c *script.Call) error {
			key := c.Str(1)
			delete(e.sessionStore, key)
			return nil
		},
	}, nil)
}

// jsonStoreFuncs returns the script functions for one durable store. They look
// the store up on each call.
func jsonStoreFuncs(store func() JSONStore) map[string]script.GoFunc {
	return map[string]script.GoFunc{
		// set(key, value): value may be a string, number,
		// boolean, or JSON-able table; nil deletes the key.
		// Returns true, or nil + error message.
		"set": func(c *script.Call) error {
			key := c.Str(1)
			value := c.Arg(2)

			if value.IsNil() {
				if err := store().Delete(key); err != nil {
					return fail(c, err)
				}
				c.Return(true)
				return nil
			}

			raw, err := encodeJSONValue(value, nil, boundedJSON)
			if err != nil {
				return fail(c, err)
			}
			if err := store().Set(key, raw); err != nil {
				return fail(c, err)
			}
			c.Return(true)
			return nil
		},

		// get(key): returns the decoded value, or nil.
		"get": func(c *script.Call) error {
			key := c.Str(1)
			raw, ok := store().Get(key)
			if !ok {
				c.Return(nil)
				return nil
			}
			v, err := decodeJSON(raw, compatibleJSON)
			if err != nil {
				return fail(c, err)
			}
			c.Return(script.Tree{V: v})
			return nil
		},

		// keys(): returns the stored keys as a sorted array.
		"keys": func(c *script.Call) error {
			c.Return(script.Tree{V: anySlice(store().Keys())})
			return nil
		},

		// delete(key): returns true, or nil + error message.
		"delete": func(c *script.Call) error {
			key := c.Str(1)
			if err := store().Delete(key); err != nil {
				return fail(c, err)
			}
			c.Return(true)
			return nil
		},
	}
}
