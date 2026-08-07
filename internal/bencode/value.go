// Package bencode implements decoding and encoding of the bencode
// serialization format defined in BEP 3 (BitTorrent metainfo).
//
// Decoding produces immutable Value trees. Every Value records the byte
// span it was decoded from in the source data, which lets callers hash
// exact original byte ranges (e.g. the info dict for info_hash) without
// re-encoding and losing byte-level fidelity.
//
// Dictionaries are represented as an ordered slice of pairs, not a map,
// because key order is part of the wire format and matters for
// hashing and round-trips.
package bencode

import "strconv"

// Kind identifies the type of a decoded Value.
type Kind uint8

const (
	// KindInvalid marks the zero Value and programmatically built
	// values that never received a Kind. It is the zero constant so
	// the zero Value is never mistaken for a valid string.
	KindInvalid Kind = iota
	// KindString is a byte string.
	KindString
	// KindInt is a signed integer.
	KindInt
	// KindList is an ordered list of values.
	KindList
	// KindDict is an ordered set of key/value pairs. Keys are byte strings.
	KindDict
)

// Pair is a single dictionary entry.
type Pair struct {
	Key   []byte
	Value Value
}

// Value is one decoded bencode value. The zero Value is invalid.
type Value struct {
	Kind Kind

	// Str is the payload for KindString.
	Str []byte
	// Int is the payload for KindInt.
	Int int64
	// List is the payload for KindList.
	List []Value
	// Dict is the payload for KindDict, in wire order.
	Dict []Pair

	// Begin and End delimit the exact source bytes this value was
	// decoded from: source[Begin:End]. Both are zero for values that
	// were constructed programmatically rather than decoded.
	Begin, End int
}

// String returns a human-readable representation of the value, intended
// for debugging and error messages, not for wire output.
func (v Value) String() string {
	switch v.Kind {
	case KindString:
		return strconv.Quote(string(v.Str))
	case KindInt:
		return strconv.FormatInt(v.Int, 10)
	case KindList:
		out := "["
		for i, item := range v.List {
			if i > 0 {
				out += ", "
			}
			out += item.String()
		}
		return out + "]"
	case KindDict:
		out := "{"
		for i, p := range v.Dict {
			if i > 0 {
				out += ", "
			}
			out += strconv.Quote(string(p.Key)) + ": " + p.Value.String()
		}
		return out + "}"
	default:
		return "<invalid>"
	}
}

// Get returns the value stored under key, and whether the key exists.
// Only valid for dictionary values.
func (v Value) Get(key string) (Value, bool) {
	if v.Kind != KindDict {
		return Value{}, false
	}
	for _, p := range v.Dict {
		if string(p.Key) == key {
			return p.Value, true
		}
	}
	return Value{}, false
}

// GetString returns the decoded byte string stored under key, or "" if
// the key is absent or holds a non-string value.
func (v Value) GetString(key string) string {
	if val, ok := v.Get(key); ok && val.Kind == KindString {
		return string(val.Str)
	}
	return ""
}

// GetInt returns the integer stored under key, or 0 if the key is
// absent or holds a non-integer value.
func (v Value) GetInt(key string) int64 {
	if val, ok := v.Get(key); ok && val.Kind == KindInt {
		return val.Int
	}
	return 0
}

// GetDict returns the dictionary stored under key, or nil if the key
// is absent or holds a non-dictionary value.
func (v Value) GetDict(key string) (Value, bool) {
	if val, ok := v.Get(key); ok && val.Kind == KindDict {
		return val, true
	}
	return Value{}, false
}

// GetList returns the list stored under key, or nil if the key is
// absent or holds a non-list value.
func (v Value) GetList(key string) ([]Value, bool) {
	if val, ok := v.Get(key); ok && val.Kind == KindList {
		return val.List, true
	}
	return nil, false
}

// raw returns the source slice this value was decoded from, or nil when
// the value was built programmatically.
func (v Value) raw(source []byte) []byte {
	if v.Begin == 0 && v.End == 0 {
		return nil
	}
	return source[v.Begin:v.End]
}
