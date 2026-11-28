package dbx

import (
	"reflect"
)

// This file holds the WRITE side of the reflection layer: reading column
// values out of a record to build INSERT / UPDATE / DELETE. Reads live in
// dest.go and in ScanRows because a destination is any struct that overlaps
// the result, while a written record must match the model exactly.

// valuesFor extracts the column values of one record, in the order of cols.
// A field that is absent from the record yields nil, so multi-row inserts
// with omitempty fields still line up with the column list.
func (m *Model) valuesFor(sv reflect.Value, cols []string) ([]interface{}, error) {
	out := make([]interface{}, len(cols))
	for i, col := range cols {
		f, ok := m.fieldFor(col)
		if !ok {
			return nil, errorf("dbx: column %q is not mapped in %s", col, m.typ.Name())
		}
		fv, ok := fieldByIndex(sv, f.index)
		if !ok {
			return nil, errorf("dbx: cannot read field %s of %s", f.goName, m.typ.Name())
		}
		out[i] = fv.Interface()
	}
	return out, nil
}

// writableColumns returns the columns to insert for one record: every
// writable field, minus omitempty fields that currently hold a zero value.
func (m *Model) writableColumns(sv reflect.Value) []string {
	cols := make([]string, 0, len(m.writable))
	for _, idx := range m.writable {
		f := m.fields[idx]
		if f.omitZero {
			if fv, ok := fieldByIndex(sv, f.index); ok && fv.IsZero() {
				continue
			}
		}
		cols = append(cols, f.column)
	}
	return cols
}
