package dbx

import (
	"context"
	"database/sql"
)

// The package-level helpers below are thin wrappers over the Model methods.
// They accept the database as the first argument after context, matching the
// style requested in the design draft:
//
//	var u User
//	err := dbx.GetContext(ctx, db, UserModel, &u, "", "username=?", "bob")
//
// They are equivalent to the method form:
//
//	err = UserModel.GetContext(ctx, db, &u, "", "username=?", "bob")

// GetContext loads a single row into dest. See Model.GetContext.
func GetContext(ctx context.Context, db DB, model *Model, dest interface{}, selectClause, whereClause string, args ...interface{}) error {
	return model.GetContext(ctx, db, dest, selectClause, whereClause, args...)
}

// ListContext loads matching rows into a slice. See Model.ListContext.
func ListContext(ctx context.Context, db DB, model *Model, dest interface{}, selectClause, whereClause string, args ...interface{}) error {
	return model.ListContext(ctx, db, dest, selectClause, whereClause, args...)
}

// CountContext counts matching rows. See Model.CountContext.
func CountContext(ctx context.Context, db DB, model *Model, whereClause string, args ...interface{}) (int64, error) {
	return model.CountContext(ctx, db, whereClause, args...)
}

// Exists reports whether at least one row matches the condition. See Model.Exists.
func Exists(ctx context.Context, db DB, model *Model, whereClause string, args ...interface{}) (bool, error) {
	return model.Exists(ctx, db, whereClause, args...)
}

// InsertContext inserts one or more records. See Model.InsertContext.
func InsertContext(ctx context.Context, db DB, model *Model, values ...interface{}) (sql.Result, error) {
	return model.InsertContext(ctx, db, values...)
}

// InsertIgnoreContext inserts records, skipping duplicate keys. See Model.InsertIgnoreContext.
func InsertIgnoreContext(ctx context.Context, db DB, model *Model, values ...interface{}) (sql.Result, error) {
	return model.InsertIgnoreContext(ctx, db, values...)
}

// UpsertContext inserts records, updating them when the key exists. See Model.UpsertContext.
func UpsertContext(ctx context.Context, db DB, model *Model, opts UpsertOpts, values ...interface{}) (sql.Result, error) {
	return model.UpsertContext(ctx, db, opts, values...)
}

// UpdateContext writes a record. See Model.UpdateContext.
func UpdateContext(ctx context.Context, db DB, model *Model, value interface{}, whereClause string, args ...interface{}) (int64, error) {
	return model.UpdateContext(ctx, db, value, whereClause, args...)
}

// UpdateColumnsContext writes only the named columns of a record. See
// Model.UpdateColumnsContext.
func UpdateColumnsContext(ctx context.Context, db DB, model *Model, value interface{}, columns []string, whereClause string, args ...interface{}) (int64, error) {
	return model.UpdateColumnsContext(ctx, db, value, columns, whereClause, args...)
}

// DeleteContext removes matching rows. See Model.DeleteContext.
func DeleteContext(ctx context.Context, db DB, model *Model, whereClause string, args ...interface{}) (int64, error) {
	return model.DeleteContext(ctx, db, whereClause, args...)
}

// DeleteByPK removes the record with the primary key of value. See Model.DeleteByPK.
func DeleteByPK(ctx context.Context, db DB, model *Model, value interface{}) (int64, error) {
	return model.DeleteByPK(ctx, db, value)
}

// QueryRowContext executes a query that returns at most one row and scans
// it into dest, which must be a non-nil pointer to a struct. It returns
// ErrNoRows when the query returns no rows, matching sql.Row.Scan semantics.
//
//	// Single row by primary key
//	var u UserInfo
//	err := dbx.QueryRowContext(ctx, db, &u, "SELECT id, name FROM t_user WHERE id=?", 42)
//
// The destination needs only the columns the query returns.
func QueryRowContext(ctx context.Context, db DB, dest interface{}, query string, args ...interface{}) (err error) {
	timer := startTimer()
	defer func() { timer.finish(query, args, err) }()

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	err = ScanRow(rows, dest)
	return err
}

// QueryContext executes a query and scans all rows into dest, which must be
// a pointer to a slice of a struct (or pointer to struct). The slice is reset
// before appending, so a reused slice never keeps stale rows.
//
//	var out []UserInfo
//	err := dbx.QueryContext(ctx, db, &out, "SELECT id, name FROM t_user WHERE active=?", true)
//
// The element type needs only the columns the query returns.
func QueryContext(ctx context.Context, db DB, dest interface{}, query string, args ...interface{}) (err error) {
	timer := startTimer()
	defer func() { timer.finish(query, args, err) }()

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	err = ScanRows(rows, dest)
	return err
}

// ExecContext runs a write statement and returns the driver's sql.Result. It is
// the logging counterpart to QueryContext: use it for raw INSERT/UPDATE/DELETE
// (or DDL) that is not driven by a Model, so the statement still reaches the
// SQL logger installed via SetLogger.
//
// The error is passed through unwrapped; the logger already records the query,
// so callers get the raw driver error and can pair it with LastInsertId /
// RowsAffected:
//
//	n, err := dbx.RowsAffected(dbx.ExecContext(ctx, db,
//	    "DELETE FROM t_user WHERE status=?", "inactive"))
func ExecContext(ctx context.Context, db DB, query string, args ...interface{}) (sql.Result, error) {
	timer := startTimer()
	res, err := db.ExecContext(ctx, query, args...)
	timer.finish(query, args, err)
	return res, err
}

// LastInsertId returns the auto-generated primary key from an INSERT.
// It accepts the (sql.Result, error) pair directly, so the two-step boilerplate
// collapses into a single expression:
//
//	id, err := dbx.LastInsertId(UserModel.InsertContext(ctx, db, u))
//	if err != nil {
//		return err
//	}
//
// It returns 0 when err is non-nil, so callers only need a single nil check.
func LastInsertId(res sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// RowsAffected returns the number of rows affected by an INSERT, UPDATE or
// DELETE. It accepts the (sql.Result, error) pair directly:
//
//	n, err := dbx.RowsAffected(UserModel.DeleteContext(ctx, db, "status=?", "deleted"))
//	if err != nil {
//		return err
//	}
//
// It returns 0 when err is non-nil, so callers only need a single nil check.
func RowsAffected(res sql.Result, err error) (int64, error) {
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
