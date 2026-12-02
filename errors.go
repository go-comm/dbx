package dbx

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// Sentinel errors for common database failure categories. Use errors.Is to
// test for them; the original driver error remains reachable through the
// error chain (dbError.Unwrap).
//
// The sentinels cover the categories that callers most often need to branch
// on — "duplicate key, ignore it" vs "foreign key, alarm" vs "table missing,
// init bug" vs "deadlock, retry". A duplicate key is a constraint violation
// like any other, so an error classified as ErrDuplicateKey matches
// ErrConstraint too: the finer name narrows the branch, it does not move the
// error to another category. For distinctions finer than these (which CHECK
// constraint failed, say), errors.As into the driver's own error type.
var (
	// ErrConstraint reports a constraint violation that is not a duplicate
	// key: NOT NULL, CHECK, or a constraint the driver only reports under its
	// generic constraint code.
	ErrConstraint = errors.New("constraint violation")

	// ErrDuplicateKey reports a unique or primary key conflict. It matches
	// ErrConstraint as well.
	ErrDuplicateKey = errors.New("duplicate key")

	// ErrForeignKey reports a foreign key violation: the referenced row does
	// not exist.
	ErrForeignKey = errors.New("foreign key violation")

	// ErrNoTable reports that the target table does not exist.
	ErrNoTable = errors.New("table does not exist")

	// ErrDeadlock reports a deadlock or lock timeout that the caller may
	// retry.
	ErrDeadlock = errors.New("deadlock or lock timeout")
)

// dbError annotates a driver error with the statement that produced it and,
// when the error could be classified, with a sentinel error. It preserves
// both reachability contracts:
//
//	errors.Is(err, ErrDuplicateKey) // true when classified as a duplicate
//	errors.Is(err, ErrConstraint)   // true for every classified constraint,
//	                              // duplicates included
//	errors.Is(err, driverErr)       // true — the original driver error is
//	                              //     still in the chain (A4 contract)
//
// Go 1.16 compatible: errors.Is calls Is(target) first, then walks Unwrap.
type dbError struct {
	sentinel error // nil when the error could not be classified
	cause    error // the original driver error
	query    string
}

func (e *dbError) Error() string {
	if e.sentinel == nil {
		return fmt.Sprintf("dbx: %v\n\tquery: %s", e.cause, e.query)
	}
	return fmt.Sprintf("dbx: %s: %v\n\tquery: %s", e.sentinel, e.cause, e.query)
}

// Unwrap returns the original driver error, so errors.Is / errors.As reach it.
func (e *dbError) Unwrap() error { return e.cause }

// Is reports whether target is the classified sentinel. errors.Is calls this
// before walking the Unwrap chain, so the sentinel is reachable without
// disturbing the driver-error chain. A duplicate is reported under
// ErrConstraint too, so the existing errors.Is(err, ErrConstraint) branch
// keeps catching it: only a caller that wants duplicates alone has to name
// the finer sentinel.
func (e *dbError) Is(target error) bool {
	if e.sentinel == nil {
		return false
	}
	return target == e.sentinel ||
		(e.sentinel == ErrDuplicateKey && target == ErrConstraint)
}

// wrapQuery annotates a driver error with the statement that produced it.
// When the error can be classified into a known category, a sentinel is
// attached so callers can branch with errors.Is instead of matching text.
func wrapQuery(err error, query string) error {
	if err == nil {
		return nil
	}
	return &dbError{sentinel: classify(err), cause: err, query: query}
}

// codeError is implemented by drivers that expose a numeric error code
// (e.g. modernc.org/sqlite's Error.Code()).
type codeError interface{ Code() int }

// stateError is implemented by drivers that expose a SQLSTATE string
// (e.g. pgx's Error.SQLState()).
type stateError interface{ SQLState() string }

// classify maps a driver error to one of the sentinel errors, or nil when
// the error does not match any known category.
//
// Three layers, in order of preference:
//
//	L1  Interface duck-typing — the driver exposes Code() or SQLState().
//	L2  Reflection on exported fields — MySQL Number, SQLite Code/
//	    ExtendedCode, pq Code (string).
//	L3  Text fallback — match common driver messages.
//
// A code or state the tables below do not recognise is not the end of the
// road: the next layer still gets its chance, and the text layer runs last.
// Two drivers need that. SQLite reports the primary code 19 when extended
// result codes are switched off, and SQL Server numbers a foreign key and a
// check conflict alike (547), so only the message can tell them apart.
//
// None of the layers imports a driver package, so the library stays
// dependency-free.
func classify(err error) error {
	// L1: interface duck-typing.
	var ce codeError
	if errors.As(err, &ce) {
		if s := classifyCode(ce.Code()); s != nil {
			return s
		}
	}
	var se stateError
	if errors.As(err, &se) {
		if s := classifyState(se.SQLState()); s != nil {
			return s
		}
	}

	// L2: reflection on exported fields. ExtendedCode first (more specific
	// than Code for SQLite), then Number (MySQL, SQL Server), then Code
	// (SQLite int, pq string).
	if code, ok := reflectIntField(err, "ExtendedCode"); ok {
		if s := classifyCode(code); s != nil {
			return s
		}
	}
	if code, ok := reflectIntField(err, "Number"); ok {
		if s := classifyCode(code); s != nil {
			return s
		}
	}
	if code, ok := reflectIntField(err, "Code"); ok {
		if s := classifyCode(code); s != nil {
			return s
		}
	}
	if state, ok := reflectStringField(err, "Code"); ok {
		if s := classifyState(state); s != nil {
			return s
		}
	}

	// L3: text fallback.
	return classifyText(err.Error())
}

// reflectIntField looks for an exported integer field with the given name on
// err or any pointer in its chain, whatever its width or signedness: MySQL
// declares Number as uint16 and SQL Server as int32, so accepting only int
// would miss both. Unexported fields are skipped.
func reflectIntField(err error, name string) (int, bool) {
	v := reflect.ValueOf(err)
	for v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return 0, false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return 0, false
	}
	f := v.FieldByName(name)
	if !f.IsValid() || !f.CanInterface() {
		return 0, false
	}
	switch f.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return int(f.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return int(f.Uint()), true
	}
	return 0, false
}

// reflectStringField looks for an exported string field with the given name.
func reflectStringField(err error, name string) (string, bool) {
	v := reflect.ValueOf(err)
	for v.Kind() == reflect.Ptr {
		if v.IsNil() {
			return "", false
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return "", false
	}
	f := v.FieldByName(name)
	if !f.IsValid() || !f.CanInterface() || f.Kind() != reflect.String {
		return "", false
	}
	return f.String(), true
}

// classifyCode maps a numeric driver code to a sentinel.
//
// The SQLite numbers are the extended result codes of sqlite3.h: UNIQUE is
// 2067 and PRIMARYKEY 1555, while SQLITE_BUSY_SNAPSHOT is 517 — 1555 is a
// primary key conflict, not a lock. A driver that reports primary codes only
// gives 19, which stays the generic constraint.
func classifyCode(code int) error {
	switch code {
	// MySQL
	case 1062, 1586: // ER_DUP_ENTRY, ER_DUP_ENTRY_WITH_KEY_NAME
		return ErrDuplicateKey
	case 1048: // ER_BAD_NULL_ERROR
		return ErrConstraint
	case 3819: // ER_CHECK_CONSTRAINT_VIOLATED (MySQL 8.0.16+)
		return ErrConstraint
	case 1451, 1452: // parent row missing / child row would be orphaned
		return ErrForeignKey
	case 1146: // ER_NO_SUCH_TABLE
		return ErrNoTable
	case 1205, 1213: // ER_LOCK_WAIT_TIMEOUT, ER_LOCK_DEADLOCK; 1205 is also
		// SQL Server's deadlock victim, so the one case covers both drivers
		return ErrDeadlock
	// SQLite
	case 1555, 2067, 2579: // PRIMARYKEY, UNIQUE, ROWID
		return ErrDuplicateKey
	case 19, 275, 1299, 1811: // CONSTRAINT, CHECK, NOTNULL, TRIGGER
		return ErrConstraint
	case 787: // CONSTRAINT_FOREIGNKEY
		return ErrForeignKey
	case 5, 6, 261, 517: // BUSY, LOCKED, BUSY_RECOVERY, BUSY_SNAPSHOT
		return ErrDeadlock
	// SQL Server
	case 2601, 2627: // duplicate key row / violation of UNIQUE KEY constraint
		return ErrDuplicateKey
	case 515: // cannot insert NULL into a column
		return ErrConstraint
	case 208: // invalid object name
		return ErrNoTable
	}
	return nil
}

// classifyState maps a SQLSTATE string to a sentinel.
func classifyState(state string) error {
	switch state {
	case "23505": // unique_violation
		return ErrDuplicateKey
	case "23502": // not_null_violation
		return ErrConstraint
	case "23514": // check_violation
		return ErrConstraint
	case "23503": // foreign_key_violation
		return ErrForeignKey
	case "42P01": // undefined_table
		return ErrNoTable
	case "40P01": // deadlock_detected
		return ErrDeadlock
	}
	return nil
}

// classifyText matches common driver error messages that carry no structured
// code. It is the last resort when neither an interface nor a field is
// present, and the tie-breaker where one number covers two categories: SQL
// Server says "FOREIGN KEY" or "CHECK" in the text of its 547.
func classifyText(msg string) error {
	if strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "Duplicate entry") ||
		strings.Contains(msg, "Violation of UNIQUE KEY constraint") ||
		strings.Contains(msg, "Error 1062:") {
		return ErrDuplicateKey
	}
	if strings.Contains(msg, "FOREIGN KEY constraint") ||
		strings.Contains(msg, "foreign key constraint fails") ||
		strings.Contains(msg, "violates foreign key constraint") ||
		strings.Contains(msg, "Error 1452:") {
		return ErrForeignKey
	}
	if strings.Contains(msg, "no such table") ||
		strings.Contains(msg, "doesn't exist") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "Unknown table") ||
		strings.Contains(msg, "Invalid object name") ||
		strings.Contains(msg, "Error 1146:") {
		return ErrNoTable
	}
	if strings.Contains(msg, "NOT NULL constraint failed") ||
		strings.Contains(msg, "violates not-null constraint") ||
		strings.Contains(msg, "cannot be null") ||
		strings.Contains(msg, "does not allow nulls") ||
		strings.Contains(msg, "CHECK constraint failed") ||
		strings.Contains(msg, "violates check constraint") ||
		strings.Contains(msg, "Check constraint") ||
		strings.Contains(msg, "conflicted with the CHECK constraint") {
		return ErrConstraint
	}
	if strings.Contains(msg, "Deadlock found") ||
		strings.Contains(msg, "deadlock detected") ||
		strings.Contains(msg, "Lock request time out period exceeded") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "Error 1213:") {
		return ErrDeadlock
	}
	return nil
}
