package canonical

import "testing"

func TestSortsKeysByUTF16(t *testing.T) {
	got, err := CanonicalJSON(map[string]any{"b": 1, "a": 2, "c": 3})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"a":2,"b":1,"c":3}` {
		t.Fatalf("got %s", got)
	}
}

func TestStringEscaping(t *testing.T) {
	got, err := CanonicalJSON("a\"b\\c\nd\u0001")
	if err != nil {
		t.Fatal(err)
	}
	if want := `"a\"b\\c\nd\u0001"`; string(got) != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

// TestESNumberFormatting locks the RFC 8785 §3.2.2.3 number rules that Go and
// TypeScript must agree on: plain decimal within range, exponent form outside it.
func TestESNumberFormatting(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{0.00001, "0.00001"},
		{1e21, "1e+21"},
		{1e20, "100000000000000000000"},
		{1e-7, "1e-7"},
		{123.456, "123.456"},
		{-0.000001, "-0.000001"},
		{0, "0"},
	}
	for _, tc := range cases {
		got, err := CanonicalJSON(tc.in)
		if err != nil {
			t.Fatalf("%v: %v", tc.in, err)
		}
		if string(got) != tc.want {
			t.Fatalf("%v: got %s want %s", tc.in, got, tc.want)
		}
	}
}

func TestNFC(t *testing.T) {
	if NormalizeString("cafe\u0301") != NormalizeString("caf\u00e9") {
		t.Fatal("NFC-equivalent strings must normalize identically")
	}
}

func TestHashStable(t *testing.T) {
	a, _ := Hash(map[string]any{"x": 1, "y": 2})
	b, _ := Hash(map[string]any{"y": 2, "x": 1})
	if a != b || a == "" {
		t.Fatalf("key order must not change hash: %s vs %s", a, b)
	}
}