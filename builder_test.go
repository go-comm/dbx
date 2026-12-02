package dbx

import (
	"testing"
)

func TestSelectQuery(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{style: phQ}
	got := m.selectQuery(p, "", "")
	want := "SELECT id,username,password FROM t_user"
	if got != want {
		t.Errorf("selectQuery() = %q, want %q", got, want)
	}
}

func TestSelectQuery_WithWhere(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{style: phQ}
	got := m.selectQuery(p, "", "username=?")
	want := "SELECT id,username,password FROM t_user WHERE username=?"
	if got != want {
		t.Errorf("selectQuery() = %q, want %q", got, want)
	}
}

func TestSelectQuery_WithSelectClause(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{style: phQ}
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
	p := &ph{style: phQ}
	got := m.selectQuery(p, "", "")
	want := "SELECT `id`,`username`,`password` FROM `t_user`"
	if got != want {
		t.Errorf("quoted selectQuery() = %q, want %q", got, want)
	}
}

func TestInsertQuery_Values(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{style: phQ}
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
	p := &ph{style: phQ}
	got := m.selectQuery(p, "", "")
	want := "SELECT `id`,`username`,`password` FROM `t_user`"
	if got != want {
		t.Errorf("per-model selectQuery() = %q, want %q", got, want)
	}
	clause := m.upsertClause([]string{"id"}, []string{"username"})
	if wantClause := " AS new ON DUPLICATE KEY UPDATE `username`=new.`username`"; clause != wantClause {
		t.Errorf("per-model upsert clause = %q, want %q", clause, wantClause)
	}

	// the package default is unchanged: a model without the option follows it
	m2 := MustModel(new(userModel))
	if got := m2.selectQuery(p, "", ""); got != `SELECT "id","username","password" FROM "t_user"` {
		t.Errorf("default selectQuery() = %q, want Postgres-quoted", got)
	}
}

// TestDialectOption_SQLServer checks the SQL Server built-in: bracket quoting
// and @p1 placeholders, without disturbing the package default.
func TestDialectOption_SQLServer(t *testing.T) {
	m := MustModel(new(userModel), Dialect(DialectSQLServer))
	p := m.ph()
	got := m.selectQuery(p, "", "id=? AND name='a?b'")
	want := "SELECT [id],[username],[password] FROM [t_user] WHERE id=@p1 AND name='a?b'"
	if got != want {
		t.Errorf("sqlserver selectQuery() = %q, want %q", got, want)
	}
}

// TestExistsQuery_SQLServer: SQL Server bounds a row with TOP 1, not LIMIT 1.
func TestExistsQuery_SQLServer(t *testing.T) {
	m := withDialect(t, DialectSQLServer)
	p := m.ph()
	got := m.existsQuery(p, "id=?")
	want := "SELECT TOP 1 1 FROM [t_user] WHERE id=@p1"
	if got != want {
		t.Errorf("sqlserver exists = %q, want %q", got, want)
	}
}

// TestMergeUpsert_SQLServer: MERGE ... WITH (HOLDLOCK) that updates on conflict
// and inserts when the key is absent.
func TestMergeUpsert_SQLServer(t *testing.T) {
	m := withDialect(t, DialectSQLServer)
	p := m.ph()
	got := m.mergeUpsert(p, []string{"id", "username"}, []string{"id"}, []string{"username"}, 1)
	want := "MERGE INTO [t_user] WITH (HOLDLOCK) AS target " +
		"USING (VALUES (@p1,@p2)) AS source ([id],[username]) " +
		"ON target.[id]=source.[id] " +
		"WHEN MATCHED THEN UPDATE SET [username]=source.[username] " +
		"WHEN NOT MATCHED THEN INSERT ([id],[username]) VALUES (source.[id],source.[username])"
	if got != want {
		t.Errorf("sqlserver merge upsert = %q, want %q", got, want)
	}
}

// TestMergeInsertIgnore_SQLServer: MERGE with only WHEN NOT MATCHED leaves
// existing rows untouched.
func TestMergeInsertIgnore_SQLServer(t *testing.T) {
	m := withDialect(t, DialectSQLServer)
	p := m.ph()
	got := m.mergeInsertIgnore(p, []string{"id", "username"}, []string{"id"}, 1)
	want := "MERGE INTO [t_user] WITH (HOLDLOCK) AS target " +
		"USING (VALUES (@p1,@p2)) AS source ([id],[username]) " +
		"ON target.[id]=source.[id] " +
		"WHEN NOT MATCHED THEN INSERT ([id],[username]) VALUES (source.[id],source.[username])"
	if got != want {
		t.Errorf("sqlserver merge insert-ignore = %q, want %q", got, want)
	}
}

// TestUpsertClause_MySQL: AS alias + ON DUPLICATE KEY UPDATE c=alias.c, the
// row alias form MySQL 8.0.19+ and MariaDB 10.3.3+ take, and the built-in
// DialectMySQL default that keeps 8.0.20+ from logging a deprecation warning.
func TestUpsertClause_MySQL(t *testing.T) {
	m := withDialect(t, DialectMySQL)
	clause := m.upsertClause([]string{"id"}, []string{"username"})
	want := " AS new ON DUPLICATE KEY UPDATE `username`=new.`username`"
	if clause != want {
		t.Errorf("mysql upsert clause = %q, want %q", clause, want)
	}
}

// TestUpsertClause_MySQLLegacy: the MySQLLegacyUpsert feature restores the
// VALUES(col) spelling, the only one MySQL 5.5–8.0.18 parses.
func TestUpsertClause_MySQLLegacy(t *testing.T) {
	m := withDialect(t, DialectMySQLLegacy)
	clause := m.upsertClause([]string{"id"}, []string{"username"})
	want := " ON DUPLICATE KEY UPDATE `username`=VALUES(`username`)"
	if clause != want {
		t.Errorf("legacy mysql upsert clause = %q, want %q", clause, want)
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
	p := &ph{style: phQ}
	q := m.updateQueryWith(p, []string{"username"}, "id=?")
	want := "UPDATE t_user SET username=? WHERE id=?"
	if q != want {
		t.Errorf("update = %q, want %q", q, want)
	}
}

// TestInsertIgnoreQuery_MySQL: INSERT IGNORE comes right after INSERT.
func TestInsertIgnoreQuery_MySQL(t *testing.T) {
	m := withDialect(t, DialectMySQL)
	p := &ph{style: phStyle(m.dialect.Placeholder)}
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
	p := &ph{style: phStyle(m.dialect.Placeholder)}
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
	p := &ph{style: phStyle(m.dialect.Placeholder)}
	cols := []string{"id", "username"}
	q := m.insertSQL(p, cols, 2, true)
	want := `INSERT INTO "t_user" ("id","username") VALUES ($1,$2),($3,$4) ON CONFLICT DO NOTHING`
	if q != want {
		t.Errorf("pg insert-ignore = %q, want %q", q, want)
	}
}

func TestDeleteQuery(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{style: phQ}
	q := m.deleteQuery(p, "id=?")
	want := "DELETE FROM t_user WHERE id=?"
	if q != want {
		t.Errorf("delete = %q, want %q", q, want)
	}
}

func TestCountQuery(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{style: phQ}
	q := m.countQuery(p, "username=?")
	want := "SELECT COUNT(1) FROM t_user WHERE username=?"
	if q != want {
		t.Errorf("count = %q, want %q", q, want)
	}
}

func TestExistsQuery(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{style: phQ}
	q := m.existsQuery(p, "id=?")
	want := "SELECT 1 FROM t_user WHERE id=? LIMIT 1"
	if q != want {
		t.Errorf("exists = %q, want %q", q, want)
	}
}

func TestExistsQuery_EmptyCond(t *testing.T) {
	m := MustModel(new(userModel))
	p := &ph{style: phQ}
	q := m.existsQuery(p, "")
	want := "SELECT 1 FROM t_user LIMIT 1"
	if q != want {
		t.Errorf("exists = %q, want %q", q, want)
	}
}

func TestExistsQuery_Numbered(t *testing.T) {
	m := MustModel(new(userModel))
	m.dialect.Placeholder = PlaceholderDollar
	p := &ph{style: phDollar}
	q := m.existsQuery(p, "id=? AND name='a?b'")
	want := "SELECT 1 FROM t_user WHERE id=$1 AND name='a?b' LIMIT 1"
	if q != want {
		t.Errorf("numbered exists = %q, want %q", q, want)
	}
}

func TestNumberedPlaceholders(t *testing.T) {
	m := MustModel(new(userModel))
	m.dialect.Placeholder = PlaceholderDollar
	p := &ph{style: phDollar}
	q := m.updateQueryWith(p, []string{"username", "email"}, "id=? AND active=?")
	// renderCond rewrites "?" inside the condition to continue the counter.
	want := "UPDATE t_user SET username=$1,email=$2 WHERE id=$3 AND active=$4"
	if q != want {
		t.Errorf("numbered update = %q, want %q", q, want)
	}
}

func TestNumberedPlaceholders_RespectsQuotedStrings(t *testing.T) {
	m := MustModel(new(userModel))
	m.dialect.Placeholder = PlaceholderDollar
	p := &ph{style: phDollar}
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
