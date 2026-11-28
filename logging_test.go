package dbx

import (
	"bytes"
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestSetLogger_CapturesQueryAndArgs verifies that the global logger is called
// with the query, actual parameter values, duration, and nil error on success.
func TestSetLogger_CapturesQueryAndArgs(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{int64(1), "alice"}}

	var capturedQuery string
	var capturedArgs []interface{}
	var capturedDuration time.Duration
	var capturedErr error

	SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
		capturedQuery = query
		capturedArgs = args
		capturedDuration = d
		capturedErr = err
	})
	t.Cleanup(func() { SetLogger(nil) })

	m := MustModel(new(userModel))
	u := &userModel{ID: "1", Username: "alice"}
	// Empty whereClause: the model reads the PK from dest (ID="1") and appends
	// it to the arguments — pass no explicit args, else they duplicate.
	err := m.GetContext(context.Background(), db, u, "", "")

	if err != nil {
		t.Fatalf("GetContext error: %v", err)
	}
	if capturedQuery == "" {
		t.Fatal("logger not called")
	}
	if capturedErr != nil {
		t.Errorf("capturedErr = %v, want nil", capturedErr)
	}
	if len(capturedArgs) != 1 || capturedArgs[0] != "1" {
		t.Errorf("capturedArgs = %v, want [\"1\"]", capturedArgs)
	}
	if capturedDuration < 0 {
		t.Errorf("capturedDuration = %v, want non-negative", capturedDuration)
	}
}

// TestSetLogger_CapturesError verifies that the logger is called with the
// driver error on a failed query.
func TestSetLogger_CapturesError(t *testing.T) {
	db, st := newFakeDB(t)
	st.QueryErr = errors.New("driver: connection reset")

	var capturedErr error

	SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
		capturedErr = err
	})
	t.Cleanup(func() { SetLogger(nil) })

	m := MustModel(new(userModel))
	_ = m.GetContext(context.Background(), db, &userModel{}, "", "", "1")

	if capturedErr == nil {
		t.Fatal("logger not called with error")
	}
	// The logger sees the final wrapped error, which annotates the driver
	// error with the statement.
	if !strings.Contains(capturedErr.Error(), st.QueryErr.Error()) {
		t.Errorf("capturedErr = %v, want it to carry the driver error %q", capturedErr, st.QueryErr)
	}
}

// TestSetLogger_LogsScanError is the core reason logging lives inside the
// model methods rather than wrapping the DB interface: a query that succeeds
// at the driver level but fails during row scanning must still be reported,
// with the scan error as the final err.
func TestSetLogger_LogsScanError(t *testing.T) {
	db, st := newFakeDB(t)
	// CreatedAt is int64; "not-a-number" cannot convert, so Scan fails while
	// the query itself returned rows successfully.
	st.Cols = []string{"id", "created_at"}
	st.Rows = [][]driver.Value{{"x1", "not-a-number"}}

	var capturedQuery string
	var capturedErr error

	SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
		capturedQuery = query
		capturedErr = err
	})
	t.Cleanup(func() { SetLogger(nil) })

	m := MustModel(new(embeddedModel))
	err := m.GetContext(context.Background(), db, &embeddedModel{}, "", "id=?", "x1")

	if err == nil {
		t.Fatal("expected a scan error from GetContext")
	}
	if capturedQuery == "" {
		t.Fatal("logger not called for a scan failure")
	}
	// This is what logDB wrapping QueryContext could never observe: the error
	// surfaces only while consuming rows, after QueryContext has returned.
	if !strings.Contains(capturedErr.Error(), "not-a-number") {
		t.Errorf("capturedErr = %v, want it to carry the scan conversion failure", capturedErr)
	}
}

// TestSetLogger_ExecPath verifies that ExecContext calls (Insert/Update/Delete)
// are logged with result info.
func TestSetLogger_ExecPath(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 3

	var capturedQuery string
	var capturedArgs []interface{}
	var capturedErr error

	SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
		capturedQuery = query
		capturedArgs = args
		capturedErr = err
	})
	t.Cleanup(func() { SetLogger(nil) })

	m := MustModel(new(userModel))
	_, err := m.InsertContext(context.Background(), db, &userModel{ID: "1", Username: "bob"})

	if err != nil {
		t.Fatalf("InsertContext error: %v", err)
	}
	if capturedQuery == "" {
		t.Fatal("logger not called for ExecContext")
	}
	if capturedErr != nil {
		t.Errorf("capturedErr = %v, want nil", capturedErr)
	}
	if len(capturedArgs) != 2 || capturedArgs[0] != "1" || capturedArgs[1] != "bob" {
		t.Errorf("capturedArgs = %v, want [\"1\" \"bob\"]", capturedArgs)
	}
}

// TestSetLogger_NilLogger_NoPanic verifies that calling methods with a nil
// logger (the default) does not panic and works normally.
func TestSetLogger_NilLogger_NoPanic(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{int64(1), "carol"}}

	m := MustModel(new(userModel))
	u := &userModel{ID: "1", Username: "carol"}
	// No logger set: startTimer returns an inert timer whose finish is a no-op.
	err := m.GetContext(context.Background(), db, u, "", "")

	if err != nil {
		t.Fatalf("GetContext error with nil logger: %v", err)
	}
	if u.Username != "carol" {
		t.Errorf("scan failed: username = %q", u.Username)
	}
}

// TestSetLogger_QueryContext logs the raw query helper.
func TestSetLogger_QueryContext(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "name"}
	st.Rows = [][]driver.Value{{int64(42), "dave"}}

	var capturedQuery string
	var capturedArgs []interface{}
	var capturedErr error

	SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
		capturedQuery = query
		capturedArgs = args
		capturedErr = err
	})
	t.Cleanup(func() { SetLogger(nil) })

	var out []userInfo
	err := QueryContext(context.Background(), db, &out, "SELECT id, name FROM t_user WHERE id=?", 42)

	if err != nil {
		t.Fatalf("QueryContext error: %v", err)
	}
	if capturedQuery != "SELECT id, name FROM t_user WHERE id=?" {
		t.Errorf("capturedQuery = %q, want %q", capturedQuery, "SELECT id, name FROM t_user WHERE id=?")
	}
	if len(capturedArgs) != 1 || capturedArgs[0] != 42 {
		t.Errorf("capturedArgs = %v, want [42]", capturedArgs)
	}
	if capturedErr != nil {
		t.Errorf("capturedErr = %v, want nil", capturedErr)
	}
}

// TestSetLogger_QueryRowContext logs the raw query helper.
func TestSetLogger_QueryRowContext(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "name"}
	st.Rows = [][]driver.Value{{int64(99), "eve"}}

	var capturedQuery string
	var capturedArgs []interface{}
	var capturedErr error

	SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
		capturedQuery = query
		capturedArgs = args
		capturedErr = err
	})
	t.Cleanup(func() { SetLogger(nil) })

	var u userInfo
	err := QueryRowContext(context.Background(), db, &u, "SELECT id, name FROM t_user WHERE id=?", 99)

	if err != nil {
		t.Fatalf("QueryRowContext error: %v", err)
	}
	if capturedQuery != "SELECT id, name FROM t_user WHERE id=?" {
		t.Errorf("capturedQuery = %q, want %q", capturedQuery, "SELECT id, name FROM t_user WHERE id=?")
	}
	if len(capturedArgs) != 1 || capturedArgs[0] != 99 {
		t.Errorf("capturedArgs = %v, want [99]", capturedArgs)
	}
	if capturedErr != nil {
		t.Errorf("capturedErr = %v, want nil", capturedErr)
	}
}

// TestSetLogger_ConcurrentSafety verifies that SetLogger and startTimer/finish
// can be called concurrently without panics or data races. Only the
// package-level global (atomic logger value) is touched, so this stays race-free
// without stressing the fake driver's own bookkeeping.
func TestSetLogger_ConcurrentSafety(t *testing.T) {
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				SetLogger(func(q string, a []interface{}, d time.Duration, e error) {})
				startTimer().finish("SELECT 1", nil, nil)
				SetLogger(nil)
			}
		}()
	}
	wg.Wait()
	// Leave the global logger clean for any following test.
	SetLogger(nil)
}

// TestSetLogger_CountContext uses QueryContext internally and is logged.
func TestSetLogger_CountContext(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"n"}
	st.Rows = [][]driver.Value{{int64(7)}}

	var capturedQuery string
	var capturedArgs []interface{}
	var capturedErr error

	SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
		capturedQuery = query
		capturedArgs = args
		capturedErr = err
	})
	t.Cleanup(func() { SetLogger(nil) })

	m := MustModel(new(userModel))
	n, err := m.CountContext(context.Background(), db, "status=?", "active")

	if err != nil {
		t.Fatalf("CountContext error: %v", err)
	}
	if n != 7 {
		t.Errorf("CountContext = %d, want 7", n)
	}
	if capturedQuery == "" {
		t.Fatal("logger not called for CountContext")
	}
	if capturedErr != nil {
		t.Errorf("capturedErr = %v, want nil", capturedErr)
	}
	if len(capturedArgs) != 1 || capturedArgs[0] != "active" {
		t.Errorf("capturedArgs = %v, want [\"active\"]", capturedArgs)
	}
}

// TestSetLogger_ExecContext verifies the package-level raw ExecContext helper
// forwards the statement to the SQL logger and returns the driver result.
func TestSetLogger_ExecContext(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 5

	var capturedQuery string
	var capturedArgs []interface{}
	var capturedErr error

	SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
		capturedQuery = query
		capturedArgs = args
		capturedErr = err
	})
	t.Cleanup(func() { SetLogger(nil) })

	res, err := ExecContext(context.Background(), db,
		"DELETE FROM t_user WHERE status=?", "inactive")

	if err != nil {
		t.Fatalf("ExecContext error: %v", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		t.Fatalf("RowsAffected error: %v", err)
	}
	if n != 5 {
		t.Errorf("RowsAffected = %d, want 5", n)
	}
	if capturedQuery != "DELETE FROM t_user WHERE status=?" {
		t.Errorf("capturedQuery = %q, want %q", capturedQuery, "DELETE FROM t_user WHERE status=?")
	}
	if len(capturedArgs) != 1 || capturedArgs[0] != "inactive" {
		t.Errorf("capturedArgs = %v, want [\"inactive\"]", capturedArgs)
	}
	if capturedErr != nil {
		t.Errorf("capturedErr = %v, want nil", capturedErr)
	}
}

// TestSetLogger_ExecContext_Error verifies the raw ExecContext helper logs a
// failed statement with the driver error.
func TestSetLogger_ExecContext_Error(t *testing.T) {
	db, st := newFakeDB(t)
	st.ExecErr = errors.New("table does not exist")

	var capturedErr error
	var capturedQuery string

	SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
		capturedQuery = query
		capturedErr = err
	})
	t.Cleanup(func() { SetLogger(nil) })

	_, err := ExecContext(context.Background(), db, "DROP TABLE t_user")
	if err == nil {
		t.Fatal("expected a driver error from ExecContext")
	}
	// The raw helper passes the error through unwrapped.
	if !errors.Is(err, st.ExecErr) {
		t.Errorf("err = %v, want the raw driver error", err)
	}
	if capturedQuery != "DROP TABLE t_user" {
		t.Errorf("capturedQuery = %q, want %q", capturedQuery, "DROP TABLE t_user")
	}
	if capturedErr == nil {
		t.Fatal("logger not called with error")
	}
	if !errors.Is(capturedErr, st.ExecErr) {
		t.Errorf("capturedErr = %v, want the raw driver error", capturedErr)
	}
}

// TestStdLogger_Success verifies the standard-library logger factory writes a
// line carrying the query, arguments, duration and a nil error marker.
func TestStdLogger_Success(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{int64(1), "alice"}}

	var buf bytes.Buffer
	SetLogger(StdLogger(&buf))
	t.Cleanup(func() { SetLogger(nil) })

	m := MustModel(new(userModel))
	u := &userModel{ID: "1", Username: "alice"}
	if err := m.GetContext(context.Background(), db, u, "", ""); err != nil {
		t.Fatalf("GetContext error: %v", err)
	}

	out := buf.String()
	for _, want := range []string{"SELECT", "t_user", "args=", "err=<nil>"} {
		if !strings.Contains(out, want) {
			t.Errorf("output %q missing %q", out, want)
		}
	}
	// log.Logger.Output appends the trailing newline itself when the message
	// does not end with one; assert the contract so a future change from
	// log.New to a raw writer cannot silently drop line terminators.
	if !strings.HasSuffix(out, "\n") {
		t.Errorf("output %q missing trailing newline", out)
	}
	if strings.Contains(out, "\n\n") {
		t.Errorf("output %q has a doubled newline; Printf must not add one manually", out)
	}
}

// TestStdLogger_Error verifies a failed statement still prints the line with
// the error text rather than err=<nil>.
func TestStdLogger_Error(t *testing.T) {
	db, st := newFakeDB(t)
	st.QueryErr = errors.New("connection reset")

	var buf bytes.Buffer
	SetLogger(StdLogger(&buf))
	t.Cleanup(func() { SetLogger(nil) })

	m := MustModel(new(userModel))
	_ = m.GetContext(context.Background(), db, &userModel{}, "", "", "1")

	out := buf.String()
	if !strings.Contains(out, "err=") {
		t.Fatalf("output %q missing err field", out)
	}
	if strings.Contains(out, "err=<nil>") {
		t.Errorf("output %q shows err=<nil> for a failed query", out)
	}
	if !strings.Contains(out, "connection reset") {
		t.Errorf("output %q missing driver error text", out)
	}
}

// TestStdLogger_NilWriter verifies a nil writer falls back to standard error
// instead of panicking. It only asserts the call returns without panicking —
// output goes to the real stderr, which we do not assert on.
func TestStdLogger_NilWriter(t *testing.T) {
	f := StdLogger(nil)
	if f == nil {
		t.Fatal("StdLogger(nil) returned nil func")
	}
	// Invoke directly; this writes one line to os.Stderr.
	f("SELECT 1", []interface{}{1}, time.Millisecond, nil)
}
