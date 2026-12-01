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
// init bug" vs "deadlock, retry". For finer distinctions (e.g. unique vs
// check constraint), errors.As into the driver's own error type.
var (
	// ErrConstraint reports a constraint violation: duplicate key, NOT NULL,
	// CHECK, or primary key conflict.
	ErrConstraint = errors.New("constraint violation")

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
//	errors.Is(err, ErrConstraint)  // true when classified as a constraint
//	errors.Is(err, driverErr)      // true — the original driver error is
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
// disturbing the driver-error chain.
func (e *dbError) Is(target error) bool { return target == e.sentinel }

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
// None of the layers imports a driver package, so the library stays
// dependency-free.
func classify(err error) error {
	// L1: interface duck-typing.
	var ce codeError
	if errors.As(err, &ce) {
		return classifyCode(ce.Code())
	}
	var se stateError
	if errors.As(err, &se) {
		return classifyState(se.SQLState())
	}

	// L2: reflection on exported fields. ExtendedCode first (more specific
	// than Code for SQLite), then Number (MySQL), then Code (SQLite int,
	// pq string).
	if code, ok := reflectIntField(err, "ExtendedCode"); ok {
		return classifyCode(code)
	}
	if code, ok := reflectIntField(err, "Number"); ok {
		return classifyCode(code)
	}
	if code, ok := reflectIntField(err, "Code"); ok {
		return classifyCode(code)
	}
	if state, ok := reflectStringField(err, "Code"); ok {
		return classifyState(state)
	}

	// L3: text fallback.
	return classifyText(err.Error())
}

// reflectIntField looks for an exported int field with the given name on err
// or any pointer in its chain. Unexported fields are skipped.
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
	if !f.IsValid() || !f.CanInterface() || f.Kind() != reflect.Int {
		return 0, false
	}
	return int(f.Int()), true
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
func classifyCode(code int) error {
	switch code {
	// MySQL
	case 1062: // ER_DUP_ENTRY
		return ErrConstraint
	case 1452: // ER_NO_REFERENCED_ROW_2
		return ErrForeignKey
	case 1146: // ER_NO_SUCH_TABLE
		return ErrNoTable
	case 1213: // ER_LOCK_DEADLOCK
		return ErrDeadlock
	// SQLite
	case 19, 2067: // SQLITE_CONSTRAINT, SQLITE_CONSTRAINT_UNIQUE
		return ErrConstraint
	case 787: // SQLITE_CONSTRAINT_FOREIGNKEY
		return ErrForeignKey
	case 5, 6, 1555: // SQLITE_BUSY, SQLITE_LOCKED, SQLITE_BUSY_SNAPSHOT
		return ErrDeadlock
	}
	return nil
}

// classifyState maps a SQLSTATE string to a sentinel.
func classifyState(state string) error {
	switch state {
	case "23505": // unique_violation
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
// present.
func classifyText(msg string) error {
	if strings.Contains(msg, "UNIQUE constraint failed") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "Duplicate entry") ||
		strings.Contains(msg, "Error 1062:") {
		return ErrConstraint
	}
	if strings.Contains(msg, "FOREIGN KEY constraint failed") ||
		strings.Contains(msg, "foreign key constraint fails") ||
		strings.Contains(msg, "Error 1452:") {
		return ErrForeignKey
	}
	if strings.Contains(msg, "no such table") ||
		strings.Contains(msg, "doesn't exist") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "Unknown table") ||
		strings.Contains(msg, "Error 1146:") {
		return ErrNoTable
	}
	if strings.Contains(msg, "Deadlock found") ||
		strings.Contains(msg, "deadlock detected") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "Error 1213:") {
		return ErrDeadlock
	}
	return nil
}
