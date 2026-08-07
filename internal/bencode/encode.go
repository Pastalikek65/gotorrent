package bencode

import "strconv"

// Encode serializes v to bencode bytes. Values built by Decode are
// re-encoded byte-for-byte identically (round-trip safe), because
// dictionary order is preserved.
func Encode(v Value) []byte {
	var buf []byte
	return appendValue(buf, v)
}

func appendValue(buf []byte, v Value) []byte {
	switch v.Kind {
	case KindString:
		buf = strconv.AppendInt(buf, int64(len(v.Str)), 10)
		buf = append(buf, ':')
		return append(buf, v.Str...)
	case KindInt:
		buf = append(buf, 'i')
		buf = strconv.AppendInt(buf, v.Int, 10)
		return append(buf, 'e')
	case KindList:
		buf = append(buf, 'l')
		for _, item := range v.List {
			buf = appendValue(buf, item)
		}
		return append(buf, 'e')
	case KindDict:
		buf = append(buf, 'd')
		for _, p := range v.Dict {
			buf = strconv.AppendInt(buf, int64(len(p.Key)), 10)
			buf = append(buf, ':')
			buf = append(buf, p.Key...)
			buf = appendValue(buf, p.Value)
		}
		return append(buf, 'e')
	default:
		return buf
	}
}
