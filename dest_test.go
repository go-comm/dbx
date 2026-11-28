package dbx

import (
	"context"
	"database/sql/driver"
	"errors"
	"reflect"
	"testing"
)

// ---- destInfoOf / planScan / readDest (internal) ----

func TestDestInfoOf_Cache(t *testing.T) {
	m := MustModel(new(userModel))
	di, err := destInfoOf(m.Type())
	if err != nil {
		t.Fatalf("destInfoOf error: %v", err)
	}
	if di.name != "userModel" {
		t.Errorf("name = %q, want %q", di.name, "userModel")
	}
	if len(di.fields) != 3 {
		t.Errorf("fields = %d, want 3", len(di.fields))
	}
	// Second call returns cached entry
	di2, _ := destInfoOf(m.Type())
	if di != di2 {
		t.Error("expected cached destInfo")
	}
}

func TestDestInfoOf_RejectsNonStruct(t *testing.T) {
	_, err := destInfoOf(reflect.TypeOf("string"))
	if err == nil {
		t.Error("expected error for non-struct type")
	}
}

func TestPlanScan_MatchesColumns(t *testing.T) {
	m := MustModel(new(userModel))
	di, _ := destInfoOf(m.Type())
	sp, err := planScan(di, []string{"id", "username", "password"})
	if err != nil {
		t.Fatalf("planScan error: %v", err)
	}
	if sp.target[0] != 0 || sp.target[1] != 1 || sp.target[2] != 2 {
		t.Errorf("target = %v, want [0 1 2]", sp.target)
	}
}

func TestPlanScan_PartialMatchDiscardsExtra(t *testing.T) {
	m := MustModel(new(userModel))
	di, _ := destInfoOf(m.Type())
	sp, err := planScan(di, []string{"id", "extra", "username"})
	if err != nil {
		t.Fatalf("planScan error: %v", err)
	}
	// extra column -> -1 (discard)
	if sp.target[1] != -1 {
		t.Errorf("extra column target = %d, want -1", sp.target[1])
	}
}

func TestPlanScan_NoMatchRefused(t *testing.T) {
	m := MustModel(new(userModel))
	di, _ := destInfoOf(m.Type())
	_, err := planScan(di, []string{"foo", "bar"})
	if err == nil {
		t.Error("expected error when no column matches")
	}
}

func TestPlanScan_TableQualifierNormalized(t *testing.T) {
	m := MustModel(new(userModel))
	di, _ := destInfoOf(m.Type())
	sp, err := planScan(di, []string{"t_user.id", "t_user.username"})
	if err != nil {
		t.Fatalf("planScan error: %v", err)
	}
	if sp.target[0] != 0 || sp.target[1] != 1 {
		t.Errorf("target = %v, want [0 1]", sp.target)
	}
}

func TestReadDest_ValidPointer(t *testing.T) {
	u := &userInfo{}
	sv, di, err := readDest(u)
	if err != nil {
		t.Fatalf("readDest error: %v", err)
	}
	if !sv.IsValid() || sv.Kind() != reflect.Struct {
		t.Errorf("sv = %v", sv)
	}
	if di.name != "userInfo" {
		t.Errorf("di.name = %q, want %q", di.name, "userInfo")
	}
}

func TestReadDest_AcceptsDoublePointer(t *testing.T) {
	var u *userInfo
	_, di, err := readDest(&u)
	if err != nil {
		t.Fatalf("readDest error: %v", err)
	}
	if di.name != "userInfo" {
		t.Errorf("di.name = %q, want %q", di.name, "userInfo")
	}
}

func TestReadDest_RejectsNil(t *testing.T) {
	_, _, err := readDest((*userInfo)(nil))
	if err == nil {
		t.Error("expected error for nil dest")
	}
}

func TestReadDest_RejectsNonPointer(t *testing.T) {
	_, _, err := readDest(userInfo{})
	if err == nil {
		t.Error("expected error for non-pointer dest")
	}
}

// ---- ScanRow (public API) ----

func TestScanRow_OneRow(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{"42", "bob"}}

	rows, err := db.QueryContext(context.Background(), "SELECT id, username FROM t_user WHERE id=?", 42)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()

	var u userInfo
	if err := ScanRow(rows, &u); err != nil {
		t.Fatalf("ScanRow error: %v", err)
	}
	if u.ID != "42" || u.Username != "bob" {
		t.Errorf("u = %+v", u)
	}
}

func TestScanRow_NoRows(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = nil

	rows, err := db.QueryContext(context.Background(), "SELECT id, username FROM t_user WHERE id=?", 404)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()

	var u userInfo
	if err := ScanRow(rows, &u); !errors.Is(err, ErrNoRows) {
		t.Fatalf("expected ErrNoRows, got %v", err)
	}
}

func TestScanRow_MultipleRows(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{
		{"1", "alice"},
		{"2", "bob"},
	}

	rows, err := db.QueryContext(context.Background(), "SELECT id, username FROM t_user")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()

	var u userInfo
	if err := ScanRow(rows, &u); err != nil {
		t.Fatalf("ScanRow error: %v", err)
	}
	if u.ID != "1" || u.Username != "alice" {
		t.Errorf("u = %+v, want the first row", u)
	}
}

func TestScanRow_BadDest(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id"}
	st.Rows = [][]driver.Value{{"1"}}

	rows, err := db.QueryContext(context.Background(), "SELECT id FROM t_user")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()

	u := userInfo{}
	if err := ScanRow(rows, u); err == nil {
		t.Error("expected error for a non-pointer destination")
	}
}

// ---- ScanRows (public API) ----

func TestScanRows_HandWrittenSQL(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"order_id", "user_name", "amount"}
	st.Rows = [][]driver.Value{
		{"1", "alice", int64(50)},
		{"2", "bob", int64(80)},
	}

	rows, err := db.QueryContext(context.Background(),
		"SELECT o.order_id, u.user_name, o.amount FROM t_order o JOIN t_user u ON o.user_id=u.id")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()

	type orderJoin struct {
		OrderID  string `db:"order_id"`
		UserName string `db:"user_name"`
		Amount   int64  `db:"amount"`
	}
	var out []orderJoin
	if err := ScanRows(rows, &out); err != nil {
		t.Fatalf("ScanRows error: %v", err)
	}
	if len(out) != 2 {
		t.Fatalf("len(out) = %d, want 2", len(out))
	}
	if out[0].OrderID != "1" || out[0].UserName != "alice" || out[0].Amount != 50 {
		t.Errorf("out[0] = %+v", out[0])
	}
	if out[1].UserName != "bob" {
		t.Errorf("out[1] = %+v", out[1])
	}
}

func TestScanRows_PointerSlice(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{"1", "alice"}, {"2", "bob"}}

	rows, err := db.QueryContext(context.Background(), "SELECT id, username FROM t_user")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()

	var out []*userInfo
	if err := ScanRows(rows, &out); err != nil {
		t.Fatalf("ScanRows error: %v", err)
	}
	if len(out) != 2 || out[0].Username != "alice" || out[1].Username != "bob" {
		t.Errorf("out = %+v", out)
	}
}

func TestScanRows_ResetsSlice(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id"}
	st.Rows = [][]driver.Value{{"2"}}

	rows, err := db.QueryContext(context.Background(), "SELECT id FROM t_user")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()

	out := []userInfo{{ID: "stale", Username: "old"}}
	if err := ScanRows(rows, &out); err != nil {
		t.Fatalf("ScanRows error: %v", err)
	}
	if len(out) != 1 || out[0].ID != "2" {
		t.Errorf("out = %+v, want stale rows reset", out)
	}
}

func TestScanRows_BadDest(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id"}
	st.Rows = [][]driver.Value{{"1"}}

	rows, err := db.QueryContext(context.Background(), "SELECT id FROM t_user")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()

	var notSlice userInfo
	if err := ScanRows(rows, &notSlice); err == nil {
		t.Error("expected error for a non-slice destination")
	}
}

func TestScanRows_NoColumnMatch(t *testing.T) {
	db, st := newFakeDB(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{"1", "alice"}}

	rows, err := db.QueryContext(context.Background(), "SELECT id, username FROM t_user")
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer rows.Close()

	type unrelated struct {
		Foo string
		Bar string
	}
	var out []unrelated
	if err := ScanRows(rows, &out); err == nil {
		t.Error("expected error when destination matches no column")
	}
}
