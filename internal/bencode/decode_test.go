package bencode

import (
	"bytes"
	"strings"
	"testing"
)

func TestDecodeString(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "4:spam", "spam"},
		{"empty", "0:", ""},
		{"multi digit length", "11:hello world", "hello world"},
		{"unicode bytes", "8:çiğdem", "çiğdem"},
		{"binary bytes", "3:\x00\x01\x02", "\x00\x01\x02"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := Decode([]byte(tt.in))
			if err != nil {
				t.Fatalf("Decode(%q) error: %v", tt.in, err)
			}
			if v.Kind != KindString || string(v.Str) != tt.want {
				t.Fatalf("Decode(%q) = %s, want string %q", tt.in, v, tt.want)
			}
			if v.Begin != 0 || v.End != len(tt.in) {
				t.Fatalf("span = [%d,%d), want [0,%d)", v.Begin, v.End, len(tt.in))
			}
		})
	}
}

func TestDecodeInt(t *testing.T) {
	tests := []struct {
		in   string
		want int64
	}{
		{"i42e", 42},
		{"i0e", 0},
		{"i-42e", -42},
		{"i2147483648e", 2147483648},
		{"i-9223372036854775808e", -9223372036854775808},
	}
	for _, tt := range tests {
		v, err := Decode([]byte(tt.in))
		if err != nil {
			t.Fatalf("Decode(%q) error: %v", tt.in, err)
		}
		if v.Kind != KindInt || v.Int != tt.want {
			t.Fatalf("Decode(%q) = %s, want %d", tt.in, v, tt.want)
		}
	}
}

func TestDecodeContainer(t *testing.T) {
	tests := []struct {
		name string
		in   string
		kind Kind
		len  int
	}{
		{"empty list", "le", KindList, 0},
		{"empty dict", "de", KindDict, 0},
		{"list of strings", "l4:spam4:eggse", KindList, 2},
		{"list of ints", "li1ei2ei3ee", KindList, 3},
		{"nested list", "ll4:spameli42eee", KindList, 2},
		{"dict", "d3:bar4:spam3:fooi42ee", KindDict, 2},
		{"nested dict", "d4:infod3:key5:valueee", KindDict, 1},
		{"unicode key", "d8:çiğdem8:çiğdeme", KindDict, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := Decode([]byte(tt.in))
			if err != nil {
				t.Fatalf("Decode(%q) error: %v", tt.in, err)
			}
			if v.Kind != tt.kind {
				t.Fatalf("Decode(%q).Kind = %v, want %v", tt.in, v.Kind, tt.kind)
			}
			n := len(v.List)
			if v.Kind == KindDict {
				n = len(v.Dict)
			}
			if n != tt.len {
				t.Fatalf("Decode(%q) has %d children, want %d", tt.in, n, tt.len)
			}
		})
	}
}

func TestDecodeDictKeyOrderAndAccess(t *testing.T) {
	v, err := Decode([]byte("d3:bar4:spam3:fooi42e4:listli1ei2eee"))
	if err != nil {
		t.Fatal(err)
	}
	// Wire order preserved.
	if got := string(v.Dict[0].Key); got != "bar" {
		t.Fatalf("first key = %q, want %q", got, "bar")
	}
	if got := string(v.Dict[1].Key); got != "foo" {
		t.Fatalf("second key = %q, want %q", got, "foo")
	}
	// Lookup helpers.
	if got := v.GetString("bar"); got != "spam" {
		t.Fatalf("GetString(bar) = %q, want %q", got, "spam")
	}
	if got := v.GetInt("foo"); got != 42 {
		t.Fatalf("GetInt(foo) = %d, want 42", got)
	}
	if _, ok := v.Get("missing"); ok {
		t.Fatal("Get(missing) should not report found")
	}
	if _, ok := v.GetDict("list"); ok {
		t.Fatal("GetDict(list) should report not-dict")
	}
	if list, ok := v.GetList("list"); !ok || len(list) != 2 {
		t.Fatal("GetList(list) should return the 2-element list")
	}
}

func TestDecodeErrors(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{"bad prefix", "x"},
		{"empty input", ""},
		{"string truncated", "4:sp"},
		{"string missing colon", "4spam"},
		{"string length leading zero", "04:spam"},
		{"string huge length", "999999999999999999999999:spam"},
		{"int missing terminator", "i42"},
		{"int no digits", "ie"},
		{"int leading zero", "i04e"},
		{"int negative zero", "i-0e"},
		{"int leading zero after sign", "i-01e"},
		{"int out of range", "i9223372036854775808e"},
		{"list unterminated", "l4:spam"},
		{"dict unterminated", "d3:key4:val"},
		{"dict key not string", "di42e3:val"},
		{"dict key missing value", "d3:keye"},
		{"dict duplicate key", "d3:key4:val3:key4:val2e"},
		{"trailing garbage", "i1e i2e"},
		{"trailing single byte", "4:spamx"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Decode([]byte(tt.in)); err == nil {
				t.Fatalf("Decode(%q) succeeded, want error", tt.in)
			} else if _, ok := err.(*SyntaxError); !ok {
				t.Fatalf("Decode(%q) error type = %T, want *SyntaxError", tt.in, err)
			}
		})
	}
}

func TestSyntaxErrorOffset(t *testing.T) {
	_, err := Decode([]byte("4:sp"))
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "offset") {
		t.Fatalf("error %q does not mention offset", err)
	}
}

func TestEncodeRoundTrip(t *testing.T) {
	corpus := []string{
		"4:spam",
		"0:",
		"i0e",
		"i-42e",
		"le",
		"de",
		"li1ei2ei3ee",
		"l4:spam4:eggse",
		"d3:bar4:spam3:fooi42ee",
		"d4:infod3:key5:valueee",
		"ll4:spameli42eee",
		"d8:çiğdem8:çiğdeme",
	}
	for _, in := range corpus {
		v, err := Decode([]byte(in))
		if err != nil {
			t.Fatalf("Decode(%q) error: %v", in, err)
		}
		got := Encode(v)
		if !bytes.Equal(got, []byte(in)) {
			t.Errorf("Encode(Decode(%q)) = %q, want %q", in, got, in)
		}
	}
}

func TestSpanExtraction(t *testing.T) {
	// The info dict span must point exactly at the inner dict bytes so
	// callers can hash original bytes.
	src := []byte("d4:infod3:key5:valueee")
	root, err := Decode(src)
	if err != nil {
		t.Fatal(err)
	}
	info, ok := root.GetDict("info")
	if !ok {
		t.Fatal("missing info dict")
	}
	got := src[info.Begin:info.End]
	want := []byte("d3:key5:valuee")
	if !bytes.Equal(got, want) {
		t.Fatalf("info span = %q, want %q", got, want)
	}
}

func TestGetOnNonDictReturnsNotFound(t *testing.T) {
	v, err := Decode([]byte("4:spam"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := v.Get("x"); ok {
		t.Fatal("Get on string should report not found")
	}
}

func TestValueTypesPanicFreeString(t *testing.T) {
	// String() must never panic, including on the zero value.
	var zero Value
	if zero.String() != "<invalid>" {
		t.Fatalf("zero Value.String() = %q", zero.String())
	}
}
