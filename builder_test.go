package dbx

import (
	"testing"
)

func TestSelectQuery(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{numbered: false}
	got := m.selectQuery(p, "", "")
	want := "SELECT id,username,password FROM t_user"
	if got != want {
		t.Errorf("selectQuery() = %q, want %q", got, want)
	}
}

func TestSelectQuery_WithWhere(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{numbered: false}
	got := m.selectQuery(p, "", "username=?")
	want := "SELECT id,username,password FROM t_user WHERE username=?"
	if got != want {
		t.Errorf("selectQuery() = %q, want %q", got, want)
	}
}

func TestSelectQuery_WithSelectClause(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{numbered: false}
	got := m.selectQuery(p, "id,username", "username=?")
	want := "SELECT id,username FROM t_user WHERE username=?"
	if got != want {
		t.Errorf("selectQuery() = %q, want %q", got, want)
	}
}

func TestSelectQuery_Quoted(t *testing.T) {
	// Identifier quoting is a build-time setting: the column list is
	// pre-rendered in NewModel, so the dialect must be configured before the
	// model is constructed (see SetDialect).
	m := withDialect(t, DialectMySQL)
	p := &ph{numbered: false}
	got := m.selectQuery(p, "", "")
	want := "SELECT `id`,`username`,`password` FROM `t_user`"
	if got != want {
		t.Errorf("quoted selectQuery() = %q, want %q", got, want)
	}
}

func TestInsertQuery_Values(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{numbered: false}
	cols := []string{"id", "username"}
	q := m.insertQuery(p, cols) + " VALUES " + insertValues(p, len(cols), 2)
	want := "INSERT INTO t_user (id,username) VALUES (?,?),(?,?)"
	if q != want {
		t.Errorf("insert = %q, want %q", q, want)
	}
}

// withDialect pins a dialect, returns a model built under it, and restores the
// package-wide dialect after the test.
func withDialect(t *testing.T, d DialectConfig) *Model {
	t.Helper()
	prev := current
	SetDialect(d)
	t.Cleanup(func() { current = prev })
	return MustModel(new(userModel))
}

// TestDialectOption: a model built with Dialect keeps its own config even
// while the package default says otherwise, and the default itself is left
// untouched for models built without the option.
func TestDialectOption(t *testing.T) {
	prev := current
	SetDialect(DialectPostgres) // global default says Postgres
	t.Cleanup(func() { current = prev })

	m := MustModel(new(userModel), Dialect(DialectMySQL))
	p := &ph{numbered: false}
	got := m.selectQuery(p, "", "")
	want := "SELECT `id`,`username`,`password` FROM `t_user`"
	if got != want {
		t.Errorf("per-model selectQuery() = %q, want %q", got, want)
	}
	clause := m.upsertClause([]string{"id"}, []string{"username"})
	if wantClause := " ON DUPLICATE KEY UPDATE `username`=VALUES(`username`)"; clause != wantClause {
		t.Errorf("per-model upsert clause = %q, want %q", clause, wantClause)
	}

	// the package default is unchanged: a model without the option follows it
	m2 := MustModel(new(userModel))
	if got := m2.selectQuery(p, "", ""); got != `SELECT "id","username","password" FROM "t_user"` {
		t.Errorf("default selectQuery() = %q, want Postgres-quoted", got)
	}
}

// TestUpsertClause_MySQL: ON DUPLICATE KEY UPDATE, VALUES() form (5.5+).
func TestUpsertClause_MySQL(t *testing.T) {
	m := withDialect(t, DialectMySQL)
	clause := m.upsertClause([]string{"id"}, []string{"username"})
	want := " ON DUPLICATE KEY UPDATE `username`=VALUES(`username`)"
	if clause != want {
		t.Errorf("mysql upsert clause = %q, want %q", clause, want)
	}
}

// TestUpsertClause_SQLite: ON CONFLICT(col) DO UPDATE SET c=excluded.c.
func TestUpsertClause_SQLite(t *testing.T) {
	m := withDialect(t, DialectSQLite)
	clause := m.upsertClause([]string{"id"}, []string{"username"})
	want := " ON CONFLICT (`id`) DO UPDATE SET `username`=excluded.`username`"
	if clause != want {
		t.Errorf("sqlite upsert clause = %q, want %q", clause, want)
	}
}

// TestUpsertClause_Postgres: ON CONFLICT(col) DO UPDATE SET c=EXCLUDED.c,
// numbered placeholders are not involved (no extra args).
func TestUpsertClause_Postgres(t *testing.T) {
	m := withDialect(t, DialectPostgres)
	clause := m.upsertClause([]string{"username"}, []string{"id"})
	want := ` ON CONFLICT ("username") DO UPDATE SET "id"=EXCLUDED."id"`
	if clause != want {
		t.Errorf("pg upsert clause = %q, want %q", clause, want)
	}
}

func TestUpdateQuery_ExcludesPKAndReadonly(t *testing.T) {
	// userModel: id(primary), username(writable), password(readonly)
	m := MustModel(new(userModel))
	p := &ph{numbered: false}
	q := m.updateQueryWith(p, []string{"username"}, "id=?")
	want := "UPDATE t_user SET username=? WHERE id=?"
	if q != want {
		t.Errorf("update = %q, want %q", q, want)
	}
}

// TestInsertIgnoreQuery_MySQL: INSERT IGNORE comes right after INSERT.
func TestInsertIgnoreQuery_MySQL(t *testing.T) {
	m := withDialect(t, DialectMySQL)
	p := &ph{numbered: m.dialect.Numbered}
	cols := []string{"id", "username"}
	q := m.insertSQL(p, cols, 1, true)
	want := "INSERT IGNORE INTO `t_user` (`id`,`username`) VALUES (?,?)"
	if q != want {
		t.Errorf("mysql insert-ignore = %q, want %q", q, want)
	}
}

// TestInsertIgnoreQuery_SQLite: the flavour is INSERT OR IGNORE.
func TestInsertIgnoreQuery_SQLite(t *testing.T) {
	m := withDialect(t, DialectSQLite)
	p := &ph{numbered: m.dialect.Numbered}
	cols := []string{"id", "username"}
	q := m.insertSQL(p, cols, 1, true)
	want := "INSERT OR IGNORE INTO `t_user` (`id`,`username`) VALUES (?,?)"
	if q != want {
		t.Errorf("sqlite insert-ignore = %q, want %q", q, want)
	}
}

// TestInsertIgnoreQuery_Postgres: no prefix; ON CONFLICT DO NOTHING is a
// suffix AFTER VALUES, and numbered placeholders carry through VALUES.
func TestInsertIgnoreQuery_Postgres(t *testing.T) {
	m := withDialect(t, DialectPostgres)
	p := &ph{numbered: m.dialect.Numbered}
	cols := []string{"id", "username"}
	q := m.insertSQL(p, cols, 2, true)
	want := `INSERT INTO "t_user" ("id","username") VALUES ($1,$2),($3,$4) ON CONFLICT DO NOTHING`
	if q != want {
		t.Errorf("pg insert-ignore = %q, want %q", q, want)
	}
}

func TestDeleteQuery(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{numbered: false}
	q := m.deleteQuery(p, "id=?")
	want := "DELETE FROM t_user WHERE id=?"
	if q != want {
		t.Errorf("delete = %q, want %q", q, want)
	}
}

func TestCountQuery(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{numbered: false}
	q := m.countQuery(p, "username=?")
	want := "SELECT COUNT(1) FROM t_user WHERE username=?"
	if q != want {
		t.Errorf("count = %q, want %q", q, want)
	}
}

func TestExistsQuery(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{numbered: false}
	q := m.existsQuery(p, "id=?")
	want := "SELECT 1 FROM t_user WHERE id=? LIMIT 1"
	if q != want {
		t.Errorf("exists = %q, want %q", q, want)
	}
}

func TestExistsQuery_EmptyCond(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{numbered: false}
	q := m.existsQuery(p, "")
	want := "SELECT 1 FROM t_user LIMIT 1"
	if q != want {
		t.Errorf("exists = %q, want %q", q, want)
	}
}

func TestExistsQuery_Numbered(t *testing.T) {
	m := MustModel(new(userModel))
	m.dialect.Numbered = true
	p := &ph{numbered: true}
	q := m.existsQuery(p, "id=? AND name='a?b'")
	want := "SELECT 1 FROM t_user WHERE id=$1 AND name='a?b' LIMIT 1"
	if q != want {
		t.Errorf("numbered exists = %q, want %q", q, want)
	}
}

func TestNumberedPlaceholders(t *testing.T) {
	m := MustModel(new(userModel))
	m.dialect.Numbered = true
	p := &ph{numbered: true}
	q := m.updateQueryWith(p, []string{"username", "email"}, "id=? AND active=?")
	// renderCond rewrites "?" inside the condition to continue the counter.
	want := "UPDATE t_user SET username=$1,email=$2 WHERE id=$3 AND active=$4"
	if q != want {
		t.Errorf("numbered update = %q, want %q", q, want)
	}
}

func TestNumberedPlaceholders_RespectsQuotedStrings(t *testing.T) {
	m := MustModel(new(userModel))
	m.dialect.Numbered = true
	p := &ph{numbered: true}
	q := m.selectQuery(p, "", "name='a?b' AND id=?")
	want := "SELECT id,username,password FROM t_user WHERE name='a?b' AND id=$1"
	if q != want {
		t.Errorf("quoted-string placeholders = %q, want %q", q, want)
	}
}

func TestNormalizeCond(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"   ", ""},
		{"id=?", "id=?"},
		{"where id=?", "id=?"},
		{"WHERE  id=?", "id=?"},
		{"id=?", "id=?"},
	}
	for _, c := range cases {
		if got := normalizeCond(c.in); got != c.want {
			t.Errorf("normalizeCond(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
