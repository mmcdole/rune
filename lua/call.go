package lua

import (
	"math"
	"time"

	"github.com/mmcdole/rune/script"
)

// Helpers for reading script arguments and returning values.

// fail returns nil plus err's message to the script. Primitives use it for
// recoverable runtime failures (not connected, file not found); raising is
// reserved for programmer errors like wrong argument types (c.Str and friends).
func fail(c *script.Call, err error) error {
	c.Return(nil, err.Error())
	return nil
}

// nonEmptyStringArg reads argument 1 as a non-empty string or returns a
// caller-attributed error naming api and argName.
func nonEmptyStringArg(c *script.Call, api, argName string) (string, error) {
	if v := c.Arg(1); v.Kind() == script.KindString && v.Str() != "" {
		return v.Str(), nil
	}
	return "", c.Errorf("%s: %s must be a non-empty string", api, argName)
}

// finiteInt returns v's integer value when v is a finite whole number in [min, max].
func finiteInt(v script.Value, min, max int) (int, bool) {
	if v.Kind() != script.KindNumber {
		return 0, false
	}
	n := v.Num()
	if math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n ||
		n < float64(min) || n > float64(max) {
		return 0, false
	}
	return int(n), true
}

// toDuration converts script number seconds to Go duration.
func toDuration(seconds float64) time.Duration {
	return time.Duration(seconds * float64(time.Second))
}

// anySlice converts strings to the element type script.Tree arrays need.
func anySlice(values []string) []any {
	out := make([]any, len(values))
	for i, v := range values {
		out[i] = v
	}
	return out
}
