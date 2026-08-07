package bencode

import (
	"bytes"
	"fmt"
	"strconv"
)

// SyntaxError describes a malformed bencode stream. Off is the byte
// offset in the source data where decoding failed.
type SyntaxError struct {
	Off int
	Msg string
}

func (e *SyntaxError) Error() string {
	return fmt.Sprintf("bencode: syntax error at offset %d: %s", e.Off, e.Msg)
}

// Decode parses exactly one bencode value from data. It returns an
// error if the stream is malformed or if data contains trailing bytes
// after the value, which would indicate truncated or concatenated
// input.
func Decode(data []byte) (Value, error) {
	v, err := decodeValue(data, 0)
	if err != nil {
		return Value{}, err
	}
	if v.End != len(data) {
		return Value{}, &SyntaxError{
			Off: v.End,
			Msg: fmt.Sprintf("%d trailing byte(s) after value", len(data)-v.End),
		}
	}
	return v, nil
}

// decodeValue dispatches on the type prefix at offset off.
func decodeValue(data []byte, off int) (Value, error) {
	if off >= len(data) {
		return Value{}, &SyntaxError{Off: off, Msg: "unexpected end of input"}
	}
	switch c := data[off]; {
	case c >= '0' && c <= '9':
		return decodeString(data, off)
	case c == 'i':
		return decodeInt(data, off)
	case c == 'l':
		return decodeList(data, off)
	case c == 'd':
		return decodeDict(data, off)
	default:
		return Value{}, &SyntaxError{Off: off, Msg: fmt.Sprintf("invalid type prefix %q", c)}
	}
}

// decodeString parses "<len>:<bytes>". Leading zeroes in the length are
// rejected per the BEP 3 spec ("01:" is invalid).
func decodeString(data []byte, off int) (Value, error) {
	colon := bytes.IndexByte(data[off:], ':')
	if colon < 0 {
		return Value{}, &SyntaxError{Off: off, Msg: "string length not terminated by ':'"}
	}
	lenStart := off
	lenEnd := off + colon
	if lenEnd == lenStart {
		return Value{}, &SyntaxError{Off: off, Msg: "empty string length"}
	}
	if data[lenStart] == '0' && lenEnd > lenStart+1 {
		return Value{}, &SyntaxError{Off: lenStart, Msg: "leading zero in string length"}
	}
	n, err := strconv.ParseInt(string(data[lenStart:lenEnd]), 10, 64)
	if err != nil || n < 0 {
		return Value{}, &SyntaxError{Off: lenStart, Msg: fmt.Sprintf("invalid string length %q", data[lenStart:lenEnd])}
	}
	payloadStart := lenEnd + 1
	if payloadStart+int(n) > len(data) {
		return Value{}, &SyntaxError{
			Off: payloadStart,
			Msg: fmt.Sprintf("string of length %d exceeds remaining input (%d bytes)", n, len(data)-payloadStart),
		}
	}
	end := payloadStart + int(n)
	return Value{
		Kind:  KindString,
		Str:   data[payloadStart:end],
		Begin: off,
		End:   end,
	}, nil
}

// decodeInt parses "i<digits>e". Leading zeroes, negative zero, and
// missing terminators are rejected.
func decodeInt(data []byte, off int) (Value, error) {
	i := off + 1
	start := i
	if i < len(data) && data[i] == '-' {
		i++
	}
	if i >= len(data) {
		return Value{}, &SyntaxError{Off: off, Msg: "truncated integer"}
	}
	digitsStart := i
	for i < len(data) && data[i] >= '0' && data[i] <= '9' {
		i++
	}
	if i == digitsStart {
		return Value{}, &SyntaxError{Off: i, Msg: "integer has no digits"}
	}
	if data[digitsStart] == '0' && i > digitsStart+1 {
		return Value{}, &SyntaxError{Off: digitsStart, Msg: "leading zero in integer"}
	}
	if start != digitsStart && i == digitsStart+1 && data[digitsStart] == '0' {
		return Value{}, &SyntaxError{Off: start, Msg: "negative zero is not a valid integer"}
	}
	if i >= len(data) || data[i] != 'e' {
		return Value{}, &SyntaxError{Off: i, Msg: "integer not terminated by 'e'"}
	}
	n, err := strconv.ParseInt(string(data[start:i]), 10, 64)
	if err != nil {
		return Value{}, &SyntaxError{Off: start, Msg: fmt.Sprintf("integer %q out of range", data[start:i])}
	}
	return Value{
		Kind:  KindInt,
		Int:   n,
		Begin: off,
		End:   i + 1,
	}, nil
}

// decodeList parses "l<values>e".
func decodeList(data []byte, off int) (Value, error) {
	i := off + 1
	var items []Value
	for {
		if i >= len(data) {
			return Value{}, &SyntaxError{Off: off, Msg: "list not terminated by 'e'"}
		}
		if data[i] == 'e' {
			return Value{Kind: KindList, List: items, Begin: off, End: i + 1}, nil
		}
		item, err := decodeValue(data, i)
		if err != nil {
			return Value{}, err
		}
		items = append(items, item)
		i = item.End
	}
}

// decodeDict parses "d<key><value>...e". Keys must be byte strings and
// must not repeat.
func decodeDict(data []byte, off int) (Value, error) {
	i := off + 1
	var pairs []Pair
	for {
		if i >= len(data) {
			return Value{}, &SyntaxError{Off: off, Msg: "dict not terminated by 'e'"}
		}
		if data[i] == 'e' {
			return Value{Kind: KindDict, Dict: pairs, Begin: off, End: i + 1}, nil
		}
		key, err := decodeString(data, i)
		if err != nil {
			return Value{}, err
		}
		for _, p := range pairs {
			if bytes.Equal(p.Key, key.Str) {
				return Value{}, &SyntaxError{Off: key.Begin, Msg: fmt.Sprintf("duplicate dict key %q", key.Str)}
			}
		}
		val, err := decodeValue(data, key.End)
		if err != nil {
			return Value{}, err
		}
		pairs = append(pairs, Pair{Key: key.Str, Value: val})
		i = val.End
	}
}
