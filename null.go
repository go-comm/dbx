package dbx

import (
	"database/sql/driver"
	"errors"
	"math"
	"reflect"
	"strconv"
	"time"

	"github.com/go-comm/dbx/internal/jsonutil"
)

// Null types for nullable columns. They exist because scanning a NULL into a
// plain string, bool or int fails in the driver ("converting NULL to string
// is unsupported"), while database/sql's own sql.Null* types marshal as
// {"String":"","Valid":false} and pollute JSON output.
//
// The read path hands the field address straight to rows.Scan, so a field of
// any of these types works without touching dbx; the write path passes
// fv.Interface() through database/sql, which calls Value() at Exec time.
//
// Three properties come for free:
//
//   - The zero value is NULL: {V:"", Valid:false} is IsZero, so the omitempty
//     tag skips NULL columns and writes every column that has a value.
//   - JSON: a valid value marshals bare ("x", 42, true); NULL marshals as
//     null, exactly like a plain field would.
//   - database/sql compatibility: Scan accepts the same driver values
//     database/sql accepts (string, []byte, numbers, bools), and Value()
//     returns nil for NULL.
//
// Usage: a model field is simply one of these types:
//
//	type OpLog struct {
//	    ID     string     `db:"id,primary"`
//	    Detail NullString `db:"detail"`
//	    At     NullTime   `db:"at"`
//	}

// NullString is a nullable string column.
type NullString struct {
	String string
	Valid  bool
}

// Scan implements sql.Scanner: nil sets Valid=false, and every other value is
// accepted that database/sql accepts for a string (string, []byte).
func (n *NullString) Scan(value interface{}) error {
	n.Valid = false
	if value == nil {
		n.String = ""
		return nil
	}
	switch v := value.(type) {
	case string:
		n.String, n.Valid = v, true
		return nil
	case []byte:
		n.String, n.Valid = string(v), true
		return nil
	}
	return errors.New("dbx: cannot scan " + typeString(reflectValueOf(value)) + " into NullString")
}

// Value implements driver.Valuer: NULL when invalid, the bare string otherwise.
func (n NullString) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return n.String, nil
}

// MarshalJSON renders the bare string, or null when invalid. It routes through
// the JSONer hook so every Null type escapes the same way, whatever library is
// installed: an escape-free string is quoted in one copy by internal/jsonutil,
// anything else goes to the installed codec.
func (n NullString) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte("null"), nil
	}
	return jsonutil.MarshalString(jsonImpl.Marshal, n.String)
}

// UnmarshalJSON accepts null (invalid) or a JSON string. Same split as
// MarshalJSON: an escape-free value is decoded in one copy, anything else goes
// to the installed codec.
func (n *NullString) UnmarshalJSON(data []byte) error {
	n.Valid = false
	if jsonutil.IsNull(data) {
		n.String = ""
		return nil
	}
	s, err := jsonutil.UnmarshalString(jsonImpl.Unmarshal, data)
	if err != nil {
		return err
	}
	n.String, n.Valid = s, true
	return nil
}

// NullBool is a nullable bool column.
type NullBool struct {
	Bool  bool
	Valid bool
}

// Scan implements sql.Scanner.
func (n *NullBool) Scan(value interface{}) error {
	n.Valid = false
	if value == nil {
		n.Bool = false
		return nil
	}
	switch v := value.(type) {
	case bool:
		n.Bool, n.Valid = v, true
		return nil
	case []byte:
		b, err := strconv.ParseBool(string(v))
		if err != nil {
			return err
		}
		n.Bool, n.Valid = b, true
		return nil
	case string:
		b, err := strconv.ParseBool(v)
		if err != nil {
			return err
		}
		n.Bool, n.Valid = b, true
		return nil
	}
	return errors.New("dbx: cannot scan " + typeString(reflectValueOf(value)) + " into NullBool")
}

// Value implements driver.Valuer.
func (n NullBool) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return n.Bool, nil
}

// MarshalJSON renders the bare bool, or null when invalid. The literals are
// spelled directly: json.Marshal would route a bool through reflection for the
// same four bytes.
func (n NullBool) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte("null"), nil
	}
	if n.Bool {
		return []byte("true"), nil
	}
	return []byte("false"), nil
}

// UnmarshalJSON accepts null (invalid) or a JSON bool.
func (n *NullBool) UnmarshalJSON(data []byte) error {
	n.Valid = false
	if jsonutil.IsNull(data) {
		n.Bool = false
		return nil
	}
	b, err := strconv.ParseBool(string(data))
	if err != nil {
		return err
	}
	n.Bool, n.Valid = b, true
	return nil
}

// NullInt is a nullable int column.
type NullInt struct {
	Int   int
	Valid bool
}

// Scan implements sql.Scanner, accepting what database/sql accepts for an
// int: int, int64, float64 (truncated), []byte and string digits.
func (n *NullInt) Scan(value interface{}) error {
	n.Valid = false
	if value == nil {
		n.Int = 0
		return nil
	}
	i, err := scanInt64(value)
	if err != nil {
		return err
	}
	n.Int, n.Valid = int(i), true
	return nil
}

// Value implements driver.Valuer.
func (n NullInt) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return n.Int, nil
}

// MarshalJSON renders the bare number, or null when invalid. MarshalInt64 is
// the whole story: strconv's digits are byte for byte what encoding/json emits.
func (n NullInt) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte("null"), nil
	}
	return jsonutil.MarshalInt64(int64(n.Int)), nil
}

// UnmarshalJSON accepts null (invalid) or a JSON number.
func (n *NullInt) UnmarshalJSON(data []byte) error {
	n.Valid = false
	if jsonutil.IsNull(data) {
		n.Int = 0
		return nil
	}
	v, err := jsonutil.UnmarshalInt(data)
	if err != nil {
		return err
	}
	n.Int, n.Valid = v, true
	return nil
}

// NullInt32 is a nullable int32 column: the width of a SQL Server INT or MySQL
// INT. A driver value outside the int32 range errors instead of silently
// dropping the high bits.
type NullInt32 struct {
	Int32 int32
	Valid bool
}

// Scan implements sql.Scanner, accepting what database/sql accepts for an
// integer — int, int64, float64 (truncated), []byte and string digits — but
// only within the int32 range.
func (n *NullInt32) Scan(value interface{}) error {
	n.Valid = false
	if value == nil {
		n.Int32 = 0
		return nil
	}
	i, err := scanInt64(value)
	if err != nil {
		return err
	}
	if i < math.MinInt32 || i > math.MaxInt32 {
		return errors.New("dbx: " + strconv.FormatInt(i, 10) + " out of int32 range for NullInt32")
	}
	n.Int32, n.Valid = int32(i), true
	return nil
}

// Value implements driver.Valuer.
func (n NullInt32) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return n.Int32, nil
}

// MarshalJSON renders the bare number, or null when invalid.
func (n NullInt32) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte("null"), nil
	}
	return jsonutil.MarshalInt64(int64(n.Int32)), nil
}

// UnmarshalJSON accepts null (invalid) or a JSON number within int32; a number
// too large for the column errors through UnmarshalInt32.
func (n *NullInt32) UnmarshalJSON(data []byte) error {
	n.Valid = false
	if jsonutil.IsNull(data) {
		n.Int32 = 0
		return nil
	}
	v, err := jsonutil.UnmarshalInt32(data)
	if err != nil {
		return err
	}
	n.Int32, n.Valid = v, true
	return nil
}

// NullInt64 is a nullable int64 column.
type NullInt64 struct {
	Int64 int64
	Valid bool
}

// Scan implements sql.Scanner, accepting what database/sql accepts for an
// int64: int, int64, float64 (truncated), []byte and string digits.
func (n *NullInt64) Scan(value interface{}) error {
	n.Valid = false
	if value == nil {
		n.Int64 = 0
		return nil
	}
	i, err := scanInt64(value)
	if err != nil {
		return err
	}
	n.Int64, n.Valid = i, true
	return nil
}

// Value implements driver.Valuer.
func (n NullInt64) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return n.Int64, nil
}

// MarshalJSON renders the bare number, or null when invalid.
func (n NullInt64) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte("null"), nil
	}
	return jsonutil.MarshalInt64(n.Int64), nil
}

// UnmarshalJSON accepts null (invalid) or a JSON number.
func (n *NullInt64) UnmarshalJSON(data []byte) error {
	n.Valid = false
	if jsonutil.IsNull(data) {
		n.Int64 = 0
		return nil
	}
	v, err := jsonutil.UnmarshalInt64(data)
	if err != nil {
		return err
	}
	n.Int64, n.Valid = v, true
	return nil
}

// NullFloat32 is a nullable float32 column: the width of a SQL Server REAL or
// MySQL FLOAT. A driver value narrows to float32 like any float conversion —
// precision beyond the column's width is lost silently, exactly as SQL itself
// would round it.
type NullFloat32 struct {
	Float32 float32
	Valid   bool
}

// Scan implements sql.Scanner, accepting what database/sql accepts for a
// float: float32, float64, int, int64, []byte and string digits.
func (n *NullFloat32) Scan(value interface{}) error {
	n.Valid = false
	if value == nil {
		n.Float32 = 0
		return nil
	}
	f, err := scanFloat(value)
	if err != nil {
		return err
	}
	n.Float32, n.Valid = float32(f), true
	return nil
}

// Value implements driver.Valuer.
func (n NullFloat32) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return n.Float32, nil
}

// MarshalJSON renders the bare number, or null when invalid.
func (n NullFloat32) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte("null"), nil
	}
	return jsonutil.MarshalFloat32(n.Float32)
}

// UnmarshalJSON accepts null (invalid) or a JSON number.
func (n *NullFloat32) UnmarshalJSON(data []byte) error {
	n.Valid = false
	if jsonutil.IsNull(data) {
		n.Float32 = 0
		return nil
	}
	v, err := jsonutil.UnmarshalFloat32(data)
	if err != nil {
		return err
	}
	n.Float32, n.Valid = v, true
	return nil
}

// NullFloat64 is a nullable float64 column.
type NullFloat64 struct {
	Float64 float64
	Valid   bool
}

// Scan implements sql.Scanner, accepting what database/sql accepts for a
// float64: float64, int, int64, []byte and string digits.
func (n *NullFloat64) Scan(value interface{}) error {
	n.Valid = false
	if value == nil {
		n.Float64 = 0
		return nil
	}
	f, err := scanFloat(value)
	if err != nil {
		return err
	}
	n.Float64, n.Valid = f, true
	return nil
}

// Value implements driver.Valuer.
func (n NullFloat64) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return n.Float64, nil
}

// MarshalJSON renders the bare number, or null when invalid. jsonutil replicates
// encoding/json's float encoder, so the output matches the standard library
// byte for byte — including rejecting NaN and Inf, which a bare
// strconv.AppendFloat would emit as invalid JSON.
func (n NullFloat64) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte("null"), nil
	}
	return jsonutil.MarshalFloat64(n.Float64)
}

// UnmarshalJSON accepts null (invalid) or a JSON number.
func (n *NullFloat64) UnmarshalJSON(data []byte) error {
	n.Valid = false
	if jsonutil.IsNull(data) {
		n.Float64 = 0
		return nil
	}
	v, err := jsonutil.UnmarshalFloat64(data)
	if err != nil {
		return err
	}
	n.Float64, n.Valid = v, true
	return nil
}

// NullTime is a nullable timestamp column.
type NullTime struct {
	Time  time.Time
	Valid bool
}

// Scan implements sql.Scanner: nil sets Valid=false; a string or []byte is
// parsed as RFC3339, the layout database/sql itself uses for timestamps.
func (n *NullTime) Scan(value interface{}) error {
	n.Valid = false
	if value == nil {
		n.Time = time.Time{}
		return nil
	}
	switch v := value.(type) {
	case time.Time:
		n.Time, n.Valid = v, true
		return nil
	case string:
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return err
		}
		n.Time, n.Valid = t, true
		return nil
	case []byte:
		return n.Scan(string(v))
	}
	return errors.New("dbx: cannot scan " + typeString(reflectValueOf(value)) + " into NullTime")
}

// Value implements driver.Valuer.
func (n NullTime) Value() (driver.Value, error) {
	if !n.Valid {
		return nil, nil
	}
	return n.Time, nil
}

// MarshalJSON renders the bare timestamp (RFC3339 via time.Time's own
// marshaler), or null when invalid.
func (n NullTime) MarshalJSON() ([]byte, error) {
	if !n.Valid {
		return []byte("null"), nil
	}
	return n.Time.MarshalJSON()
}

// UnmarshalJSON accepts null (invalid) or a JSON timestamp string.
func (n *NullTime) UnmarshalJSON(data []byte) error {
	if jsonutil.IsNull(data) {
		n.Time, n.Valid = time.Time{}, false
		return nil
	}
	err := n.Time.UnmarshalJSON(data)
	n.Valid = err == nil
	return err
}

// NullInts is a nullable column holding a list of int as a JSON array in a
// TEXT / JSON column. See NullInt64s for the reasoning.
type NullInts []int

// Scan implements sql.Scanner.
func (n *NullInts) Scan(value interface{}) error {
	*n = nil
	switch v := value.(type) {
	case nil:
		return nil
	case NullInts:
		*n = v
		return nil
	case []int:
		*n = v
		return nil
	case []byte:
		var out []int
		if err := jsonImpl.Unmarshal(v, &out); err != nil {
			return err
		}
		*n = out
		return nil
	case string:
		var out []int
		if err := jsonImpl.Unmarshal([]byte(v), &out); err != nil {
			return err
		}
		*n = out
		return nil
	}
	return errors.New("dbx: cannot scan " + typeString(reflectValueOf(value)) + " into NullInts")
}

// Value implements driver.Valuer.
func (n NullInts) Value() (driver.Value, error) {
	if n == nil {
		return nil, nil
	}
	b, err := jsonImpl.Marshal([]int(n))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// NullInt64s is a nullable column holding a list of int64 as a JSON array
// in a TEXT / JSON column: "[1,2,3]". None of the dialects dbx targets has a
// native integer-array column type, so JSON text is the one representation
// they all store.
//
// It is a slice, not a struct with a Valid flag, so the three properties of
// the other Null types hold without repeating them: nil is NULL, reflect
// reports a nil slice as IsZero so omitempty skips the column, and
// encoding/json already renders nil as null and a list as [1,2,3] — no
// MarshalJSON needed. A non-nil empty slice is a real empty list and writes
// "[]", which is not the same as NULL.
type NullInt64s []int64

// Scan implements sql.Scanner: nil clears the list, a string or []byte is
// decoded as a JSON array, and a driver that returns the typed slice directly
// is taken as is. The list is decoded into a temporary first, so a malformed
// array never leaves a half-filled list in the field.
func (n *NullInt64s) Scan(value interface{}) error {
	*n = nil
	switch v := value.(type) {
	case nil:
		return nil
	case NullInt64s:
		*n = v
		return nil
	case []int64:
		*n = v
		return nil
	case []byte:
		var out []int64
		if err := jsonImpl.Unmarshal(v, &out); err != nil {
			return err
		}
		*n = out
		return nil
	case string:
		var out []int64
		if err := jsonImpl.Unmarshal([]byte(v), &out); err != nil {
			return err
		}
		*n = out
		return nil
	}
	return errors.New("dbx: cannot scan " + typeString(reflectValueOf(value)) + " into NullInt64s")
}

// Value implements driver.Valuer: nil writes NULL, a list writes its JSON
// form. The array leaves as a string rather than the []byte Marshal returned,
// because a []byte parameter is routed to a binary value by drivers such as
// lib/pq, which a TEXT or JSON column cannot accept.
func (n NullInt64s) Value() (driver.Value, error) {
	if n == nil {
		return nil, nil
	}
	b, err := jsonImpl.Marshal([]int64(n))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// NullStrings is a nullable column holding a list of strings as a JSON
// array in a TEXT / JSON column. See NullInt64s for the reasoning.
type NullStrings []string

// Scan implements sql.Scanner.
func (n *NullStrings) Scan(value interface{}) error {
	*n = nil
	switch v := value.(type) {
	case nil:
		return nil
	case NullStrings:
		*n = v
		return nil
	case []string:
		*n = v
		return nil
	case []byte:
		var out []string
		if err := jsonImpl.Unmarshal(v, &out); err != nil {
			return err
		}
		*n = out
		return nil
	case string:
		var out []string
		if err := jsonImpl.Unmarshal([]byte(v), &out); err != nil {
			return err
		}
		*n = out
		return nil
	}
	return errors.New("dbx: cannot scan " + typeString(reflectValueOf(value)) + " into NullStrings")
}

// Value implements driver.Valuer.
func (n NullStrings) Value() (driver.Value, error) {
	if n == nil {
		return nil, nil
	}
	b, err := jsonImpl.Marshal([]string(n))
	if err != nil {
		return nil, err
	}
	return string(b), nil
}

// scanInt64 converts a driver value the way database/sql converts into an
// integer: exact ints pass through, floats are truncated, []byte and string
// are parsed as base-10 digits. bool is deliberately refused — silently
// mapping true to 1 would hide a schema mismatch.
func scanInt64(value interface{}) (int64, error) {
	switch v := value.(type) {
	case int:
		return int64(v), nil
	case int32:
		return int64(v), nil
	case int64:
		return v, nil
	case float64:
		return int64(v), nil
	case []byte:
		return strconv.ParseInt(string(v), 10, 64)
	case string:
		return strconv.ParseInt(v, 10, 64)
	}
	return 0, errors.New("dbx: cannot scan " + typeString(reflectValueOf(value)) + " into an integer column")
}

// scanFloat converts a driver value the way database/sql converts into a
// float: exact floats and ints pass through, []byte and string are parsed.
// bool is deliberately refused — silently mapping true to 1 would hide a
// schema mismatch.
func scanFloat(value interface{}) (float64, error) {
	switch v := value.(type) {
	case float32:
		return float64(v), nil
	case float64:
		return v, nil
	case int:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case []byte:
		return strconv.ParseFloat(string(v), 64)
	case string:
		return strconv.ParseFloat(v, 64)
	}
	return 0, errors.New("dbx: cannot scan " + typeString(reflectValueOf(value)) + " into a float column")
}

// reflectValueOf keeps the error wording aligned with dest.go's typeString
// without importing reflect into every Scan switch above.
func reflectValueOf(v interface{}) reflect.Value { return reflect.ValueOf(v) }
