package lua

import (
	"github.com/mmcdole/rune/script"
)

// registerStoreFuncs registers rune._store.* (durable, disk-backed) and
// rune._session.* (in-memory, kept across /reload) primitives. The public
// rune.store and rune.session APIs are defined in Lua (base.lua).
func (e *Engine) registerStoreFuncs() {
	e.vm.RegisterModule("rune._store", map[string]script.GoFunc{
		// rune._store.set(key, value): value may be a string, number,
		// boolean, or JSON-able table; nil deletes the key.
		// Returns true, or nil + error message.
		"set": func(c *script.Call) error {
			key := c.Str(1)
			value := c.Arg(2)

			if value.IsNil() {
				if err := e.host.StoreDelete(key); err != nil {
					return fail(c, err)
				}
				c.Return(true)
				return nil
			}

			raw, err := encodeJSONValue(value, nil, boundedJSON)
			if err != nil {
				return fail(c, err)
			}
			if err := e.host.StoreSet(key, raw); err != nil {
				return fail(c, err)
			}
			c.Return(true)
			return nil
		},

		// rune._store.get(key): returns the decoded value, or nil.
		"get": func(c *script.Call) error {
			key := c.Str(1)
			raw, ok := e.host.StoreGet(key)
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

		// rune._store.delete(key): returns true, or nil + error message.
		"delete": func(c *script.Call) error {
			key := c.Str(1)
			if err := e.host.StoreDelete(key); err != nil {
				return fail(c, err)
			}
			c.Return(true)
			return nil
		},
	}, nil)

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
