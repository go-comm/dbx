package dbx

import (
	"database/sql"
	"database/sql/driver"
	"io"
	"sync"
	"testing"
)

// A minimal in-package fake driver. It records every statement and replays
// canned rows, so tests can assert both the generated SQL and the reflective
// scanning without pulling in a third-party database driver.

type fakeState struct {
	Queries      []string
	Args         [][]driver.Value
	Cols         []string
	Rows         [][]driver.Value
	ExecErr      error
	QueryErr     error
	LastInsertID int64
	Affected     int64
}

func (s *fakeState) lastQuery() string {
	if len(s.Queries) == 0 {
		return ""
	}
	return s.Queries[len(s.Queries)-1]
}

func (s *fakeState) lastArgs() []driver.Value {
	if len(s.Args) == 0 {
		return nil
	}
	return s.Args[len(s.Args)-1]
}

var (
	fakesMu sync.Mutex
	fakes   = map[string]*fakeState{}
	fakeSeq int
)

// newFakeDB registers a fresh fake database and returns it with its recorder.
// The caller closes the *sql.DB.
func newFakeDB(t *testing.T) (*sql.DB, *fakeState) {
	t.Helper()
	fakesMu.Lock()
	fakeSeq++
	dsn := "fake-" + string(rune('a'+fakeSeq%26)) + itoa(fakeSeq)
	st := &fakeState{Affected: 1}
	fakes[dsn] = st
	fakesMu.Unlock()

	db, err := sql.Open("dbxfake", dsn)
	if err != nil {
		t.Fatalf("open fake db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db, st
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

type fakeDriver struct{}

func (fakeDriver) Open(dsn string) (driver.Conn, error) {
	fakesMu.Lock()
	st := fakes[dsn]
	fakesMu.Unlock()
	if st == nil {
		return nil, errorf("fake: unknown dsn %q", dsn)
	}
	return &fakeConn{st: st}, nil
}

type fakeConn struct{ st *fakeState }

func (c *fakeConn) Prepare(query string) (driver.Stmt, error) {
	return &fakeStmt{conn: c, query: query}, nil
}
func (c *fakeConn) Close() error { return nil }

// Begin records a transaction start so tests can assert the exact
// BEGIN / statement / COMMIT-or-ROLLBACK sequence produced by Transact.
func (c *fakeConn) Begin() (driver.Tx, error) {
	c.record("BEGIN", nil)
	return &fakeTx{conn: c}, nil
}

type fakeTx struct {
	conn   *fakeConn
	closed bool
}

func (t *fakeTx) Commit() error {
	if t.closed {
		return errorf("fake: commit after the transaction was already finished")
	}
	t.closed = true
	t.conn.record("COMMIT", nil)
	return nil
}

func (t *fakeTx) Rollback() error {
	if t.closed {
		// database/sql only calls Rollback once, but a defensive error here
		// would make a double-rollback bug visible instead of silent.
		return errorf("fake: rollback after the transaction was already finished")
	}
	t.closed = true
	t.conn.record("ROLLBACK", nil)
	return nil
}

func (c *fakeConn) record(query string, args []driver.Value) {
	c.st.Queries = append(c.st.Queries, query)
	cp := make([]driver.Value, len(args))
	copy(cp, args)
	c.st.Args = append(c.st.Args, cp)
}

type fakeStmt struct {
	conn  *fakeConn
	query string
}

func (s *fakeStmt) Close() error  { return nil }
func (s *fakeStmt) NumInput() int { return -1 }

func (s *fakeStmt) Exec(args []driver.Value) (driver.Result, error) {
	s.conn.record(s.query, args)
	if s.conn.st.ExecErr != nil {
		return nil, s.conn.st.ExecErr
	}
	return fakeResult{id: s.conn.st.LastInsertID, rows: s.conn.st.Affected}, nil
}

func (s *fakeStmt) Query(args []driver.Value) (driver.Rows, error) {
	s.conn.record(s.query, args)
	if s.conn.st.QueryErr != nil {
		return nil, s.conn.st.QueryErr
	}
	return &fakeRows{cols: s.conn.st.Cols, rows: s.conn.st.Rows}, nil
}

type fakeResult struct {
	id, rows int64
}

func (r fakeResult) LastInsertId() (int64, error) { return r.id, nil }
func (r fakeResult) RowsAffected() (int64, error) { return r.rows, nil }

type fakeRows struct {
	cols []string
	rows [][]driver.Value
	pos  int
}

func (r *fakeRows) Columns() []string { return r.cols }
func (r *fakeRows) Close() error      { return nil }
func (r *fakeRows) Next(dest []driver.Value) error {
	if r.pos >= len(r.rows) {
		return io.EOF
	}
	row := r.rows[r.pos]
	r.pos++
	if len(row) != len(dest) {
		return errorf("fake: row has %d values, destination wants %d", len(row), len(dest))
	}
	copy(dest, row)
	return nil
}

func init() {
	sql.Register("dbxfake", fakeDriver{})
}
