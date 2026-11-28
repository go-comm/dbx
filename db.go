package dbx

import (
	"context"
	"database/sql"
)

// DB is the minimal interface satisfied by *sql.DB, *sql.Conn and *sql.Tx.
//
// The concrete *sql.Rows / *sql.Row / sql.Result types are part of the
// signature on purpose: it is exactly the method set those three types
// share, so any of them can be passed in without an adapter, and a test
// double only has to implement the standard database/sql driver contract.
// Passing a *sql.Tx lets a group of model calls share one transaction:
//
//	tx, _ := db.Begin()
//	defer tx.Rollback()
//	dbx.InsertContext(ctx, tx, model, u)
//	dbx.UpdateContext(ctx, tx, model, u)
//	tx.Commit()
type DB interface {
	QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
}
