package dbx

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"
	"testing"
)

// newLabeledDB returns a fake database whose DSN is prefixed with a label, so
// a test can tell which pool member served a statement by reading lastQuery.
// The prefix must be safe in a query — the fake driver echoes the DSN through,
// so a marker like "W:" is used rather than a real server name.
func newLabeledDB(t *testing.T, label string) (*sql.DB, *fakeState) {
	t.Helper()
	fakesMu.Lock()
	fakeSeq++
	dsn := label + ":" + itoa(fakeSeq)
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

// TestReadWrite_WriteServesExec checks that ExecContext always reaches the
// write database.
func TestReadWrite_WriteServesExec(t *testing.T) {
	w, ws := newLabeledDB(t, "W")
	r1, _ := newLabeledDB(t, "R1")
	r2, _ := newLabeledDB(t, "R2")
	rw := ReadWrite(w, r1, r2)

	if _, err := rw.ExecContext(context.Background(), "UPDATE t SET x=1", "ignored"); err != nil {
		t.Fatalf("ExecContext error: %v", err)
	}
	if q := ws.lastQuery(); q != "UPDATE t SET x=1" {
		t.Errorf("write query = %q, want the UPDATE on the write database", q)
	}
}

// TestReadWrite_RoundRobin checks that reads are spread across the read
// databases in turn.
func TestReadWrite_RoundRobin(t *testing.T) {
	w, _ := newLabeledDB(t, "W")
	r1, s1 := newLabeledDB(t, "R1")
	r2, s2 := newLabeledDB(t, "R2")
	r3, s3 := newLabeledDB(t, "R3")
	rw := ReadWrite(w, r1, r2, r3)

	const n = 6
	for i := 0; i < n; i++ {
		rows, err := rw.QueryContext(context.Background(), "SELECT 1")
		if err != nil {
			t.Fatalf("query %d: %v", i, err)
		}
		rows.Close()
	}

	// Six reads over three replicas: each gets exactly two.
	if len(s1.Queries)+len(s2.Queries)+len(s3.Queries) != n {
		t.Fatalf("reads = %d, want %d", len(s1.Queries)+len(s2.Queries)+len(s3.Queries), n)
	}
	for _, st := range []*fakeState{s1, s2, s3} {
		if len(st.Queries) != 2 {
			t.Errorf("replica got %d reads, want 2", len(st.Queries))
		}
	}
}

// TestReadWrite_NoReadsGoesToWrite checks that ReadWrite(w) routes
// everything to the write database, making it a plain single-database handle.
func TestReadWrite_NoReadsGoesToWrite(t *testing.T) {
	w, ws := newLabeledDB(t, "W")
	rw := ReadWrite(w)

	rows, err := rw.QueryContext(context.Background(), "SELECT 1")
	if err != nil {
		t.Fatalf("QueryContext error: %v", err)
	}
	rows.Close()
	if q := ws.lastQuery(); q != "SELECT 1" {
		t.Errorf("query = %q, want it on the write database when there are no readers", q)
	}
}

// TestReadWrite_BeginTxPinsWrite checks that a transaction starts on the
// write database — Transact against a ReadWriteDB must not touch a replica.
func TestReadWrite_BeginTxPinsWrite(t *testing.T) {
	w, ws := newLabeledDB(t, "W")
	r1, rs := newLabeledDB(t, "R1")
	rw := ReadWrite(w, r1)

	err := Transact(context.Background(), rw, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(context.Background(), "INSERT INTO t (id) VALUES (?)", "1"); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Transact error: %v", err)
	}

	if len(rs.Queries) != 0 {
		t.Errorf("the read database saw %d statement(s), want none inside a transaction", len(rs.Queries))
	}
	// The write database saw BEGIN, the INSERT, and COMMIT.
	if len(ws.Queries) != 3 || ws.Queries[0] != "BEGIN" || ws.Queries[2] != "COMMIT" {
		t.Errorf("write database saw %v, want BEGIN … COMMIT", ws.Queries)
	}
}

// TestReadWrite_WriteDB checks that WriteDB exposes the write database, so a
// locking read or a read-your-own-writes query can target it directly.
func TestReadWrite_WriteDB(t *testing.T) {
	w, _ := newLabeledDB(t, "W")
	r1, _ := newLabeledDB(t, "R1")
	rw := ReadWrite(w, r1)

	if rw.WriteDB() != w {
		t.Error("WriteDB did not return the write database")
	}
}

// TestReadWrite_ReadDBs checks that ReadDBs returns the read databases in
// order, and that mutating the returned slice cannot change the pool.
func TestReadWrite_ReadDBs(t *testing.T) {
	w, _ := newLabeledDB(t, "W")
	r1, _ := newLabeledDB(t, "R1")
	r2, _ := newLabeledDB(t, "R2")
	rw := ReadWrite(w, r1, r2)

	got := rw.ReadDBs()
	if len(got) != 2 || got[0] != r1 || got[1] != r2 {
		t.Fatalf("ReadDBs = %d entries, want [r1 r2]", len(got))
	}
	got[0] = w
	again := rw.ReadDBs()
	if again[0] == w {
		t.Error("mutating the returned slice leaked into the pool")
	}
}

// TestReadWrite_ReadDB checks that ReadDB hands out the read databases in
// round-robin order and falls back to the write database when there are none.
func TestReadWrite_ReadDB(t *testing.T) {
	w, _ := newLabeledDB(t, "W")
	r1, _ := newLabeledDB(t, "R1")
	r2, _ := newLabeledDB(t, "R2")
	rw := ReadWrite(w, r1, r2)

	want := []DB{r1, r2, r1, r2}
	for i, db := range want {
		if got := rw.ReadDB(); got != db {
			t.Errorf("ReadDB %d = %v, want %v", i, got, db)
		}
	}

	// With no read databases configured the fallback is the write database.
	solo := ReadWrite(w)
	for i := 0; i < 3; i++ {
		if got := solo.ReadDB(); got != DB(w) {
			t.Errorf("ReadDB %d = %v, want the write database", i, got)
		}
	}
}

// TestReadWrite_WriteDBEscapeHatch checks that WriteDB exposes the write
// database for a hand-written locking read, so the caller can pin a statement
// the routing would otherwise send to a replica.
func TestReadWrite_WriteDBEscapeHatch(t *testing.T) {
	w, ws := newLabeledDB(t, "W")
	r1, rs := newLabeledDB(t, "R1")
	rw := ReadWrite(w, r1)

	ws.Cols = []string{"id", "username"}
	ws.Rows = [][]driver.Value{{"7", "bob"}}

	var u userInfo
	err := QueryRowContext(context.Background(), rw.WriteDB(), &u,
		"SELECT id, username FROM t_user WHERE id=? FOR UPDATE", "7")
	if err != nil {
		t.Fatalf("QueryRowContext error: %v", err)
	}
	if u.ID != "7" || u.Username != "bob" {
		t.Errorf("dest = %+v, want the row for id 7", u)
	}
	if q := ws.lastQuery(); q != "SELECT id, username FROM t_user WHERE id=? FOR UPDATE" {
		t.Errorf("query = %q, want it on the write database", q)
	}
	if len(rs.Queries) != 0 {
		t.Errorf("the read database saw %d statement(s), want none for a FOR UPDATE", len(rs.Queries))
	}
}

// TestReadWrite_Concurrent checks that concurrent reads are safe and never
// touch the write database.
func TestReadWrite_Concurrent(t *testing.T) {
	w, ws := newLabeledDB(t, "W")
	r1, _ := newLabeledDB(t, "R1")
	r2, _ := newLabeledDB(t, "R2")
	rw := ReadWrite(w, r1, r2)

	const n = 32
	var wg sync.WaitGroup
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func() {
			defer wg.Done()
			rows, err := rw.QueryContext(context.Background(), "SELECT 1")
			if err != nil {
				t.Errorf("query: %v", err)
				return
			}
			rows.Close()
		}()
	}
	wg.Wait()

	if len(ws.Queries) != 0 {
		t.Errorf("the write database saw %d read(s), want none", len(ws.Queries))
	}
}

// TestReadWrite_NonBeginerWrite checks that a write database that cannot
// begin a transaction fails at BeginTx with a clear error, not a panic.
func TestReadWrite_NonBeginerWrite(t *testing.T) {
	// The DB interface has no BeginTx, so a minimal double works.
	dou := &nonBeginerDB{}
	rw := ReadWrite(dou)
	if _, err := rw.BeginTx(context.Background(), nil); err == nil {
		t.Fatal("BeginTx succeeded on a non-beginner write database, want an error")
	}
}

type nonBeginerDB struct{}

func (nonBeginerDB) QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error) {
	return nil, errors.New("not used")
}
func (nonBeginerDB) QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	return nil
}
func (nonBeginerDB) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	return nil, errors.New("not used")
}
