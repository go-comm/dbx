package dbx

import (
	"reflect"
	"strings"
)

// ToSnake converts a Go identifier to a snake_case SQL identifier.
//
// The rule is fixed here to avoid ambiguity: a capital letter starts a new
// word, except that a run of capitals is kept together as an acronym, and the
// last capital of such a run starts a new word only when a lowercase letter
// follows it. Digits attach to the preceding word.
//
//	"ID"        -> "id"
//	"Username"  -> "username"
//	"HTTPCode"  -> "http_code"
//	"UserID"    -> "user_id"
//	"Md5"       -> "md5"
//	"V2Api"     -> "v2_api"
//
// Conversion is done on runes, never on bytes, so non-ASCII field names are
// passed through unchanged rather than split mid-character.
func ToSnake(s string) string {
	rs := []rune(s)
	var b strings.Builder
	b.Grow(len(s) + 4)
	for i, r := range rs {
		if !isUpperASCII(r) {
			b.WriteRune(r)
			continue
		}
		if i > 0 {
			prev := rs[i-1]
			nextIsLower := i+1 < len(rs) && isLowerASCII(rs[i+1])
			// username|Username2 -> boundary after a lowercase letter or digit.
			// HTTPCode -> boundary before the final capital of an acronym run.
			if isLowerASCII(prev) || isDigitASCII(prev) || (isUpperASCII(prev) && nextIsLower) {
				b.WriteByte('_')
			}
		}
		b.WriteRune(r + ('a' - 'A'))
	}
	return b.String()
}

func isUpperASCII(r rune) bool { return r >= 'A' && r <= 'Z' }
func isLowerASCII(r rune) bool { return r >= 'a' && r <= 'z' }
func isDigitASCII(r rune) bool { return r >= '0' && r <= '9' }

// field is one mapped leaf column of a model struct.
type field struct {
	goName   string // Go field name, e.g. "Username"
	column   string // database column, e.g. "username"
	index    []int  // reflect index path from the model struct root
	depth    int    // 0 = declared on the model struct, >0 = from an embed
	readOnly bool   // never written by INSERT / UPDATE (tag ",readonly")
	omitZero bool   // skipped by INSERT / UPDATE when the value is zero (tag ",omitempty")
	isPK     bool   // declared with tag ",primary"
}

// parseTag splits a db tag into the column name and its option list.
// Go 1.16 has no strings.Cut, so SplitN is used deliberately.
func parseTag(tag string) (name string, opts []string) {
	parts := strings.Split(tag, ",")
	return strings.TrimSpace(parts[0]), parts[1:]
}

// buildFields walks t and appends its mapped columns to out in declaration
// order, flattening embedded structs in place so the base fields keep their
// position.
//
// An anonymous field is flattened when its (non-pointer) type is a struct and
// it carries no explicit column name; otherwise it is treated as one column.
// An exported struct can be forced to a single column with `db:"name"`.
//
// Embedded *struct is rejected: a nil pointer has no addressable leaf field to
// scan into. An unexported embedded struct is still flattened, because reflect
// reports its exported leaf fields as settable (verified).
func buildFields(t reflect.Type, prefix []int, depth int, out *[]field) error {
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return errNotStruct(t)
	}

	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		idx := appendIndex(prefix, i)

		if !sf.Anonymous {
			// A named unexported field is not settable through reflect.
			if sf.PkgPath != "" {
				continue
			}
			f, ok, err := mapField(sf, idx, depth)
			if err != nil {
				return err
			}
			if ok {
				*out = append(*out, f)
			}
			continue
		}

		// Anonymous (embedded) field.
		ft := sf.Type
		deref := ft
		for deref.Kind() == reflect.Ptr {
			deref = deref.Elem()
		}
		if deref.Kind() == reflect.Struct && ft.Kind() == reflect.Ptr {
			return errorf("dbx: embedded pointer struct %s.%s is not supported, use an embedded value", t.Name(), sf.Name)
		}
		if sf.Tag.Get("db") == "-" {
			continue
		}
		name, _ := parseTag(sf.Tag.Get("db"))
		// Flatten a value struct embed that is not explicitly named a column.
		// An unexported embedded struct cannot be a single column (its own
		// value is not settable), so it is always flattened.
		if deref.Kind() == reflect.Struct && !(sf.PkgPath == "" && name != "") {
			if err := buildFields(deref, idx, depth+1, out); err != nil {
				return err
			}
			continue
		}
		if sf.PkgPath != "" {
			continue // unexported non-struct embed, not settable
		}
		f, ok, err := mapField(sf, idx, depth)
		if err != nil {
			return err
		}
		if ok {
			*out = append(*out, f)
		}
	}
	return nil
}

// mapField turns a single struct field into a column, honouring the db tag.
// ok is false when the field is explicitly skipped with `db:"-"`.
func mapField(sf reflect.StructField, index []int, depth int) (f field, ok bool, err error) {
	tag := sf.Tag.Get("db")
	if tag == "-" {
		return field{}, false, nil
	}
	name, opts := parseTag(tag)
	if name == "" {
		name = ToSnake(sf.Name)
	}
	f = field{goName: sf.Name, column: name, index: index, depth: depth}
	for _, o := range opts {
		switch strings.TrimSpace(strings.ToLower(o)) {
		case "":
		case "readonly":
			f.readOnly = true
		case "omitempty":
			f.omitZero = true
		case "primary", "pk":
			f.isPK = true
		default:
			return field{}, false, errorf("dbx: unknown db tag option %q on field %s", o, sf.Name)
		}
	}
	return f, true, nil
}

// resolveFields collapses duplicate columns: a field declared on the model
// struct (lower depth) shadows one from an embedded struct with the same
// column, and a same-depth duplicate is a struct bug reported as an error.
func resolveFields(in []field) ([]field, error) {
	pos := make(map[string]int, len(in))
	out := make([]field, 0, len(in))
	for _, f := range in {
		key := strings.ToLower(f.column)
		at, dup := pos[key]
		if !dup {
			pos[key] = len(out)
			out = append(out, f)
			continue
		}
		switch {
		case out[at].depth < f.depth:
			// existing outer field wins, embedded one is dropped
		case out[at].depth > f.depth:
			out[at] = f // outer field replaces an earlier embedded one
		default:
			return nil, errorf("dbx: duplicate column %q in struct (fields %q and %q)", f.column, out[at].goName, f.goName)
		}
	}
	return out, nil
}

// appendIndex returns a fresh path so sibling branches never alias one slice.
func appendIndex(prefix []int, i int) []int {
	out := make([]int, len(prefix)+1)
	copy(out, prefix)
	out[len(prefix)] = i
	return out
}

// fieldByIndex resolves an index path without panicking on a nil embed.
func fieldByIndex(v reflect.Value, index []int) (reflect.Value, bool) {
	for _, i := range index {
		for v.Kind() == reflect.Ptr {
			if v.IsNil() {
				return reflect.Value{}, false
			}
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct || i >= v.NumField() {
			return reflect.Value{}, false
		}
		v = v.Field(i)
	}
	return v, true
}
