package dbx

import (
	"database/sql"
	"reflect"
	"strings"
	"sync"
)

// destInfo is the column mapping of a destination struct used for reading.
//
// A model decides what a query selects; a destination decides which of those
// columns land where. The two types need not be the same: a result column
// with no matching destination field is discarded, and a destination field
// with no matching column keeps its zero value. That is what lets a User
// model scan into a UserInfo that holds only part of the columns plus a few
// fields that never come from the database.
//
// Writes do not use this: an INSERT or UPDATE must match the model exactly,
// because a column the model expects but the value cannot supply would be
// silently dropped or overwritten with a zero.
type destInfo struct {
	name     string
	fields   []field
	byColumn map[string]int // lower(column) -> index into fields
}

// destCache holds one destInfo per struct type.
//
// The mapping is derived from the type and its tags alone, so an entry never
// goes stale and can be shared by every goroutine. The cache is keyed by
// reflect.Type, which is unique per type for the life of the process, so it
// grows with the number of distinct destination types the program scans into
// (bounded in practice, and each entry is a small slice and map).
var destCache sync.Map // reflect.Type -> *destInfo

// destInfoOf returns the column mapping of a struct type, building it on
// first use.
func destInfoOf(t reflect.Type) (*destInfo, error) {
	if cached, ok := destCache.Load(t); ok {
		return cached.(*destInfo), nil
	}

	var raw []field
	if err := buildFields(t, nil, 0, &raw); err != nil {
		return nil, err
	}
	fields, err := resolveFields(raw)
	if err != nil {
		return nil, err
	}
	di := &destInfo{
		name:     t.Name(),
		fields:   fields,
		byColumn: make(map[string]int, len(fields)),
	}
	for i, f := range fields {
		di.byColumn[strings.ToLower(f.column)] = i
	}

	// Two goroutines racing on the first use may both build a mapping; the
	// loser's copy is discarded. The build is pure, so LoadOrStore keeps the
	// code lock-free without any correctness cost.
	actual, _ := destCache.LoadOrStore(t, di)
	return actual.(*destInfo), nil
}

// scanPlan says, for each result column, which destination field to write or
// that the value is not wanted.
type scanPlan struct {
	cols   []string
	target []int // index into destInfo.fields, -1 discards the value
}

// planScan matches result columns against a destination mapping.
//
// Selecting a destination that shares no column at all with the result is
// refused: that is nearly always the wrong model paired with the wrong
// struct, and returning a full slice of zero values would be the worst
// possible outcome.
func planScan(di *destInfo, columns []string) (*scanPlan, error) {
	sp := &scanPlan{cols: columns, target: make([]int, len(columns))}
	matched := 0
	for i, col := range columns {
		idx, ok := di.byColumn[normalizeColumn(col)]
		if !ok {
			sp.target[i] = -1
			continue
		}
		sp.target[i] = idx
		matched++
	}
	if len(columns) > 0 && matched == 0 {
		return nil, errorf("dbx: destination %s matches none of the result columns (%s): wrong model, or add db tags",
			di.name, strings.Join(columns, ", "))
	}
	return sp, nil
}

// rowScanner turns result rows into destination field pointers. Build one per
// query; it is reused for every row that query returns.
type rowScanner struct {
	di    *destInfo
	sp    *scanPlan
	args  []interface{} // output buffer, rewritten for each row
	sinks []interface{} // one *interface{} per discarded column
}

func newRowScanner(di *destInfo, columns []string) (*rowScanner, error) {
	sp, err := planScan(di, columns)
	if err != nil {
		return nil, err
	}
	rs := &rowScanner{
		di:    di,
		sp:    sp,
		args:  make([]interface{}, len(columns)),
		sinks: make([]interface{}, len(columns)),
	}
	// A discarded column is still consumed, so the driver and the destination
	// stay in step. The sink is allocated once per query, not once per row.
	for i, t := range sp.target {
		if t < 0 {
			rs.sinks[i] = new(interface{})
		}
	}
	return rs, nil
}

// dests returns the Scan destinations for one struct value.
func (rs *rowScanner) dests(sv reflect.Value) ([]interface{}, error) {
	for i, t := range rs.sp.target {
		if t < 0 {
			rs.args[i] = rs.sinks[i]
			continue
		}
		f := rs.di.fields[t]
		fv, ok := fieldByIndex(sv, f.index)
		if !ok {
			return nil, errorf("dbx: cannot address field %s of %s for column %q", f.goName, rs.di.name, rs.sp.cols[i])
		}
		if !fv.CanAddr() {
			return nil, errorf("dbx: field %s of %s is not addressable, pass a pointer to the struct", f.goName, rs.di.name)
		}
		rs.args[i] = fv.Addr().Interface()
	}
	return rs.args, nil
}

// readDest normalises dest into an addressable struct value plus its mapping.
// Unlike the write path it does not compare against the model type: any
// struct that overlaps the result can be filled.
func readDest(dest interface{}) (reflect.Value, *destInfo, error) {
	rv := reflect.ValueOf(dest)
	if rv.Kind() != reflect.Ptr || rv.IsNil() {
		return reflect.Value{}, nil, errorf("dbx: read destination must be a non-nil pointer to a struct, got %s", typeString(rv))
	}
	rv = rv.Elem()
	// Allow **T by allocating the inner pointer when it is nil.
	if rv.Kind() == reflect.Ptr {
		if rv.IsNil() {
			rv.Set(reflect.New(rv.Type().Elem()))
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return reflect.Value{}, nil, errNotStruct(rv.Type())
	}
	di, err := destInfoOf(rv.Type())
	if err != nil {
		return reflect.Value{}, nil, err
	}
	return rv, di, nil
}

// normalizeColumn strips a table or schema qualifier and lowercases a column
// name, so "t_user.User_Name" and "user_name" both match.
func normalizeColumn(col string) string {
	c := strings.TrimSpace(col)
	if i := strings.LastIndexByte(c, '.'); i >= 0 {
		c = c[i+1:]
	}
	return strings.ToLower(c)
}

// typeString renders a reflect.Value's type safely, including the invalid
// zero Value that reflect.ValueOf(nil) produces.
func typeString(v reflect.Value) string {
	if !v.IsValid() {
		return "nil"
	}
	return v.Type().String()
}

// elemStructType unwraps a slice element type down to a struct type,
// reporting whether elements are pointers.
func elemStructType(t reflect.Type) (structType reflect.Type, isPtr bool, err error) {
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
		isPtr = true
	}
	if t.Kind() != reflect.Struct {
		return nil, false, errNotStruct(t)
	}
	return t, isPtr, nil
}

// scanRowInto scans the first row of a result set into an already-resolved
// destination. It is the single shared implementation behind GetContext and
// ScanRow, so the two read paths cannot drift apart.
//
// It returns ErrNoRows when the result is empty. The caller decides whether
// and how to annotate the error: GetContext wraps everything except ErrNoRows
// with the statement text (the wrap must not swallow ErrNoRows, or callers
// lose their errors.Is(err, sql.ErrNoRows) check), while ScanRow returns the
// error untouched because it never sees the SQL.
func scanRowInto(rows *sql.Rows, sv reflect.Value, di *destInfo) error {
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	rs, err := newRowScanner(di, columns)
	if err != nil {
		return err
	}

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return ErrNoRows
	}
	args, err := rs.dests(sv)
	if err != nil {
		return err
	}
	if err := rows.Scan(args...); err != nil {
		return err
	}
	return rows.Err()
}

// ScanRow scans the first row of a query into dest, which must be a
// non-nil pointer to a struct:
//
//	rows, err := db.QueryContext(ctx, "SELECT id, name FROM t_user WHERE id=?", 1)
//	if err != nil { return err }
//	defer rows.Close()
//	var u UserInfo
//	err = dbx.ScanRow(rows, &u)
//
// It is the single-row counterpart of ScanRows, for hand-written SQL that
// this package does not build. The destination needs only the columns the
// query returned, exactly as with ScanRows.
//
// When the query returns no row, ErrNoRows is returned, mirroring
// GetContext and sql.Row.Scan, so callers can test with errors.Is. When it
// returns several rows, the first one is used and the rest are ignored —
// the same lenient rule sql.Row applies.
//
// ScanRow does not close the rows; the caller owns that. The rows after the
// first are left unread, so close the result set when you are done with it.
func ScanRow(rows *sql.Rows, dest interface{}) error {
	sv, di, err := readDest(dest)
	if err != nil {
		return err
	}
	return scanRowInto(rows, sv, di)
}

// ScanRows drains the remaining rows of a query into dest, which must be a
// pointer to a slice of a struct (or of pointers to a struct):
//
//	rows, err := db.QueryContext(ctx, "SELECT o.id, u.name FROM t_order o JOIN t_user u ON o.user_id=u.id")
//	if err != nil { return err }
//	defer rows.Close()
//	var out []OrderBrief
//	err = dbx.ScanRows(rows, &out)
//
// It is the read-side escape hatch for hand-written SQL — joins, aggregates,
// views — anything this package does not build: the rows can come from any
// *sql.Rows, and the element type need only overlap the result columns.
//
// ScanRows consumes the rows up to the end and returns rows.Err(). It does not
// close the rows; the caller owns that. The destination slice is reset to
// length zero before appending, so a reused slice never keeps stale rows.
//
// A destination slice that shares no column at all with the result is refused:
// that is nearly always the wrong query paired with the wrong struct, and
// returning a full slice of zero values would be the worst possible outcome.
func ScanRows(rows *sql.Rows, dest interface{}) error {
	slicePtr := reflect.ValueOf(dest)
	if slicePtr.Kind() != reflect.Ptr || slicePtr.IsNil() {
		return errorf("dbx: ScanRows destination must be a non-nil pointer to a slice, got %s", typeString(slicePtr))
	}
	sv := slicePtr.Elem()
	if sv.Kind() != reflect.Slice {
		return errorf("dbx: ScanRows destination must be a pointer to a slice, got %s", sv.Type().String())
	}

	elemType, isPtr, err := elemStructType(sv.Type().Elem())
	if err != nil {
		return err
	}
	di, err := destInfoOf(elemType)
	if err != nil {
		return err
	}

	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	rs, err := newRowScanner(di, columns)
	if err != nil {
		return err
	}

	sv.SetLen(0)
	for rows.Next() {
		ev := reflect.New(elemType) // *T, addressable
		args, err := rs.dests(ev.Elem())
		if err != nil {
			return err
		}
		if err := rows.Scan(args...); err != nil {
			return err
		}
		if isPtr {
			sv.Set(reflect.Append(sv, ev))
		} else {
			sv.Set(reflect.Append(sv, ev.Elem()))
		}
	}
	return rows.Err()
}
