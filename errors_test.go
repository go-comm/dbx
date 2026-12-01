package dbx

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// --- fake driver error types for classification tests ---

// fakeCodeErr simulates a driver error with a Code() method (modernc sqlite).
type fakeCodeErr struct{ code int }

func (e *fakeCodeErr) Error() string { return "fake code error" }
func (e *fakeCodeErr) Code() int     { return e.code }

// fakeMySQLErr simulates *mysql.MySQLError (Number field).
type fakeMySQLErr struct {
	Number  int
	Message string
}

func (e *fakeMySQLErr) Error() string { return e.Message }

// fakePQErr simulates *pq.Error (Code string field).
type fakePQErr struct {
	Code string
}

func (e *fakePQErr) Error() string { return e.Code }

// fakeSQLiteErr simulates *sqlite3.Error (Code/ExtendedCode fields).
type fakeSQLiteErr struct {
	Code         int
	ExtendedCode int
}

func (e *fakeSQLiteErr) Error() string {
	return "fake sqlite error"
}

// --- classifier unit tests ---

func TestClassifyCode(t *testing.T) {
	cases := []struct {
		code int
		want error
	}{
		{1062, ErrConstraint},
		{1452, ErrForeignKey},
		{1146, ErrNoTable},
		{1213, ErrDeadlock},
		{19, ErrConstraint},
		{2067, ErrConstraint},
		{787, ErrForeignKey},
		{5, ErrDeadlock},
		{6, ErrDeadlock},
		{1555, ErrDeadlock},
		{9999, nil},
	}
	for _, c := range cases {
		if got := classifyCode(c.code); got != c.want {
			t.Errorf("classifyCode(%d) = %v, want %v", c.code, got, c.want)
		}
	}
}

func TestClassifyState(t *testing.T) {
	cases := []struct {
		state string
		want  error
	}{
		{"23505", ErrConstraint},
		{"23503", ErrForeignKey},
		{"42P01", ErrNoTable},
		{"40P01", ErrDeadlock},
		{"42601", nil},
	}
	for _, c := range cases {
		if got := classifyState(c.state); got != c.want {
			t.Errorf("classifyState(%q) = %v, want %v", c.state, got, c.want)
		}
	}
}

func TestClassifyText(t *testing.T) {
	cases := []struct {
		msg  string
		want error
	}{
		{"UNIQUE constraint failed: t_user.username", ErrConstraint},
		{"duplicate key value violates unique constraint \"idx\"", ErrConstraint},
		{"Error 1062: Duplicate entry 'x' for key 'PRIMARY'", ErrConstraint},
		{"FOREIGN KEY constraint failed: t_order.user_id", ErrForeignKey},
		{"foreign key constraint fails", ErrForeignKey},
		{"Error 1452: Cannot add or update a child row", ErrForeignKey},
		{"no such table: t_user", ErrNoTable},
		{"Table 'db.t_user' doesn't exist", ErrNoTable},
		{"relation \"users\" does not exist", ErrNoTable},
		{"Deadlock found when trying to get lock", ErrDeadlock},
		{"deadlock detected", ErrDeadlock},
		{"database is locked", ErrDeadlock},
		{"some random failure", nil},
	}
	for _, c := range cases {
		got := classifyText(c.msg)
		if got != c.want {
			t.Errorf("classifyText(%q) = %v, want %v", c.msg, got, c.want)
		}
	}
}

func TestClassify_L1_Interface(t *testing.T) {
	// modernc sqlite: implements Code() int.
	cases := []struct {
		code int
		want error
	}{
		{2067, ErrConstraint},
		{787, ErrForeignKey},
		{5, ErrDeadlock},
		{42, nil},
	}
	for _, c := range cases {
		err := &fakeCodeErr{code: c.code}
		got := classify(err)
		if got != c.want {
			t.Errorf("classify(fakeCodeErr{%d}) = %v, want %v", c.code, got, c.want)
		}
	}
}

func TestClassify_L2_Reflection_MySQL(t *testing.T) {
	// go-sql-driver/mysql: *MySQLError has Number int field.
	cases := []struct {
		code int
		want error
	}{
		{1062, ErrConstraint},
		{1452, ErrForeignKey},
		{1146, ErrNoTable},
		{1213, ErrDeadlock},
		{9999, nil}, // unknown code falls through to text
	}
	for _, c := range cases {
		err := &fakeMySQLErr{Number: c.code, Message: "Error"}
		got := classify(err)
		if got != c.want {
			t.Errorf("classify(fakeMySQLErr{Number:%d}) = %v, want %v", c.code, got, c.want)
		}
	}
}

func TestClassify_L2_Reflection_SQLite(t *testing.T) {
	// mattn/go-sqlite3: *sqlite3.Error has Code and ExtendedCode int fields.
	err := &fakeSQLiteErr{Code: 19, ExtendedCode: 2067}
	if got := classify(err); got != ErrConstraint {
		t.Errorf("classify(sqlite unique) = %v, want ErrConstraint", got)
	}
	err = &fakeSQLiteErr{Code: 19, ExtendedCode: 787}
	if got := classify(err); got != ErrForeignKey {
		t.Errorf("classify(sqlite fk) = %v, want ErrForeignKey", got)
	}
}

func TestClassify_L2_Reflection_PQ(t *testing.T) {
	// lib/pq: *pq.Error has Code string field (SQLSTATE).
	cases := []struct {
		code string
		want error
	}{
		{"23505", ErrConstraint},
		{"23503", ErrForeignKey},
		{"42P01", ErrNoTable},
		{"40P01", ErrDeadlock},
	}
	for _, c := range cases {
		err := &fakePQErr{Code: c.code}
		got := classify(err)
		if got != c.want {
			t.Errorf("classify(fakePQErr{Code:%q}) = %v, want %v", c.code, got, c.want)
		}
	}
}

// --- wrapQuery integration tests ---

func TestWrapQuery_SentinelReachable(t *testing.T) {
	db, st := newFakeDB(t)
	st.ExecErr = &fakeCodeErr{code: 2067} // UNIQUE constraint via Code() method

	m := MustModel(new(userModel))
	_, err := m.InsertContext(context.Background(), db, &userModel{ID: "1", Username: "bob"})
	if err == nil {
		t.Fatal("expected error from ExecErr")
	}

	// The sentinel is reachable.
	if !errors.Is(err, ErrConstraint) {
		t.Errorf("errors.Is(err, ErrConstraint) = false, want true; err = %v", err)
	}

	// The original driver error is still reachable (A4 contract).
	var ce codeError
	if !errors.As(err, &ce) {
		t.Errorf("errors.As(err, codeError) = false, want true; err = %v", err)
	}

	// Other sentinels do not match.
	if errors.Is(err, ErrForeignKey) || errors.Is(err, ErrNoTable) || errors.Is(err, ErrDeadlock) {
		t.Errorf("a wrong sentinel matched; err = %v", err)
	}
}

func TestWrapQuery_ReflectionMySQL(t *testing.T) {
	db, st := newFakeDB(t)
	st.ExecErr = &fakeMySQLErr{Number: 1062, Message: "Error 1062: Duplicate entry"}

	m := MustModel(new(userModel))
	_, err := m.InsertContext(context.Background(), db, &userModel{ID: "1", Username: "bob"})
	if err == nil {
		t.Fatal("expected error from ExecErr")
	}

	if !errors.Is(err, ErrConstraint) {
		t.Errorf("errors.Is(err, ErrConstraint) = false, want true; err = %v", err)
	}

	// The original MySQL error is still reachable.
	var mysqlErr *fakeMySQLErr
	if !errors.As(err, &mysqlErr) {
		t.Errorf("errors.As(err, *fakeMySQLErr) = false, want true; err = %v", err)
	}
}

func TestWrapQuery_ReflectionPQ(t *testing.T) {
	db, st := newFakeDB(t)
	st.ExecErr = &fakePQErr{Code: "23505"}

	m := MustModel(new(userModel))
	_, err := m.InsertContext(context.Background(), db, &userModel{ID: "1", Username: "bob"})
	if err == nil {
		t.Fatal("expected error from ExecErr")
	}

	if !errors.Is(err, ErrConstraint) {
		t.Errorf("errors.Is(err, ErrConstraint) = false, want true; err = %v", err)
	}
}

func TestWrapQuery_TextFallback(t *testing.T) {
	db, st := newFakeDB(t)
	st.ExecErr = errors.New("UNIQUE constraint failed: t_user.username")

	m := MustModel(new(userModel))
	_, err := m.InsertContext(context.Background(), db, &userModel{ID: "1", Username: "bob"})
	if err == nil {
		t.Fatal("expected error from ExecErr")
	}

	if !errors.Is(err, ErrConstraint) {
		t.Errorf("errors.Is(err, ErrConstraint) = false, want true; err = %v", err)
	}
}

func TestWrapQuery_Unclassified(t *testing.T) {
	db, st := newFakeDB(t)
	st.ExecErr = errors.New("some random failure")

	m := MustModel(new(userModel))
	_, err := m.InsertContext(context.Background(), db, &userModel{ID: "1", Username: "bob"})
	if err == nil {
		t.Fatal("expected error from ExecErr")
	}

	// No sentinel matches for an unclassified error.
	if errors.Is(err, ErrConstraint) || errors.Is(err, ErrForeignKey) ||
		errors.Is(err, ErrNoTable) || errors.Is(err, ErrDeadlock) {
		t.Errorf("an unclassified error matched a sentinel; err = %v", err)
	}

	// The original driver error is still reachable.
	if !errors.Is(err, st.ExecErr) {
		t.Errorf("errors.Is(err, original) = false, want true; err = %v", err)
	}
}

// --- dbError method tests ---

func TestDbError_Error(t *testing.T) {
	cause := errors.New("UNIQUE constraint failed: t_user.username")
	query := "INSERT INTO t_user (id,username) VALUES (?,?)"

	// With sentinel.
	e := &dbError{sentinel: ErrConstraint, cause: cause, query: query}
	got := e.Error()
	if !strings.Contains(got, "constraint violation") {
		t.Errorf("Error() = %q, want it to mention the sentinel", got)
	}
	if !strings.Contains(got, "UNIQUE constraint failed") {
		t.Errorf("Error() = %q, want it to mention the cause", got)
	}
	if !strings.Contains(got, "INSERT INTO t_user") {
		t.Errorf("Error() = %q, want it to mention the query", got)
	}

	// Without sentinel.
	e2 := &dbError{cause: cause, query: query}
	got2 := e2.Error()
	if strings.Contains(got2, "constraint violation") {
		t.Errorf("unclassified Error() = %q, want no sentinel text", got2)
	}
	if !strings.Contains(got2, "UNIQUE constraint failed") {
		t.Errorf("unclassified Error() = %q, want it to mention the cause", got2)
	}
}

func TestDbError_Is(t *testing.T) {
	e := &dbError{sentinel: ErrConstraint, cause: errors.New("x"), query: "q"}

	if !e.Is(ErrConstraint) {
		t.Error("Is(ErrConstraint) = false, want true")
	}
	if e.Is(ErrForeignKey) {
		t.Error("Is(ErrForeignKey) = true, want false")
	}
	if e.Is(nil) {
		t.Error("Is(nil) = true, want false")
	}
	// When sentinel is nil, no target matches.
	e2 := &dbError{cause: errors.New("x"), query: "q"}
	if e2.Is(ErrConstraint) {
		t.Error("unclassified Is(ErrConstraint) = true, want false")
	}
}

func TestDbError_Unwrap(t *testing.T) {
	cause := errors.New("original driver error")
	e := &dbError{sentinel: ErrConstraint, cause: cause, query: "q"}
	if e.Unwrap() != cause {
		t.Errorf("Unwrap() = %v, want %v", e.Unwrap(), cause)
	}
}

// --- ErrNoRows still returns unwrapped ---

func TestErrNoRows_Unwrapped(t *testing.T) {
	db, _ := newFakeDB(t)
	m := MustModel(new(userModel))

	var u userModel
	err := m.GetContext(context.Background(), db, &u, "", "id=?", "nonexistent")
	if !errors.Is(err, ErrNoRows) {
		t.Errorf("GetContext error = %v, want ErrNoRows", err)
	}
}
