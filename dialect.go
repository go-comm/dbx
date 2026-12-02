package dbx

import "sync"

// DialectKind identifies which SQL dialect a model should target. It drives
// the statement-shape branches (insert-ignore spelling, upsert clause) that
// cannot be expressed as data; quoting and placeholder style live in
// DialectConfig.
type DialectKind int

const (
	// KindMySQL (5.5+) is the default statement-shape behaviour. Its upsert tail
	// uses the row alias form, which a server older than MySQL 8.0.19 (MariaDB
	// 10.3.3) cannot parse: set the MySQLLegacyUpsert feature for those.
	KindMySQL DialectKind = iota
	// KindPostgres targets PostgreSQL.
	KindPostgres
	// KindSQLite targets SQLite.
	KindSQLite
	// KindSQLServer targets Microsoft SQL Server (T-SQL). Its upsert and
	// insert-ignore use MERGE rather than an INSERT suffix; see UpsertContext.
	KindSQLServer
)

// PlaceholderStyle selects the token ph.next emits for each bound argument.
// Most drivers take a positional ?; PostgreSQL counts $1,$2,…; SQL Server
// names them @p1,@p2,… (the go-mssqldb driver binds positional arguments to
// those names).
type PlaceholderStyle int

const (
	// PlaceholderQ is a plain ?, the MySQL/SQLite form and the zero value.
	PlaceholderQ PlaceholderStyle = iota
	// PlaceholderDollar is $1,$2,…, the PostgreSQL form.
	PlaceholderDollar
	// PlaceholderAt is @p1,@p2,…, the SQL Server form.
	PlaceholderAt
)

// DialectFeature is a statement-shape option a dialect may carry. A feature's
// name says which flavour it belongs to and what it changes; a config for
// another flavour may carry it, but it stays inert there. Features combine
// with a bitwise OR.
type DialectFeature uint32

const (
	// MySQLLegacyUpsert selects the deprecated "c=VALUES(c)" spelling of the
	// MySQL upsert tail. It is the only spelling MySQL 5.5–8.0.18 parses, and
	// from 8.0.20 every use of it draws a deprecation warning. Left unset —
	// the zero value, and what DialectMySQL uses — the tail carries the row
	// alias that MySQL 8.0.19+ and MariaDB 10.3.3+ prefer.
	MySQLLegacyUpsert DialectFeature = 1 << iota
)

// DialectConfig bundles everything a model needs to build statements for one
// database flavour: which SQL dialect to branch on, the identifier quoting
// characters, the placeholder form, and the statement-shape features
// (DialectFeature) that a dialect of that flavour may carry.
//
// The zero value DialectConfig{} means no quoting, ? placeholders, KindMySQL
// behaviour and no features — the same as the package's pre-SetDialect
// default.
//
// A Model copies the active config at construction time, so SetDialect must be
// called before any MustModel/NewModel (typically from init()); changing it
// afterwards does not retroactively update already-built models. A model that
// was handed its own config through the Dialect option keeps that config
// regardless of the package default.
type DialectConfig struct {
	Kind        DialectKind
	Left        byte // left quote, 0 disables quoting
	Right       byte // right quote
	Placeholder PlaceholderStyle
	// Features carries statement-shape options; see DialectFeature.
	Features DialectFeature
}

// The built-in dialects.
var (
	DialectMySQL       = DialectConfig{Kind: KindMySQL, Left: '`', Right: '`', Placeholder: PlaceholderQ}
	DialectMySQLLegacy = DialectConfig{Kind: KindMySQL, Left: '`', Right: '`', Placeholder: PlaceholderQ, Features: MySQLLegacyUpsert}
	DialectPostgres    = DialectConfig{Kind: KindPostgres, Left: '"', Right: '"', Placeholder: PlaceholderDollar}
	DialectSQLite      = DialectConfig{Kind: KindSQLite, Left: '`', Right: '`', Placeholder: PlaceholderQ}
	DialectSQLServer   = DialectConfig{Kind: KindSQLServer, Left: '[', Right: ']', Placeholder: PlaceholderAt}
)

// current is the package-wide active dialect. It is a copy so a caller can
// hand a DialectConfig value (built-in or custom) to SetDialect without the
// package retaining a reference to a mutable var.
var (
	dialectMu sync.RWMutex
	current   = DialectConfig{} // zero value == no quoting, ? placeholders, MySQL behaviour
)

// applyDialect copies the active dialect into a model.
func applyDialect(m *Model) {
	dialectMu.RLock()
	defer dialectMu.RUnlock()
	m.dialect = current
}

// SetDialect sets the default dialect (quoting style, placeholder form and SQL
// behaviour) that subsequently built models use. It MUST be invoked before any
// MustModel/NewModel — except models built with the Dialect option, which
// carry their own config.
//
//	SetDialect(dbx.DialectPostgres)
//
// A custom dialect is a DialectConfig value, so a future flavour can be
// described without touching the package:
//
//	SetDialect(dbx.DialectConfig{Kind: dbx.KindPostgres, Left: '[', Right: ']'})
//
// For one process serving several flavours at once, prefer dbx.Dialect on the
// models that differ instead of flipping this global back and forth.
func SetDialect(d DialectConfig) {
	dialectMu.Lock()
	current = d
	dialectMu.Unlock()
}
