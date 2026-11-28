package dbx

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

// dbxTxAssertion lists the statements Transact emitted, in order, so tests
// can pin down the exact BEGIN / work / COMMIT-or-ROLLBACK sequence.
func statements(st *fakeState) []string {
	qs := st.Queries
	if len(qs) == 0 {
		return nil
	}
	out := make([]string, len(qs))
	copy(out, qs)
	return out
}

func TestTransact_CommitsOnSuccess(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))

	err := Transact(context.Background(), db, func(tx *sql.Tx) error {
		u := userModel{ID: "42", Username: "bob"}
		if _, err := m.InsertContext(context.Background(), tx, u); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Transact error: %v", err)
	}

	got := statements(st)
	want := []string{"BEGIN", "INSERT INTO t_user (id,username) VALUES (?,?)", "COMMIT"}
	if !equalStrSlice(got, want) {
		t.Errorf("sequence = %v, want %v", got, want)
	}
}

func TestTransact_RollsBackOnError(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))

	sentinel := errors.New("boom")
	err := Transact(context.Background(), db, func(tx *sql.Tx) error {
		u := userModel{ID: "1", Username: "a"}
		if _, err := m.InsertContext(context.Background(), tx, u); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected the callback error to propagate, got %v", err)
	}

	got := statements(st)
	want := []string{"BEGIN", "INSERT INTO t_user (id,username) VALUES (?,?)", "ROLLBACK"}
	if !equalStrSlice(got, want) {
		t.Errorf("sequence = %v, want %v", got, want)
	}
}

func TestTransact_RollsBackOnPanic(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))

	func() {
		defer func() {
			if r := recover(); r == nil {
				t.Error("expected the callback panic to propagate")
			}
		}()
		_ = Transact(context.Background(), db, func(tx *sql.Tx) error {
			u := userModel{ID: "1", Username: "a"}
			if _, err := m.InsertContext(context.Background(), tx, u); err != nil {
				return err
			}
			panic("kaboom")
		})
	}()

	got := statements(st)
	want := []string{"BEGIN", "INSERT INTO t_user (id,username) VALUES (?,?)", "ROLLBACK"}
	if !equalStrSlice(got, want) {
		t.Errorf("sequence = %v, want %v", got, want)
	}
}

func TestTransact_BeginError(t *testing.T) {
	// A nil callback is rejected before Begin even runs.
	db, _ := newFakeDB(t)
	if err := Transact(context.Background(), db, nil); err == nil {
		t.Error("expected error for nil callback")
	}
}

func TestTransact_PropagatesStatementError(t *testing.T) {
	db, st := newFakeDB(t)
	st.ExecErr = errors.New("statement failed")

	err := Transact(context.Background(), db, func(tx *sql.Tx) error {
		u := userModel{ID: "1", Username: "a"}
		_, err := MustModel(new(userModel)).InsertContext(context.Background(), tx, u)
		return err
	})
	if err == nil {
		t.Fatal("expected the statement error to propagate")
	}
	// Even though the statement failed, the transaction must still be rolled
	// back, not leaked.
	got := statements(st)
	want := []string{"BEGIN", "INSERT INTO t_user (id,username) VALUES (?,?)", "ROLLBACK"}
	if !equalStrSlice(got, want) {
		t.Errorf("sequence = %v, want %v", got, want)
	}
}
