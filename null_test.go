package dbx

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// nullModel exercises the Null* types on both the read and write paths.
type nullModel struct {
	ID     string     `db:"id,primary"`
	Detail NullString `db:"detail"`
	At     NullTime   `db:"at"`
	Count  NullInt64  `db:"count"`
}

func (n nullModel) PrimaryKey() string { return "id" }
func (n nullModel) TableName() string  { return "null_model" }

func TestNullString_Scan(t *testing.T) {
	var n NullString
	if err := n.Scan(nil); err != nil || n.Valid || n.String != "" {
		t.Fatalf("Scan(nil) = %+v, err %v; want invalid empty", n, err)
	}
	if err := n.Scan("x"); err != nil || !n.Valid || n.String != "x" {
		t.Fatalf("Scan(string) = %+v, err %v", n, err)
	}
	if err := n.Scan([]byte("y")); err != nil || n.String != "y" {
		t.Fatalf("Scan([]byte) = %+v, err %v", n, err)
	}
	if err := n.Scan(42); err == nil {
		t.Errorf("Scan(int) should fail, got nil error")
	}
}

func TestNullInt64_Scan(t *testing.T) {
	var n NullInt64
	if err := n.Scan(nil); err != nil || n.Valid {
		t.Fatalf("Scan(nil) = %+v, err %v", n, err)
	}
	for _, tc := range []struct {
		in   interface{}
		want int64
	}{
		{int(7), 7},
		{int64(8), 8},
		{float64(9.9), 9}, // truncated like database/sql
		{[]byte("10"), 10},
		{"11", 11},
	} {
		if err := n.Scan(tc.in); err != nil || !n.Valid || n.Int64 != tc.want {
			t.Errorf("Scan(%v) = %+v, err %v", tc.in, n, err)
		}
	}
	if err := n.Scan(true); err == nil {
		t.Errorf("Scan(bool) should fail, got nil error")
	}
	if err := n.Scan("abc"); err == nil {
		t.Errorf("Scan(\"abc\") should fail, got nil error")
	}
}

func TestNullInt32_Scan(t *testing.T) {
	var n NullInt32
	if err := n.Scan(nil); err != nil || n.Valid {
		t.Fatalf("Scan(nil) = %+v, err %v", n, err)
	}
	for _, tc := range []struct {
		in   interface{}
		want int32
	}{
		{int(7), 7},
		{int32(8), 8},
		{int64(9), 9},
		{[]byte("10"), 10},
		{"11", 11},
	} {
		if err := n.Scan(tc.in); err != nil || !n.Valid || n.Int32 != tc.want {
			t.Errorf("Scan(%v) = %+v, err %v", tc.in, n, err)
		}
	}
	// Outside int32 errors instead of truncating the high bits.
	for _, bad := range []interface{}{float64(2147483648), "2147483648", int64(2147483648)} {
		if err := n.Scan(bad); err == nil {
			t.Errorf("Scan(%v) should fail as out of range", bad)
		}
	}
	if err := n.Scan(true); err == nil {
		t.Errorf("Scan(bool) should fail")
	}
}

func TestNullFloat32_Scan(t *testing.T) {
	var n NullFloat32
	if err := n.Scan(nil); err != nil || n.Valid {
		t.Fatalf("Scan(nil) = %+v, err %v", n, err)
	}
	for _, tc := range []struct {
		in   interface{}
		want float32
	}{
		{float32(1.5), 1.5},
		{float64(2.5), 2.5}, // narrows like any float conversion
		{int(3), 3},
		{[]byte("4.5"), 4.5},
		{"5.5", 5.5},
	} {
		if err := n.Scan(tc.in); err != nil || !n.Valid || n.Float32 != tc.want {
			t.Errorf("Scan(%v) = %+v, err %v", tc.in, n, err)
		}
	}
	if err := n.Scan(true); err == nil {
		t.Errorf("Scan(bool) should fail")
	}
}

func TestNullTime_Scan(t *testing.T) {
	var n NullTime
	if err := n.Scan(nil); err != nil || n.Valid {
		t.Fatalf("Scan(nil) = %+v, err %v", n, err)
	}
	ts := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	if err := n.Scan(ts); err != nil || !n.Valid || !n.Time.Equal(ts) {
		t.Fatalf("Scan(time.Time) = %+v, err %v", n, err)
	}
	if err := n.Scan("2026-12-01T10:30:00Z"); err != nil || !n.Valid {
		t.Fatalf("Scan(string) = %+v, err %v", n, err)
	}
	if err := n.Scan(42); err == nil {
		t.Errorf("Scan(int) should fail, got nil error")
	}
}

func TestNullTypes_Value(t *testing.T) {
	// The zero value is NULL, and a valid value passes through bare.
	if v, err := (NullString{}).Value(); err != nil || v != nil {
		t.Errorf("NullString{}.Value() = %v, err %v; want nil", v, err)
	}
	if v, err := (NullString{String: "x", Valid: true}).Value(); err != nil || v != "x" {
		t.Errorf("Value() = %v, err %v; want \"x\"", v, err)
	}
	if v, err := (NullTime{}).Value(); err != nil || v != nil {
		t.Errorf("NullTime{}.Value() = %v, err %v; want nil", v, err)
	}
	if v, err := (NullInt64{}).Value(); err != nil || v != nil {
		t.Errorf("NullInt64{}.Value() = %v, err %v; want nil", v, err)
	}
}

func TestNullTypes_JSON(t *testing.T) {
	cases := []struct {
		name string
		in   interface{ MarshalJSON() ([]byte, error) }
		want string
	}{
		{"string valid", NullString{String: "x", Valid: true}, `"x"`},
		{"string null", NullString{}, `null`},
		{"bool valid", NullBool{Bool: true, Valid: true}, `true`},
		{"bool false", NullBool{Bool: false, Valid: true}, `false`},
		{"bool null", NullBool{}, `null`},
		{"int valid", NullInt{Int: 42, Valid: true}, `42`},
		{"int null", NullInt{}, `null`},
		{"int64 valid", NullInt64{Int64: -1, Valid: true}, `-1`},
		{"int64 null", NullInt64{}, `null`},
		{"int32 valid", NullInt32{Int32: 42, Valid: true}, `42`},
		{"int32 null", NullInt32{}, `null`},
		{"float valid", NullFloat64{Float64: 1.5, Valid: true}, `1.5`},
		{"float32 valid", NullFloat32{Float32: 1.5, Valid: true}, `1.5`},
		{"float32 null", NullFloat32{}, `null`},
		{"float null", NullFloat64{}, `null`},
		{"time valid", NullTime{Time: time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC), Valid: true}, `"2026-12-01T10:30:00Z"`},
		{"time null", NullTime{}, `null`},
	}
	for _, tc := range cases {
		got, err := json.Marshal(tc.in)
		if err != nil {
			t.Errorf("%s: marshal error: %v", tc.name, err)
			continue
		}
		if string(got) != tc.want {
			t.Errorf("%s: marshal = %s, want %s", tc.name, got, tc.want)
		}
	}

	// Unmarshal: null means invalid, a real value means valid.
	var ns NullString
	if err := json.Unmarshal([]byte("null"), &ns); err != nil || ns.Valid {
		t.Errorf("unmarshal null = %+v, err %v; want invalid", ns, err)
	}
	if err := json.Unmarshal([]byte(`"y"`), &ns); err != nil || !ns.Valid || ns.String != "y" {
		t.Errorf("unmarshal \"y\" = %+v, err %v", ns, err)
	}
	var nt NullTime
	if err := json.Unmarshal([]byte(`"2026-12-01T10:30:00Z"`), &nt); err != nil || !nt.Valid {
		t.Errorf("unmarshal time = %+v, err %v", nt, err)
	}
}

// TestNullString_ScanErrorPropagates pins that a bad driver value surfaces
// through GetContext as an error rather than a silent zero.
func TestNullString_ScanErrorPropagates(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "detail"}
	st.Rows = [][]driver.Value{{"42", int64(42)}}
	m := MustModel(new(nullModel))
	var n nullModel
	err := m.GetContext(context.Background(), db, &n, "", "")
	if err == nil {
		t.Fatalf("GetContext should fail when the driver value cannot scan")
	}
	if !strings.Contains(err.Error(), "NullString") {
		t.Errorf("err = %v, want it to name the failing NullString Scan", err)
	}
}

// TestNullTypes_ReadEndToEnd scans a row with NULL columns into Null* fields.
func TestNullTypes_ReadEndToEnd(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "detail", "at", "count"}
	st.Rows = [][]driver.Value{{"42", nil, nil, nil}}
	m := MustModel(new(nullModel))
	var n nullModel
	if err := m.GetContext(context.Background(), db, &n, "", ""); err != nil {
		t.Fatalf("GetContext error: %v", err)
	}
	if n.ID != "42" {
		t.Fatalf("n = %+v", n)
	}
	if n.Detail.Valid || n.At.Valid || n.Count.Valid {
		t.Errorf("NULL columns must land as invalid: %+v", n)
	}
}

// TestNullTypes_OmitemptyCombo pins the interplay with omitempty: the zero
// value is NULL, so an omitempty field is skipped when NULL and written when
// it holds a value.
type nullOptModel struct {
	ID    string     `db:"id,primary"`
	Token NullString `db:"token,omitempty"`
}

func (n nullOptModel) PrimaryKey() string { return "id" }
func (n nullOptModel) TableName() string  { return "null_opt_model" }

func TestNullTypes_OmitemptyCombo(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(nullOptModel))

	// NULL token: column omitted, no placeholder.
	if _, err := m.InsertContext(context.Background(), db, &nullOptModel{ID: "1"}); err != nil {
		t.Fatalf("insert NULL: %v", err)
	}
	if st.lastQuery() != "INSERT INTO null_opt_model (id) VALUES (?)" {
		t.Errorf("query = %q, want the NULL token column omitted", st.lastQuery())
	}

	// Valid token: column written with the bare value.
	if _, err := m.InsertContext(context.Background(), db, &nullOptModel{ID: "2", Token: NullString{String: "t", Valid: true}}); err != nil {
		t.Fatalf("insert value: %v", err)
	}
	if st.lastQuery() != "INSERT INTO null_opt_model (id,token) VALUES (?,?)" {
		t.Errorf("query = %q", st.lastQuery())
	}
	if a := st.lastArgs(); len(a) != 2 || a[1] != driver.Value("t") {
		t.Errorf("args = %v, want [2 \"t\"]", a)
	}
}

// TestNullTypes_RoundTrip covers Scan/Value/UnmarshalJSON for the remaining
// types in one pass: NULL in, NULL out; a value in, the same value out.
func TestNullTypes_RoundTrip(t *testing.T) {
	var nb NullBool
	if err := nb.Scan(nil); err != nil || nb.Valid {
		t.Errorf("NullBool Scan(nil) = %+v, err %v", nb, err)
	}
	if err := nb.Scan([]byte("true")); err != nil || !nb.Valid || !nb.Bool {
		t.Errorf("NullBool Scan([]byte) = %+v, err %v", nb, err)
	}
	if v, err := (NullBool{Bool: true, Valid: true}).Value(); err != nil || v != true {
		t.Errorf("NullBool Value() = %v, err %v", v, err)
	}
	if err := json.Unmarshal([]byte("false"), &nb); err != nil || !nb.Valid || nb.Bool {
		t.Errorf("NullBool unmarshal false = %+v, err %v", nb, err)
	}

	var ni NullInt
	if err := ni.Scan(int(5)); err != nil || !ni.Valid || ni.Int != 5 {
		t.Errorf("NullInt Scan(int) = %+v, err %v", ni, err)
	}
	if err := ni.Scan("abc"); err == nil {
		t.Errorf("NullInt Scan(\"abc\") should fail")
	}
	if v, err := (NullInt{Int: 7, Valid: true}).Value(); err != nil || v != 7 {
		t.Errorf("NullInt Value() = %v, err %v", v, err)
	}
	if err := json.Unmarshal([]byte("9"), &ni); err != nil || !ni.Valid || ni.Int != 9 {
		t.Errorf("NullInt unmarshal 9 = %+v, err %v", ni, err)
	}
	if err := json.Unmarshal([]byte("null"), &ni); err != nil || ni.Valid {
		t.Errorf("NullInt unmarshal null = %+v, err %v", ni, err)
	}

	var n32 NullInt32
	if err := n32.Scan(int(5)); err != nil || !n32.Valid || n32.Int32 != 5 {
		t.Errorf("NullInt32 Scan(int) = %+v, err %v", n32, err)
	}
	if err := n32.Scan("abc"); err == nil {
		t.Errorf("NullInt32 Scan(\"abc\") should fail")
	}
	if v, err := (NullInt32{Int32: 7, Valid: true}).Value(); err != nil || v != int32(7) {
		t.Errorf("NullInt32 Value() = %v, err %v", v, err)
	}
	if err := json.Unmarshal([]byte("9"), &n32); err != nil || !n32.Valid || n32.Int32 != 9 {
		t.Errorf("NullInt32 unmarshal 9 = %+v, err %v", n32, err)
	}
	// A JSON number too large for the column errors and leaves the field NULL.
	if err := json.Unmarshal([]byte("2147483648"), &n32); err == nil || n32.Valid {
		t.Errorf("NullInt32 unmarshal 2147483648: %+v, err %v; want err, invalid", n32, err)
	}

	var n64 NullInt64
	if err := n64.Scan(int64(-3)); err != nil || !n64.Valid || n64.Int64 != -3 {
		t.Errorf("NullInt64 Scan(int64) = %+v, err %v", n64, err)
	}
	if v, err := (NullInt64{Int64: 1, Valid: true}).Value(); err != nil || v != int64(1) {
		t.Errorf("NullInt64 Value() = %v, err %v", v, err)
	}
	if err := json.Unmarshal([]byte("-2"), &n64); err != nil || !n64.Valid || n64.Int64 != -2 {
		t.Errorf("NullInt64 unmarshal = %+v, err %v", n64, err)
	}

	var nf32 NullFloat32
	if err := nf32.Scan("1.5"); err != nil || !nf32.Valid || nf32.Float32 != 1.5 {
		t.Errorf("NullFloat32 Scan(string) = %+v, err %v", nf32, err)
	}
	if v, err := (NullFloat32{Float32: 2.5, Valid: true}).Value(); err != nil || v != float32(2.5) {
		t.Errorf("NullFloat32 Value() = %v, err %v", v, err)
	}
	if err := json.Unmarshal([]byte("3.5"), &nf32); err != nil || !nf32.Valid || nf32.Float32 != 3.5 {
		t.Errorf("NullFloat32 unmarshal = %+v, err %v", nf32, err)
	}

	var nf NullFloat64
	if err := nf.Scan("1.5"); err != nil || !nf.Valid || nf.Float64 != 1.5 {
		t.Errorf("NullFloat64 Scan(string) = %+v, err %v", nf, err)
	}
	if err := nf.Scan(true); err == nil {
		t.Errorf("NullFloat64 Scan(bool) should fail")
	}
	if v, err := (NullFloat64{Float64: 2.5, Valid: true}).Value(); err != nil || v != 2.5 {
		t.Errorf("NullFloat64 Value() = %v, err %v", v, err)
	}
	if err := json.Unmarshal([]byte("3.5"), &nf); err != nil || !nf.Valid || nf.Float64 != 3.5 {
		t.Errorf("NullFloat64 unmarshal = %+v, err %v", nf, err)
	}
}

// TestNullString_EscapingMatchesEncodingJSON pins NullString's JSON output to
// encoding/json's for the whole escape corpus: control bytes, HTML characters,
// U+2028/2029 and invalid UTF-8.
func TestNullString_EscapingMatchesEncodingJSON(t *testing.T) {
	corpus := []string{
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
	for _, s := range corpus {
		want, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("json.Marshal(%q): %v", s, err)
		}
		got, err := (NullString{String: s, Valid: true}).MarshalJSON()
		if err != nil {
			t.Errorf("NullString.MarshalJSON(%q): %v", s, err)
			continue
		}
		if string(got) != string(want) {
			t.Errorf("NullString.MarshalJSON(%q) = %s, want %s", s, got, want)
		}
		// The output must itself be valid JSON decoding back to s. Invalid
		// UTF-8 cannot round-trip (it becomes \ufffd), so only assert the
		// round trip for valid strings.
		if utf8.ValidString(s) {
			var n NullString
			if err := n.UnmarshalJSON(got); err != nil {
				t.Errorf("NullString.UnmarshalJSON(%s) for %q: %v", got, s, err)
			} else if !n.Valid || n.String != s {
				t.Errorf("round trip of %q = %+v", s, n)
			}
		}
	}
}

// BenchmarkUnmarshalShort documents why the numeric Null types parse with
// strconv instead of json.Unmarshal: a fresh json.Unmarshal allocates a decoder
// (and reflect machinery) just to read one short value. The string case is kept
// as the baseline NullString now pays, since its JSON goes through the hook.
func BenchmarkUnmarshalShort(b *testing.B) {
	bools := [][]byte{[]byte("true"), []byte("false")}
	ints := [][]byte{[]byte("42"), []byte("-1")}
	floats := [][]byte{[]byte("1.5")}
	strs := [][]byte{[]byte(`"user@example.com"`)}

	b.Run("bool:json.Unmarshal", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var v bool
			_ = json.Unmarshal(bools[i%2], &v)
		}
	})
	b.Run("bool:strconv", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = strconv.ParseBool(string(bools[i%2]))
		}
	})
	b.Run("int:json.Unmarshal", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var v int
			_ = json.Unmarshal(ints[i%2], &v)
		}
	})
	b.Run("int:strconv", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = strconv.ParseInt(string(ints[i%2]), 10, 64)
		}
	})
	b.Run("float:json.Unmarshal", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var v float64
			_ = json.Unmarshal(floats[0], &v)
		}
	})
	b.Run("float:strconv", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = strconv.ParseFloat(string(floats[0]), 64)
		}
	})
	b.Run("string:json.Unmarshal", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var v string
			_ = json.Unmarshal(strs[0], &v)
		}
	})
}

// BenchmarkNullString measures NullString's JSON through the hook's default:
// the escaping is encoding/json's, which is the cost accepted for having one
// JSON path across the Null family and for plugging in a faster JSONer.
func BenchmarkNullString(b *testing.B) {
	n := NullString{String: "user@example.com", Valid: true}
	data := []byte(`"user@example.com"`)

	b.Run("MarshalJSON", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = n.MarshalJSON()
		}
	})
	// The same work without the hook, to price the interface dispatch.
	b.Run("MarshalJSON:json.Marshal direct", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _ = json.Marshal(n.String)
		}
	})
	b.Run("UnmarshalJSON", func(b *testing.B) {
		var out NullString
		for i := 0; i < b.N; i++ {
			_ = out.UnmarshalJSON(data)
		}
	})
	b.Run("UnmarshalJSON:json.Unmarshal direct", func(b *testing.B) {
		var s string
		for i := 0; i < b.N; i++ {
			_ = json.Unmarshal(data, &s)
		}
	})
}

// TestNullString_UnmarshalEscapes pins NullString's decoding against
// encoding/json for inputs that carry escapes, including HTML characters and
// emoji.
func TestNullString_UnmarshalEscapes(t *testing.T) {
	corpus := []string{
		`"plain"`,
		`""`,
		`"a\"b"`,
		`"a\\b"`,
		`"A"`,
		`"line\nbreak"`,
		`"你好"`,
		`"emoji 😀"`,
		`"mixed \"q\" \\ 😀"`,
	}
	for _, in := range corpus {
		var want string
		if err := json.Unmarshal([]byte(in), &want); err != nil {
			t.Fatalf("json.Unmarshal(%s): %v", in, err)
		}
		var got NullString
		if err := got.UnmarshalJSON([]byte(in)); err != nil {
			t.Errorf("NullString.UnmarshalJSON(%s): %v", in, err)
			continue
		}
		if !got.Valid || got.String != want {
			t.Errorf("unmarshal %s = %+v, want %q", in, got, want)
		}
	}
}

// TestNullTypes_FailureLeavesInvalid pins the invariant that a failed
// Scan or UnmarshalJSON must leave Valid=false even if it was true before:
// the caller must never observe a stale Valid=true after an error.
func TestNullTypes_FailureLeavesInvalid(t *testing.T) {
	// Scan: pre-set Valid, then feed a bad driver value.
	ns := NullString{String: "old", Valid: true}
	if err := ns.Scan(42); err == nil || ns.Valid {
		t.Errorf("NullString.Scan(42) after valid: err=%v, Valid=%v; want err, Valid=false", err, ns.Valid)
	}

	ni := NullInt{Int: 99, Valid: true}
	if err := ni.Scan("abc"); err == nil || ni.Valid {
		t.Errorf("NullInt.Scan(\"abc\") after valid: err=%v, Valid=%v", err, ni.Valid)
	}

	nb := NullBool{Bool: true, Valid: true}
	if err := nb.Scan(42); err == nil || nb.Valid {
		t.Errorf("NullBool.Scan(42) after valid: err=%v, Valid=%v", err, nb.Valid)
	}

	nf := NullFloat64{Float64: 1.5, Valid: true}
	if err := nf.Scan(true); err == nil || nf.Valid {
		t.Errorf("NullFloat64.Scan(true) after valid: err=%v, Valid=%v", err, nf.Valid)
	}

	nt := NullTime{Time: time.Now(), Valid: true}
	if err := nt.Scan(42); err == nil || nt.Valid {
		t.Errorf("NullTime.Scan(42) after valid: err=%v, Valid=%v", err, nt.Valid)
	}

	// UnmarshalJSON: pre-set Valid, then feed malformed input.
	var ns2 NullString
	ns2.String, ns2.Valid = "old", true
	if err := ns2.UnmarshalJSON([]byte(`123`)); err == nil || ns2.Valid {
		t.Errorf("NullString.UnmarshalJSON(123) after valid: err=%v, Valid=%v", err, ns2.Valid)
	}

	var nb2 NullBool
	nb2.Bool, nb2.Valid = true, true
	if err := nb2.UnmarshalJSON([]byte(`"yes"`)); err == nil || nb2.Valid {
		t.Errorf("NullBool.UnmarshalJSON(\"yes\") after valid: err=%v, Valid=%v", err, nb2.Valid)
	}

	var ni2 NullInt
	ni2.Int, ni2.Valid = 7, true
	if err := ni2.UnmarshalJSON([]byte(`"x"`)); err == nil || ni2.Valid {
		t.Errorf("NullInt.UnmarshalJSON(\"x\") after valid: err=%v, Valid=%v", err, ni2.Valid)
	}

	var ni32 NullInt32
	ni32.Int32, ni32.Valid = 7, true
	if err := ni32.UnmarshalJSON([]byte(`"x"`)); err == nil || ni32.Valid {
		t.Errorf("NullInt32.UnmarshalJSON(\"x\") after valid: err=%v, Valid=%v", err, ni32.Valid)
	}

	var n64_2 NullInt64
	n64_2.Int64, n64_2.Valid = 7, true
	if err := n64_2.UnmarshalJSON([]byte(`"x"`)); err == nil || n64_2.Valid {
		t.Errorf("NullInt64.UnmarshalJSON(\"x\") after valid: err=%v, Valid=%v", err, n64_2.Valid)
	}

	var nf32_2 NullFloat32
	nf32_2.Float32, nf32_2.Valid = 1.5, true
	if err := nf32_2.UnmarshalJSON([]byte(`"x"`)); err == nil || nf32_2.Valid {
		t.Errorf("NullFloat32.UnmarshalJSON(\"x\") after valid: err=%v, Valid=%v", err, nf32_2.Valid)
	}

	var nf2 NullFloat64
	nf2.Float64, nf2.Valid = 1.5, true
	if err := nf2.UnmarshalJSON([]byte(`"x"`)); err == nil || nf2.Valid {
		t.Errorf("NullFloat64.UnmarshalJSON(\"x\") after valid: err=%v, Valid=%v", err, nf2.Valid)
	}

	var nt2 NullTime
	nt2.Time, nt2.Valid = time.Now(), true
	if err := nt2.UnmarshalJSON([]byte(`123`)); err == nil || nt2.Valid {
		t.Errorf("NullTime.UnmarshalJSON(123) after valid: err=%v, Valid=%v", err, nt2.Valid)
	}
}

// nullSliceModel exercises the slice Null types on both paths.
type nullSliceModel struct {
	ID   string      `db:"id,primary"`
	Tags NullStrings `db:"tags"`
	Nums NullInt64s  `db:"nums"`
}

func (n nullSliceModel) PrimaryKey() string { return "id" }
func (n nullSliceModel) TableName() string  { return "null_slice_model" }

func TestNullStrings_Scan(t *testing.T) {
	var n NullStrings
	if err := n.Scan(nil); err != nil || n != nil {
		t.Fatalf("Scan(nil) = %v, err %v; want nil", n, err)
	}
	if err := n.Scan([]byte(`["a","b"]`)); err != nil || len(n) != 2 || n[0] != "a" || n[1] != "b" {
		t.Fatalf("Scan([]byte) = %v, err %v", n, err)
	}
	if err := n.Scan(`["c"]`); err != nil || len(n) != 1 || n[0] != "c" {
		t.Fatalf("Scan(string) = %v, err %v", n, err)
	}
	if err := n.Scan([]string{"d"}); err != nil || len(n) != 1 || n[0] != "d" {
		t.Fatalf("Scan([]string) = %v, err %v", n, err)
	}
	// A JSON null column is a NULL list, not a one-element list of "null".
	if err := n.Scan([]byte("null")); err != nil || n != nil {
		t.Fatalf("Scan(null json) = %v, err %v; want nil", n, err)
	}
	// A valid list followed by bad input must leave nil, never the old list.
	for _, bad := range []interface{}{42, true, `["a",1]`, "nope"} {
		n = NullStrings{"stale"}
		if err := n.Scan(bad); err == nil || n != nil {
			t.Errorf("Scan(%v) = %v, err %v; want err, nil", bad, n, err)
		}
	}
}

func TestNullInt64s_Scan(t *testing.T) {
	var n NullInt64s
	if err := n.Scan(nil); err != nil || n != nil {
		t.Fatalf("Scan(nil) = %v, err %v", n, err)
	}
	if err := n.Scan([]byte("[1,2,3]")); err != nil || len(n) != 3 || n[0] != 1 || n[2] != 3 {
		t.Fatalf("Scan([]byte) = %v, err %v", n, err)
	}
	if err := n.Scan("[]"); err != nil || len(n) != 0 || n == nil {
		t.Fatalf("Scan(empty) = %v, err %v; want a non-nil empty list", n, err)
	}
	if err := n.Scan([]int64{7, 8}); err != nil || len(n) != 2 || n[1] != 8 {
		t.Fatalf("Scan([]int64) = %v, err %v", n, err)
	}
	for _, bad := range []interface{}{42, "nope", `[1,"x"]`} {
		n = NullInt64s{9}
		if err := n.Scan(bad); err == nil || n != nil {
			t.Errorf("Scan(%v) = %v, err %v; want err, nil", bad, n, err)
		}
	}
}

func TestNullInts_Scan(t *testing.T) {
	var n NullInts
	if err := n.Scan(nil); err != nil || n != nil {
		t.Fatalf("Scan(nil) = %v, err %v", n, err)
	}
	if err := n.Scan([]byte("[4,5]")); err != nil || len(n) != 2 || n[0] != 4 || n[1] != 5 {
		t.Fatalf("Scan([]byte) = %v, err %v", n, err)
	}
	if err := n.Scan("[-1]"); err != nil || len(n) != 1 || n[0] != -1 {
		t.Fatalf("Scan(string) = %v, err %v", n, err)
	}
	if err := n.Scan([]int{7}); err != nil || len(n) != 1 || n[0] != 7 {
		t.Fatalf("Scan([]int) = %v, err %v", n, err)
	}
	for _, bad := range []interface{}{42, "nope", `[1,"x"]`} {
		n = NullInts{9}
		if err := n.Scan(bad); err == nil || n != nil {
			t.Errorf("Scan(%v) = %v, err %v; want err, nil", bad, n, err)
		}
	}
}

func TestNullSliceTypes_Value(t *testing.T) {
	if v, err := (NullStrings(nil)).Value(); err != nil || v != nil {
		t.Errorf("nil NullStrings Value() = %v, err %v; want nil", v, err)
	}
	if v, err := (NullStrings{"a", "b"}).Value(); err != nil || v != `["a","b"]` {
		t.Errorf("Value() = %v, err %v; want [\"a\",\"b\"]", v, err)
	}
	// An empty list is a real [] and not NULL.
	if v, err := (NullStrings{}).Value(); err != nil || v != "[]" {
		t.Errorf("empty Value() = %v, err %v; want []", v, err)
	}
	if v, err := (NullInt64s(nil)).Value(); err != nil || v != nil {
		t.Errorf("nil NullInt64s Value() = %v, err %v", v, err)
	}
	if v, err := (NullInt64s{1, -2}).Value(); err != nil || v != "[1,-2]" {
		t.Errorf("Value() = %v, err %v; want [1,-2]", v, err)
	}
	if v, err := (NullInt64s{}).Value(); err != nil || v != "[]" {
		t.Errorf("empty Value() = %v, err %v", v, err)
	}
	if v, err := (NullInts(nil)).Value(); err != nil || v != nil {
		t.Errorf("nil NullInts Value() = %v, err %v", v, err)
	}
	if v, err := (NullInts{1, -2}).Value(); err != nil || v != "[1,-2]" {
		t.Errorf("Value() = %v, err %v; want [1,-2]", v, err)
	}
	if v, err := (NullInts{}).Value(); err != nil || v != "[]" {
		t.Errorf("empty Value() = %v, err %v", v, err)
	}
}

// TestNullSliceTypes_JSON pins that a slice Null type needs no MarshalJSON of
// its own: encoding/json renders nil as null and a list as a bare array.
func TestNullSliceTypes_JSON(t *testing.T) {
	b, err := json.Marshal(NullInt64s{1, 2, 3})
	if err != nil || string(b) != "[1,2,3]" {
		t.Errorf("marshal = %s, err %v", b, err)
	}
	b, err = json.Marshal(NullInt64s(nil))
	if err != nil || string(b) != "null" {
		t.Errorf("marshal nil = %s, err %v", b, err)
	}
	b, err = json.Marshal(NullStrings{"x", "y"})
	if err != nil || string(b) != `["x","y"]` {
		t.Errorf("marshal = %s, err %v", b, err)
	}
	b, err = json.Marshal(NullInts{1, 2, 3})
	if err != nil || string(b) != "[1,2,3]" {
		t.Errorf("marshal = %s, err %v", b, err)
	}

	var ns NullStrings
	if err := json.Unmarshal([]byte(`["a"]`), &ns); err != nil || len(ns) != 1 || ns[0] != "a" {
		t.Errorf("unmarshal = %v, err %v", ns, err)
	}
	if err := json.Unmarshal([]byte("null"), &ns); err != nil || ns != nil {
		t.Errorf("unmarshal null = %v, err %v; want nil", ns, err)
	}
}

// TestNullSliceTypes_OmitemptyCombo pins the omitempty interplay: nil is NULL
// and is skipped, an empty list is a value and writes "[]".
type nullSliceOptModel struct {
	ID   string      `db:"id,primary"`
	Tags NullStrings `db:"tags,omitempty"`
}

func (n nullSliceOptModel) PrimaryKey() string { return "id" }
func (n nullSliceOptModel) TableName() string  { return "null_slice_opt_model" }

func TestNullSliceTypes_OmitemptyCombo(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(nullSliceOptModel))

	if _, err := m.InsertContext(context.Background(), db, &nullSliceOptModel{ID: "1"}); err != nil {
		t.Fatalf("insert NULL: %v", err)
	}
	if st.lastQuery() != "INSERT INTO null_slice_opt_model (id) VALUES (?)" {
		t.Errorf("query = %q, want the NULL list column omitted", st.lastQuery())
	}

	if _, err := m.InsertContext(context.Background(), db, &nullSliceOptModel{ID: "2", Tags: NullStrings{}}); err != nil {
		t.Fatalf("insert empty: %v", err)
	}
	if st.lastQuery() != "INSERT INTO null_slice_opt_model (id,tags) VALUES (?,?)" {
		t.Errorf("query = %q", st.lastQuery())
	}
	if a := st.lastArgs(); a[1] != driver.Value("[]") {
		t.Errorf("args = %v, want the empty list written as []", a)
	}
}

func TestNullSliceTypes_ReadEndToEnd(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "tags", "nums"}
	st.Rows = [][]driver.Value{{"42", nil, []byte(`[1,2]`)}}
	m := MustModel(new(nullSliceModel))

	var a nullSliceModel
	if err := m.GetContext(context.Background(), db, &a, "", ""); err != nil {
		t.Fatalf("GetContext: %v", err)
	}
	if a.Tags != nil || len(a.Nums) != 2 || a.Nums[1] != 2 {
		t.Errorf("row = %+v; want NULL tags and [1,2] nums", a)
	}

	// A second fake DB plays the row where the array column is NULL.
	db2, st2 := newFakeDB(t)
	st2.Cols = []string{"id", "tags", "nums"}
	st2.Rows = [][]driver.Value{{"43", []byte(`["a"]`), nil}}
	var b nullSliceModel
	if err := m.GetContext(context.Background(), db2, &b, "", ""); err != nil {
		t.Fatalf("GetContext: %v", err)
	}
	if b.Nums != nil || len(b.Tags) != 1 || b.Tags[0] != "a" {
		t.Errorf("row = %+v; want NULL nums and [a] tags", b)
	}
}

func TestNullSliceTypes_WritePath(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(nullSliceModel))
	n := nullSliceModel{ID: "42", Tags: NullStrings{"a", "b"}}
	if _, err := m.UpdateContext(context.Background(), db, &n, ""); err != nil {
		t.Fatalf("UpdateContext error: %v", err)
	}
	want := "UPDATE null_slice_model SET tags=?,nums=? WHERE id=?"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	a := st.lastArgs()
	if len(a) != 3 || a[0] != driver.Value(`["a","b"]`) || a[1] != nil || a[2] != driver.Value("42") {
		t.Errorf("args = %v, want [[\"a\",\"b\"] nil 42]", a)
	}
}

// TestNullTypes_WritePath pins that Value() feeds the driver at Exec time:
// the valid column passes its bare value, the NULL columns write NULL.
func TestNullTypes_WritePath(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(nullModel))
	n := nullModel{ID: "42", Detail: NullString{String: "x", Valid: true}}
	if _, err := m.UpdateContext(context.Background(), db, &n, ""); err != nil {
		t.Fatalf("UpdateContext error: %v", err)
	}
	want := "UPDATE null_model SET detail=?,at=?,count=? WHERE id=?"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	a := st.lastArgs()
	if len(a) != 4 || a[0] != driver.Value("x") || a[1] != nil || a[2] != nil || a[3] != driver.Value("42") {
		t.Errorf("args = %v, want [\"x\" nil nil 42]", a)
	}
}

// recordingJSON counts calls so the test can tell which types route through the
// JSONer hook. It delegates to encoding/json, so behavior is unchanged.
type recordingJSON struct {
	marshal   int
	unmarshal int
}

func (r *recordingJSON) Marshal(v interface{}) ([]byte, error) {
	r.marshal++
	return json.Marshal(v)
}

func (r *recordingJSON) Unmarshal(data []byte, v interface{}) error {
	r.unmarshal++
	return json.Unmarshal(data, v)
}

func TestSetJSON(t *testing.T) {
	rec := &recordingJSON{}
	SetJSON(rec)
	t.Cleanup(func() { SetJSON(nil) })

	// The slice Null types route through the hook.
	var n NullInts
	if err := n.Scan([]byte("[1,2]")); err != nil || len(n) != 2 {
		t.Fatalf("Scan = %v, err %v", n, err)
	}
	if v, err := (NullInt64s{3}).Value(); err != nil || v != "[3]" {
		t.Errorf("Value() = %v, err %v", v, err)
	}
	if v, err := (NullStrings{"a"}).Value(); err != nil || v != `["a"]` {
		t.Errorf("Value() = %v, err %v", v, err)
	}
	if rec.unmarshal == 0 || rec.marshal == 0 {
		t.Errorf("hook calls = %d marshal, %d unmarshal; want both > 0", rec.marshal, rec.unmarshal)
	}

	// NullString splits the work: an escape-free value never reaches the hook
	// (internal/jsonutil quotes it in one copy), an escaped value does.
	before := rec.marshal + rec.unmarshal
	var ns NullString
	if err := ns.UnmarshalJSON([]byte(`"a<b"`)); err != nil || ns.String != "a<b" {
		t.Errorf("UnmarshalJSON = %+v, err %v", ns, err)
	}
	if _, err := (NullString{String: "x", Valid: true}).MarshalJSON(); err != nil {
		t.Errorf("MarshalJSON error: %v", err)
	}
	if rec.marshal+rec.unmarshal != before {
		t.Errorf("escape-free NullString routed %d hook calls; want none", rec.marshal+rec.unmarshal-before)
	}
	if err := ns.UnmarshalJSON([]byte(`"a\"b"`)); err != nil || ns.String != `a"b` {
		t.Errorf("escaped UnmarshalJSON = %+v, err %v", ns, err)
	}
	if _, err := (NullString{String: "a<b", Valid: true}).MarshalJSON(); err != nil {
		t.Errorf("MarshalJSON error: %v", err)
	}
	if rec.marshal+rec.unmarshal != before+2 {
		t.Errorf("escaped NullString routed %d hook calls; want 2", rec.marshal+rec.unmarshal-before)
	}

	// The literal / strconv types still build their output directly.
	before = rec.marshal + rec.unmarshal
	if _, err := (NullBool{Bool: true, Valid: true}).MarshalJSON(); err != nil {
		t.Errorf("MarshalJSON error: %v", err)
	}
	if rec.marshal+rec.unmarshal != before {
		t.Errorf("NullBool routed through the JSONer hook; want none")
	}

	// nil restores encoding/json.
	SetJSON(nil)
	if v, err := (NullInts{1}).Value(); err != nil || v != "[1]" {
		t.Errorf("Value() after restore = %v, err %v", v, err)
	}
}

// errJSON always fails, to pin that a failing hook propagates the error and
// leaves the field nil.
type errJSON struct{}

func (errJSON) Marshal(v interface{}) ([]byte, error) {
	return nil, errors.New("dbx: boom")
}

func (errJSON) Unmarshal(data []byte, v interface{}) error {
	return errors.New("dbx: boom")
}

func TestSetJSON_ErrorPropagates(t *testing.T) {
	SetJSON(errJSON{})
	t.Cleanup(func() { SetJSON(nil) })

	var n NullInts
	if err := n.Scan([]byte("[1]")); err == nil || n != nil {
		t.Errorf("Scan = %v, err %v; want err, nil", n, err)
	}
	if _, err := (NullInt64s{1}).Value(); err == nil {
		t.Errorf("Value() should fail through the hook")
	}
	var ns NullString
	// An escaped value is what reaches the hook; an escape-free one never does.
	if err := ns.UnmarshalJSON([]byte(`"a\"b"`)); err == nil || ns != (NullString{}) {
		t.Errorf("NullString.UnmarshalJSON = %+v, err %v; want err, zero value", ns, err)
	}
	if _, err := (NullString{String: "a<b", Valid: true}).MarshalJSON(); err == nil {
		t.Errorf("NullString.MarshalJSON should fail through the hook")
	}
}
