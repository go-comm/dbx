package dbx

import (
	"context"
	"database/sql/driver"
	"reflect"
	"strings"
	"testing"
)

// TestIn_ExpandsSlice expands a slice into one placeholder per element and
// flattens the arguments, leaving a trailing scalar in place.
func TestIn_ExpandsSlice(t *testing.T) {
	cond, args, err := In("id in (?) and status = ?", []int{1, 2, 3}, "active")
	if err != nil {
		t.Fatalf("In error: %v", err)
	}
	if want := "id in (?,?,?) and status = ?"; cond != want {
		t.Errorf("cond = %q, want %q", cond, want)
	}
	want := []interface{}{1, 2, 3, "active"}
	if !equalInterfaceSlice(args, want) {
		t.Errorf("args = %#v, want %#v", args, want)
	}
}

// TestIn_ScalarPassthrough keeps a scalar argument as a single placeholder.
func TestIn_ScalarPassthrough(t *testing.T) {
	cond, args, err := In("username = ?", "bob")
	if err != nil {
		t.Fatalf("In error: %v", err)
	}
	if cond != "username = ?" {
		t.Errorf("cond = %q, want %q", cond, "username = ?")
	}
	if !equalInterfaceSlice(args, []interface{}{"bob"}) {
		t.Errorf("args = %#v, want [bob]", args)
	}
}

// TestIn_EmptySlice_NULL expands an empty slice to IN (NULL), not to a
// dangling "()" which no dialect accepts.
func TestIn_EmptySlice_NULL(t *testing.T) {
	cond, args, err := In("id in (?)", []int{})
	if err != nil {
		t.Fatalf("In error: %v", err)
	}
	if want := "id in (NULL)"; cond != want {
		t.Errorf("cond = %q, want %q", cond, want)
	}
	if len(args) != 0 {
		t.Errorf("args = %#v, want empty", args)
	}
}

// TestIn_StringSlice expands a []string like any other slice.
func TestIn_StringSlice(t *testing.T) {
	cond, args, err := In("name in (?)", []string{"a", "b"})
	if err != nil {
		t.Fatalf("In error: %v", err)
	}
	if want := "name in (?,?)"; cond != want {
		t.Errorf("cond = %q, want %q", cond, want)
	}
	if !equalInterfaceSlice(args, []interface{}{"a", "b"}) {
		t.Errorf("args = %#v, want [a b]", args)
	}
}

// TestIn_ByteSlice_SingleValue treats []byte as one binary value, so it does
// not expand — binding a BLOB into a single placeholder.
func TestIn_ByteSlice_SingleValue(t *testing.T) {
	cond, args, err := In("data = ?", []byte{0x01, 0x02})
	if err != nil {
		t.Fatalf("In error: %v", err)
	}
	if cond != "data = ?" {
		t.Errorf("cond = %q, want %q", cond, "data = ?")
	}
	if len(args) != 1 {
		t.Fatalf("args = %#v, want 1 element", args)
	}
	if b, ok := args[0].([]byte); !ok || !reflect.DeepEqual(b, []byte{0x01, 0x02}) {
		t.Errorf("args[0] = %#v, want the original []byte", args[0])
	}
}

// TestIn_QuotedQuestionMark skips a "?" inside a quoted string.
func TestIn_QuotedQuestionMark(t *testing.T) {
	cond, args, err := In("note = 'what?' and id in (?)", []int{5})
	if err != nil {
		t.Fatalf("In error: %v", err)
	}
	if want := "note = 'what?' and id in (?)"; cond != want {
		t.Errorf("cond = %q, want %q", cond, want)
	}
	if !equalInterfaceSlice(args, []interface{}{5}) {
		t.Errorf("args = %#v, want [5]", args)
	}
}

// TestIn_TooFewArgs reports an error when a "?" has no matching argument.
func TestIn_TooFewArgs(t *testing.T) {
	if _, _, err := In("id = ?"); err == nil {
		t.Fatal("expected an error for a placeholder without an argument")
	}
}

// TestIn_LeftoverArgs reports an error when more arguments are passed than the
// condition has placeholders.
func TestIn_LeftoverArgs(t *testing.T) {
	if _, _, err := In("id = ?", 1, 2); err == nil {
		t.Fatal("expected an error for an unbound argument")
	}
}

// TestIn_NilSlice treats a nil slice as empty and expands to NULL.
func TestIn_NilSlice(t *testing.T) {
	cond, args, err := In("id in (?)", []int(nil))
	if err != nil {
		t.Fatalf("In error: %v", err)
	}
	if want := "id in (NULL)"; cond != want {
		t.Errorf("cond = %q, want %q", cond, want)
	}
	if len(args) != 0 {
		t.Errorf("args = %#v, want empty", args)
	}
}

// TestIn_EndToEnd drives a ListContext through the expanded condition and
// verifies the query reaches the driver with the flattened argument list.
func TestIn_EndToEnd(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{
		{int64(1), "a"},
		{int64(2), "b"},
	}

	cond, args, err := In("id in (?)", []int{1, 2})
	if err != nil {
		t.Fatalf("In error: %v", err)
	}
	m := MustModel(new(userModel))
	var out []userInfo
	if err := m.ListContext(context.Background(), db, &out, "", cond, args...); err != nil {
		t.Fatalf("ListContext error: %v", err)
	}
	q := st.lastQuery()
	if !strings.Contains(q, "id in (?,?)") {
		t.Errorf("query = %q, want an expanded IN list", q)
	}
	got := st.lastArgs()
	if len(got) != 2 || got[0] != int64(1) || got[1] != int64(2) {
		t.Errorf("args = %v, want [1 2]", got)
	}
}

// TestIn_NumberedDialect rewrites the expanded "?" placeholders to $1,$2,… in
// a Postgres-style model, keeping the numbering monotonic.
func TestIn_NumberedDialect(t *testing.T) {
	m := withDialect(t, DialectPostgres)
	cond, args, err := In("id in (?) and status = ?", []int{1, 2}, "ok")
	if err != nil {
		t.Fatalf("In error: %v", err)
	}
	// In produces "?"-placeholders; the model then numbers them.
	got := m.renderCond(&ph{style: phDollar}, cond)
	if want := "id in ($1,$2) and status = $3"; got != want {
		t.Errorf("renderCond = %q, want %q", got, want)
	}
	if !equalInterfaceSlice(args, []interface{}{1, 2, "ok"}) {
		t.Errorf("args = %#v, want [1 2 ok]", args)
	}
}
