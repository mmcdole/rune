package script

import (
	"errors"
	"fmt"
)

// Call is the scope of one host-function invocation. Every Value or
// TableView obtained from it is valid only until the host function
// returns. Argument positions are 1-based, like Lua.
type Call struct {
	b CallBackend
}

// CallBackend is implemented by each engine; host code never uses it
// directly.
type CallBackend interface {
	Arg(i int) Value
	SetReturn(vals []any)
	Raise(msg string) // unwinds the call; never returns
	Where() string    // "file:line: " of the script caller, or ""
}

// NewCall creates a Call backed by b for engine backend implementations.
func NewCall(b CallBackend) Call { return Call{b: b} }

// Arg returns the value at position i (KindNil past the last argument).
func (c *Call) Arg(i int) Value { return c.b.Arg(i) }

// Str returns argument i as a string, coercing numbers, or raises
// a type error.
func (c *Call) Str(i int) string { return c.str(i, c.b.Arg(i)) }

// OptStr returns argument i as a string, or def when nil/absent.
func (c *Call) OptStr(i int, def string) string {
	v := c.b.Arg(i)
	if v.k == KindNil {
		return def
	}
	return c.str(i, v)
}

// Num returns argument i as a number or raises a type error.
func (c *Call) Num(i int) float64 {
	v := c.b.Arg(i)
	if v.k != KindNumber {
		c.typeError(i, "number", v.k)
	}
	return v.n
}

// Int returns argument i truncated to int.
func (c *Call) Int(i int) int { return int(c.Num(i)) }

// Bool returns argument i as a boolean or raises a type error.
func (c *Call) Bool(i int) bool {
	v := c.b.Arg(i)
	if v.k != KindBool {
		c.typeError(i, "boolean", v.k)
	}
	return v.b
}

// Table returns a view of the table at position i or raises.
func (c *Call) Table(i int) TableView {
	v := c.b.Arg(i)
	if v.k != KindTable {
		c.typeError(i, "table", v.k)
	}
	return v.t
}

// Payload returns the Go payload of the typed object at position i or
// raises. Method implementations use position 1 (the receiver).
func (c *Call) Payload(i int) any {
	v := c.b.Arg(i)
	if v.k != KindObject {
		c.typeError(i, "object", v.k)
	}
	return v.p
}

// Return sets the call's results. See script.go for accepted types.
// Calling it again replaces previous results.
// An unsupported result type, including a nested Tree value, raises a
// script error when the host function returns.
func (c *Call) Return(vals ...any) { c.b.SetReturn(vals) }

// Errorf returns a script error carrying the script caller's position,
// matching engine error attribution.
func (c *Call) Errorf(format string, args ...any) error {
	return errors.New(c.b.Where() + fmt.Sprintf(format, args...))
}

// str converts argument i, already read as v, to a string or raises.
func (c *Call) str(i int, v Value) string {
	switch v.k {
	case KindString:
		return v.s
	case KindNumber:
		return formatNumber(v.n)
	}
	c.typeError(i, "string", v.k)
	return ""
}

func (c *Call) typeError(i int, want string, got Kind) {
	c.b.Raise(c.b.Where() + fmt.Sprintf("bad argument #%d (%s expected, got %s)", i, want, got))
}
