package dbx

import (
	"context"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
)

func TestGetContext_ByPK(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = [][]driver.Value{{"42", "bob", "secret"}}

	m := MustModel(new(userModel))
	var u userModel
	u.ID = "42"
	if err := m.GetContext(context.Background(), db, &u, "", ""); err != nil {
		t.Fatalf("GetContext error: %v", err)
	}
	if u.ID != "42" || u.Username != "bob" || u.Password != "secret" {
		t.Errorf("scanned = %+v", u)
	}
	// WHERE built from the primary key.
	if st.lastQuery() != "SELECT id,username,password FROM t_user WHERE id=?" {
		t.Errorf("query = %q", st.lastQuery())
	}
	if len(st.lastArgs()) != 1 || st.lastArgs()[0] != driver.Value("42") {
		t.Errorf("args = %v", st.lastArgs())
	}
}

func TestGetContext_ByCondition(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = [][]driver.Value{{"42", "bob", "secret"}}

	m := MustModel(new(userModel))
	var u userModel
	if err := m.GetContext(context.Background(), db, &u, "", "username=?", "bob"); err != nil {
		t.Fatalf("GetContext error: %v", err)
	}
	if st.lastQuery() != "SELECT id,username,password FROM t_user WHERE username=?" {
		t.Errorf("query = %q", st.lastQuery())
	}
	if len(st.lastArgs()) != 1 || st.lastArgs()[0] != driver.Value("bob") {
		t.Errorf("args = %v", st.lastArgs())
	}
}

func TestGetContext_NotFound(t *testing.T) {
	db, _ := newFakeDB(t)
	st := &fakeState{}
	// empty result
	db.Close()
	db, st = newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = nil

	m := MustModel(new(userModel))
	var u userModel
	u.ID = "42"
	err := m.GetContext(context.Background(), db, &u, "", "")
	if !errors.Is(err, ErrNoRows) {
		t.Errorf("expected ErrNoRows, got %v", err)
	}
	// ErrNoRows must be returned unwrapped. wrapQuery uses %v rather than %w,
	// so wrapping it would break the errors.Is check for every caller that
	// maps "not found" onto a 404.
	if err != ErrNoRows {
		t.Errorf("ErrNoRows was wrapped: %v", err)
	}
}

func TestListContext(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = [][]driver.Value{
		{"1", "alice", "p1"},
		{"2", "bob", "p2"},
	}

	m := MustModel(new(userModel))
	var users []userModel
	if err := m.ListContext(context.Background(), db, &users, "", ""); err != nil {
		t.Fatalf("ListContext error: %v", err)
	}
	if len(users) != 2 {
		t.Fatalf("len(users) = %d, want 2", len(users))
	}
	if users[0].Username != "alice" || users[1].Username != "bob" {
		t.Errorf("users = %+v", users)
	}
}

func TestListContext_PointerSlice(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = [][]driver.Value{
		{"1", "alice", "p1"},
		{"2", "bob", "p2"},
	}

	m := MustModel(new(userModel))
	var users []*userModel
	if err := m.ListContext(context.Background(), db, &users, "", ""); err != nil {
		t.Fatalf("ListContext error: %v", err)
	}
	if len(users) != 2 || users[0].Username != "alice" {
		t.Errorf("users = %+v", users)
	}
}

// userInfo holds only part of the userModel columns, plus a field (extra)
// that never comes from the database. The read path fills the overlapping
// columns and leaves the rest zero — the write path, by contrast, requires a
// value that matches the model exactly.
type userInfo struct {
	ID       string `db:"id"`
	Username string `db:"username"`
	Extra    string
}

// TestGetContext_OverlappingDest verifies the read path accepts a destination
// struct that shares only some columns with the model and adds a field that
// the query never returns.
func TestGetContext_OverlappingDest(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = [][]driver.Value{{"42", "bob", "secret"}}

	m := MustModel(new(userModel))
	var info userInfo
	if err := m.GetContext(context.Background(), db, &info, "", "username=?", "bob"); err != nil {
		t.Fatalf("GetContext error: %v", err)
	}
	if info.ID != "42" || info.Username != "bob" {
		t.Errorf("info = %+v", info)
	}
	// password is returned but has no destination field; extra never comes
	// from the database and must stay zero.
	if info.Extra != "" {
		t.Errorf("extra should stay zero, got %q", info.Extra)
	}
}

// TestGetContext_OverlappingDest_ByPK reads a User row through the primary
// key field that the narrower destination shares with the model.
func TestGetContext_OverlappingDest_ByPK(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = [][]driver.Value{{"42", "bob", "secret"}}

	m := MustModel(new(userModel))
	info := userInfo{ID: "42"}
	if err := m.GetContext(context.Background(), db, &info, "", ""); err != nil {
		t.Fatalf("GetContext error: %v", err)
	}
	if info.Username != "bob" {
		t.Errorf("info = %+v", info)
	}
	// The empty condition reads the model's primary key (id) from the
	// destination mapping, which resolves to userInfo.ID.
	if st.lastQuery() != "SELECT id,username,password FROM t_user WHERE id=?" {
		t.Errorf("query = %q", st.lastQuery())
	}
}

// TestListContext_OverlappingDest scans model rows into a slice of a narrower
// destination type.
func TestListContext_OverlappingDest(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = [][]driver.Value{
		{"1", "alice", "p1"},
		{"2", "bob", "p2"},
	}

	m := MustModel(new(userModel))
	var infos []userInfo
	if err := m.ListContext(context.Background(), db, &infos, "", ""); err != nil {
		t.Fatalf("ListContext error: %v", err)
	}
	if len(infos) != 2 {
		t.Fatalf("len(infos) = %d, want 2", len(infos))
	}
	if infos[0].ID != "1" || infos[0].Username != "alice" {
		t.Errorf("infos[0] = %+v", infos[0])
	}
	if infos[1].Username != "bob" {
		t.Errorf("infos[1] = %+v", infos[1])
	}
}

// TestListContext_OverlappingDest_SelectClause narrows the SELECT list to the
// columns the destination has, which is the recommended pairing.
func TestListContext_OverlappingDest_SelectClause(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{"1", "alice"}}

	m := MustModel(new(userModel))
	var infos []userInfo
	if err := m.ListContext(context.Background(), db, &infos, "id,username", ""); err != nil {
		t.Fatalf("ListContext error: %v", err)
	}
	if len(infos) != 1 || infos[0].Username != "alice" {
		t.Errorf("infos = %+v", infos)
	}
	if st.lastQuery() != "SELECT id,username FROM t_user" {
		t.Errorf("query = %q", st.lastQuery())
	}
}

func TestCountContext(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"count"}
	st.Rows = [][]driver.Value{{int64(7)}}

	m := MustModel(new(userModel))
	n, err := m.CountContext(context.Background(), db, "active=?", 1)
	if err != nil {
		t.Fatalf("CountContext error: %v", err)
	}
	if n != 7 {
		t.Errorf("count = %d, want 7", n)
	}
	if st.lastQuery() != "SELECT COUNT(1) FROM t_user WHERE active=?" {
		t.Errorf("query = %q", st.lastQuery())
	}
}

// Exists never loads data: it only asks whether one row arrives. The fake
// driver replays a single "1" column, matching what the query selects.
func TestExists_True(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"x"}
	st.Rows = [][]driver.Value{{int64(1)}}

	m := MustModel(new(userModel))
	ok, err := m.Exists(context.Background(), db, "id=?", "42")
	if err != nil {
		t.Fatalf("Exists error: %v", err)
	}
	if !ok {
		t.Error("expected true for matching row")
	}
	if st.lastQuery() != "SELECT 1 FROM t_user WHERE id=? LIMIT 1" {
		t.Errorf("query = %q", st.lastQuery())
	}
	if len(st.lastArgs()) != 1 || st.lastArgs()[0] != driver.Value("42") {
		t.Errorf("args = %v", st.lastArgs())
	}
}

func TestExists_False(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"x"}
	st.Rows = nil // no row back

	m := MustModel(new(userModel))
	ok, err := m.Exists(context.Background(), db, "id=?", "404")
	if err != nil {
		t.Fatalf("Exists error: %v", err)
	}
	if ok {
		t.Error("expected false when no row matches")
	}
}

func TestExists_EmptyCond_TableHasRows(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"x"}
	st.Rows = [][]driver.Value{{int64(1)}}

	m := MustModel(new(userModel))
	ok, err := m.Exists(context.Background(), db, "")
	if err != nil {
		t.Fatalf("Exists error: %v", err)
	}
	if !ok {
		t.Error("expected true: empty condition tests whether the table has any row")
	}
	if st.lastQuery() != "SELECT 1 FROM t_user LIMIT 1" {
		t.Errorf("query = %q", st.lastQuery())
	}
}

func TestExists_EmptyCond_TableEmpty(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"x"}
	st.Rows = nil

	m := MustModel(new(userModel))
	ok, err := m.Exists(context.Background(), db, "")
	if err != nil {
		t.Fatalf("Exists error: %v", err)
	}
	if ok {
		t.Error("expected false for an empty table")
	}
}

func TestExists_QueryError(t *testing.T) {
	db, st := newFakeDB(t)
	st.QueryErr = errors.New("boom")

	m := MustModel(new(userModel))
	ok, err := m.Exists(context.Background(), db, "id=?", "1")
	if err == nil {
		t.Fatal("expected error to propagate from the driver")
	}
	if ok {
		t.Error("expected false alongside the error")
	}
}

func TestExists_PackageLevel(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"x"}
	st.Rows = [][]driver.Value{{int64(1)}}

	m := MustModel(new(userModel))
	ok, err := Exists(context.Background(), db, m, "username=?", "bob")
	if err != nil {
		t.Fatalf("package Exists error: %v", err)
	}
	if !ok {
		t.Error("expected true")
	}
	if st.lastQuery() != "SELECT 1 FROM t_user WHERE username=? LIMIT 1" {
		t.Errorf("query = %q", st.lastQuery())
	}
}

func TestInsertIgnoreContext_MySQLDefault(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "bob"}
	res, err := m.InsertIgnoreContext(context.Background(), db, u)
	if err != nil {
		t.Fatalf("InsertIgnoreContext error: %v", err)
	}
	// password is readonly -> excluded
	want := "INSERT IGNORE INTO t_user (id,username) VALUES (?,?)"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Errorf("affected = %d, want 1", n)
	}
}

func TestInsertIgnoreContext_MultiRow(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 2
	m := MustModel(new(userModel))
	if _, err := m.InsertIgnoreContext(context.Background(), db,
		userModel{ID: "1", Username: "alice"},
		userModel{ID: "2", Username: "bob"},
	); err != nil {
		t.Fatalf("InsertIgnoreContext error: %v", err)
	}
	want := "INSERT IGNORE INTO t_user (id,username) VALUES (?,?),(?,?)"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if len(st.lastArgs()) != 4 {
		t.Errorf("args = %v, want 4", st.lastArgs())
	}
}

func TestInsertIgnoreContext_Postgres(t *testing.T) {
	// Save and restore the exact package-level default: zero value (no
	// quoting, ? placeholders, MySQL behaviour).
	prev := current
	SetDialect(DialectPostgres)
	t.Cleanup(func() { current = prev })

	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "bob"}
	if _, err := m.InsertIgnoreContext(context.Background(), db, u); err != nil {
		t.Fatalf("InsertIgnoreContext error: %v", err)
	}
	want := `INSERT INTO "t_user" ("id","username") VALUES ($1,$2) ON CONFLICT DO NOTHING`
	if st.lastQuery() != want {
		t.Errorf("pg query = %q, want %q", st.lastQuery(), want)
	}
	if len(st.lastArgs()) != 2 || st.lastArgs()[0] != driver.Value("42") || st.lastArgs()[1] != driver.Value("bob") {
		t.Errorf("args = %v", st.lastArgs())
	}
}

func TestInsertIgnoreContext_NoValues(t *testing.T) {
	db, _ := newFakeDB(t)
	m := MustModel(new(userModel))
	if _, err := m.InsertIgnoreContext(context.Background(), db); err == nil {
		t.Error("expected error for no values")
	}
}

func TestInsertIgnoreContext_PackageLevel(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	if _, err := InsertIgnoreContext(context.Background(), db, m, userModel{ID: "1"}); err != nil {
		t.Fatalf("package InsertIgnoreContext error: %v", err)
	}
	if st.lastQuery() != "INSERT IGNORE INTO t_user (id,username) VALUES (?,?)" {
		t.Errorf("query = %q", st.lastQuery())
	}
}

func TestInsertContext_SingleRow(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "bob", Password: "secret"}
	if _, err := m.InsertContext(context.Background(), db, u); err != nil {
		t.Fatalf("InsertContext error: %v", err)
	}
	// password is readonly -> excluded
	want := "INSERT INTO t_user (id,username) VALUES (?,?)"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if len(st.lastArgs()) != 2 {
		t.Errorf("args = %v, want 2 values", st.lastArgs())
	}
}

func TestInsertContext_MultiRow(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(userModel))
	u1 := userModel{ID: "1", Username: "alice"}
	u2 := userModel{ID: "2", Username: "bob"}
	if _, err := m.InsertContext(context.Background(), db, u1, u2); err != nil {
		t.Fatalf("InsertContext error: %v", err)
	}
	want := "INSERT INTO t_user (id,username) VALUES (?,?),(?,?)"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if len(st.lastArgs()) != 4 {
		t.Errorf("args = %v, want 4 values", st.lastArgs())
	}
}

func TestUpdateContext_ByPK(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "newname"}
	n, err := m.UpdateContext(context.Background(), db, &u, "")
	if err != nil {
		t.Fatalf("UpdateContext error: %v", err)
	}
	if n != 1 {
		t.Errorf("affected = %d, want 1", n)
	}
	// SET username, WHERE id. password readonly.
	want := "UPDATE t_user SET username=? WHERE id=?"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if len(st.lastArgs()) != 2 || st.lastArgs()[0] != driver.Value("newname") || st.lastArgs()[1] != driver.Value("42") {
		t.Errorf("args = %v", st.lastArgs())
	}
}

func TestUpsertContext_MySQLDefault(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "bob"}
	res, err := m.UpsertContext(context.Background(), db, UpsertOpts{}, u)
	if err != nil {
		t.Fatalf("UpsertContext error: %v", err)
	}
	// password readonly -> not inserted -> not updated; id is conflict -> not updated
	want := "INSERT INTO t_user (id,username) VALUES (?,?) AS new ON DUPLICATE KEY UPDATE username=new.username"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Errorf("affected = %d, want 1", n)
	}
	if len(st.lastArgs()) != 2 {
		t.Errorf("args = %v, want 2 values (no extra for ON DUPLICATE KEY)", st.lastArgs())
	}
}

func TestUpsertContext_MultiRow(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 2
	m := MustModel(new(userModel))
	_, err := m.UpsertContext(context.Background(), db, UpsertOpts{},
		userModel{ID: "1", Username: "alice"},
		userModel{ID: "2", Username: "bob"},
	)
	if err != nil {
		t.Fatalf("UpsertContext multi error: %v", err)
	}
	want := "INSERT INTO t_user (id,username) VALUES (?,?),(?,?) AS new ON DUPLICATE KEY UPDATE username=new.username"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if len(st.lastArgs()) != 4 {
		t.Errorf("args count = %d, want 4", len(st.lastArgs()))
	}
}

func TestUpsertContext_Postgres(t *testing.T) {
	prev := current
	SetDialect(DialectPostgres)
	t.Cleanup(func() { current = prev })

	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "bob"}
	if _, err := m.UpsertContext(context.Background(), db, UpsertOpts{}, u); err != nil {
		t.Fatalf("UpsertContext PG error: %v", err)
	}
	want := `INSERT INTO "t_user" ("id","username") VALUES ($1,$2) ON CONFLICT ("id") DO UPDATE SET "username"=EXCLUDED."username"`
	if st.lastQuery() != want {
		t.Errorf("pg upsert = %q, want %q", st.lastQuery(), want)
	}
	// No extra args for the ON CONFLICT clause
	if len(st.lastArgs()) != 2 {
		t.Errorf("args = %v, want 2 (insert values only)", st.lastArgs())
	}
}

func TestUpsertContext_SQLite(t *testing.T) {
	prev := current
	SetDialect(DialectSQLite)
	t.Cleanup(func() { current = prev })

	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "bob"}
	if _, err := m.UpsertContext(context.Background(), db, UpsertOpts{}, u); err != nil {
		t.Fatalf("UpsertContext SQLite error: %v", err)
	}
	want := "INSERT INTO `t_user` (`id`,`username`) VALUES (?,?) ON CONFLICT (`id`) DO UPDATE SET `username`=excluded.`username`"
	if st.lastQuery() != want {
		t.Errorf("sqlite upsert = %q, want %q", st.lastQuery(), want)
	}
}

// TestUpsertContext_CustomConflict tests explicit Conflict/Update opt values.
func TestUpsertContext_CustomConflict(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(altModel))
	a := altModel{ID: "42", Name: "Alice", Email: "a@b.c"}
	_, err := m.UpsertContext(context.Background(), db,
		UpsertOpts{Conflict: []string{"user_id"}, Update: []string{"display_name", "email"}},
		a)
	if err != nil {
		t.Fatalf("UpsertContext custom error: %v", err)
	}
	// MySQL default: row alias + ON DUPLICATE KEY UPDATE, conflict ignored (MySQL-specific)
	want := "INSERT INTO users (user_id,display_name,email) VALUES (?,?,?) AS new ON DUPLICATE KEY UPDATE display_name=new.display_name,email=new.email"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
}

// TestUpsertContext_UpdateColNotInInsert ensures an update column not in the
// INSERT list is rejected early, not silently ignored.
func TestUpsertContext_UpdateColNotInInsert(t *testing.T) {
	db, _ := newFakeDB(t)
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "bob"}
	// password is readonly -> not in cols -> should error
	_, err := m.UpsertContext(context.Background(), db,
		UpsertOpts{Update: []string{"password"}}, u)
	if err == nil {
		t.Error("expected error for readonly update column")
	}
}

// TestUpsertContext_NoValues rejects an empty values list.
func TestUpsertContext_NoValues(t *testing.T) {
	db, _ := newFakeDB(t)
	m := MustModel(new(userModel))
	_, err := m.UpsertContext(context.Background(), db, UpsertOpts{})
	if err == nil {
		t.Error("expected error for no values")
	}
}

func TestUpdateContext_EmptyPK_Errors(t *testing.T) {
	db, _ := newFakeDB(t)
	m := MustModel(new(userModel))
	u := userModel{Username: "x"}
	_, err := m.UpdateContext(context.Background(), db, &u, "")
	if err == nil {
		t.Error("expected error for empty PK in update")
	}
}

func TestDeleteContext(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	n, err := m.DeleteContext(context.Background(), db, "id=?", "42")
	if err != nil {
		t.Fatalf("DeleteContext error: %v", err)
	}
	if n != 1 {
		t.Errorf("affected = %d, want 1", n)
	}
	if st.lastQuery() != "DELETE FROM t_user WHERE id=?" {
		t.Errorf("query = %q", st.lastQuery())
	}
}

func TestDeleteContext_RefusesEmpty(t *testing.T) {
	db, _ := newFakeDB(t)
	m := MustModel(new(userModel))
	_, err := m.DeleteContext(context.Background(), db, "")
	if err == nil {
		t.Error("expected error for empty delete condition")
	}
}

func TestPackageLevelFunctions_ExplicitDB(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = [][]driver.Value{{"42", "bob", "secret"}}

	m := MustModel(new(userModel))
	var u userModel
	u.ID = "42"
	// dbx.GetContext(ctx, db, model, dest, select, where, args...)
	if err := GetContext(context.Background(), db, m, &u, "", ""); err != nil {
		t.Fatalf("package GetContext error: %v", err)
	}
	if u.Username != "bob" {
		t.Errorf("u = %+v", u)
	}
	if st.lastQuery() != "SELECT id,username,password FROM t_user WHERE id=?" {
		t.Errorf("query = %q", st.lastQuery())
	}
}

// TestScanUnmappedColumn checks the relaxed read path: a result column with
// no destination field is discarded, and the overlapping fields still fill.
func TestScanUnmappedColumn(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "unknown_col", "username"}
	st.Rows = [][]driver.Value{{"1", "x", "y"}}

	m := MustModel(new(userModel))
	var u userModel
	u.ID = "1"
	if err := m.GetContext(context.Background(), db, &u, "", ""); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if u.Username != "y" {
		t.Errorf("u = %+v, want Username filled around the unknown column", u)
	}
}

// TestScanNoColumnMatch makes sure a destination that shares nothing with the
// result is still refused instead of silently returning zero values.
func TestScanNoColumnMatch(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = [][]driver.Value{{"1", "alice", "p1"}}

	m := MustModel(new(userModel))
	type unrelated struct {
		Foo string
		Bar string
	}
	var dst unrelated
	err := m.GetContext(context.Background(), db, &dst, "", "id=?", "1")
	if err == nil {
		t.Error("expected error when destination matches no column")
	}
}

func TestInsertContext_OmitemptyBehavior(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(embeddedModel))
	// record1: token empty -> omitted -> NULL
	// record2: token set -> column included -> token value
	r1 := embeddedModel{baseFields: baseFields{ID: "1", CreatedAt: 100}, Username: "a"}
	r2 := embeddedModel{baseFields: baseFields{ID: "2", CreatedAt: 200}, Username: "b", Token: "tok"}
	if _, err := m.InsertContext(context.Background(), db, r1, r2); err != nil {
		t.Fatalf("InsertContext error: %v", err)
	}
	// created_at is readonly -> excluded
	// token included because at least one record has it non-empty
	want := "INSERT INTO embedded_model (id,username,token) VALUES (?,?,?),(?,?,?)"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	// 6 args: r1(id,username,token=NULL), r2(id,username,token="tok")
	if len(st.lastArgs()) != 6 {
		t.Errorf("args count = %d, want 6", len(st.lastArgs()))
	}
	if st.lastArgs()[2] != nil {
		t.Errorf("r1 token arg = %v, want nil", st.lastArgs()[2])
	}
	if st.lastArgs()[5] != driver.Value("tok") {
		t.Errorf("r2 token arg = %v, want %q", st.lastArgs()[5], "tok")
	}
}

func TestUpdateContext_OmitemptySkipsZero(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(embeddedModel))
	// Token is omitempty and empty -> skipped
	u := embeddedModel{baseFields: baseFields{ID: "42"}, Username: "new", Token: ""}
	n, err := m.UpdateContext(context.Background(), db, &u, "")
	if err != nil {
		t.Fatalf("UpdateContext error: %v", err)
	}
	if n != 1 {
		t.Errorf("affected = %d", n)
	}
	// SET username only (id pk, created_at readonly, token omitted)
	want := "UPDATE embedded_model SET username=? WHERE id=?"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if len(st.lastArgs()) != 2 {
		t.Errorf("args = %v, want 2", st.lastArgs())
	}
}

func TestUpdateColumnsContext_ByPK(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "newname"}
	n, err := m.UpdateColumnsContext(context.Background(), db, &u, []string{"username"}, "")
	if err != nil {
		t.Fatalf("UpdateColumnsContext error: %v", err)
	}
	if n != 1 {
		t.Errorf("affected = %d, want 1", n)
	}
	want := "UPDATE t_user SET username=? WHERE id=?"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if len(st.lastArgs()) != 2 || st.lastArgs()[0] != driver.Value("newname") || st.lastArgs()[1] != driver.Value("42") {
		t.Errorf("args = %v", st.lastArgs())
	}
}

// TestUpdateColumnsContext_ZeroValueWritten is the point of the method: an
// explicitly listed omitempty column is written even when it is zero, while
// UpdateContext would skip it.
func TestUpdateColumnsContext_ZeroValueWritten(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(embeddedModel))
	u := embeddedModel{baseFields: baseFields{ID: "42"}, Username: "keep", Token: ""}
	if _, err := m.UpdateColumnsContext(context.Background(), db, &u, []string{"token"}, ""); err != nil {
		t.Fatalf("UpdateColumnsContext error: %v", err)
	}
	want := "UPDATE embedded_model SET token=? WHERE id=?"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if len(st.lastArgs()) != 2 || st.lastArgs()[0] != driver.Value("") {
		t.Errorf("args = %v, want [\"\" 42]", st.lastArgs())
	}
}

func TestUpdateColumnsContext_CustomWhere(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 2
	m := MustModel(new(userModel))
	u := userModel{ID: "ignored", Username: "anon"}
	n, err := m.UpdateColumnsContext(context.Background(), db, &u, []string{"username"}, "username<>?", "bob")
	if err != nil {
		t.Fatalf("UpdateColumnsContext error: %v", err)
	}
	if n != 2 {
		t.Errorf("affected = %d, want 2", n)
	}
	want := "UPDATE t_user SET username=? WHERE username<>?"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	// SET value first, then the caller's args; the primary key is not appended.
	if len(st.lastArgs()) != 2 || st.lastArgs()[0] != driver.Value("anon") || st.lastArgs()[1] != driver.Value("bob") {
		t.Errorf("args = %v", st.lastArgs())
	}
}

// TestUpdateColumnsContext_NumberedPlaceholders pins the SET-then-WHERE arg
// order for numbered dialects.
func TestUpdateColumnsContext_NumberedPlaceholders(t *testing.T) {
	prev := current
	SetDialect(DialectPostgres)
	t.Cleanup(func() { current = prev })

	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "bob"}
	if _, err := m.UpdateColumnsContext(context.Background(), db, &u, []string{"username"}, ""); err != nil {
		t.Fatalf("UpdateColumnsContext PG error: %v", err)
	}
	want := `UPDATE "t_user" SET "username"=$1 WHERE "id"=$2`
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
}

// TestUpdateColumnsContext_SQLExpression checks the column=expression form:
// the right-hand side is verbatim SET text and contributes no argument.
func TestUpdateColumnsContext_SQLExpression(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(userModel))
	u := userModel{ID: "42", Username: "ignored"}
	n, err := m.UpdateColumnsContext(context.Background(), db, &u, []string{"username=concat('a',username)"}, "")
	if err != nil {
		t.Fatalf("UpdateColumnsContext expression error: %v", err)
	}
	if n != 1 {
		t.Errorf("affected = %d, want 1", n)
	}
	want := "UPDATE t_user SET username=concat('a',username) WHERE id=?"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	// Only the WHERE value is bound; the expression needs no argument.
	if len(st.lastArgs()) != 1 || st.lastArgs()[0] != driver.Value("42") {
		t.Errorf("args = %v, want [42]", st.lastArgs())
	}
}

// TestUpdateColumnsContext_MixedColumnsAndExpression mixes plain columns
// (value read from the record) with an expression in one statement.
func TestUpdateColumnsContext_MixedColumnsAndExpression(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 1
	m := MustModel(new(embeddedModel))
	u := embeddedModel{baseFields: baseFields{ID: "42"}, Username: "keep", Token: ""}
	_, err := m.UpdateColumnsContext(context.Background(), db, &u, []string{"username", "token=length(token)"}, "")
	if err != nil {
		t.Fatalf("mixed error: %v", err)
	}
	want := "UPDATE embedded_model SET username=?,token=length(token) WHERE id=?"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	if len(st.lastArgs()) != 2 || st.lastArgs()[0] != driver.Value("keep") || st.lastArgs()[1] != driver.Value("42") {
		t.Errorf("args = %v", st.lastArgs())
	}
}

func TestUpdateColumnsContext_Rejects(t *testing.T) {
	m := MustModel(new(embeddedModel))
	u := embeddedModel{baseFields: baseFields{ID: "42"}}
	db, _ := newFakeDB(t)

	cases := []struct {
		name    string
		columns []string
		wantMsg string
	}{
		{"empty", nil, "no columns specified"},
		{"empty expression", []string{"username="}, "empty expression"},
		{"placeholder in expression", []string{"username=username+?"}, "placeholder"},
		{"expression on primary key", []string{"id=id+1"}, "primary key column"},
		{"expression on read-only", []string{"created_at=now()"}, "read-only"},
		{"unknown", []string{"nope"}, "unknown column"},
		{"unknown in expression", []string{"nope=nope+1"}, "unknown column"},
		{"primary key", []string{"id"}, "primary key column"},
		{"read-only", []string{"created_at"}, "read-only"},
		{"duplicate", []string{"username", "Username"}, "listed twice"},
	}
	for _, tc := range cases {
		_, err := m.UpdateColumnsContext(context.Background(), db, &u, tc.columns, "")
		if err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.wantMsg) {
			t.Errorf("%s: error = %v, want it to mention %q", tc.name, err, tc.wantMsg)
		}
	}
}

// hookedModel exercises the BeforeCreate / BeforeUpdate lifecycle hooks:
// BeforeCreate fills created_at, BeforeUpdate rewrites username.
type hookedModel struct {
	ID        string `db:"id,primary"`
	Username  string `db:"username"`
	CreatedAt int64  `db:"created_at"`
}

func (h *hookedModel) BeforeCreate(ctx context.Context) error {
	h.CreatedAt = 99
	return nil
}

func (h *hookedModel) BeforeUpdate(ctx context.Context) error {
	h.Username = "hooked"
	return nil
}

func (h hookedModel) PrimaryKey() string { return "id" }
func (h hookedModel) TableName() string  { return "hooked_model" }

type failingCreateModel struct{ hookedModel }

func (f *failingCreateModel) BeforeCreate(context.Context) error { return errors.New("boom") }

type failingUpdateModel struct{ hookedModel }

func (f *failingUpdateModel) BeforeUpdate(context.Context) error { return errors.New("boom") }

// valueHookModel implements the hook with a value receiver, which dbx refuses
// for a value record because the mutation would be lost.
type valueHookModel struct{ hookedModel }

func (v valueHookModel) BeforeCreate(context.Context) error { return nil }

func TestBeforeCreate_FillsColumns(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(hookedModel))
	h := hookedModel{ID: "42", Username: "bob"}
	if _, err := m.InsertContext(context.Background(), db, &h); err != nil {
		t.Fatalf("InsertContext error: %v", err)
	}
	want := "INSERT INTO hooked_model (id,username,created_at) VALUES (?,?,?)"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	args := st.lastArgs()
	if len(args) != 3 || args[0] != driver.Value("42") || args[1] != driver.Value("bob") || args[2] != driver.Value(int64(99)) {
		t.Errorf("args = %v", args)
	}
	if h.CreatedAt != 99 {
		t.Errorf("h.CreatedAt = %d, want the hook to have set 99", h.CreatedAt)
	}
}

func TestBeforeCreate_ErrorAborts(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(failingCreateModel))
	_, err := m.InsertContext(context.Background(), db, &failingCreateModel{hookedModel: hookedModel{ID: "42"}})
	if err == nil || err.Error() != "boom" {
		t.Fatalf("err = %v, want boom", err)
	}
	if st.lastQuery() != "" {
		t.Errorf("no statement should run, got %q", st.lastQuery())
	}
}

func TestBeforeUpdate_RewritesSetValues(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(hookedModel))
	u := hookedModel{ID: "42", Username: "orig"}
	if _, err := m.UpdateContext(context.Background(), db, &u, ""); err != nil {
		t.Fatalf("UpdateContext error: %v", err)
	}
	// UpdateContext writes every updatable column: username (rewritten by the
	// hook) and created_at (left zero by the hook, still written).
	want := "UPDATE hooked_model SET username=?,created_at=? WHERE id=?"
	if st.lastQuery() != want {
		t.Errorf("query = %q, want %q", st.lastQuery(), want)
	}
	args := st.lastArgs()
	if len(args) != 3 || args[0] != driver.Value("hooked") || args[1] != driver.Value(int64(0)) || args[2] != driver.Value("42") {
		t.Errorf("args = %v", args)
	}
}

func TestBeforeUpdate_UpdateColumnsContext(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(hookedModel))
	u := hookedModel{ID: "42", Username: "orig"}
	if _, err := m.UpdateColumnsContext(context.Background(), db, &u, []string{"username"}, ""); err != nil {
		t.Fatalf("UpdateColumnsContext error: %v", err)
	}
	args := st.lastArgs()
	if len(args) != 2 || args[0] != driver.Value("hooked") || args[1] != driver.Value("42") {
		t.Errorf("args = %v", args)
	}
}

func TestBeforeUpdate_ErrorAborts(t *testing.T) {
	db, st := newFakeDB(t)
	m := MustModel(new(failingUpdateModel))
	_, err := m.UpdateContext(context.Background(), db, &failingUpdateModel{hookedModel: hookedModel{ID: "42"}}, "")
	if err == nil || err.Error() != "boom" {
		t.Fatalf("err = %v, want boom", err)
	}
	if st.lastQuery() != "" {
		t.Errorf("no statement should run, got %q", st.lastQuery())
	}
}

func TestHook_ValueRecordRefused(t *testing.T) {
	db, _ := newFakeDB(t)
	m := MustModel(new(valueHookModel))
	_, err := m.InsertContext(context.Background(), db, valueHookModel{hookedModel: hookedModel{ID: "42"}})
	if err == nil || !strings.Contains(err.Error(), "not a pointer") {
		t.Fatalf("err = %v, want refusal of a value record", err)
	}
}

func TestNumberedPlaceholders_EndToEnd(t *testing.T) {
	prev := current
	SetDialect(DialectPostgres)
	t.Cleanup(func() { current = prev })

	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username", "password"}
	st.Rows = [][]driver.Value{{"42", "bob", "secret"}}

	m := MustModel(new(userModel))
	var u userModel
	u.ID = "42"
	if err := m.GetContext(context.Background(), db, &u, "", ""); err != nil {
		t.Fatalf("GetContext error: %v", err)
	}
	// id is primary -> WHERE id=$1
	want := "SELECT \"id\",\"username\",\"password\" FROM \"t_user\" WHERE \"id\"=$1"
	if st.lastQuery() != want {
		t.Errorf("numbered query = %q, want %q", st.lastQuery(), want)
	}
}

// TestQueryRowContext_ModelFree runs a raw query with no Model and scans one row.
func TestQueryRowContext_ModelFree(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{"42", "bob"}}

	var u userInfo
	err := QueryRowContext(context.Background(), db, &u, "SELECT id, username FROM t_user WHERE id=?", 42)
	if err != nil {
		t.Fatalf("QueryRowContext error: %v", err)
	}
	if u.ID != "42" || u.Username != "bob" {
		t.Errorf("u = %+v", u)
	}
	if st.lastQuery() != "SELECT id, username FROM t_user WHERE id=?" {
		t.Errorf("query = %q", st.lastQuery())
	}
	if len(st.lastArgs()) != 1 || st.lastArgs()[0] != driver.Value(int64(42)) {
		t.Errorf("args = %v, want [42]", st.lastArgs())
	}
}

// TestQueryRowContext_ModelFree_NoRows verifies ErrNoRows when nothing matches.
func TestQueryRowContext_ModelFree_NoRows(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = nil

	var u userInfo
	if err := QueryRowContext(context.Background(), db, &u, "SELECT id, username FROM t_user WHERE id=?", 404); !errors.Is(err, ErrNoRows) {
		t.Fatalf("expected ErrNoRows, got %v", err)
	}
}

// TestQueryContext_ModelFree runs a raw query with no Model and scans a slice.
func TestQueryContext_ModelFree(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{"1", "alice"}, {"2", "bob"}}

	var out []userInfo
	err := QueryContext(context.Background(), db, &out, "SELECT id, username FROM t_user WHERE active=?", true)
	if err != nil {
		t.Fatalf("QueryContext error: %v", err)
	}
	if len(out) != 2 || out[0].Username != "alice" || out[1].Username != "bob" {
		t.Errorf("out = %+v", out)
	}
}

// TestQueryContext_ModelFree_ResetsSlice confirms a reused destination resets.
func TestQueryContext_ModelFree_ResetsSlice(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{"2", "bob"}}

	out := []userInfo{{ID: "stale", Username: "old"}}
	err := QueryContext(context.Background(), db, &out, "SELECT id, username FROM t_user")
	if err != nil {
		t.Fatalf("QueryContext error: %v", err)
	}
	if len(out) != 1 || out[0].ID != "2" {
		t.Errorf("out = %+v, want stale rows reset", out)
	}
}

// TestQueryContext_ModelFree_BadDest rejects a non-slice destination.
func TestQueryContext_ModelFree_BadDest(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{"1", "alice"}}

	var u userInfo
	if err := QueryContext(context.Background(), db, &u, "SELECT id, username FROM t_user"); err == nil {
		t.Error("expected error for a non-slice destination")
	}
}

// TestLastInsertId_Helper verifies the package-level LastInsertId helper.
func TestLastInsertId_Helper(t *testing.T) {
	db, st := newFakeDB(t)
	st.LastInsertID = 42

	res, err := db.ExecContext(context.Background(), "INSERT INTO t_user (id, username) VALUES (?,?)", "1", "a")
	if err != nil {
		t.Fatalf("Exec error: %v", err)
	}

	id, err := LastInsertId(res, err)
	if err != nil {
		t.Fatalf("LastInsertId error: %v", err)
	}
	if id != 42 {
		t.Errorf("id = %d, want 42", id)
	}

	// Error path: LastInsertId returns 0 when err is non-nil
	id, err = LastInsertId(nil, errors.New("boom"))
	if err == nil {
		t.Error("expected error")
	}
	if id != 0 {
		t.Errorf("id = %d, want 0 on error", id)
	}
}

// TestRowsAffected_Helper verifies the package-level RowsAffected helper.
func TestRowsAffected_Helper(t *testing.T) {
	db, st := newFakeDB(t)
	st.Affected = 7

	res, err := db.ExecContext(context.Background(), "UPDATE t_user SET username=?", "bob")
	if err != nil {
		t.Fatalf("Exec error: %v", err)
	}

	n, err := RowsAffected(res, err)
	if err != nil {
		t.Fatalf("RowsAffected error: %v", err)
	}
	if n != 7 {
		t.Errorf("n = %d, want 7", n)
	}

	// Error path
	n, err = RowsAffected(nil, errors.New("boom"))
	if err == nil {
		t.Error("expected error")
	}
	if n != 0 {
		t.Errorf("n = %d, want 0 on error", n)
	}
}

// --- multi-row INSERT row-count limit (A2) ---

func TestInsertContext_ExceedsMaxRows(t *testing.T) {
	defer SetDialect(DialectConfig{})
	SetDialect(DialectMySQL)

	type r struct {
		ID int64 `db:"id,primary"`
	}
	m := mustModel(t, new(r))

	db, st := newFakeDB(t)
	values := make([]interface{}, 0, maxInsertRows+1)
	for i := 1; i <= maxInsertRows+1; i++ {
		values = append(values, &r{ID: int64(i)})
	}

	_, err := InsertContext(context.Background(), db, m, values...)
	if err == nil {
		t.Fatal("expected an error for exceeding maxInsertRows")
	}
	if len(st.Queries) != 0 {
		t.Fatalf("no statement should run before the check, got %d", len(st.Queries))
	}
}

func TestInsertContext_WithinMaxRows(t *testing.T) {
	defer SetDialect(DialectConfig{})
	SetDialect(DialectMySQL)

	type r struct {
		ID int64 `db:"id,primary"`
	}
	m := mustModel(t, new(r))

	db, st := newFakeDB(t)
	values := make([]interface{}, 0, maxInsertRows)
	for i := 1; i <= maxInsertRows; i++ {
		values = append(values, &r{ID: int64(i)})
	}
	if _, err := InsertContext(context.Background(), db, m, values...); err != nil {
		t.Fatalf("InsertContext: %v", err)
	}
	if len(st.Queries) != 1 {
		t.Fatalf("expected a single statement, got %d", len(st.Queries))
	}
}

// --- wrapQuery keeps the driver error reachable (A4) ---

type testDriverErr struct{ code int }

func (e *testDriverErr) Error() string { return "driver error" }

func TestWrapQuery_ErrorsIsAndAs(t *testing.T) {
	db, st := newFakeDB(t)
	sentinel := &testDriverErr{code: 1062}
	st.ExecErr = sentinel

	type r0 struct {
		ID int64 `db:"id,primary"`
	}
	m := mustModel(t, new(r0))
	_, err := InsertContext(context.Background(), db, m, &r0{ID: 1})
	if err == nil {
		t.Fatal("expected an error")
	}
	var de *testDriverErr
	if !errors.As(err, &de) {
		t.Fatalf("errors.As should reach the driver error, got %v", err)
	}
	if de.code != 1062 {
		t.Errorf("code = %d, want 1062", de.code)
	}
	if !errors.Is(err, sentinel) {
		t.Error("errors.Is should match the sentinel error")
	}
}

// mustModel builds a Model from a plain struct (no Modeler required) and fails
// the test on error.
func mustModel(t *testing.T, v interface{}) *Model {
	t.Helper()
	m, err := NewModel(v)
	if err != nil {
		t.Fatalf("NewModel: %v", err)
	}
	return m
}
