package dbx

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
)

// ErrNoRows is returned by GetContext when the query matched nothing. It
// mirrors sql.ErrNoRows so callers can test with errors.Is.
var ErrNoRows = sql.ErrNoRows

// maxInsertRows is the maximum number of records a single InsertContext,
// InsertIgnoreContext, or UpsertContext call may carry. Exceeding it is
// refused up front so a caller must chunk large batches explicitly — this
// keeps the multi-row statement within every supported driver's parameter
// limit without silent splitting.
const maxInsertRows = 200

// ---------------------------------------------------------------------------
// Model query methods
//
// Every method takes the database as its first argument. It must satisfy the
// DB interface, i.e. be a *sql.DB, *sql.Conn or *sql.Tx playable in the
// current statement (a closed connection fails at the driver level).
//
// Each method reports its outcome to the SQL logger (see SetLogger) at the
// point of return, so for reads the recorded duration spans both the query
// round-trip and row scanning, and the recorded error is the value the caller
// receives. This is why logging lives here rather than around the DB
// interface: a *sql.Rows handed back by QueryContext has not been consumed,
// so an interface-level wrapper could only see the un-sampled round-trip.
// ---------------------------------------------------------------------------

// GetContext loads a single row into dest.
//
// dest may be any struct (or pointer to struct) whose fields overlap the
// columns returned by the query. It does not need to match the model type.
// If whereClause is empty the primary key of the model is read from dest —
// dest must therefore have a field mapping to that column.
//
//	// By primary key: dest must have the pk field.
//	var ui UserInfo
//	ui.ID = "42"
//	err = model.GetContext(ctx, db, &ui, "", "")
//
//	// By explicit condition: dest only needs the columns being selected.
//	var u User
//	err = model.GetContext(ctx, db, &u, "", "username=?", "bob")
func (m *Model) GetContext(ctx context.Context, db DB, dest interface{}, selectClause, whereClause string, args ...interface{}) (err error) {
	sv, di, err := readDest(dest)
	if err != nil {
		return err
	}

	cond, pkArgs, err := m.resolveGetCond(di, sv, whereClause)
	if err != nil {
		return err
	}
	p := m.ph()
	query := m.selectQuery(p, selectClause, cond)
	full := append(cloneArgs(args), pkArgs...)

	// Log on return: duration must cover scanRowInto, and err the final value.
	timer := startTimer()
	defer func() { timer.finish(query, full, err) }()

	rows, err := db.QueryContext(ctx, query, full...)
	if err != nil {
		return wrapQuery(err, query)
	}
	defer rows.Close()

	// Assign into the named err so the deferred logger sees the scan outcome.
	// scanRowInto returns ErrNoRows when empty: it is returned unwrapped so the
	// caller sees a clean sql.ErrNoRows with no query text. All other errors get
	// the query annotation (wrapQuery wraps with %w, so errors.Is still works).
	if err = scanRowInto(rows, sv, di); err != nil {
		if errors.Is(err, ErrNoRows) {
			return ErrNoRows
		}
		return wrapQuery(err, query)
	}
	return nil
}

// resolveGetCond returns the WHERE clause and its implicit arguments.
//
// An explicit whereClause is used as given. Otherwise the model's primary key
// column is looked up in the destination mapping — dest must have a matching
// field — and its value is read from dest to form "pk=?".
func (m *Model) resolveGetCond(di *destInfo, sv reflect.Value, whereClause string) (string, []interface{}, error) {
	if normalizeCond(whereClause) != "" {
		return whereClause, nil, nil
	}
	f, err := m.pkField()
	if err != nil {
		return "", nil, err
	}
	idx, ok := di.byColumn[strings.ToLower(f.column)]
	if !ok {
		return "", nil, errorf("dbx: GetContext on %s: no WHERE clause, and the destination %s has no field for the primary key %q; pass an explicit condition",
			m.typ.Name(), di.name, f.column)
	}
	fv, ok := fieldByIndex(sv, di.fields[idx].index)
	if !ok {
		return "", nil, errorf("dbx: cannot read primary key field %s of %s", di.fields[idx].goName, di.name)
	}
	return m.quoteIdent(f.column) + "=?", []interface{}{fv.Interface()}, nil
}

// ListContext loads every matching row into dest, which must be a pointer to
// a slice of a struct or of pointers to a struct ([]User or []*UserBrief).
//
// The element type need not match the model type: only the fields that overlap
// the returned columns are filled, and the rest keep their zero value.
//
// Semantics of selectClause / whereClause match GetContext.
func (m *Model) ListContext(ctx context.Context, db DB, dest interface{}, selectClause, whereClause string, args ...interface{}) (err error) {
	p := m.ph()
	query := m.selectQuery(p, selectClause, whereClause)

	timer := startTimer()
	defer func() { timer.finish(query, args, err) }()

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return wrapQuery(err, query)
	}
	defer rows.Close()
	err = ScanRows(rows, dest)
	return err
}

// Exists reports whether at least one row matches the condition, without
// loading any data:
//
//	ok, err := UserModel.Exists(ctx, db, "id=?", "42")
//
// With an empty condition it tests whether the table has any row at all. The
// generated statement is "SELECT 1 FROM t WHERE … LIMIT 1"; see existsQuery
// for why it is not the scalar EXISTS form.
func (m *Model) Exists(ctx context.Context, db DB, whereClause string, args ...interface{}) (ok bool, err error) {
	p := m.ph()
	query := m.existsQuery(p, whereClause)

	timer := startTimer()
	defer func() { timer.finish(query, args, err) }()

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return false, wrapQuery(err, query)
	}
	defer rows.Close()
	if !rows.Next() {
		// Assign into the named err so the deferred logger records a scan error.
		if err = rows.Err(); err != nil {
			return false, wrapQuery(err, query)
		}
		return false, nil
	}
	return true, nil
}

// CountContext returns the number of rows matching the condition.
func (m *Model) CountContext(ctx context.Context, db DB, whereClause string, args ...interface{}) (n int64, err error) {
	p := m.ph()
	query := m.countQuery(p, whereClause)

	timer := startTimer()
	defer func() { timer.finish(query, args, err) }()

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, wrapQuery(err, query)
	}
	defer rows.Close()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return 0, wrapQuery(err, query)
		}
		// COUNT always returns one row; this is defensive.
		return 0, ErrNoRows
	}
	if err = rows.Scan(&n); err != nil {
		return 0, wrapQuery(err, query)
	}
	err = rows.Err()
	return n, err
}

// InsertContext inserts one or more records (up to maxInsertRows). Each value
// must be the model struct or a pointer to it.
//
// Read-only fields (db:",readonly") are never part of the column list.
// Optional fields (db:",omitempty") that are zero in every record are also
// omitted, letting the database apply its own default; when at least one
// record provides a value, the column is included and the records that leave
// it empty contribute NULL.
//
// All records are inserted in a single statement. Exceeding maxInsertRows is
// an error, not a silent split; chunk large batches yourself if you need more.
func (m *Model) InsertContext(ctx context.Context, db DB, values ...interface{}) (sql.Result, error) {
	if len(values) > maxInsertRows {
		return nil, errorf("dbx: InsertContext on %s: %d records exceeds the maximum of %d per call", m.typ.Name(), len(values), maxInsertRows)
	}
	cols, structs, args, err := m.prepareInsert(ctx, values)
	if err != nil {
		return nil, err
	}
	p := m.ph()
	query := m.insertSQL(p, cols, len(structs), false)
	timer := startTimer()
	res, err := db.ExecContext(ctx, query, args...)
	timer.finish(query, args, err)
	if err != nil {
		return nil, wrapQuery(err, query)
	}
	return res, nil
}

// InsertIgnoreContext is like InsertContext but skips rows that would violate
// a primary key or unique index, using the dialect's native syntax:
//
//	MySQL    INSERT IGNORE INTO t (c1,c2) VALUES ...
//	SQLite   INSERT OR IGNORE INTO t (c1,c2) VALUES ...
//	Postgres INSERT INTO t (c1,c2) VALUES ... ON CONFLICT DO NOTHING
//	SQLServer MERGE INTO t USING (VALUES ...) AS source ON target.pk=source.pk
//	         WHEN NOT MATCHED THEN INSERT ...   (needs a primary key)
//
// It returns the same sql.Result as InsertContext; RowsAffected reports how
// many rows were actually inserted (skipped rows do not count). The
// omitempty/readonly logic matches InsertContext. See InsertContext for
// details on writable columns, multi-row statements, and the caveat about
// MySQL's IGNORE suppressing non-duplicate warnings.
func (m *Model) InsertIgnoreContext(ctx context.Context, db DB, values ...interface{}) (sql.Result, error) {
	if len(values) > maxInsertRows {
		return nil, errorf("dbx: InsertIgnoreContext on %s: %d records exceeds the maximum of %d per call", m.typ.Name(), len(values), maxInsertRows)
	}
	cols, structs, args, err := m.prepareInsert(ctx, values)
	if err != nil {
		return nil, err
	}

	query := ""
	if m.dialect.Kind == KindSQLServer {
		// MERGE needs a conflict target to decide what "already exists" means.
		pk := m.PrimaryKey()
		if pk == "" {
			return nil, errorf("dbx: InsertIgnoreContext on %s: SQL Server needs a primary key to detect duplicates", m.typ.Name())
		}
		if !hasColumn(cols, pk) {
			return nil, errorf("dbx: InsertIgnoreContext on %s: primary key %q is not among the inserted columns (%s)", m.typ.Name(), pk, strings.Join(cols, ","))
		}
		query = m.mergeInsertIgnore(m.ph(), cols, []string{pk}, len(structs))
	} else {
		query = m.insertSQL(m.ph(), cols, len(structs), true)
	}

	timer := startTimer()
	res, err := db.ExecContext(ctx, query, args...)
	timer.finish(query, args, err)
	if err != nil {
		return nil, wrapQuery(err, query)
	}
	return res, nil
}

// UpsertOpts controls the "insert or update" behaviour.
type UpsertOpts struct {
	// Conflict lists the columns that form the unique key. When empty, the
	// model's primary key is used. PostgreSQL, SQLite and SQL Server require a
	// conflict target; MySQL ignores this field because its ON DUPLICATE KEY
	// clause reacts to any unique index.
	Conflict []string

	// Update lists the columns to overwrite when the row already exists.
	// When empty, every writable column except the conflict columns (and
	// the primary key) is updated. Columns not in the INSERT list are
	// rejected — only columns actually being inserted can be refreshed.
	Update []string
}

// UpsertContext inserts the given records; when a row with the same conflict
// target already exists, the listed columns are updated instead of failing.
//
//	// Default: conflict=PK, update=all writable non-key columns
//	res, err := UserModel.UpsertContext(ctx, db, dbx.UpsertOpts{}, u)
//
//	// Custom conflict on username, only refresh status and updated_at
//	res, err := UserModel.UpsertContext(ctx, db,
//	    dbx.UpsertOpts{Conflict: []string{"username"}, Update: []string{"status", "updated_at"}},
//	    u)
//
// Caveats:
//  1. PostgreSQL, SQLite and SQL Server require a conflict target that matches
//     a unique index. If the model has no primary key and Conflict is not
//     provided, an error is returned. MySQL ignores Conflict entirely (its ON
//     DUPLICATE KEY fires on any unique key).
//  2. Update columns must be a subset of the INSERT columns — only columns
//     actually provided can be refreshed. If an Update column is omitted from
//     the insert (e.g. omitempty + zero), the call errors.
//  3. PostgreSQL's ON CONFLICT DO UPDATE errors if two rows in the same
//     statement would conflict on the same key ("command cannot affect row a
//     second time"). MySQL and SQLite do not have this restriction.
//  4. SQL Server emits a MERGE ... WITH (HOLDLOCK) statement (its native
//     upsert); MERGE without HOLDLOCK is racy under concurrency, so the hint is
//     always included. A multi-row MERGE matches each source row independently,
//     so it has no PostgreSQL-style duplicate-key-in-one-statement error.
func (m *Model) UpsertContext(ctx context.Context, db DB, opts UpsertOpts, values ...interface{}) (sql.Result, error) {
	if len(values) > maxInsertRows {
		return nil, errorf("dbx: UpsertContext on %s: %d records exceeds the maximum of %d per call", m.typ.Name(), len(values), maxInsertRows)
	}
	cols, structs, args, err := m.prepareInsert(ctx, values)
	if err != nil {
		return nil, err
	}

	conflict := opts.Conflict
	if len(conflict) == 0 {
		pk := m.PrimaryKey()
		if pk == "" {
			if m.dialect.Kind == KindPostgres || m.dialect.Kind == KindSQLite || m.dialect.Kind == KindSQLServer {
				return nil, errorf("dbx: UpsertContext on %s: no primary key and Conflict not specified — required for PostgreSQL/SQLite/SQL Server", m.typ.Name())
			}
			// MySQL: no conflict target needed; ODKU will fire on any unique key.
			// conflict stays empty; upsertClause will handle it.
		} else {
			conflict = []string{pk}
		}
	}

	// Validate conflict columns exist in the INSERT list. A conflict target
	// that is not being inserted cannot be matched by the database.
	for _, c := range conflict {
		if !hasColumn(cols, c) {
			return nil, errorf("dbx: upsert conflict column %q is not among the inserted columns (%s)", c, strings.Join(cols, ","))
		}
	}

	update := opts.Update
	if len(update) == 0 {
		// Default: all INSERT columns except conflict columns.
		// Also exclude primary key (it's always a conflict column by default).
		skip := make(map[string]bool, len(conflict)+1)
		for _, c := range conflict {
			skip[strings.ToLower(c)] = true
		}
		if pk := m.PrimaryKey(); pk != "" {
			skip[strings.ToLower(pk)] = true
		}
		for _, c := range cols {
			if !skip[strings.ToLower(c)] {
				update = append(update, c)
			}
		}
	}

	if len(update) == 0 {
		return nil, errorf("dbx: UpsertContext on %s has no columns to update: every writable column is a key, or db:\",readonly\"?", m.typ.Name())
	}

	// Validate update columns exist in the INSERT list. Only a column that is
	// actually inserted can be refreshed from the incoming values.
	for _, c := range update {
		if !hasColumn(cols, c) {
			return nil, errorf("dbx: upsert update column %q is not among the inserted columns (%s)", c, strings.Join(cols, ","))
		}
	}

	query := ""
	if m.dialect.Kind == KindSQLServer {
		query = m.mergeUpsert(m.ph(), cols, conflict, update, len(structs))
	} else {
		query = m.insertSQL(m.ph(), cols, len(structs), false) + m.upsertClause(conflict, update)
	}

	timer := startTimer()
	res, err := db.ExecContext(ctx, query, args...)
	timer.finish(query, args, err)
	if err != nil {
		return nil, wrapQuery(err, query)
	}
	return res, nil
}

// prepareInsert is the shared head of every INSERT variant: it expands the
// values into structs, unions the writable columns, and builds the argument
// list (NULL for omitted omitempty fields).
func (m *Model) prepareInsert(ctx context.Context, values []interface{}) (cols []string, structs []reflect.Value, args []interface{}, err error) {
	if len(values) == 0 {
		return nil, nil, nil, errors.New("dbx: insert called with no values")
	}

	structs = make([]reflect.Value, len(values))
	for i, v := range values {
		sv, err := structValue(v, m)
		if err != nil {
			return nil, nil, nil, err
		}
		if err := m.runBeforeCreate(ctx, v); err != nil {
			return nil, nil, nil, err
		}
		structs[i] = sv
		cols = mergeColumns(cols, m.writableColumns(sv))
	}
	if len(cols) == 0 {
		return nil, nil, nil, errorf("dbx: no writable columns for %s: every field is db:\",readonly\"?", m.typ.Name())
	}

	args = make([]interface{}, 0, len(cols)*len(structs))
	for _, sv := range structs {
		vals, err := m.valuesFor(sv, cols)
		if err != nil {
			return nil, nil, nil, err
		}
		for j, v := range vals {
			if isOmitted(sv, m, cols[j]) {
				args = append(args, nil)
			} else {
				args = append(args, v)
			}
		}
	}
	return cols, structs, args, nil
}

// UpdateContext writes the record's values.
//
// The primary key and read-only fields are excluded from SET. When
// whereClause is empty the primary key value read from value identifies the
// row, which is the usual case:
//
//	u.Password = "new"
//	model.UpdateContext(ctx, db, &u)                 // UPDATE … WHERE id=?
//	model.UpdateContext(ctx, db, &u, "username=?", "bob")
//
// Optional fields (db:",omitempty") that are zero are skipped, so a partial
// update never wipes a column by accident.
func (m *Model) UpdateContext(ctx context.Context, db DB, value interface{}, whereClause string, args ...interface{}) (int64, error) {
	sv, err := structValue(value, m)
	if err != nil {
		return 0, err
	}
	if err := m.runBeforeUpdate(ctx, value); err != nil {
		return 0, err
	}

	var cols []string
	for _, idx := range m.updatable {
		f := m.fields[idx]
		if f.omitZero {
			if fv, ok := fieldByIndex(sv, f.index); ok && fv.IsZero() {
				continue
			}
		}
		cols = append(cols, f.column)
	}
	if len(cols) == 0 {
		return 0, errorf("dbx: UpdateContext on %s produced no columns to write", m.typ.Name())
	}
	setArgs, err := m.valuesFor(sv, cols)
	if err != nil {
		return 0, err
	}

	cond, err := m.normalizeUpdateCond(sv, whereClause)
	if err != nil {
		return 0, err
	}
	p := m.ph()
	query := m.updateQueryWith(p, cols, cond)
	full := append(setArgs, args...)
	full = append(full, whereArgs(m, sv, whereClause)...)

	timer := startTimer()
	res, err := db.ExecContext(ctx, query, full...)
	timer.finish(query, full, err)
	if err != nil {
		return 0, wrapQuery(err, query)
	}
	return affected(res)
}

// UpdateColumnsContext writes only the named columns of one record, bypassing
// the omitempty rules: a column listed here is written even when its value is
// zero, so the explicit list outweighs the tag. Use it for partial updates
// that must clear a column:
//
//	model.UpdateColumnsContext(ctx, db, &u, []string{"password"})
//
// An entry containing "=" is a column/expression pair: the left-hand side names
// the column, and the right-hand side is inserted into SET verbatim, so a
// counter can be bumped in SQL without reading the record first. Such an
// expression is raw SQL and cannot carry a "?" placeholder — bind its value
// through a plain column or the WHERE clause instead:
//
//	model.UpdateColumnsContext(ctx, db, &u, []string{"username", "version=version+1"}, "id=?", 42)
//	// UPDATE t_user SET username=?, version=version+1 WHERE id=?
//
// The primary key and read-only fields are refused on either form, as are
// unknown and duplicate names. An empty condition targets the row by its
// primary key value, exactly like UpdateContext.
func (m *Model) UpdateColumnsContext(ctx context.Context, db DB, value interface{}, columns []string, where string, args ...interface{}) (int64, error) {
	if len(columns) == 0 {
		return 0, errorf("dbx: UpdateColumnsContext on %s: no columns specified", m.typ.Name())
	}
	sv, err := structValue(value, m)
	if err != nil {
		return 0, err
	}
	if err := m.runBeforeUpdate(ctx, value); err != nil {
		return 0, err
	}

	p := m.ph()
	set := make([]string, 0, len(columns))
	setArgs := make([]interface{}, 0, len(columns))
	seen := make(map[string]bool, len(columns))
	for _, entry := range columns {
		col, expr := entry, ""
		if eq := strings.Index(entry, "="); eq >= 0 {
			col, expr = strings.TrimSpace(entry[:eq]), strings.TrimSpace(entry[eq+1:])
			if expr == "" {
				return 0, errorf("dbx: UpdateColumnsContext on %s: empty expression for column %q", m.typ.Name(), col)
			}
			if strings.ContainsRune(expr, '?') {
				return 0, errorf("dbx: UpdateColumnsContext on %s: expression %q contains a placeholder; pass its value as a plain column or through the WHERE clause", m.typ.Name(), expr)
			}
		}
		f, ok := m.fieldFor(col)
		if !ok {
			return 0, errorf("dbx: UpdateColumnsContext on %s: unknown column %q", m.typ.Name(), col)
		}
		if f.readOnly {
			return 0, errorf("dbx: UpdateColumnsContext on %s: column %q is read-only", m.typ.Name(), col)
		}
		if strings.EqualFold(f.column, m.pk) {
			return 0, errorf("dbx: UpdateColumnsContext on %s: primary key column %q cannot be updated", m.typ.Name(), col)
		}
		if seen[f.column] {
			return 0, errorf("dbx: UpdateColumnsContext on %s: column %q listed twice", m.typ.Name(), col)
		}
		seen[f.column] = true

		if expr != "" {
			set = append(set, m.quoteIdent(f.column)+"="+expr)
			continue
		}
		fv, ok := fieldByIndex(sv, f.index)
		if !ok {
			return 0, errorf("dbx: cannot read field %s of %s", f.goName, m.typ.Name())
		}
		set = append(set, m.quoteIdent(f.column)+"="+p.next())
		setArgs = append(setArgs, fv.Interface())
	}

	cond, err := m.normalizeUpdateCond(sv, where)
	if err != nil {
		return 0, err
	}
	query := "UPDATE " + m.quoteIdent(m.tableName) + " SET " + strings.Join(set, ",") + whereClause(m.renderCond(p, cond))
	full := append(setArgs, args...)
	full = append(full, whereArgs(m, sv, where)...)

	timer := startTimer()
	res, err := db.ExecContext(ctx, query, full...)
	timer.finish(query, full, err)
	if err != nil {
		return 0, wrapQuery(err, query)
	}
	return affected(res)
}

// DeleteContext removes the rows matching the condition. An empty condition
// is refused on purpose: it would truncate the table. Run an explicit
// statement through db.ExecContext if that is really what you want.
func (m *Model) DeleteContext(ctx context.Context, db DB, whereClause string, args ...interface{}) (int64, error) {
	if normalizeCond(whereClause) == "" {
		return 0, errorf("dbx: DeleteContext refuses an empty condition on %s: pass a WHERE clause", m.tableName)
	}
	p := m.ph()
	query := m.deleteQuery(p, whereClause)

	timer := startTimer()
	res, err := db.ExecContext(ctx, query, args...)
	timer.finish(query, args, err)
	if err != nil {
		return 0, wrapQuery(err, query)
	}
	return affected(res)
}

// DeleteByPK removes the record whose primary key is read from value.
func (m *Model) DeleteByPK(ctx context.Context, db DB, value interface{}) (int64, error) {
	f, err := m.pkField()
	if err != nil {
		return 0, err
	}
	rv, err := structValue(value, m)
	if err != nil {
		return 0, err
	}
	fv, ok := fieldByIndex(rv, f.index)
	if !ok {
		return 0, errorf("dbx: cannot read primary key field %s of %s", f.goName, m.typ.Name())
	}
	if fv.IsZero() {
		return 0, errorf("dbx: DeleteByPK on %s: primary key %q is empty", m.typ.Name(), f.column)
	}
	p := m.ph()
	query := m.deleteQuery(p, m.quoteIdent(f.column)+"="+p.next())
	pkArg := []interface{}{fv.Interface()}

	timer := startTimer()
	res, err := db.ExecContext(ctx, query, fv.Interface())
	timer.finish(query, pkArg, err)
	if err != nil {
		return 0, wrapQuery(err, query)
	}
	return affected(res)
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// runBeforeCreate calls the record's BeforeCreate hook, if it implements one.
// The record must be a pointer: a hook mutates fields, and a value receiver
// cannot be observed by the caller.
func (m *Model) runBeforeCreate(ctx context.Context, v interface{}) error {
	h, ok := v.(BeforeCreater)
	if !ok {
		return nil
	}
	if reflect.TypeOf(v).Kind() != reflect.Ptr {
		return errorf("dbx: BeforeCreate on %s: the record implements BeforeCreater but is not a pointer, so the hook's changes would be lost", m.typ.Name())
	}
	return h.BeforeCreate(ctx)
}

// runBeforeUpdate calls the record's BeforeUpdate hook, if it implements one.
// The same pointer rule as runBeforeCreate applies.
func (m *Model) runBeforeUpdate(ctx context.Context, v interface{}) error {
	h, ok := v.(BeforeUpdater)
	if !ok {
		return nil
	}
	if reflect.TypeOf(v).Kind() != reflect.Ptr {
		return errorf("dbx: BeforeUpdate on %s: the record implements BeforeUpdater but is not a pointer, so the hook's changes would be lost", m.typ.Name())
	}
	return h.BeforeUpdate(ctx)
}

// whereArgs mirrors destPKArgs for Update: the key value goes last.
func whereArgs(m *Model, sv reflect.Value, whereClause string) []interface{} {
	if normalizeCond(whereClause) != "" {
		return nil
	}
	f, err := m.pkField()
	if err != nil {
		return nil
	}
	fv, ok := fieldByIndex(sv, f.index)
	if !ok {
		return nil
	}
	return []interface{}{fv.Interface()}
}

// normalizeUpdateCond resolves the condition for Update.
func (m *Model) normalizeUpdateCond(sv reflect.Value, whereClause string) (string, error) {
	if normalizeCond(whereClause) != "" {
		return whereClause, nil
	}
	f, err := m.pkField()
	if err != nil {
		return "", err
	}
	fv, ok := fieldByIndex(sv, f.index)
	if !ok {
		return "", errorf("dbx: cannot read primary key field %s of %s", f.goName, m.typ.Name())
	}
	if fv.IsZero() {
		return "", errorf("dbx: UpdateContext on %s: no WHERE clause and primary key %q is empty", m.typ.Name(), f.column)
	}
	return m.quoteIdent(f.column) + "=?", nil
}

// updateQueryWith builds UPDATE with an explicit SET column list.
func (m *Model) updateQueryWith(p *ph, cols []string, cond string) string {
	set := make([]string, len(cols))
	for i, c := range cols {
		set[i] = m.quoteIdent(c) + "=" + p.next()
	}
	return "UPDATE " + m.quoteIdent(m.tableName) + " SET " + strings.Join(set, ",") +
		whereClause(m.renderCond(p, cond))
}

// isOmitted reports whether a column was dropped from a record because it is
// omitempty and zero, in which case NULL is inserted explicitly.
func isOmitted(sv reflect.Value, m *Model, column string) bool {
	f, ok := m.fieldFor(column)
	if !ok || !f.omitZero {
		return false
	}
	fv, ok := fieldByIndex(sv, f.index)
	return ok && fv.IsZero()
}

// mergeColumns unions two column lists preserving first-seen order.
func mergeColumns(a, b []string) []string {
	seen := make(map[string]bool, len(a)+len(b))
	for _, c := range a {
		seen[strings.ToLower(c)] = true
	}
	out := append([]string(nil), a...)
	for _, c := range b {
		k := strings.ToLower(c)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return out
}

// hasColumn reports whether a column name appears in a list, case-insensitively.
func hasColumn(cols []string, column string) bool {
	for _, c := range cols {
		if strings.EqualFold(c, column) {
			return true
		}
	}
	return false
}

// cloneArgs copies a variadic slice before appending, so the caller's backing
// array is never mutated.
func cloneArgs(args []interface{}) []interface{} {
	if len(args) == 0 {
		return nil
	}
	out := make([]interface{}, len(args))
	copy(out, args)
	return out
}

// affected extracts RowsAffected, passing driver errors through.
func affected(res sql.Result) (int64, error) {
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, nil
}

// wrapQuery is defined in errors.go
