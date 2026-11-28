package dbx

import (
	"reflect"
	"strings"
)

// In expands a slice argument into a comma-separated placeholder list so it
// can be used with an SQL IN clause.
//
// database/sql cannot bind a slice to a single placeholder: "id IN (?)" with
// []int{1,2,3} asks the driver to bind one value, and it fails. In rewrites
// the query in place, turning the "?" that the slice binds to into one
// placeholder per element:
//
//	cond, a, err := dbx.In("id in (?) and status = ?", ids, "active")
//	// cond = "id in (?,?,?) and status = ?"
//	// a    = []interface{}{1, 2, 3, "active"}
//	err = m.ListContext(ctx, db, &out, "", cond, a...)
//
// The caller writes the surrounding parens ("IN (?)"); In only replaces the
// placeholder. The rewrite is positional: every "?" in the condition consumes
// the next argument, and a slice argument expands to as many "?" as it has
// elements. A "?" inside a quoted string is not a placeholder and is left
// alone.
//
// An empty slice expands to the literal NULL rather than to nothing, because
// "IN ()" is a syntax error in every dialect:
//
//	dbx.In("id in (?)", []int{})  // "id in (NULL)"  — matches no row
//
// The result is a condition using "?" placeholders, so it can be passed to any
// Model method: a numbered dialect (PostgreSQL) rewrites them to $1,$2,… on
// the way out, exactly as it does for a hand-written condition.
//
// In does not modify the caller's slice and does not touch the database.
func In(query string, args ...interface{}) (string, []interface{}, error) {
	// Placeholders in the output, one per bound value.
	var outArgs []interface{}
	var b strings.Builder
	b.Grow(len(query) + 8)

	// argIdx is the index into args of the next argument to bind.
	argIdx := 0
	var quote byte

	for i := 0; i < len(query); i++ {
		c := query[i]
		switch {
		case quote != 0:
			// Inside a quoted string: copy verbatim, and watch for the end.
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
			b.WriteByte(c)
		case c == '?':
			if argIdx >= len(args) {
				return "", nil, errorf("dbx: In: not enough arguments for the %d placeholders in %q", countPlaceholders(query), query)
			}
			arg := args[argIdx]
			argIdx++

			vals, isSlice := sliceValues(arg)
			if !isSlice {
				// A scalar binds to a single placeholder.
				b.WriteByte('?')
				outArgs = append(outArgs, arg)
				continue
			}
			if len(vals) == 0 {
				// An empty list: "IN ()" is invalid SQL, so expand to the
				// literal NULL — "id IN (?)" becomes "id IN (NULL)", which is
				// valid and matches no row. The caller supplies the parens.
				b.WriteString("NULL")
				continue
			}
			// One placeholder per element. The caller supplies the surrounding
			// parentheses, so "id IN (?)" with three values becomes
			// "id IN (?,?,?)".
			for j, v := range vals {
				if j > 0 {
					b.WriteByte(',')
				}
				b.WriteByte('?')
				outArgs = append(outArgs, v)
			}
		default:
			b.WriteByte(c)
		}
	}

	if argIdx < len(args) {
		return "", nil, errorf("dbx: In: %d argument(s) left unbound: the condition %q has %d placeholder(s)", len(args)-argIdx, query, countPlaceholders(query))
	}
	return b.String(), outArgs, nil
}

// sliceValues reports whether arg is a slice that should expand into
// multiple placeholders, and returns its elements.
//
// A []byte is a single binary value, not a list, so it stays one placeholder
// (database/sql binds it as a BLOB). Any other slice or array expands.
func sliceValues(arg interface{}) ([]interface{}, bool) {
	if arg == nil {
		return nil, false
	}
	v := reflect.ValueOf(arg)
	switch v.Kind() {
	case reflect.Slice, reflect.Array:
	default:
		return nil, false
	}
	// []byte is one value, not a list.
	if v.Kind() == reflect.Slice && v.Type().Elem().Kind() == reflect.Uint8 {
		return nil, false
	}
	n := v.Len()
	out := make([]interface{}, n)
	for i := 0; i < n; i++ {
		out[i] = v.Index(i).Interface()
	}
	return out, true
}

// countPlaceholders counts the "?" placeholders in a condition, skipping the
// ones inside quoted strings.
func countPlaceholders(cond string) int {
	n := 0
	var quote byte
	for i := 0; i < len(cond); i++ {
		c := cond[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == '?':
			n++
		}
	}
	return n
}
