package lua

import (
	"fmt"

	"github.com/mmcdole/rune/script"
)

// Temporary helpers that keep the pre-distill call sites on the new script
// API: materialized call results and DecodeTree, both formerly in script.
// The lua package rewrite replaces them.

// callResult is a materialized call result. Only scalar kinds carry data.
type callResult struct {
	Kind script.Kind
	Bool bool
	Num  float64
	Str  string
	text string // tostring rendering
}

// String renders the result with tostring semantics.
func (r callResult) String() string { return r.text }

// False reports an explicit boolean false.
func (r callResult) False() bool { return r.Kind == script.KindBool && !r.Bool }

func (e *Engine) callModule(module, fn string, nret int, args ...any) ([]callResult, bool, error) {
	return callModule(e.vm, module, fn, nret, args...)
}

func callModule(vm script.Engine, module, fn string, nret int, args ...any) ([]callResult, bool, error) {
	var out []callResult
	found, err := vm.CallModule(module, fn, nret, args, func(vals []script.Value) error {
		for _, v := range vals {
			r := callResult{Kind: v.Kind(), text: v.String()}
			switch v.Kind() {
			case script.KindBool:
				r.Bool = v.Bool()
			case script.KindNumber:
				r.Num = v.Num()
			case script.KindString:
				r.Str = v.Str()
			}
			out = append(out, r)
		}
		return nil
	})
	for len(out) < nret {
		out = append(out, callResult{Kind: script.KindNil, text: "nil"})
	}
	return out, found, err
}

// decodeTreeValue converts a table (and nested tables) into Go trees:
// sequences with keys exactly 1..n become []any, all-string-keyed
// tables become map[string]any, empty tables become empty maps.
// Mixed keys, holes, non-scalar leaves, cycles, or nesting beyond
// maxDepth are errors. Shared policy: identical on every backend.
func decodeTreeValue(v script.Value, maxDepth int) (any, error) {
	return decodeTree(v, map[uintptr]bool{}, maxDepth, 0)
}

func decodeTree(v script.Value, seen map[uintptr]bool, maxDepth, depth int) (any, error) {
	if depth > maxDepth {
		return nil, fmt.Errorf("value nested deeper than %d levels", maxDepth)
	}
	switch v.Kind() {
	case script.KindNil:
		return nil, nil
	case script.KindBool:
		return v.Bool(), nil
	case script.KindNumber:
		return v.Num(), nil
	case script.KindString:
		return v.Str(), nil
	case script.KindTable:
		t := v.Table()
		if seen[t.ID()] {
			return nil, fmt.Errorf("value contains a reference cycle")
		}
		seen[t.ID()] = true
		defer delete(seen, t.ID())
		n := t.Len()
		numeric, total := 0, 0
		numOK := true
		var strKeys []string
		var strVals []script.Value
		var walkErr error
		t.Each(func(k, val script.Value) bool {
			total++
			switch k.Kind() {
			case script.KindNumber:
				f := k.Num()
				if f != float64(int64(f)) || f < 1 || f > float64(n) {
					numOK = false
				}
				numeric++
			case script.KindString:
				strKeys = append(strKeys, k.Str())
				strVals = append(strVals, val)
			default:
				walkErr = fmt.Errorf("cannot store table key of type %s", k.Kind())
				return false
			}
			return true
		})
		if walkErr != nil {
			return nil, walkErr
		}
		if total == 0 {
			return map[string]any{}, nil
		}
		if numeric == total && numOK && numeric == n {
			arr := make([]any, n)
			for i := 1; i <= n; i++ {
				gv, err := decodeTree(t.Index(i), seen, maxDepth, depth+1)
				if err != nil {
					return nil, err
				}
				arr[i-1] = gv
			}
			return arr, nil
		}
		if numeric > 0 {
			return nil, fmt.Errorf("table mixes array and string keys (or the array has holes)")
		}
		obj := make(map[string]any, total)
		for i, k := range strKeys {
			gv, err := decodeTree(strVals[i], seen, maxDepth, depth+1)
			if err != nil {
				return nil, err
			}
			obj[k] = gv
		}
		return obj, nil
	default:
		return nil, fmt.Errorf("cannot store a %s", v.Kind())
	}
}
