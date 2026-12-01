package lua

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mmcdole/rune/script"
)

const (
	jsonMaxDepth   = 64
	jsonMaxBytes   = 5 << 20
	jsonMaxNodes   = 100000
	jsonMaxInteger = 1<<53 - 1
)

// jsonNull is the unique payload type of rune.json.null.
type jsonNull struct{}

type jsonPolicy struct {
	strict                       bool
	maxDepth, maxBytes, maxNodes int
}

// The rune.json API uses strictJSON, which rejects invalid Unicode, duplicate
// object keys, and integers Lua cannot represent safely, and limits input size,
// depth, and node count. Storage reads use compatibleJSON so existing saved
// values continue to decode. Storage writes and GMCP use boundedJSON so
// server-controlled nesting is bounded during decoding and encoding without
// enforcing rune.json's strict rules.
var strictJSON = jsonPolicy{strict: true, maxDepth: jsonMaxDepth, maxBytes: jsonMaxBytes, maxNodes: jsonMaxNodes}
var compatibleJSON = jsonPolicy{}
var boundedJSON = jsonPolicy{maxDepth: jsonMaxDepth}

func (e *Engine) registerJSONFuncs() {
	e.vm.RegisterType("JSONNull", nil)
	e.vm.RegisterModule("rune._json", map[string]script.GoFunc{
		"encode": func(c *script.Call) error {
			text, err := encodeJSONValue(c.Arg(1), c.Arg(2).Table(), strictJSON)
			if err != nil {
				return fail(c, err)
			}
			c.Return(text)
			return nil
		},
		"decode": func(c *script.Call) error {
			value, err := decodeJSON(c.Str(1), strictJSON)
			if err != nil {
				return fail(c, err)
			}
			c.Return(script.Tree{V: packJSON(value)})
			return nil
		},
	}, map[string]any{
		"null": script.Obj{Type: "JSONNull", Payload: jsonNull{}},
	})
}

// ---------------------------------------------------------------------------
// Encode
// ---------------------------------------------------------------------------

func encodeJSONValue(v script.Value, kinds script.TableView, policy jsonPolicy) (string, error) {
	w := jsonWriter{
		seen:   make(map[uintptr]bool),
		kinds:  kinds,
		policy: policy,
	}
	if err := w.writeValue(v, 0, "$"); err != nil {
		return "", err
	}
	return w.String(), nil
}

// jsonWriter encodes script.Values straight to JSON in a single pass, using
// encoding/json for string escaping and number formatting. It checks limits
// as it goes, so large inputs fail before building the full output string.
type jsonWriter struct {
	strings.Builder
	nodes  int
	seen   map[uintptr]bool
	kinds  script.TableView // optional weak-key table mapping tables -> "array"|"object"
	policy jsonPolicy
}

func (w *jsonWriter) writeValue(v script.Value, depth int, path string) error {
	w.nodes++
	if w.policy.maxNodes > 0 && w.nodes > w.policy.maxNodes {
		return fmt.Errorf("%s: JSON exceeds %d values", path, w.policy.maxNodes)
	}
	switch v.Kind() {
	case script.KindNil:
		return w.appendAt(path, "null")
	case script.KindObject:
		if w.policy.strict {
			if _, ok := v.Payload().(jsonNull); ok {
				return w.appendAt(path, "null")
			}
		}
		return fmt.Errorf("%s: cannot encode %s", path, v.Kind())
	case script.KindBool:
		if v.Bool() {
			return w.appendAt(path, "true")
		}
		return w.appendAt(path, "false")
	case script.KindString:
		if err := w.quoted(v.Str()); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	case script.KindNumber:
		n := v.Num()
		if w.policy.strict {
			if err := validJSONNumber(n); err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
		}
		b, err := json.Marshal(n)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return w.appendAt(path, string(b))
	case script.KindTable:
		return w.writeTable(v.Table(), depth, path)
	default:
		return fmt.Errorf("%s: cannot encode %s", path, v.Kind())
	}
}

func (w *jsonWriter) writeTable(t script.TableView, depth int, path string) error {
	if w.policy.maxDepth > 0 && depth >= w.policy.maxDepth {
		return fmt.Errorf("%s: JSON exceeds %d container levels", path, w.policy.maxDepth)
	}
	id := t.ID()
	if w.seen[id] {
		return fmt.Errorf("%s: reference cycle", path)
	}
	w.seen[id] = true
	defer delete(w.seen, id)

	type field struct {
		key string
		val script.Value
	}
	count, numeric, highest := 0, 0, 0
	var fields []field
	var walkErr error
	t.Each(func(k, child script.Value) bool {
		count++
		if w.policy.maxNodes > 0 && count > w.policy.maxNodes {
			walkErr = fmt.Errorf("%s: JSON exceeds %d values", path, w.policy.maxNodes)
			return false
		}
		switch k.Kind() {
		case script.KindNumber:
			f := k.Num()
			if f >= 1 && !math.IsInf(f, 0) && math.Trunc(f) == f && f <= float64(jsonMaxInteger) {
				numeric++
				if int(f) > highest {
					highest = int(f)
				}
			} else {
				walkErr = fmt.Errorf("%s: keys must be strings or positive integers", path)
				return false
			}
		case script.KindString:
			fields = append(fields, field{key: k.Str(), val: child})
		default:
			walkErr = fmt.Errorf("%s: keys must be strings or positive integers", path)
			return false
		}
		return true
	})
	if walkErr != nil {
		return walkErr
	}

	shape := ""
	if w.kinds != nil {
		shape = w.kinds.Lookup(t).Str()
	}
	if shape == "" {
		if numeric > 0 {
			shape = "array"
		} else {
			shape = "object"
		}
	}
	if (shape == "array" && (numeric != count || highest != count)) ||
		(shape == "object" && numeric != 0) {
		return fmt.Errorf("%s: mixed keys, sparse array, or keys incompatible with %s", path, shape)
	}

	if shape == "array" {
		if err := w.appendAt(path, "["); err != nil {
			return err
		}
		for i := 1; i <= count; i++ {
			if i > 1 {
				if err := w.appendAt(path, ","); err != nil {
					return err
				}
			}
			if err := w.writeValue(t.Index(i), depth+1, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		return w.appendAt(path, "]")
	}

	if err := w.appendAt(path, "{"); err != nil {
		return err
	}
	sort.Slice(fields, func(i, j int) bool { return fields[i].key < fields[j].key })
	for i, f := range fields {
		if i > 0 {
			if err := w.appendAt(path, ","); err != nil {
				return err
			}
		}
		if err := w.quoted(f.key); err != nil {
			return fmt.Errorf("%s: object key: %w", path, err)
		}
		if err := w.appendAt(path, ":"); err != nil {
			return err
		}
		if err := w.writeValue(f.val, depth+1, fmt.Sprintf("%s[%q]", path, f.key)); err != nil {
			return err
		}
	}
	return w.appendAt(path, "}")
}

func (w *jsonWriter) quoted(s string) error {
	if w.policy.maxBytes > 0 && len(s)+2 > w.policy.maxBytes-w.Len() {
		return fmt.Errorf("JSON exceeds 5 MiB")
	}
	if !utf8.ValidString(s) {
		if w.policy.strict {
			return fmt.Errorf("invalid UTF-8 string")
		}
		// Replace each invalid byte with U+FFFD ourselves: encoding/json
		// writes it as a � escape in Go 1.26 and literally in 1.27.
		s = strings.Map(func(r rune) rune { return r }, s)
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return w.append(string(b))
}

func (w *jsonWriter) appendAt(path, s string) error {
	if err := w.append(s); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func (w *jsonWriter) append(s string) error {
	if w.policy.maxBytes > 0 && len(s) > w.policy.maxBytes-w.Len() {
		return fmt.Errorf("JSON exceeds 5 MiB")
	}
	w.WriteString(s)
	return nil
}

// ---------------------------------------------------------------------------
// Decode
// ---------------------------------------------------------------------------

func decodeJSON(text string, policy jsonPolicy) (any, error) {
	if policy.maxBytes > 0 && len(text) > policy.maxBytes {
		return nil, fmt.Errorf("JSON exceeds 5 MiB")
	}
	if policy.strict && !utf8.ValidString(text) {
		return nil, fmt.Errorf("invalid UTF-8 JSON")
	}
	if policy.strict {
		if err := validateJSONSurrogates(text); err != nil {
			return nil, err
		}
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	nodes := 0
	value, err := readJSONValue(d, 0, &nodes, policy)
	if err != nil {
		return nil, fmt.Errorf("JSON near byte %d: %w", d.InputOffset(), err)
	}
	if _, err := d.Token(); err != io.EOF {
		if err == nil {
			err = fmt.Errorf("unexpected trailing value")
		}
		return nil, fmt.Errorf("JSON near byte %d: %w", d.InputOffset(), err)
	}
	return value, nil
}

// A Unicode escape such as \uD800 must be followed by its matching low
// surrogate. Go's JSON parser replaces an unmatched surrogate with the
// replacement character (U+FFFD). Check these escapes first so rune.json can
// report malformed input instead of silently changing it. The standard
// decoder checks the rest of the JSON syntax.
func validateJSONSurrogates(text string) error {
	inString := false
	hex4 := func(s string) (uint64, bool) { n, err := strconv.ParseUint(s, 16, 16); return n, err == nil }
	for i := 0; i < len(text); i++ {
		if text[i] == '"' {
			inString = !inString
			continue
		}
		if !inString || text[i] != '\\' {
			continue
		}
		i++
		if i >= len(text) {
			break
		}
		if text[i] != 'u' || i+4 >= len(text) {
			continue
		}
		n, ok := hex4(text[i+1 : i+5])
		if !ok {
			continue
		}
		if n >= 0xDC00 && n <= 0xDFFF {
			return fmt.Errorf("unpaired Unicode surrogate at byte %d", i)
		}
		if n >= 0xD800 && n <= 0xDBFF {
			if i+10 >= len(text) || text[i+5:i+7] != `\u` {
				return fmt.Errorf("unpaired Unicode surrogate at byte %d", i)
			}
			low, ok := hex4(text[i+7 : i+11])
			if !ok || low < 0xDC00 || low > 0xDFFF {
				return fmt.Errorf("unpaired Unicode surrogate at byte %d", i)
			}
			i += 6
		}
		i += 4
	}
	return nil
}

// readJSONValue parses one value into Go maps, slices, and scalar values.
// It leaves JSON null as Go nil. The caller decides how to present those
// values to Lua: rune.json preserves null and array/object types, while the
// existing storage and GMCP APIs use nil and ordinary tables.
func readJSONValue(d *json.Decoder, depth int, nodes *int, policy jsonPolicy) (any, error) {
	*nodes++
	if policy.maxNodes > 0 && *nodes > policy.maxNodes {
		return nil, fmt.Errorf("JSON exceeds %d values", policy.maxNodes)
	}
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	switch v := token.(type) {
	case nil:
		return nil, nil
	case string, bool:
		return v, nil
	case json.Number:
		n, err := strconv.ParseFloat(string(v), 64)
		if err != nil {
			return nil, fmt.Errorf("number outside Lua's range")
		}
		if policy.strict {
			if err := validJSONNumber(n); err != nil {
				return nil, err
			}
		}
		return n, nil
	case json.Delim:
		if policy.maxDepth > 0 && depth >= policy.maxDepth {
			return nil, fmt.Errorf("JSON exceeds %d container levels", policy.maxDepth)
		}
		if v == '[' {
			values := []any{}
			for d.More() {
				child, err := readJSONValue(d, depth+1, nodes, policy)
				if err != nil {
					return nil, err
				}
				values = append(values, child)
			}
			if _, err := d.Token(); err != nil {
				return nil, err
			}
			return values, nil
		}
		if v == '{' {
			values := map[string]any{}
			for d.More() {
				key, err := d.Token()
				if err != nil {
					return nil, err
				}
				name, ok := key.(string)
				if !ok {
					return nil, fmt.Errorf("object key must be a string")
				}
				if _, exists := values[name]; exists && policy.strict {
					return nil, fmt.Errorf("duplicate object key %q", name)
				}
				child, err := readJSONValue(d, depth+1, nodes, policy)
				if err != nil {
					return nil, err
				}
				values[name] = child
			}
			if _, err := d.Token(); err != nil {
				return nil, err
			}
			return values, nil
		}
	}
	return nil, fmt.Errorf("unexpected token %v", token)
}

// packJSON prepares decoded JSON for Lua. The usual Go-to-Lua conversion
// turns nil into Lua nil, losing null table entries, and turns both empty
// arrays and empty objects into {}. Wrappers such as {"array", items} and
// {"null"} preserve those distinctions until json.lua restores the values.
// This function modifies the supplied maps and slices, which belong to this
// decode call and are not shared with other callers.
func packJSON(value any) any {
	switch v := value.(type) {
	case nil:
		return []any{"null"}
	case []any:
		for i, child := range v {
			v[i] = packJSON(child)
		}
		return []any{"array", v}
	case map[string]any:
		for key, child := range v {
			v[key] = packJSON(child)
		}
		return []any{"object", v}
	default:
		return value
	}
}

func validJSONNumber(n float64) error {
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return fmt.Errorf("non-finite number")
	}
	if math.Trunc(n) == n && math.Abs(n) > jsonMaxInteger {
		return fmt.Errorf("integer outside the safe range -(2^53-1)..(2^53-1); use a string for large IDs")
	}
	return nil
}
