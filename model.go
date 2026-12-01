package dbx

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// errorf / errNotStruct are package-local helpers kept out of the exported
// surface so the wording of construction errors stays in one place.
func errorf(format string, args ...interface{}) error {
	return fmt.Errorf(format, args...)
}

func errNotStruct(t reflect.Type) error {
	return errorf("dbx: expected struct or *struct, got %s", t.String())
}

// Modeler is the interface a table struct implements so it can be registered
// with dbx. Either method may return "" to fall back to the convention based
// default: ToSnake(struct name) for the table, and the first field tagged
// ",primary" (or a field named "id") for the primary key.
type Modeler interface {
	PrimaryKey() string
	TableName() string
}

// BeforeCreater is implemented by a model struct, or by a base struct embedded
// in it, whose BeforeCreate hook fills fields such as created_at before an
// INSERT. It runs once per record, after the record is validated and before
// its columns are chosen, so a field the hook fills is inserted like any other.
//
//	func (b *Base) BeforeCreate(ctx context.Context) error {
//	    b.CreatedAt = time.Now().UTC()
//	    return nil
//	}
//
// The record must be passed as a pointer: a hook mutates fields, and a value
// receiver cannot be observed by the caller, so a value record implementing
// the hook is refused up front. A hook that returns an error aborts the
// statement without running any SQL; the error is returned as it is.
type BeforeCreater interface {
	BeforeCreate(ctx context.Context) error
}

// BeforeUpdater is implemented by a model struct, or by a base struct embedded
// in it, whose BeforeUpdate hook fills fields such as updated_at before an
// UPDATE. It runs once, before UpdateContext or UpdateColumnsContext reads the
// values for its SET list.
//
//	func (b *Base) BeforeUpdate(ctx context.Context) error {
//	    b.UpdatedAt = time.Now().UTC()
//	    return nil
//	}
//
// The same rules as BeforeCreater apply: the record must be a pointer, and a
// hook error aborts the statement without running any SQL.
type BeforeUpdater interface {
	BeforeUpdate(ctx context.Context) error
}

// Model holds the metadata of one mapped table. It carries no database
// handle: a database is passed explicitly to every query method, so the same
// model can run against *sql.DB, *sql.Conn or *sql.Tx interchangeably, and a
// package-level model is trivially safe for concurrent use.
//
// A built Model is immutable; every metadata accessor is safe from any
// goroutine.
type Model struct {
	typ       reflect.Type // struct type, never a pointer
	tableName string
	pk        string // primary key column, "" when the table has none

	fields   []field
	byColumn map[string]int // lower(column) -> index into fields

	// Pre-rendered pieces reused by every statement this model builds.
	colsAll   string // "a,b,c"
	writable  []int  // indexes into fields for INSERT
	updatable []int  // indexes into fields for UPDATE

	dialect DialectConfig
}

// Option customises a model at construction time.
type Option func(*Model)

// Table overrides the table name, taking precedence over Modeler.TableName().
func Table(name string) Option {
	return func(m *Model) { m.tableName = strings.TrimSpace(name) }
}

// PK overrides the primary key column. It takes precedence over
// Modeler.PrimaryKey(), the ",primary" tag and the "id" convention.
func PK(column string) Option {
	return func(m *Model) { m.pk = strings.ToLower(strings.TrimSpace(column)) }
}

// Dialect sets the dialect for this model alone, overriding the package
// default picked up from SetDialect. Use it when one process talks to
// databases of more than one flavour:
//
//	users := dbx.MustModel(new(User))                       // package default
//	audit := dbx.MustModel(new(AuditLog), dbx.Dialect(dbx.DialectPostgres))
//
// The value is copied into the model at construction, so later SetDialect
// calls never change a model that was given its own dialect.
func Dialect(d DialectConfig) Option {
	return func(m *Model) { m.dialect = d }
}

// NewModel builds a Model from a struct or a pointer to struct.
//
// Table name resolution order:
//
//	Table(option) > Modeler.TableName() > ToSnake(struct name)
//
// Primary key resolution order:
//
//	PK(option) > Modeler.PrimaryKey() > field tagged ",primary" > field named "id"
//
// A model without a primary key is legal; only operations that need one
// (Update, Delete by value, Get by key) will report an error.
func NewModel(v interface{}, opts ...Option) (*Model, error) {
	t := reflect.TypeOf(v)
	if t == nil {
		return nil, errors.New("dbx: model value is nil")
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil, errNotStruct(t)
	}

	var fields []field
	if err := buildFields(t, nil, 0, &fields); err != nil {
		return nil, err
	}
	fields, err := resolveFields(fields)
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return nil, errorf("dbx: struct %s maps no columns (all fields unexported or tagged \"db:-\")", t.Name())
	}

	m := &Model{
		typ:       t,
		tableName: ToSnake(t.Name()),
		fields:    fields,
	}

	mm, isModeler := v.(Modeler)
	if isModeler {
		if name := strings.TrimSpace(mm.TableName()); name != "" {
			m.tableName = name
		}
		if pk := strings.ToLower(strings.TrimSpace(mm.PrimaryKey())); pk != "" {
			m.pk = pk
		}
	}
	if m.pk == "" {
		m.pk = conventionPK(fields)
	}
	// The package default goes in first so a Dialect option can override it for
	// this model only; rebuildColumns then renders identifiers once, with the
	// dialect that model will actually use.
	applyDialect(m)
	for _, opt := range opts {
		opt(m)
	}

	if m.tableName == "" {
		return nil, errorf("dbx: model %s has an empty table name", t.Name())
	}
	if err := m.reindex(); err != nil {
		return nil, err
	}
	if m.pk != "" {
		if _, ok := m.fieldFor(m.pk); !ok {
			return nil, errorf("dbx: primary key %q does not match any column of %s (columns: %s)", m.pk, t.Name(), strings.Join(m.Columns(), ","))
		}
	}
	m.rebuildColumns()
	return m, nil
}

// MustModel is NewModel restricted to a Modeler, and panics on invalid input.
//
// The "Must" prefix follows the standard library's convention (regexp.MustCompile):
// the call cannot fail in a way the caller can meaningfully handle, so an
// invalid model is a programming error rather than a runtime condition. It is
// intended for package-level declarations, where a misconfigured model should
// fail at init rather than at the first query:
//
//	var UserModel = dbx.MustModel(new(User))
//
// Use NewModel when the error can be handled — it returns the error instead of
// panicking.
func MustModel(m Modeler, opts ...Option) *Model {
	model, err := NewModel(m, opts...)
	if err != nil {
		panic(err)
	}
	return model
}

// conventionPK picks a primary key column from the ",primary" tag, then from
// a field whose Go name is "id" (case-insensitive), else "".
func conventionPK(fields []field) string {
	for _, f := range fields {
		if f.isPK {
			return f.column
		}
	}
	for _, f := range fields {
		if strings.EqualFold(f.goName, "id") {
			return f.column
		}
	}
	return ""
}

// reindex builds the column lookup and rejects duplicate columns, which are
// nearly always a struct bug and belong reported at registration time.
func (m *Model) reindex() error {
	m.byColumn = make(map[string]int, len(m.fields))
	for i, f := range m.fields {
		key := strings.ToLower(f.column)
		if _, dup := m.byColumn[key]; dup {
			return errorf("dbx: duplicate column %q in struct %s", f.column, m.typ.Name())
		}
		m.byColumn[key] = i
	}
	return nil
}

// rebuildColumns pre-renders the column lists shared by the SQL builders.
func (m *Model) rebuildColumns() {
	var all []string
	for i, f := range m.fields {
		all = append(all, m.quoteIdent(f.column))
		if f.readOnly {
			continue
		}
		m.writable = append(m.writable, i)
		if strings.ToLower(f.column) != m.pk {
			m.updatable = append(m.updatable, i)
		}
	}
	m.colsAll = strings.Join(all, ",")
}

// quoteIdent wraps an identifier in the model's quoting characters, if set.
func (m *Model) quoteIdent(name string) string {
	if m.dialect.Left == 0 && m.dialect.Right == 0 {
		return name
	}
	return string(m.dialect.Left) + name + string(m.dialect.Right)
}

// fieldFor returns the mapped field for a column name, case-insensitively.
func (m *Model) fieldFor(column string) (field, bool) {
	i, ok := m.byColumn[strings.ToLower(column)]
	if !ok {
		return field{}, false
	}
	return m.fields[i], true
}

// TableName returns the mapped table name.
func (m *Model) TableName() string { return m.tableName }

// PrimaryKey returns the mapped primary key column, or "" when none is set.
func (m *Model) PrimaryKey() string { return m.pk }

// Dialect returns the dialect this model was built with. The returned value is
// a copy, so mutating it does not change the model. Callers use it to branch
// on dialect-specific SQL that the package does not build for them — e.g.
// SQL Server's OFFSET/FETCH pagination.
func (m *Model) Dialect() DialectConfig { return m.dialect }

// Columns returns the column names of all mapped fields, in struct order.
func (m *Model) Columns() []string {
	out := make([]string, len(m.fields))
	for i, f := range m.fields {
		out[i] = f.column
	}
	return out
}

// Type returns the struct type the model maps.
func (m *Model) Type() reflect.Type { return m.typ }

// New returns a pointer to a fresh zero value of the mapped struct, ready to
// be filled by Get:
//
//	u := UserModel.New().(*User)
//	UserModel.Get(ctx, db, u, "", "username=?", "bob")
func (m *Model) New() interface{} {
	return reflect.New(m.typ).Interface()
}

// PKValue reads the primary key out of v, which must be the mapped struct or
// a pointer to it.
func (m *Model) PKValue(v interface{}) (interface{}, error) {
	f, err := m.pkField()
	if err != nil {
		return nil, err
	}
	rv, err := structValue(v, m)
	if err != nil {
		return nil, err
	}
	fv, ok := fieldByIndex(rv, f.index)
	if !ok {
		return nil, errorf("dbx: cannot read primary key field %s of %s", f.goName, m.typ.Name())
	}
	return fv.Interface(), nil
}

// pkField resolves the primary key field, or an error when the model has no
// usable key.
func (m *Model) pkField() (field, error) {
	if m.pk == "" {
		return field{}, errorf("dbx: model %s has no primary key: implement PrimaryKey(), tag a field with db:\",primary\", or use the PK option", m.typ.Name())
	}
	f, ok := m.fieldFor(m.pk)
	if !ok {
		return field{}, errorf("dbx: primary key %q does not match any column of %s (columns: %s)", m.pk, m.typ.Name(), m.colsAll)
	}
	return f, nil
}

// structValue normalises v to an addressable-or-readable struct value.
func structValue(v interface{}, m *Model) (reflect.Value, error) {
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Ptr {
		if rv.IsNil() {
			return reflect.Value{}, errorf("dbx: nil value for %s", m.typ.Name())
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return reflect.Value{}, errNotStruct(rv.Type())
	}
	if rv.Type() != m.typ {
		return reflect.Value{}, errorf("dbx: value of type %s does not match model type %s", rv.Type().String(), m.typ.String())
	}
	return rv, nil
}
