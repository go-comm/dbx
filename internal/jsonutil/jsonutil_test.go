package jsonutil

import (
	"encoding/json"
	"math"
	"testing"
	"unicode/utf8"
)

// corpus covers everything an escaper gets wrong: control bytes, the short
// escapes, HTML characters, U+2028/2029, invalid UTF-8 and astral runes.
var corpus = []string{
	"",
	"plain",
	"a\"b",
	"a\\b",
	"a/b",
	"\x00",
	"\x01\x02\x1f",
	"\x7f",
	"\b\f\n\r\t",
	"<tag>",
	"a&b",
	"你好，世界",
	"\u2028\u2029",
	"emoji 😀 ok",
	"mixed \x00 <b> \"q\" \\ 😀",
	string([]byte{0xff, 0xfe, 'a'}), // invalid UTF-8
	"valid \ufffd replacement",
}

// TestMarshalString_MatchesEncodingJSON pins MarshalString to encoding/json's
// default output byte for byte: the escape path delegates to encoding/json, so
// what this test really catches is a fast path that misclassifies a string the
// standard encoder would rewrite.
func TestMarshalString_MatchesEncodingJSON(t *testing.T) {
	for _, s := range corpus {
		want, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("json.Marshal(%q): %v", s, err)
		}
		got, err := MarshalString(json.Marshal, s)
		if err != nil {
			t.Errorf("MarshalString(%q): %v", s, err)
			continue
		}
		if string(got) != string(want) {
			t.Errorf("MarshalString(%q) = %s, want %s", s, got, want)
		}
		// The output must itself be valid JSON decoding back to s. Invalid
		// UTF-8 cannot round-trip (it becomes \ufffd), so only assert the
		// round trip for valid strings.
		if utf8.ValidString(s) {
			var back string
			if err := json.Unmarshal(got, &back); err != nil {
				t.Errorf("MarshalString(%q) is not valid JSON: %v", s, err)
			} else if back != s {
				t.Errorf("round trip of %q = %q", s, back)
			}
		}
	}
}

// TestUnmarshalString_MatchesEncodingJSON pins the fast path (verbatim when no
// backslash) and the fallback (encoding/json when escapes are present) against
// encoding/json for the same inputs.
func TestUnmarshalString_MatchesEncodingJSON(t *testing.T) {
	for _, s := range corpus {
		in, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("json.Marshal(%q): %v", s, err)
		}
		var want string
		if err := json.Unmarshal(in, &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", in, err)
		}
		got, err := UnmarshalString(json.Unmarshal, in)
		if err != nil {
			t.Errorf("UnmarshalString(%s): %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("UnmarshalString(%s) = %q, want %q", in, got, want)
		}
	}
}

// TestUnmarshalString_Decodes pins the injected decoder's paths that
// encoding/json's marshal output never exercises: surrogate pairs, lone
// surrogates, invalid UTF-8, uppercase hex, and trailing whitespace.
func TestUnmarshalString_Decodes(t *testing.T) {
	cases := []struct{ in, want string }{
		{`"\ud83d\ude00"`, "😀"},    // surrogate pair
		{`"\ud800"`, "\ufffd"},     // lone high surrogate
		{`"\udc00"`, "\ufffd"},     // lone low surrogate
		{`"\ud800x"`, "\ufffdx"},   // high surrogate then non-escape
		{"\"a\xffb\"", "a\ufffdb"}, // invalid UTF-8 in JSON string → U+FFFD (falls back to um)
		{`"AB"`, "AB"},             // plain ASCII with escapes elsewhere
	}
	for _, tc := range cases {
		got, err := UnmarshalString(json.Unmarshal, []byte(tc.in))
		if err != nil {
			t.Errorf("UnmarshalString(%s) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("UnmarshalString(%s) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Uppercase hex must decode like lowercase.
	if got, err := UnmarshalString(json.Unmarshal, []byte(`"\uABCD"`)); err != nil || got != "\uabcd" {
		t.Errorf("uppercase hex = %q, err %v", got, err)
	}

	// Trailing whitespace after the closing quote is allowed.
	if got, err := UnmarshalString(json.Unmarshal, []byte(`"x" `)); err != nil || got != "x" {
		t.Errorf("trailing space = %q, err %v", got, err)
	}
}

// TestUnmarshalString_Errors pins that malformed input errors instead of being
// accepted, matching encoding/json's accept/reject behavior.
func TestUnmarshalString_Errors(t *testing.T) {
	for _, in := range []string{
		"42", `["a"]`, "{", "tru", `"unterminated`, // non-strings and unterminated
		`"\q"`, `"\u12zz"`, `"a"x`, // bad escape, bad hex, trailing data
		"", // empty
	} {
		var want string
		wantErr := json.Unmarshal([]byte(in), &want) != nil
		got, err := UnmarshalString(json.Unmarshal, []byte(in))
		if (err != nil) != wantErr {
			t.Errorf("UnmarshalString(%s) = %q, err %v; standard err: %v", in, got, err, wantErr)
		}
	}
}

func TestMarshalInt64_MatchesEncodingJSON(t *testing.T) {
	ints := []int64{0, 1, -1, 42, -42, 1000000,
		9223372036854775807, -9223372036854775808}
	for _, n := range ints {
		want, err := json.Marshal(n)
		if err != nil {
			t.Fatalf("json.Marshal(%d): %v", n, err)
		}
		got := MarshalInt64(n)
		if string(got) != string(want) {
			t.Errorf("MarshalInt64(%d) = %s, want %s", n, got, want)
		}
	}
}

// TestUnmarshalInt_MatchesEncodingJSON pins UnmarshalInt / UnmarshalInt64 to
// encoding/json for the numbers a JSON encoder can produce, and pins that
// malformed numbers error. ("007" and "+5" are the known accepted-here,
// rejected-there forms; no encoder emits them.)
func TestUnmarshalInt_MatchesEncodingJSON(t *testing.T) {
	int64Corpus := []int64{0, 1, -1, 42, -42, 1000000,
		9223372036854775807, -9223372036854775808}
	for _, n := range int64Corpus {
		in, err := json.Marshal(n)
		if err != nil {
			t.Fatalf("json.Marshal(%d): %v", n, err)
		}
		var want int64
		if err := json.Unmarshal(in, &want); err != nil || want != n {
			t.Fatalf("json.Unmarshal(%s) = %d, err %v", in, want, err)
		}
		got, err := UnmarshalInt64(in)
		if err != nil || got != want {
			t.Errorf("UnmarshalInt64(%s) = %d, err %v; want %d", in, got, err, want)
		}
	}

	// The int variant over the range every Go int can hold.
	intCorpus := []int64{0, 1, -1, 42, -42, 1000000}
	for _, n := range intCorpus {
		in, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		var want int
		if err := json.Unmarshal(in, &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", in, err)
		}
		got, err := UnmarshalInt(in)
		if err != nil || got != want {
			t.Errorf("UnmarshalInt(%s) = %d, err %v; want %d", in, got, err, want)
		}
	}

	// The int32 variant over the whole range a JSON encoder can produce.
	int32Corpus := []int32{0, 1, -1, 42, -42, 2147483647, -2147483648}
	for _, n := range int32Corpus {
		in, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		var want int32
		if err := json.Unmarshal(in, &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", in, err)
		}
		got, err := UnmarshalInt32(in)
		if err != nil || got != want {
			t.Errorf("UnmarshalInt32(%s) = %d, err %v; want %d", in, got, err, want)
		}
		// A number just beyond int32 must error, like the standard decoder.
		if _, err := UnmarshalInt32([]byte("2147483648")); err == nil {
			t.Errorf("UnmarshalInt32(2147483648) should error")
		}
	}

	// Malformed numbers must error on all three, like the standard decoder.
	for _, in := range []string{"x", `"42"`, "1.5", "1e5", "true", ""} {
		var wantInt int
		var want64 int64
		errInt := json.Unmarshal([]byte(in), &wantInt) != nil
		err64 := json.Unmarshal([]byte(in), &want64) != nil
		if _, err := UnmarshalInt([]byte(in)); (err != nil) != errInt {
			t.Errorf("UnmarshalInt(%s) err = %v; standard err = %v", in, err, errInt)
		}
		if _, err := UnmarshalInt64([]byte(in)); (err != nil) != err64 {
			t.Errorf("UnmarshalInt64(%s) err = %v; standard err = %v", in, err, err64)
		}
	}
}

// TestMarshalFloat_MatchesEncodingJSON pins MarshalFloat32 / MarshalFloat64 to
// encoding/json's float encoder byte for byte — including the 'e' format for
// extreme magnitudes (1e-07 style cleanup) — and pins that NaN and Inf error.
func TestMarshalFloat_MatchesEncodingJSON(t *testing.T) {
	f64 := []float64{0, 1.5, -1.5, 100, 123456789.0, 0.000001, -0.000001,
		1e-7, 1e21, 1e22, -1e21}
	for _, f := range f64 {
		want, err := json.Marshal(f)
		if err != nil {
			t.Fatalf("json.Marshal(%v): %v", f, err)
		}
		got, err := MarshalFloat64(f)
		if err != nil {
			t.Fatalf("MarshalFloat64(%v): %v", f, err)
		}
		if string(got) != string(want) {
			t.Errorf("MarshalFloat64(%v) = %s, want %s", f, got, want)
		}
	}

	f32 := []float32{0, 1.5, -1.5, 100, float32(123456789), float32(1e-7),
		float32(1e21), math.MaxFloat32, -math.MaxFloat32}
	for _, f := range f32 {
		want, err := json.Marshal(f)
		if err != nil {
			t.Fatalf("json.Marshal(%v): %v", f, err)
		}
		got, err := MarshalFloat32(f)
		if err != nil {
			t.Fatalf("MarshalFloat32(%v): %v", f, err)
		}
		if string(got) != string(want) {
			t.Errorf("MarshalFloat32(%v) = %s, want %s", f, got, want)
		}
	}

	// NaN and Inf are invalid JSON, like encoding/json they must error.
	for _, f := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := MarshalFloat64(f); err == nil {
			t.Errorf("MarshalFloat64(%v) should error", f)
		}
	}
	for _, f := range []float32{float32(math.NaN()), float32(math.Inf(1))} {
		if _, err := MarshalFloat32(f); err == nil {
			t.Errorf("MarshalFloat32(%v) should error", f)
		}
	}
}

// TestUnmarshalFloat pins UnmarshalFloat32 / UnmarshalFloat64 to
// encoding/json for the numbers a JSON encoder can produce, and that
// malformed numbers error. ("NaN" and "Inf" are read here but rejected by
// the standard decoder; no encoder emits them.)
func TestUnmarshalFloat(t *testing.T) {
	for _, f := range []float64{0, 1.5, -1.5, 100, 1e-7, 1e21} {
		in, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		var want float64
		if err := json.Unmarshal(in, &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", in, err)
		}
		got, err := UnmarshalFloat64(in)
		if err != nil || got != want {
			t.Errorf("UnmarshalFloat64(%s) = %v, err %v; want %v", in, got, err, want)
		}
	}

	for _, f := range []float32{0, 1.5, float32(1e21), math.MaxFloat32} {
		in, err := json.Marshal(f)
		if err != nil {
			t.Fatal(err)
		}
		var want float32
		if err := json.Unmarshal(in, &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", in, err)
		}
		got, err := UnmarshalFloat32(in)
		if err != nil || got != want {
			t.Errorf("UnmarshalFloat32(%s) = %v, err %v; want %v", in, got, err, want)
		}
	}

	for _, in := range []string{"x", `"1.5"`, "1.2.3", ""} {
		var want64 float64
		var want32 float32
		err64 := json.Unmarshal([]byte(in), &want64) != nil
		err32 := json.Unmarshal([]byte(in), &want32) != nil
		if _, err := UnmarshalFloat64([]byte(in)); (err != nil) != err64 {
			t.Errorf("UnmarshalFloat64(%s) err = %v; standard err = %v", in, err, err64)
		}
		if _, err := UnmarshalFloat32([]byte(in)); (err != nil) != err32 {
			t.Errorf("UnmarshalFloat32(%s) err = %v; standard err = %v", in, err, err32)
		}
	}
}

func TestIsNull(t *testing.T) {
	// IsNull tolerates surrounding whitespace, so " null " is null too.
	for _, in := range []string{"null", " null ", "\nnull\t"} {
		if !IsNull([]byte(in)) {
			t.Errorf("IsNull(%q) = false; want true", in)
		}
	}
	for _, in := range []string{"", "nul", "nulll", `"null"`, "0", "true", "NULL"} {
		if IsNull([]byte(in)) {
			t.Errorf("IsNull(%q) = true; want false", in)
		}
	}
}

func BenchmarkMarshalString(b *testing.B) {
	values := []string{"user@example.com", "a<b>&c", "plain ascii value"}
	b.Run("fast", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = MarshalString(json.Marshal, values[0])
		}
	})
	b.Run("fast:json.Marshal", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = json.Marshal(values[0])
		}
	})
	b.Run("escape", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = MarshalString(json.Marshal, values[1])
		}
	})
}

func BenchmarkMarshalInt64(b *testing.B) {
	ints := []int64{0, 42, -42, 9223372036854775807, -9223372036854775808}
	b.Run("strconv", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = MarshalInt64(ints[i%len(ints)])
		}
	})
	b.Run("json.Marshal", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = json.Marshal(ints[i%len(ints)])
		}
	})
}

func BenchmarkUnmarshalInt(b *testing.B) {
	data := []byte("42")
	b.Run("strconv", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = UnmarshalInt(data)
		}
	})
	b.Run("json.Unmarshal", func(b *testing.B) {
		var v int
		for i := 0; i < b.N; i++ {
			_ = json.Unmarshal(data, &v)
		}
	})
}

func BenchmarkUnmarshalString(b *testing.B) {
	data := []byte(`"user@example.com"`)
	b.Run("fast", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = UnmarshalString(json.Unmarshal, data)
		}
	})
	b.Run("fast:json.Unmarshal", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var s string
			_ = json.Unmarshal(data, &s)
		}
	})
	b.Run("escape", func(b *testing.B) {
		esc := []byte(`"a\/b\\c"`)
		for i := 0; i < b.N; i++ {
			_, _ = UnmarshalString(json.Unmarshal, esc)
		}
	})
}
