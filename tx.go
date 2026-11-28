package dbx

import (
	"context"
	"database/sql"
)

// Beginer is satisfied by *sql.DB and *sql.Conn, but deliberately NOT by
// *sql.Tx: a transaction cannot start another one, so the interface makes a
// nested Begin a compile-time error instead of a runtime surprise.
type Beginer interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}

// Transact runs fn inside a transaction and is the intended replacement for
// the Begin / defer Rollback / Commit boilerplate:
//
//	err := dbx.Transact(ctx, db, func(tx *sql.Tx) error {
//		if _, err := UserModel.InsertContext(ctx, tx, u); err != nil {
//			return err
//		}
//		_, err := OrderModel.InsertContext(ctx, tx, o)
//		return err
//	})
//
// The transaction is committed when fn returns nil and rolled back when fn
// returns a non-nil error. The *sql.Tx handed to fn satisfies DB, so every
// model call accepts it unchanged.
//
// A panic inside fn also rolls the transaction back before the panic
// continues to propagate, which the bare "defer tx.Rollback()" idiom achieves
// only when the defer is placed correctly by hand.
//
// Use Transact to override isolation or read-only mode.
func Transact(ctx context.Context, db Beginer, fn func(tx *sql.Tx) error) error {
	return TransactOpts(ctx, db, nil, fn)
}

// TransactOpts is Transact with explicit transaction options, e.g. a
// serializable or read-only transaction:
//
//	err := dbx.TransactOpts(ctx, db, &sql.TxOptions{ReadOnly: true}, func(tx *sql.Tx) error {
//		…
//	})
//
// opts == nil selects the driver default.
func TransactOpts(ctx context.Context, db Beginer, opts *sql.TxOptions, fn func(tx *sql.Tx) error) error {
	if fn == nil {
		return errorf("dbx: Transact called with a nil callback")
	}
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return wrapTx(err, "begin")
	}

	// committed distinguishes "fn failed" / "panic" from "we reached the end
	// of a successful commit", so the deferred rollback never runs twice and
	// never reports a spurious ErrTxDone after a commit.
	committed := false
	defer func() {
		if !committed {
			// Rollback is best-effort: if the connection is already gone there
			// is nothing left to undo, and the original cause is more useful
			// than the rollback error.
			_ = tx.Rollback()
		}
	}()

	if err := fn(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return wrapTx(err, "commit")
	}
	committed = true
	return nil
}

// wrapTx labels the stage of a transaction failure, since "driver: bad
// connection" alone does not say whether Begin or Commit was at fault.
func wrapTx(err error, stage string) error {
	if err == nil {
		return nil
	}
	return errorf("dbx: transaction %s failed: %w", stage, err)
}
