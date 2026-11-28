package dbx

import (
	"reflect"
	"testing"
)

// ---- Model.valuesFor ----

func TestModel_ValuesFor_Success(t *testing.T) {
	m := MustModel(new(embeddedModel))
	sv := reflect.ValueOf(embeddedModel{baseFields: baseFields{ID: "42"}, Username: "bob", Token: "tok"})
	cols := []string{"id", "username", "token"}

	vals, err := m.valuesFor(sv, cols)
	if err != nil {
		t.Fatalf("valuesFor error: %v", err)
	}
	want := []interface{}{"42", "bob", "tok"}
	if !equalInterfaceSlice(vals, want) {
		t.Errorf("vals = %v, want %v", vals, want)
	}
}

func TestModel_ValuesFor_MissingColumn(t *testing.T) {
	m := MustModel(new(embeddedModel))
	sv := reflect.ValueOf(embeddedModel{baseFields: baseFields{ID: "42"}, Username: "bob"})
	cols := []string{"id", "nonexistent"}

	_, err := m.valuesFor(sv, cols)
	if err == nil {
		t.Error("expected error for missing column")
	}
}

func TestModel_ValuesFor_OmitZeroReturnsRawValue(t *testing.T) {
	m := MustModel(new(embeddedModel))
	// valuesFor returns the field's value as-is; converting a zero omitempty
	// field to nil is prepareInsert's job (via isOmitted), not valuesFor's.
	sv := reflect.ValueOf(embeddedModel{baseFields: baseFields{ID: "42"}, Username: "bob", Token: ""})
	cols := []string{"id", "username", "token"}

	vals, err := m.valuesFor(sv, cols)
	if err != nil {
		t.Fatalf("valuesFor error: %v", err)
	}
	if vals[2] != "" {
		t.Errorf("token value = %v, want the raw zero value %q", vals[2], "")
	}
}

// ---- Model.writableColumns ----

func TestModel_WritableColumns_Basic(t *testing.T) {
	m := MustModel(new(embeddedModel))
	sv := reflect.ValueOf(embeddedModel{baseFields: baseFields{ID: "1"}, Username: "a", Token: "tok"})

	cols := m.writableColumns(sv)
	want := []string{"id", "username", "token"} // created_at is readonly
	if !equalStrSlice(cols, want) {
		t.Errorf("cols = %v, want %v", cols, want)
	}
}

func TestModel_WritableColumns_OmitZeroSkipped(t *testing.T) {
	m := MustModel(new(embeddedModel))
	// Token is omitempty and zero -> should be omitted
	sv := reflect.ValueOf(embeddedModel{baseFields: baseFields{ID: "1"}, Username: "a", Token: ""})

	cols := m.writableColumns(sv)
	want := []string{"id", "username"}
	if !equalStrSlice(cols, want) {
		t.Errorf("cols = %v, want %v", cols, want)
	}
}

func TestModel_WritableColumns_OmitZeroPresentInAtLeastOne(t *testing.T) {
	m := MustModel(new(embeddedModel))
	// For multi-row inserts, prepareInsert unions columns across records.
	// Here we test the single-record helper: if the record has a non-zero
	// omitempty field, it is included.
	sv := reflect.ValueOf(embeddedModel{baseFields: baseFields{ID: "1"}, Username: "a", Token: "tok"})

	cols := m.writableColumns(sv)
	want := []string{"id", "username", "token"}
	if !equalStrSlice(cols, want) {
		t.Errorf("cols = %v, want %v", cols, want)
	}
}

func TestModel_WritableColumns_ExcludesReadOnly(t *testing.T) {
	m := MustModel(new(embeddedModel))
	sv := reflect.ValueOf(embeddedModel{baseFields: baseFields{ID: "1", CreatedAt: 123}, Username: "a"})

	cols := m.writableColumns(sv)
	// created_at is readonly -> never in writableColumns
	for _, c := range cols {
		if c == "created_at" {
			t.Errorf("readonly column %q should not appear in writableColumns", c)
		}
	}
}

// ---- helpers ----

func equalInterfaceSlice(a, b []interface{}) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
