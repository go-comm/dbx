package dbx

import (
	"strconv"
	"strings"
)

// phStyle selects which placeholder form ph.next emits.
type phStyle int

const (
	phQ      phStyle = iota // ?
	phDollar                // $1, $2, …
	phAt                    // @p1, @p2, …
)

// ph generates placeholder tokens. In numbered modes ($1, @p1, …) it keeps a
// counter so a whole statement is numbered consistently, including the
// placeholders inside a user-supplied condition.
type ph struct {
	style phStyle
	n     int
}

// next returns the next placeholder token.
func (p *ph) next() string {
	p.n++
	switch p.style {
	case phDollar:
		return "$" + strconv.Itoa(p.n)
	case phAt:
		return "@p" + strconv.Itoa(p.n)
	default:
		return "?"
	}
}

// ph returns a placeholder generator seeded from the model's dialect.
func (m *Model) ph() *ph {
	return &ph{style: phStyle(m.dialect.Placeholder)}
}

// normalizeCond trims a condition and drops a leading WHERE keyword, so both
// "id=?" and "where id=?" are accepted.
func normalizeCond(cond string) string {
	c := strings.TrimSpace(cond)
	if c == "" {
		return ""
	}
	if len(c) >= 5 && strings.EqualFold(c[:5], "where") {
		rest := strings.TrimSpace(c[5:])
		// Only strip when the keyword stands alone ("where id=?", "where  id=?").
		if rest != "" && !strings.ContainsAny(rest[:1], "=<>!") {
			return rest
		}
	}
	return c
}

// renderCond rewrites the "?" placeholders of a condition into the model's
// placeholder style. Text inside single quotes, double quotes and backticks
// is left untouched, so a literal question mark in a string is not mistaken
// for a placeholder.
//
// In numbered mode the counter continues from the placeholders already
// emitted, which keeps $1,$2,… monotonic across the whole statement.
func (m *Model) renderCond(p *ph, cond string) string {
	if m.dialect.Placeholder == PlaceholderQ {
		return cond
	}
	var b strings.Builder
	b.Grow(len(cond) + 8)
	var quote byte
	for i := 0; i < len(cond); i++ {
		c := cond[i]
		switch {
		case quote != 0:
			b.WriteByte(c)
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
			b.WriteByte(c)
		case c == '?':
			b.WriteString(p.next())
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// whereClause renders the WHERE keyword plus the condition. An empty
// condition yields an empty string.
func whereClause(cond string) string {
	c := normalizeCond(cond)
	if c == "" {
		return ""
	}
	return " WHERE " + c
}

// selectQuery builds "SELECT <cols> FROM <table> [WHERE …]".
//
// selectClause overrides the column list when it is not empty; the special
// value "*" is passed through unchanged. Otherwise every mapped column of
// the model is selected.
//
// The condition is inserted verbatim (after placeholder normalisation), so
// callers may append ORDER BY / LIMIT inside it; this library does not parse
// SQL.
func (m *Model) selectQuery(p *ph, selectClause, cond string) string {
	cols := m.colsAll
	if s := strings.TrimSpace(selectClause); s != "" {
		cols = s
	}
	return "SELECT " + cols + " FROM " + m.quoteIdent(m.tableName) +
		whereClause(m.renderCond(p, cond))
}

// insertQuery builds "INSERT INTO t (c1,c2)" for the given column names.
func (m *Model) insertQuery(p *ph, cols []string) string {
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = m.quoteIdent(c)
	}
	return "INSERT INTO " + m.quoteIdent(m.tableName) + " (" + strings.Join(quoted, ",") + ")"
}

// insertSQL assembles a complete INSERT statement, including VALUES:
//
//	ignore=false  INSERT INTO t (c1,c2) VALUES (…)
//	ignore=true   the dialect's skip-duplicate spelling, see below
//
// The three dialects put the "ignore duplicates" marker in different places,
// which is why it cannot be a single string substitution:
//
//	MySQL     INSERT IGNORE INTO t (c1,c2) VALUES (…)[1]
//	SQLite    INSERT OR IGNORE INTO t (c1,c2) VALUES (…)
//	Postgres  INSERT INTO t (c1,c2) VALUES (…) ON CONFLICT DO NOTHING
//
// MySQL and SQLite take a prefix before INTO; Postgres takes a suffix after
// the whole VALUES list. Building both halves here keeps a caller from pasting
// the suffix in the wrong place.
//
// Two caveats belong to the caller, not to this package:
//
//   - MySQL's IGNORE suppresses every error it can demote to a warning (data
//     truncation, type coercion), not only duplicate keys. It is broader than
//     "skip duplicates".
//   - All three forms need a primary key or unique index to decide what
//     "already exists" means. Without one, nothing is skipped.
//
// The Postgres form omits the conflict target, so it applies to any unique
// constraint — the same breadth as the MySQL form.
func (m *Model) insertSQL(p *ph, cols []string, rows int, ignore bool) string {
	header := m.insertQuery(p, cols)
	if ignore {
		switch m.dialect.Kind {
		case KindSQLite:
			header = "INSERT OR IGNORE INTO " + strings.TrimPrefix(header, "INSERT INTO ")
		case KindPostgres:
			// Postgres has no INSERT prefix form; the clause follows VALUES.
		default: // KindMySQL
			header = "INSERT IGNORE INTO " + strings.TrimPrefix(header, "INSERT INTO ")
		}
	}
	query := header + " VALUES " + insertValues(p, len(cols), rows)
	if ignore && m.dialect.Kind == KindPostgres {
		query += " ON CONFLICT DO NOTHING"
	}
	return query
}

// insertValues renders the VALUES part: one "(?,?,…)" group per row.
func insertValues(p *ph, colCount, rows int) string {
	if rows < 1 {
		rows = 1
	}
	var b strings.Builder
	for r := 0; r < rows; r++ {
		if r > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('(')
		for i := 0; i < colCount; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(p.next())
		}
		b.WriteByte(')')
	}
	return b.String()
}

// updateQuery builds "UPDATE t SET c1=?,c2=? [WHERE …]".
// The primary key is never part of SET.
func (m *Model) updateQuery(p *ph, cond string) string {
	set := make([]string, len(m.updatable))
	for i, idx := range m.updatable {
		set[i] = m.quoteIdent(m.fields[idx].column) + "=" + p.next()
	}
	return "UPDATE " + m.quoteIdent(m.tableName) + " SET " + strings.Join(set, ",") +
		whereClause(m.renderCond(p, cond))
}

// deleteQuery builds "DELETE FROM t [WHERE …]".
func (m *Model) deleteQuery(p *ph, cond string) string {
	return "DELETE FROM " + m.quoteIdent(m.tableName) +
		whereClause(m.renderCond(p, cond))
}

// countQuery builds "SELECT COUNT(1) FROM t [WHERE …]".
func (m *Model) countQuery(p *ph, cond string) string {
	return "SELECT COUNT(1) FROM " + m.quoteIdent(m.tableName) +
		whereClause(m.renderCond(p, cond))
}

// upsertClause returns the dialect-specific "… if the key exists, update
// instead" tail appended after the VALUES list:
//
//	MySQL     AS new ON DUPLICATE KEY UPDATE c=new.c   (row alias, 8.0.19+)
//	MySQL     ON DUPLICATE KEY UPDATE c=VALUES(c)      (legacy, 5.5–8.0.18)
//	Postgres  ON CONFLICT ("username") DO UPDATE SET username=EXCLUDED.username
//	SQLite    ON CONFLICT (`username`) DO UPDATE SET username=excluded.username
//
// MySQL reacts to any unique key and takes no conflict target, so conflict is
// ignored there. PostgreSQL and SQLite require one, and it must name a unique
// index that the INSERT provides — usually the primary key.
//
// The clause carries no placeholders of its own: VALUES(col), the alias
// reference, EXCLUDED.col and excluded.col all reference values already bound
// in the VALUES list, so the argument count stays the same as a plain INSERT.
//
// The row alias sits between the VALUES list and ON DUPLICATE KEY UPDATE, so
// it travels in this clause rather than changing insertSQL. MySQL deprecated
// VALUES(col) from 8.0.20 — it still works, but every upsert logs a warning —
// while the alias form is a syntax error before 8.0.19, so a config carrying
// the MySQLLegacyUpsert feature selects the old spelling for servers that
// cannot parse the alias.
func (m *Model) upsertClause(conflict, update []string) string {
	switch m.dialect.Kind {
	case KindPostgres, KindSQLite:
		src := "EXCLUDED"
		if m.dialect.Kind == KindSQLite {
			src = "excluded"
		}
		target := make([]string, len(conflict))
		for i, c := range conflict {
			target[i] = m.quoteIdent(c)
		}
		return " ON CONFLICT (" + strings.Join(target, ",") + ") DO UPDATE SET " + m.setList(update, src)
	default: // KindMySQL
		if m.dialect.Features&MySQLLegacyUpsert != 0 {
			return " ON DUPLICATE KEY UPDATE " + m.setList(update, "VALUES")
		}
		return " AS new ON DUPLICATE KEY UPDATE " + m.setList(update, "new")
	}
}

// setList renders "a=src.a,b=src.b". VALUES(col) is a MySQL function call,
// while a row alias, EXCLUDED.col and excluded.col are qualified column
// references, so the source is rendered as "src(col)" only for VALUES and as
// "src.col" for every other source.
func (m *Model) setList(update []string, src string) string {
	set := make([]string, len(update))
	for i, c := range update {
		q := m.quoteIdent(c)
		if src == "VALUES" {
			set[i] = q + "=VALUES(" + q + ")"
		} else {
			set[i] = q + "=" + src + "." + q
		}
	}
	return strings.Join(set, ",")
}

// mergeSource builds the "USING (VALUES (…)) AS source (c1,c2,…)" half of a
// MERGE. The placeholders inside VALUES are the only bound arguments, so the
// argument count matches a plain INSERT of the same rows.
func (m *Model) mergeSource(p *ph, cols []string, rows int) string {
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = m.quoteIdent(c)
	}
	return " USING (VALUES " + insertValues(p, len(cols), rows) + ") AS source (" + strings.Join(quoted, ",") + ")"
}

// mergeOn builds "ON target.c1=source.c1 AND target.c2=source.c2" from the
// conflict columns. SQL Server MERGE has no "any unique key" form, so a
// conflict target is mandatory.
func (m *Model) mergeOn(conflict []string) string {
	var conds []string
	for _, c := range conflict {
		q := m.quoteIdent(c)
		conds = append(conds, "target."+q+"=source."+q)
	}
	return " ON " + strings.Join(conds, " AND ")
}

// mergeInsert builds "WHEN NOT MATCHED THEN INSERT (c1,c2) VALUES (source.c1,source.c2)".
func (m *Model) mergeInsert(cols []string) string {
	quoted := make([]string, len(cols))
	src := make([]string, len(cols))
	for i, c := range cols {
		q := m.quoteIdent(c)
		quoted[i] = q
		src[i] = "source." + q
	}
	return " WHEN NOT MATCHED THEN INSERT (" + strings.Join(quoted, ",") + ") VALUES (" + strings.Join(src, ",") + ")"
}

// mergeUpdate builds "WHEN MATCHED THEN UPDATE SET u1=source.u1,…".
func (m *Model) mergeUpdate(update []string) string {
	set := make([]string, len(update))
	for i, c := range update {
		q := m.quoteIdent(c)
		set[i] = q + "=source." + q
	}
	return " WHEN MATCHED THEN UPDATE SET " + strings.Join(set, ",")
}

// mergeUpsert builds a full MERGE that updates on conflict and inserts when the
// key is absent — SQL Server's counterpart of ON DUPLICATE KEY UPDATE.
//
//	WITH (HOLDLOCK) is required to keep the statement race-free: without it two
//	concurrent MERGEs can both decide "not matched" and one fails on the key.
//	See UpsertContext for the caller-facing caveats.
func (m *Model) mergeUpsert(p *ph, cols []string, conflict []string, update []string, rows int) string {
	return "MERGE INTO " + m.quoteIdent(m.tableName) + " WITH (HOLDLOCK) AS target" +
		m.mergeSource(p, cols, rows) +
		m.mergeOn(conflict) +
		m.mergeUpdate(update) +
		m.mergeInsert(cols)
}

// mergeInsertIgnore builds a MERGE that inserts only when the key is absent and
// leaves existing rows untouched — SQL Server has no INSERT IGNORE, so MERGE
// with a single WHEN NOT MATCHED clause is the closest native spelling.
func (m *Model) mergeInsertIgnore(p *ph, cols []string, conflict []string, rows int) string {
	return "MERGE INTO " + m.quoteIdent(m.tableName) + " WITH (HOLDLOCK) AS target" +
		m.mergeSource(p, cols, rows) +
		m.mergeOn(conflict) +
		m.mergeInsert(cols)
}

// existsQuery builds "SELECT 1 FROM t [WHERE …] LIMIT 1", used by Exists to
// test whether at least one row matches.
//
// It deliberately avoids the scalar form SELECT EXISTS(…): that returns a
// native boolean on PostgreSQL but 0/1 integers on MySQL and SQLite, so
// scanning it into a fixed Go type breaks per dialect. Asking for one row and
// reporting whether it arrives needs no value conversion, and the database
// still stops at the first match. The caller ignores the "1" value entirely.
//
// SQL Server spells the row bound TOP 1 rather than LIMIT 1.
func (m *Model) existsQuery(p *ph, cond string) string {
	if m.dialect.Kind == KindSQLServer {
		return "SELECT TOP 1 1 FROM " + m.quoteIdent(m.tableName) +
			whereClause(m.renderCond(p, cond))
	}
	return "SELECT 1 FROM " + m.quoteIdent(m.tableName) +
		whereClause(m.renderCond(p, cond)) + " LIMIT 1"
}
