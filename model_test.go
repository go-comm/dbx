package dbx

import (
	"reflect"
	"strings"
	"testing"
)

type userModel struct {
	ID       string `db:"id,primary"`
	Username string
	Password string `db:",readonly"`
}

func (u userModel) PrimaryKey() string { return "id" }
func (u userModel) TableName() string  { return "t_user" }

type altModel struct {
	ID       string `db:"user_id,primary"`
	Name     string `db:"display_name"`
	Email    string
	Meta     string `db:",readonly"`
	Internal string `db:"-"`
}

func (a altModel) PrimaryKey() string { return "user_id" }
func (a altModel) TableName() string  { return "users" }

type noPK struct {
	Username string
	Email    string
}

func TestMustModel_Basic(t *testing.T) {
	m := MustModel(new(userModel))

	if m.TableName() != "t_user" {
		t.Errorf("TableName() = %q, want %q", m.TableName(), "t_user")
	}
	if m.PrimaryKey() != "id" {
		t.Errorf("PrimaryKey() = %q, want %q", m.PrimaryKey(), "id")
	}
	cols := m.Columns()
	want := []string{"id", "username", "password"}
	if !equalStrSlice(cols, want) {
		t.Errorf("Columns() = %v, want %v", cols, want)
	}
}

func TestMustModel_TagOverrides(t *testing.T) {
	m := MustModel(new(altModel))

	if m.TableName() != "users" {
		t.Errorf("TableName() = %q, want %q", m.TableName(), "users")
	}
	if m.PrimaryKey() != "user_id" {
		t.Errorf("PrimaryKey() = %q, want %q", m.PrimaryKey(), "user_id")
	}
	cols := m.Columns()
	want := []string{"user_id", "display_name", "email", "meta"}
	if !equalStrSlice(cols, want) {
		t.Errorf("Columns() = %v, want %v", cols, want)
	}
}

func TestMustModel_OptionsOverride(t *testing.T) {
	m := MustModel(new(userModel), Table("custom"), PK("username"))

	if m.TableName() != "custom" {
		t.Errorf("Table() option = %q, want %q", m.TableName(), "custom")
	}
	if m.PrimaryKey() != "username" {
		t.Errorf("PK() option = %q, want %q", m.PrimaryKey(), "username")
	}
}

func TestMustModel_NoPK_Convention(t *testing.T) {
	// no primary key, no Modeler impl, no option, no "id" field -> pk is ""
	m, err := NewModel(noPK{})
	if err != nil {
		t.Fatalf("NewModel error: %v", err)
	}
	if m.PrimaryKey() != "" {
		t.Errorf("expected empty PK, got %q", m.PrimaryKey())
	}
}

func TestMustModel_NoPK_ByIdField(t *testing.T) {
	type hasID struct {
		ID       string
		Username string
	}
	m, _ := NewModel(new(hasID))
	if m.PrimaryKey() != "id" {
		t.Errorf("convention PK = %q, want %q", m.PrimaryKey(), "id")
	}
}

func TestNewModel_RejectsNonStruct(t *testing.T) {
	_, err := NewModel("not a struct")
	if err == nil {
		t.Error("expected error for non-struct")
	}
}

func TestNewModel_RejectsNil(t *testing.T) {
	_, err := NewModel(nil)
	if err == nil {
		t.Error("expected error for nil")
	}
}

func TestModel_NewReturnsPointer(t *testing.T) {
	m := MustModel(new(userModel))
	v := m.New()
	// Should be *User
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Ptr || rv.Elem().Kind() != reflect.Struct {
		t.Errorf("New() returned non-pointer: %T", v)
	}
}

func TestModel_PKValue_ReadsCorrectField(t *testing.T) {
	m := MustModel(new(userModel))
	u := &userModel{ID: "42", Username: "bob"}
	val, err := m.PKValue(u)
	if err != nil {
		t.Fatalf("PKValue error: %v", err)
	}
	if val != "42" {
		t.Errorf("PKValue = %v, want %q", val, "42")
	}
}

// badPKModel returns a primary key column that does not exist on the struct.
type badPKModel struct {
	ID       string
	Username string
}

func (b badPKModel) PrimaryKey() string { return "nonexistent" }
func (b badPKModel) TableName() string  { return "t_bad_pk" }

// TestNewModel_RejectsInvalidPKMethod catches a wrong PrimaryKey() return
// at model-construction time, not at first query.
func TestNewModel_RejectsInvalidPKMethod(t *testing.T) {
	_, err := NewModel(new(badPKModel))
	if err == nil {
		t.Fatal("expected error for nonexistent PK column")
	}
	if !strings.Contains(err.Error(), "does not match any column") {
		t.Errorf("error message = %q, want mismatch indication", err.Error())
	}
}

// TestNewModel_RejectsInvalidPKOption catches a wrong PK() option at
// model-construction time.
func TestNewModel_RejectsInvalidPKOption(t *testing.T) {
	_, err := NewModel(new(userModel), PK("nonexistent"))
	if err == nil {
		t.Fatal("expected error for nonexistent PK option")
	}
	if !strings.Contains(err.Error(), "does not match any column") {
		t.Errorf("error message = %q, want mismatch indication", err.Error())
	}
}

func TestModel_PKValue_ReturnsZeroWithoutError(t *testing.T) {
	m := MustModel(new(userModel))
	u := &userModel{Username: "bob"}
	val, err := m.PKValue(u)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if val != "" {
		t.Errorf("PKValue = %q, want empty string for zero PK", val)
	}
}

type baseFields struct {
	ID        string `db:"id,primary"`
	CreatedAt int64  `db:"created_at,readonly"`
}

type embeddedModel struct {
	baseFields
	Username string
	Token    string `db:",omitempty"`
}

func (e embeddedModel) PrimaryKey() string { return "id" }
func (e embeddedModel) TableName() string  { return "embedded_model" }

func TestMustModel_FlattensEmbeddedStruct(t *testing.T) {
	m := MustModel(new(embeddedModel))

	if m.TableName() != "embedded_model" {
		t.Errorf("TableName() = %q", m.TableName())
	}
	if m.PrimaryKey() != "id" {
		t.Errorf("PrimaryKey() = %q, want %q (from embedded struct)", m.PrimaryKey(), "id")
	}
	cols := m.Columns()
	want := []string{"id", "created_at", "username", "token"}
	if !equalStrSlice(cols, want) {
		t.Errorf("Columns() = %v, want %v", cols, want)
	}
}

func TestMustModel_RejectsEmbeddedPointerStruct(t *testing.T) {
	type bad struct {
		*baseFields
		Username string
	}
	if _, err := NewModel(new(bad)); err == nil {
		t.Error("expected error for embedded pointer struct")
	}
}

func TestMustModel_RejectsDuplicateColumns(t *testing.T) {
	type dup struct {
		ID    string `db:"id"`
		Other string `db:"id"`
	}
	if _, err := NewModel(new(dup)); err == nil {
		t.Error("expected error for duplicate column")
	}
}

func TestMustModel_RejectsUnknownTagOption(t *testing.T) {
	type bad struct {
		ID   string `db:"id,nosuchoption"`
		Name string
	}
	if _, err := NewModel(new(bad)); err == nil {
		t.Error("expected error for unknown db tag option")
	}
}

func equalStrSlice(a, b []string) bool {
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
