package script

import "strconv"

// Value is a call-scoped script value. Scalars are carried inline;
// composite kinds reference backend storage that dies with the call.
// Values are not comparable; use Kind and accessors.
type Value struct {
	k Kind
	b bool
	n float64
	s string
	t TableView
	p any
}

// Constructors for backend implementations.
func NilValue() Value              { return Value{k: KindNil} }
func BoolValue(b bool) Value       { return Value{k: KindBool, b: b} }
func NumberValue(n float64) Value  { return Value{k: KindNumber, n: n} }
func StringValue(s string) Value   { return Value{k: KindString, s: s} }
func TableValue(t TableView) Value { return Value{k: KindTable, t: t} }
func ObjectValue(p any) Value      { return Value{k: KindObject, p: p} }
func OpaqueValue(k Kind) Value     { return Value{k: k} }

func (v Value) Kind() Kind { return v.k }

func (v Value) IsNil() bool  { return v.k == KindNil }
func (v Value) Bool() bool   { return v.k == KindBool && v.b }
func (v Value) False() bool  { return v.k == KindBool && !v.b }
func (v Value) Num() float64 { return v.n }

// Str returns the string form of a string or number, else "".
// (Mirrors LVAsString: no raising, for optional-field reads.)
func (v Value) Str() string {
	switch v.k {
	case KindString:
		return v.s
	case KindNumber:
		return formatNumber(v.n)
	}
	return ""
}

// String renders the value like the engine would (tostring semantics
// for scalars).
func (v Value) String() string {
	switch v.k {
	case KindString:
		return v.s
	case KindNumber:
		return formatNumber(v.n)
	case KindBool:
		if v.b {
			return "true"
		}
		return "false"
	case KindNil:
		return "nil"
	default:
		return v.k.String()
	}
}

// Truthy follows script truthiness: everything but nil and false.
func (v Value) Truthy() bool {
	switch v.k {
	case KindNil:
		return false
	case KindBool:
		return v.b
	}
	return true
}

// Payload returns the Go payload of a typed object, or nil if v is not an object.
func (v Value) Payload() any {
	if v.k != KindObject {
		return nil
	}
	return v.p
}

// Table returns the table view, or nil if the value is not a table.
func (v Value) Table() TableView {
	if v.k != KindTable {
		return nil
	}
	return v.t
}

// TableView is read access to a script table, valid within the call
// scope that produced it.
type TableView interface {
	// Len is the sequence length (Lua # semantics).
	Len() int
	// Field reads t[name] (raw access).
	Field(name string) Value
	// Index reads t[i] (raw access, 1-based).
	Index(i int) Value
	// Lookup reads t[key] (raw access) where key is a table in the same call scope.
	Lookup(key TableView) Value
	// Each visits every pair in engine iteration order until fn
	// returns false. Views passed to fn are scoped like all values.
	Each(fn func(k, v Value) bool)
	// Id is a stable identity for the underlying table within this
	// call scope, for cycle detection. Never compare views; compare Ids.
	Id() uintptr
}

func formatNumber(f float64) string {
	if f == float64(int64(f)) {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}
