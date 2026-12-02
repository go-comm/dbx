// Package dbx maps Go structs to database tables and builds the CRUD
// statements for them on top of database/sql.
//
// It is dependency-free (standard library only), contains no CGO, and is
// written against Go 1.16: no generics, and no "any" alias.
//
// # Declaring a model
//
// A table struct implements Modeler to name its primary key and table. Either
// method may return "" and fall back to convention: the table becomes the
// snake_cased struct name, and the primary key becomes the field tagged
// ",primary" or a field named "ID".
//
//	type User struct {
//		ID       string
//		Username string
//		Password string
//	}
//
//	func (u User) PrimaryKey() string { return "id" }
//	func (u User) TableName() string  { return "t_user" }
//
//	var UserModel = dbx.MustModel(new(User))
//
// NewModel is the same construction without the panic: it returns the model
// and an error, so a caller that must not crash can report a misconfiguration
// instead of unwinding through init().
//
// A Model holds metadata only. It never holds a database handle, so the same
// model can be used against a *sql.DB, a *sql.Conn or a *sql.Tx, and a
// package-level model is safe for concurrent use.
//
// # Running queries
//
// Both a package-level function and a model method are available; they are
// equivalent, and the database is always passed explicitly:
//
//	var u User
//	u.ID = "42"
//	err := dbx.GetContext(ctx, db, UserModel, &u, "", "")
//	err = UserModel.GetContext(ctx, db, &u, "", "username=?", "bob")
//
// The two string arguments are the SELECT list and the WHERE condition.
// Passing "" for the SELECT list selects every mapped column. Passing "" for
// the condition makes Get use the primary key value already held by dest, and
// makes Update use the primary key of the record being written. A leading
// WHERE keyword in the condition is accepted and ignored.
//
// Because the condition is inserted verbatim, ORDER BY / LIMIT may be
// appended to it:
//
//	err = UserModel.ListContext(ctx, db, &users, "", "status=1 ORDER BY id DESC LIMIT 20")
//
// # Field mapping
//
// The db tag controls the column:
//
//	type Article struct {
//		ID        int64     `db:"id,primary"`     // primary key
//		Title     string                           // column "title"
//		Body      string    `db:"content"`         // column "content"
//		ViewCount int64     `db:"view_count,readonly"` // never written
//		Slug      string    `db:"slug,omitempty"`  // omitted when zero
//		Secret    string    `db:"-"`               // not mapped
//	}
//
// Field names without a tag are converted with ToSnake, which keeps acronym
// runs together: "UserID" becomes "user_id" and "HTTPCode" becomes "http_code".
//
// Embedded structs are flattened in place, and a field on the outer struct
// shadows a same-named column coming from an embedded struct. Embedded
// *struct is rejected at registration time.
//
// # Hooks
//
// A model struct, or a base struct embedded in it, can implement BeforeCreate
// or BeforeUpdate to fill fields such as created_at / updated_at itself:
//
//	type Base struct {
//	    CreatedAt time.Time `db:"created_at"`
//	    UpdatedAt time.Time `db:"updated_at"`
//	}
//	func (b *Base) BeforeCreate(ctx context.Context) error { b.CreatedAt = time.Now().UTC(); return nil }
//	func (b *Base) BeforeUpdate(ctx context.Context) error { b.UpdatedAt = time.Now().UTC(); return nil }
//
// BeforeCreate runs once per record before INSERT (InsertContext,
// InsertIgnoreContext, UpsertContext), after the record is validated and
// before its columns are chosen, so a field the hook fills is inserted like
// any other. BeforeUpdate runs once before UpdateContext or
// UpdateColumnsContext reads the values for its SET list. A hook that returns
// an error aborts the statement without running any SQL, and the error is
// returned as it is.
//
// Two rules to keep in mind. The record must be passed as a pointer: a hook
// mutates fields, and a value receiver cannot be observed by the caller, so a
// value record implementing the hook is refused up front. And read-only fields
// stay read-only: assigning a db:",readonly" field inside a hook has no
// effect on the written columns.
//
// # Existence checks
//
// Exists reports whether at least one row matches, without loading data:
//
//	ok, err := UserModel.Exists(ctx, db, "id=?", "42")
//
// With an empty condition it tests whether the table has any row at all. The
// generated statement is "SELECT 1 … LIMIT 1" rather than the scalar
// SELECT EXISTS form, because the latter returns a native boolean on
// PostgreSQL but 0/1 integers on MySQL and SQLite. SQL Server spells the row
// bound TOP 1; for that driver run an explicit statement through db.ExecContext.
//
// CountContext counts the matching rows instead of testing for any:
//
//	n, err := UserModel.CountContext(ctx, db, "status=?", "pending")
//
// # Writes
//
// InsertContext accepts one or more records (up to 200) and emits a single
// multi-row statement. Exceeding 200 records is refused, not split; chunk large
// batches yourself. UpdateContext writes the non-key, non-readonly
// columns of a record. DeleteContext requires a condition, and refuses an empty
// one so a stray variable cannot truncate a table; DeleteByPK targets one record.
//
// UpdateColumnsContext writes only the columns it is given, which is the way to
// clear a field: an explicit column is written even when it is omitempty and
// zero, where UpdateContext would skip it. An entry containing "=" is a
// column/expression pair: the left side names the column and the right side is
// inserted into SET verbatim, so a counter can be bumped in SQL without reading
// the record first. Such an expression is raw SQL and cannot carry a "?"
// placeholder — bind its value through a plain column or the WHERE clause. The
// primary key and read-only fields are refused on either form, as are unknown
// and duplicate names; an empty condition targets the record's primary key,
// exactly as UpdateContext does.
//
//	n, err := UserModel.UpdateColumnsContext(ctx, db, &u, []string{"password"})
//	_, err = UserModel.UpdateColumnsContext(ctx, db, &u,
//	    []string{"username", "version=version+1"}, "id=?", 42)
//
//	res, err := UserModel.InsertContext(ctx, db, u1, u2)
//	id, _ := res.LastInsertId()
//
// The helpers LastInsertId and RowsAffected take a (sql.Result, error) pair
// directly, so the two steps collapse into one expression and the result is
// never used when the error is non-nil:
//
//	id, err := dbx.LastInsertId(UserModel.InsertContext(ctx, db, u))
//
//	n, err := dbx.RowsAffected(UserModel.DeleteContext(ctx, db, "status=?", "old"))
//
// PostgreSQL's drivers do not support sql.Result.LastInsertId; read a generated
// key there with a raw INSERT … RETURNING through dbx.QueryRowContext:
//
//	var id int64
//	err := dbx.QueryRowContext(ctx, db, &id,
//	    "INSERT INTO t_user (username) VALUES ($1) RETURNING id", "bob")
//
// InsertIgnoreContext inserts the same way but skips rows whose key already
// exists, spelling it in the dialect's own way:
//
//	MySQL     INSERT IGNORE INTO t (c1,c2) VALUES (…)
//	SQLite    INSERT OR IGNORE INTO t (c1,c2) VALUES (…)
//	Postgres  INSERT INTO t (c1,c2) VALUES (…) ON CONFLICT DO NOTHING
//
//	res, err := UserModel.InsertIgnoreContext(ctx, db, u)
//
// Two things to know before relying on it. All three forms need a primary key
// or unique index to decide what "already exists" means; without one, nothing
// is skipped. And MySQL's IGNORE is broader than "skip duplicates": it
// swallows every error it can demote to a warning, including data truncation
// and type coercion. When only duplicate keys should be ignored, use
// MySQL's ON DUPLICATE KEY UPDATE with a no-op assignment through
// db.ExecContext instead.
//
// UpsertContext inserts or updates in one statement. The zero-value options
// mean: conflict on the primary key, update every writable column except the
// key and read-only fields:
//
//	res, err := UserModel.UpsertContext(ctx, db, dbx.UpsertOpts{}, u)
//
// MySQL     INSERT INTO t (…) VALUES (…) AS new ON DUPLICATE KEY UPDATE c=new.c
// SQLite    INSERT INTO t (…) VALUES (…) ON CONFLICT (k) DO UPDATE SET c=excluded.c
// Postgres  INSERT INTO t (…) VALUES (…) ON CONFLICT (k) DO UPDATE SET c=EXCLUDED.c
//
// Pass UpsertOpts{Conflict, Update} to target a different unique index or to
// refresh only some columns. Both column lists must be among the columns
// actually being inserted; anything else is refused up front.
//
// Three differences to keep in mind across dialects:
//
//   - MySQL ignores Conflict entirely: ON DUPLICATE KEY fires on ANY unique
//     key, so a row colliding on a second unique index updates too.
//     PostgreSQL and SQLite match only the named conflict target.
//   - MySQL's upsert tail uses the row alias form (MySQL 8.0.19+, MariaDB
//     10.3.3+), so an 8.0.20+ server logs no "VALUES(col) is deprecated"
//     warning. For a server that cannot parse the alias, use the built-in
//     DialectMySQLLegacy (or set the MySQLLegacyUpsert feature) — the alias
//     form is a syntax error before 8.0.19, and VALUES(col) is the only
//     spelling 5.5 understands.
//   - PostgreSQL refuses a multi-row statement in which two rows collide on
//     the same key ("cannot affect row a second time"); MySQL and SQLite
//     accept it.
//
// # Transactions
//
// Transact replaces the Begin / defer Rollback / Commit boilerplate. The
// callback receives the *sql.Tx, which satisfies DB, so every model call
// accepts it unchanged; the transaction commits when the callback returns nil
// and rolls back when it returns an error. A panic inside the callback also
// rolls back before propagating:
//
//	err := dbx.Transact(ctx, db, func(tx *sql.Tx) error {
//		if _, err := UserModel.InsertContext(ctx, tx, u); err != nil {
//			return err
//		}
//		_, err := OrderModel.InsertContext(ctx, tx, o)
//		return err
//	})
//
// TransactOpts adds explicit isolation or read-only options. Because the
// callback already holds a live transaction, Transact deliberately refuses a
// *sql.Tx as its database argument, making a nested transaction a compile-time
// error.
//
// # Dialect
//
// SetDialect picks the database flavour and applies its natural quoting and
// placeholder style in one call. It must be called before building any model,
// typically from init():
//
//	func init() {
//		dbx.SetDialect(dbx.DialectPostgres)
//	}
//
// It sets the default for models that do not say otherwise. A model can carry
// its own dialect, which lets one process talk to databases of several
// flavours at once:
//
//	orders := dbx.MustModel(new(Order))                    // package default
//	audit  := dbx.MustModel(new(AuditLog), dbx.Dialect(dbx.DialectSQLite))
//
// A dialect is a DialectConfig value bundling three aspects: which SQL flavour
// to branch on (DialectConfig.Kind), the identifier quoting characters
// (Left/Right), and the placeholder form (Placeholder: ?, $1, @p1). The
// built-ins are
//
//	DialectMySQL     → KindMySQL,     `backtick` quoting, ? placeholders, alias upsert
//	DialectMySQLLegacy → same shape, but VALUES(col) upsert (5.5–8.0.18)
//	DialectPostgres  → KindPostgres,  "double-quote" quoting, $1 placeholders
//	DialectSQLite    → KindSQLite,    `backtick` quoting, ? placeholders
//	DialectSQLServer → KindSQLServer, [bracket] quoting, @p1 placeholders
//
// A custom flavour is a plain value, so nothing needs to be added to the
// package to describe one:
//
//	dbx.SetDialect(dbx.DialectConfig{Kind: dbx.KindPostgres, Left: '[', Right: ']'})
//
// Before any SetDialect call the package runs with no identifier quoting, ?
// placeholders, and behaves as KindMySQL for statements that branch on the
// dialect (e.g. InsertIgnoreContext). DialectConfig is a struct value, so the
// statement-shape and the style can be combined freely.
//
// In numbered modes ($1, @p1) the placeholders inside a user-supplied condition
// are renumbered automatically, continuing the count from the columns already
// emitted, and question marks inside quoted literals are left alone.
//
// # Nulls
//
// A nullable column maps to NullString, NullBool, NullInt, NullInt32, NullInt64,
// NullFloat32, NullFloat64, NullTime, NullStrings, NullInts or NullInt64s:
//
//	type OpLog struct {
//	    ID     string     `db:"id,primary"`
//	    Detail NullString `db:"detail"`  // TEXT NULL scans cleanly
//	    At     NullTime   `db:"at"`
//	}
//
// Scanning a NULL into a plain string fails in the driver; sql.NullString
// scans it but marshals as {"String":"","Valid":false} and pollutes JSON.
// These types scan and write NULL the same way database/sql does, and marshal
// bare: a value becomes "x", 42, true; a NULL becomes null, exactly like a
// plain field.
//
// The zero value is NULL: {String:"", Valid:false} is IsZero, so the omitempty
// tag skips NULL columns on INSERT and writes every column that has a value.
// On the write side Value() returns nil for NULL. Scan accepts the same driver
// values database/sql accepts (string, []byte, numbers, bools); NullInt,
// NullInt32 and NullInt64 truncate floats and refuse bools, because mapping
// true to 1 would hide a schema mismatch. NullInt32 additionally rejects a
// driver value outside int32 rather than dropping the high bits. NullFloat32
// narrows a wider driver value silently, as SQL itself rounds it.
//
// A list column has no native type in MySQL, SQLite or SQL Server, so
// NullStrings, NullInts and NullInt64s hold a JSON array in a TEXT / JSON
// column: nil is NULL, a list writes as ["a","b"]. They are named slices
// rather than structs with a Valid flag, so reflect reports a nil slice as
// IsZero and omitempty skips it, and encoding/json already renders nil as null
// and a list as a bare array — no MarshalJSON to write. Scan decodes a JSON
// array and also accepts the typed slice directly; a malformed array leaves
// the list nil. A non-nil empty slice is a real empty list and writes "[]",
// which is not NULL.
//
// NullString and the three slice types serialize through the JSONer hook. The
// default backend is encoding/json with the hand-written string fast paths
// from internal/jsonutil, so NullString stays fast until a faster library is
// plugged in. SetJSON swaps the whole backend for one such as jsonx's jsoniter,
// goccy or sonic driver.
//
// # JSON hook
//
// SetJSON replaces the JSON implementation used by the Null types:
//
//	dbx.SetJSON(jsonx.StandardAPI)
//
// jsonx's API — encoding/json, jsoniter, goccy and sonic — satisfies the
// JSONer interface, so dbx itself stays dependency-free. Set it once during
// init or main: the hook is read by every Scan and Value call, and replacing
// it mid-flight is a data race. SetJSON(nil) restores encoding/json.
//
// # Nulls and scanning
//
// A column is scanned straight into the struct field, so a NULL needs a
// nullable destination: use *string, sql.NullString, or a similar type.
//
// Reading is deliberately looser than writing. The destination of GetContext
// and ListContext need not be the model type: any struct sharing some of the
// returned columns is filled, and the columns it does not have are discarded.
// That makes a wide model usable with a narrow view struct:
//
//	type UserInfo struct {
//		ID       string `db:"id"`
//		Username string `db:"username"`
//		Extra    string // never comes from the database
//	}
//
//	var info UserInfo
//	err := UserModel.GetContext(ctx, db, &info, "", "username=?", "bob")
//
// A destination that matches none of the returned columns is refused, since
// that is nearly always the wrong model paired with the wrong struct.
//
// Writes do not work that way: an INSERT or UPDATE must match the model
// exactly, because a column the model expects but the value cannot supply
// would be silently dropped or overwritten with a zero.
//
// # Joins and hand-written SQL
//
// A join result spans several tables, so it has no single home in
// any Model. Build the SQL yourself, run it against db, and hand the *sql.Rows
// to ScanRows; the element type of the destination needs only the columns the
// query returned:
//
//	rows, err := db.QueryContext(ctx, `
//		SELECT o.order_id, u.user_name, o.amount
//		FROM t_order o JOIN t_user u ON o.user_id = u.id
//		WHERE o.status=?`, 1)
//	if err != nil { return err }
//	defer rows.Close()
//
//	type OrderBrief struct {
//		OrderID  string `db:"order_id"`
//		UserName string `db:"user_name"`
//		Amount   int64  `db:"amount"`
//	}
//	var orders []OrderBrief
//	if err := dbx.ScanRows(rows, &orders); err != nil {
//		return err
//	}
//
// ScanRows does not close the rows; you own that (defer rows.Close above).
// Same as the other reads, a destination matching none of the columns is
// refused.
//
// For a hand-written query that returns at most one row, ScanRow scans into a
// single struct pointer, returning ErrNoRows when nothing matches and taking
// the first row when several come back:
//
//	var u UserInfo
//	if err := dbx.ScanRow(rows, &u); err == sql.ErrNoRows {
//		// not found
//	}
//
// # Raw SQL without a Model
//
// QueryRowContext and QueryContext run a raw query and scan the results
// directly, without requiring a Model. They are convenient shortcuts for the
// common pattern of running a hand-written query and immediately scanning:
//
//	// Single row
//	var u UserInfo
//	err := dbx.QueryRowContext(ctx, db, &u,
//	    "SELECT id, name FROM t_user WHERE id=?", 42)
//
//	// Multiple rows into a slice
//	var users []UserInfo
//	err := dbx.QueryContext(ctx, db, &users,
//	    "SELECT id, name FROM t_user WHERE active=?", true)
//
// They are equivalent to running db.QueryContext yourself and handing the
// *sql.Rows to ScanRow/ScanRows, but with the rows.Close() boilerplate
// handled automatically. The destination type needs only the columns the
// query actually returns.
//
// ExecContext is the write-side counterpart: it runs a raw statement that no
// Model drives (a bulk UPDATE, a DDL command, a maintenance job) and returns
// the driver's result:
//
//	n, err := dbx.RowsAffected(dbx.ExecContext(ctx, db,
//	    "UPDATE t_user SET active=0 WHERE last_login<?", cutoff))
//
// # IN clauses with a slice
//
// database/sql cannot bind a slice to a single placeholder, so "id IN (?)"
// with a []int fails at the driver. In rewrites the condition in place,
// turning that "?" into one placeholder per element:
//
//	cond, a, err := dbx.In("id in (?) and status = ?", ids, "active")
//	// cond = "id in (?,?,?) and status = ?"
//	// a    = []interface{}{1, 2, 3, "active"}
//	err = m.ListContext(ctx, db, &out, "", cond, a...)
//
// The caller writes the surrounding parens; In only replaces the placeholder.
// The rewrite is positional, so every "?" takes the next argument and a slice
// argument expands to as many "?" as it has elements. An empty slice becomes
// the literal NULL — "id in (?)" turns into "id in (NULL)", which is valid
// SQL and matches no row.
//
// The result uses "?" placeholders, so it works with every Model method; a
// numbered dialect (PostgreSQL) renumbers them on the way out. A []byte is
// treated as a single binary value rather than a list.
//
// # SQL logging
//
// SetLogger installs a callback that receives every statement the package
// runs, with the SQL text, the parameter values, the elapsed time and the
// final error:
//
//	dbx.SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
//	    slog.Info("SQL", "query", query, "args", args, "duration", d, "err", err)
//	})
//
// The callback covers the Model methods and the raw helpers above. For reads
// the reported duration spans the query and the row scanning, and the error
// is the one the caller receives — including a failure that only shows up
// while consuming rows. Pass nil to switch logging off.
//
// StdLogger is a ready-made callback that writes each statement to an
// io.Writer through the standard library log package — the quickest way to
// see what runs without wiring a logging framework:
//
//	dbx.SetLogger(dbx.StdLogger(nil)) // nil means os.Stderr
//
// A production application usually installs its own callback instead (slog,
// zap, or an async writer), since StdLogger logs synchronously to one stream.
//
// # Error classification
//
// Every driver error returned by a Model method is annotated with the statement
// that produced it, and — when the driver error can be recognised — with one
// of five sentinel errors:
//
//	ErrDuplicateKey duplicate key: a unique or primary key conflict
//	ErrConstraint   NOT NULL, CHECK or another constraint violation
//	ErrForeignKey  the referenced row does not exist
//	ErrNoTable     the target table does not exist
//	ErrDeadlock    deadlock or lock timeout, safe to retry
//
// Use errors.Is to branch on the category instead of matching the driver's
// message text:
//
//	if err := UserModel.InsertContext(ctx, db, &u); err != nil {
//	    if errors.Is(err, dbx.ErrDuplicateKey) {
//	        return nil // duplicate report, ignore
//	    }
//	    return err // alarm
//	}
//
// A duplicate key is a constraint violation like any other, so an error
// classified as ErrDuplicateKey matches ErrConstraint too. A caller that wants
// every constraint violation, duplicates included, keeps testing ErrConstraint
// and needs no change; the finer name only narrows the branch.
//
// The original driver error stays reachable in the chain, so errors.As into
// the driver's own error type still works for finer distinctions:
//
//	var mysqlErr *mysql.MySQLError
//	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
//	    // duplicate entry
//	}
//
// Classification never imports a driver: it recognises the common drivers
// through interface methods (Code(), SQLState()), exported fields (Number,
// Code, ExtendedCode — whatever their width or signedness) and message text,
// in that order. A code or state the tables do not recognise is not the end
// of the road: the next layer still gets its chance, so SQLite reports its
// primary code 19 when extended result codes are switched off, and SQL Server
// tells a foreign key from a check conflict by its message (both are 547).
// An error that matches none of them is returned without a sentinel, exactly
// as before.
//
// ErrNoRows is returned unwrapped by GetContext and the raw helpers, so
// errors.Is(err, sql.ErrNoRows) keeps working as it always has.
//
// # Multiple databases
//
// Configure, Use, Drop and List manage several databases under names. They are
// the whole of the registry API, and every one of them is keyed by a name.
// Configure only stores the connection parameters; the connection is opened on
// the first Use, so a program can declare every database it might touch at
// startup and pay only for the ones it uses:
//
//	dbx.Configure("main", dbx.DBConfig{Driver: "mysql", DSN: mainDSN})
//	dbx.Configure("report", dbx.DBConfig{
//	    Driver:   "postgres",
//	    DSN:      reportDSN,
//	    MaxOpenConns: 10,
//	})
//
// A DBConfig is meant to be read straight out of a configuration file — every
// field carries a JSON, TOML and YAML tag. Rather than hand-writing a data
// source name, a config usually fills the addressing fields and lets the
// package assemble it: Driver decides the syntax, and for "mysql", "postgres"
// and "sqlite3"/"sqlite" the package builds the DSN from Host, Port, Username,
// Password, DBName and Params. (DBName is tagged "dbname", the driver's own
// keyword, so the config file and the assembled string read alike.) An
// explicit DSN always wins, and a driver the package does not know the syntax
// for requires one:
//
//	dbx.Configure("main", dbx.DBConfig{
//	    Driver:   "mysql",
//	    Host:     "10.0.0.5",
//	    Port:     3307,
//	    Username: "app",
//	    Password: "s3cret",
//	    DBName:   "orders",
//	    Params:   map[string]string{"charset": "utf8mb4", "parseTime": "true"},
//	})
//
// The same fields can be combined with a map of database names, so a whole
// configuration file becomes the registry in one loop:
//
//	var app struct {
//	    Databases map[string]dbx.DBConfig `toml:"database"`
//	}
//	// …load app…
//	for name, cfg := range app.Databases {
//	    if err := dbx.Configure(name, cfg); err != nil {
//	        return err
//	    }
//	}
//
// Use returns the *sql.DB registered under a name, opening it the first time:
//
//	db, err := dbx.Use("main")
//	if err != nil {
//	    return err
//	}
//	err = UserModel.GetContext(ctx, db, &u, "", "username=?", "bob")
//
// The handle is shared process-wide and owned by the registry; do not Close it.
// Drop closes it and forgets the name, and List returns the configured names:
//
//	dbx.Drop("report")            // close + remove
//	for _, name := range dbx.List() { … }
//
// A registry handle is an ordinary *sql.DB, so it works wherever a database is
// expected — including Transact and the raw helpers. The registry only resolves
// a name to a handle; it never changes the rule that the database is passed
// explicitly to every query.
//
// The pool fields of DBConfig are optional. A zero value leaves the
// database/sql default untouched, so DBConfig{Driver, DSN} alone is enough to
// configure a database. ConnMaxLifetime is worth setting on MySQL, whose
// servers close idle sockets: it retires a connection before the server does.
//
// The two lifetime fields are plain whole numbers of seconds (an int64), not
// a time.Duration: conn_max_idle_time = 300 means five minutes. JSON, TOML and
// YAML all read a bare integer, and the package converts to a time.Duration
// when it applies the limit, so a config needs no unit string.
//
// BuildDSN is exported for the cases where the assembled connection string is
// needed elsewhere — a health check, a log line, a second tool:
//
//	dsn, err := cfg.BuildDSN()
//
// One DBConfig field is behaviour rather than data: it is set in code, never
// read from a configuration file, and covers the cases a data source name
// alone cannot reach. Open is called instead of sql.Open, with the same
// driver and data source name sql.Open would have received, for a database
// that must be opened a bespoke way:
//
//	cfg := dbx.DBConfig{
//	    Driver: "mysql", Host: "db", DBName: "orders", // still resolved
//	    Open: func(driver, dsn string) (*sql.DB, error) {
//	        return sql.OpenDB(mysql.NewConnector(...)) // a hand-built path
//	    },
//	}
//	dbx.Configure("main", cfg)
//
// It composes with the rest of the config rather than replacing it: the
// addressing fields are still assembled, and both arguments arrive as
// resolved. With neither a driver nor an address set, Open sees two
// empty strings and builds the connection entirely itself.
//
// The Open call owns everything between the call and the returned handle — any
// preparation, the opening itself, and checking that the server answers. So
// the familiar "ping before handing it out" fits without an extra hook:
//
//	Open: func(driver, dsn string) (*sql.DB, error) {
//	    db, err := sql.Open(driver, dsn)
//	    if err != nil { return nil, err }
//	    if err := db.Ping(); err != nil { db.Close(); return nil, err }
//	    return db, nil
//	},
//
// The pool fields are applied to whatever Open returns. With no Open
// field set, the package opens the database with sql.Open and does not check
// the server, so the first query is what reveals an unreachable one.
//
// A configuration can also open itself. Unlike Use, this is not keyed by a
// name and the configuration never enters the registry, so it suits a program
// that owns a single database and has no use for a named pool. The handle
// belongs to the caller:
//
//	db, err := dbx.Open(cfg)
//	if err != nil { return err }
//	defer db.Close()
//
// # Read / write splitting
//
// ReadWriteDB routes reads to a pool of read databases and writes to a single
// write database, hiding the choice behind one handle:
//
//	db := dbx.ReadWrite(writeDB, read1, read2, read3)
//
//	err := UserModel.GetContext(ctx, db, &u, "", "id=?", 42)   // a read replica
//	_, err = UserModel.InsertContext(ctx, db, u)               // the write database
//	err = dbx.Transact(ctx, db, func(tx *sql.Tx) error { … }) // the write database
//
// Reads are spread across the read databases round-robin. A transaction begins
// on the write database, so it can read its own writes and commit; this is
// what makes the value safe to hand to Transact.
//
// The routing is by operation, not by reading the SQL: QueryContext and
// QueryRowContext go to a read database, ExecContext and BeginTx go to the
// write database. A statement the routing would place wrong can target the
// write database directly, through WriteDB — a SELECT … FOR UPDATE is a read,
// but it must run where it can take a lock, and a read that must see what the
// caller just wrote has to skip a replica that may still be catching up:
//
//	var u User
//	err := dbx.QueryRowContext(ctx, db.WriteDB(), &u,
//	    "SELECT id FROM t_user WHERE id=? FOR UPDATE", 42)
//
// With no read databases, ReadWrite(w) routes everything to the write
// database, so it is a plain single-database handle.
package dbx
