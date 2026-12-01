package dbx

import (
	"database/sql"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Sentinel errors reported by the database registry.
var (
	// ErrNotConfigured is returned by Use and Drop for a name that was never
	// passed to Configure.
	ErrNotConfigured = errors.New("dbx: database not configured")

	// ErrInvalidConfig is returned by Configure when a configuration cannot
	// describe a database to open.
	ErrInvalidConfig = errors.New("dbx: invalid database config")
)

// DBConfig describes how to open one database. It carries no live connection:
// Configure stores the value, and the connection is created on first Use.
//
// The struct is meant to be read straight out of a configuration file, so every
// field is tagged for the JSON, TOML and YAML conventions in use today. The
// tags carry no dependency — they are metadata that encoding/json and the
// usual TOML/YAML decoders read:
//
//	# config.toml
//	[database.main]
//	driver   = "mysql"
//	host     = "127.0.0.1"
//	port     = 3306
//	username = "app"
//	password = "s3cret"
//	dbname   = "orders"
//
//	[database.main.params]
//	charset   = "utf8mb4"
//	parseTime = "true"
//
// Two ways to name the target. Either fill the individual fields and let the
// package assemble the data source name for the driver, or set DSN and leave
// the rest empty. DSN always wins, which keeps an unusual driver-specific
// connection string reachable without the package having to understand it.
//
// The pool fields are optional; a zero value leaves the corresponding
// database/sql default untouched.
//
// The Open field is behaviour rather than data and is set in code, not in a
// configuration file. It covers the cases a data source name alone cannot
// reach.
type DBConfig struct {
	// Driver is the registered database/sql driver name: "mysql", "postgres",
	// "sqlite3", … It decides the syntax DSN is read in and the fields below
	// are written in. It must be non-empty, unless the configuration brings
	// its own Open — then Open receives the driver name and decides
	// what to do with it.
	Driver string `json:"driver" toml:"driver" yaml:"driver"`

	// DSN is a complete data source name. When set it is used verbatim and
	// every addressing field below is ignored.
	DSN string `json:"dsn" toml:"dsn" yaml:"dsn"`

	// Host is the server address: a hostname, an IPv4/IPv6 literal, or, for
	// MySQL, an absolute socket path, which switches it to a unix connection.
	Host string `json:"host" toml:"host" yaml:"host"`

	// Port is the server port. Zero means the driver's own default, which it
	// applies only when the DSN leaves the port out.
	Port int `json:"port" toml:"port" yaml:"port"`

	// Username is the account to connect as.
	Username string `json:"username" toml:"username" yaml:"username"`

	// Password is that account's secret. It is escaped for the driver's DSN
	// syntax, so a password containing "@", ":" or a space needs no special
	// handling.
	Password string `json:"password" toml:"password" yaml:"password"`

	// DBName is the schema to select, or — for the SQLite drivers, which have
	// no server — the path of the database file. The name follows the driver's
	// own keyword, dbname, which is also how it is tagged in a configuration
	// file.
	DBName string `json:"dbname" toml:"dbname" yaml:"dbname"`

	// Params are extra driver parameters appended to the assembled DSN:
	// "sslmode", "charset", "parseTime", "_pragma". Zero or one entry is the
	// common case; a driver that wants none simply gets none.
	Params map[string]string `json:"params" toml:"params" yaml:"params"`

	// MaxOpenConns sets the maximum number of open connections. Zero keeps
	// the database/sql default of no limit.
	MaxOpenConns int `json:"max_open_conns" toml:"max_open_conns" yaml:"max_open_conns"`

	// MaxIdleConns sets the maximum number of idle connections. Zero keeps
	// the database/sql default of two.
	MaxIdleConns int `json:"max_idle_conns" toml:"max_idle_conns" yaml:"max_idle_conns"`

	// ConnMaxLifetime limits how long a connection may be reused, in seconds.
	// Zero means connections are reused until the driver closes them. Set it
	// when the server drops idle sockets (MySQL wait_timeout), so the pool
	// retires a connection before the server does.
	//
	// It is a plain whole number of seconds (conn_max_lifetime = 300), so a
	// config file reads it without a unit.
	ConnMaxLifetime int64 `json:"conn_max_lifetime" toml:"conn_max_lifetime" yaml:"conn_max_lifetime"`

	// ConnMaxIdleTime limits how long a connection may sit unused, in seconds.
	// Zero keeps the database/sql default of no limit.
	ConnMaxIdleTime int64 `json:"conn_max_idle_time" toml:"conn_max_idle_time" yaml:"conn_max_idle_time"`

	// The field below is behaviour, not data: it is set in code, never read
	// from a configuration file, so it carries no config tags. The usual
	// pattern is to decode the addressing and pool fields from a file and then
	// attach whatever a plain DSN cannot express.

	// Open, when non-nil, is called instead of sql.Open, with the same
	// arguments sql.Open would have received. It is the escape hatch for a
	// database that cannot be reached by a driver name and a data source name
	// alone — one that wants sql.OpenDB with a hand-built connector, one whose
	// driver is registered under another name, one that must check the server
	// is alive before the handle is handed out.
	//
	// It composes with the rest of the config rather than replacing it: the
	// addressing fields are still assembled into the data source name, and both
	// arguments are passed through as resolved. With a driver and an address
	// set, the call sees "mysql" and "app:pw@tcp(h:3306)/d"; with neither, it
	// sees two empty strings and builds the connection however it likes.
	//
	// The Open call owns everything between the call and the returned handle:
	// preparing state, opening the connection and checking it are all its
	// business, so a failure is reported as the open failing. The pool fields
	// are applied to whatever it returns, and the handle belongs to whoever
	// opened it — the registry closes one it took from Use, and a caller of
	// Open closes its own.
	Open func(driver, dsn string) (*sql.DB, error) `json:"-" toml:"-" yaml:"-"`
}

// dsnStyle enumerates the DSN syntaxes this package can produce.
type dsnStyle int

const (
	// styleUnknown is a driver whose DSN syntax the package does not know, so
	// DBConfig.DSN must be supplied by hand.
	styleUnknown dsnStyle = iota
	styleMySQL
	stylePostgres
	styleSQLite
	styleSQLServer
)

// styleForDriver maps a driver name to the DSN syntax it expects. The spelling
// of a driver name is what a program registers it under, so the common aliases
// are folded in; matching is case-insensitive because "PostgreSQL" and
// "postgresql" both appear in the wild.
func styleForDriver(driver string) dsnStyle {
	switch strings.ToLower(driver) {
	case "mysql":
		return styleMySQL
	case "postgres", "postgresql", "pgx":
		return stylePostgres
	case "sqlite3", "sqlite":
		return styleSQLite
	case "sqlserver", "mssql":
		return styleSQLServer
	}
	return styleUnknown
}

// defaultPort returns the port a driver assumes when the DSN omits one.
func (s dsnStyle) defaultPort() string {
	switch s {
	case styleMySQL:
		return "3306"
	case stylePostgres:
		return "5432"
	case styleSQLServer:
		return "1433"
	}
	return ""
}

// BuildDSN assembles the data source name for cfg.
//
// A non-empty DBConfig.DSN is returned as it stands. Otherwise the addressing
// fields are written in the syntax the Driver expects:
//
//	mysql     [user[:pass]@][tcp(host:port)|unix(socket)]/dbname[?k=v&…]
//	postgres  host='…' port=… user='…' password='…' dbname='…' [k='v' …]
//	sqlite    /path/to.db[?k=v&…]        (an empty DBName means :memory:)
//	sqlserver sqlserver://user:pass@host:port?database=…&k=v…
//
// A driver name the package does not recognise has no syntax to write, so
// BuildDSN reports an error unless DSN is already set. The keyword/value form
// is chosen for PostgreSQL over the URL form because it needs no percent
// encoding of the password; a password holding a single quote or a backslash,
// which the keyword form quotes awkwardly, is the one case to put in DSN.
func (c DBConfig) BuildDSN() (string, error) {
	if c.DSN != "" {
		return c.DSN, nil
	}

	switch styleForDriver(c.Driver) {
	case styleMySQL:
		return c.mysqlDSN(), nil
	case stylePostgres:
		return c.postgresDSN(), nil
	case styleSQLite:
		return c.sqliteDSN(), nil
	case styleSQLServer:
		return c.sqlServerDSN(), nil
	}
	return "", errorf("dbx: driver %q has no known DSN syntax; set DBConfig.DSN to supply the connection string yourself", c.Driver)
}

// mysqlDSN writes the go-sql-driver/mysql form:
//
//	[username[:password]@][protocol[(address)]]/dbname[?param1=value1&…&paramN=valueN]
func (c DBConfig) mysqlDSN() string {
	var b strings.Builder

	// The credentials block is optional and includes its own "@", so it is
	// written as one unit. QueryEscape is what the driver documents for
	// usernames and passwords that hold "@", ":" or "/".
	if c.Username != "" || c.Password != "" {
		b.WriteString(url.QueryEscape(c.Username))
		if c.Password != "" {
			b.WriteByte(':')
			b.WriteString(url.QueryEscape(c.Password))
		}
		b.WriteByte('@')
	}

	// The protocol block is optional too; leaving it out makes the driver use
	// its compiled-in default (typically the local unix socket), so it is
	// written only when an address was actually configured.
	if c.Host != "" || c.Port != 0 {
		network := "tcp"
		address := c.Host
		if strings.HasPrefix(c.Host, "/") {
			// An absolute path is a unix socket, not a host to resolve.
			network = "unix"
		} else {
			if address == "" {
				address = "localhost"
			}
			address += ":" + strconv.Itoa(c.portOr(styleMySQL))
		}
		b.WriteString(network)
		b.WriteByte('(')
		b.WriteString(address)
		b.WriteByte(')')
	}

	b.WriteByte('/')
	b.WriteString(c.DBName)
	c.appendQueryParams(&b)
	return b.String()
}

// postgresDSN writes the keyword/value form that lib/pq and pgx both parse:
//
//	host=… port=… user=… password=… dbname=… [key=value …]
//
// Every value is single-quoted, because lib/pq treats a quoted value as
// literal text and doubles embedded quotes, which is the only way to carry a
// password with a space in it.
func (c DBConfig) postgresDSN() string {
	var parts []string
	add := func(key, value string) {
		if value != "" {
			parts = append(parts, key+"="+quoteKeywordValue(value))
		}
	}
	add("host", c.Host)
	if c.Port != 0 {
		parts = append(parts, "port="+strconv.Itoa(c.Port))
	}
	add("user", c.Username)
	add("password", c.Password)
	add("dbname", c.DBName)

	for _, key := range sortedKeys(c.Params) {
		parts = append(parts, key+"="+quoteKeywordValue(c.Params[key]))
	}
	return strings.Join(parts, " ")
}

// sqliteDSN writes the file-path form the SQLite drivers take, where the
// configured DBName is the path and the parameters become a query.
func (c DBConfig) sqliteDSN() string {
	var b strings.Builder

	path := c.DBName
	if path == "" {
		// The in-memory database is the one target that needs no path.
		path = ":memory:"
	}
	b.WriteString(path)
	c.appendQueryParams(&b)
	return b.String()
}

// sqlServerDSN writes the URL form go-mssqldb expects:
//
//	sqlserver://user:pass@host:port?database=dbname&param=value
//
// The driver accepts both this URL form and the older ADO-style key=value
// string; the URL form is used here because it percent-encodes credentials and
// parameters without the quoting a key=value string needs. An empty DBName
// leaves the database to the server default; an empty Host becomes localhost.
func (c DBConfig) sqlServerDSN() string {
	var b strings.Builder

	b.WriteString("sqlserver://")
	if c.Username != "" || c.Password != "" {
		b.WriteString(url.QueryEscape(c.Username))
		if c.Password != "" {
			b.WriteByte(':')
			b.WriteString(url.QueryEscape(c.Password))
		}
		b.WriteByte('@')
	}

	host := c.Host
	if host == "" {
		host = "localhost"
	}
	b.WriteString(host)
	if c.Port != 0 {
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(c.Port))
	}

	var params []string
	if c.DBName != "" {
		params = append(params, "database="+url.QueryEscape(c.DBName))
	}
	for _, key := range sortedKeys(c.Params) {
		params = append(params, url.QueryEscape(key)+"="+url.QueryEscape(c.Params[key]))
	}
	if len(params) > 0 {
		b.WriteByte('?')
		b.WriteString(strings.Join(params, "&"))
	}

	return b.String()
}

// portOr returns the configured port, or the driver's default when none was
// given.
func (c DBConfig) portOr(style dsnStyle) int {
	if c.Port != 0 {
		return c.Port
	}
	n, _ := strconv.Atoi(style.defaultPort())
	return n
}

// appendQueryParams writes the parameters as a URL query, sorted by key so the
// same configuration always produces the same string.
func (c DBConfig) appendQueryParams(b *strings.Builder) {
	if len(c.Params) == 0 {
		return
	}
	b.WriteByte('?')
	for i, key := range sortedKeys(c.Params) {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(url.QueryEscape(key))
		b.WriteByte('=')
		b.WriteString(url.QueryEscape(c.Params[key]))
	}
}

// quoteKeywordValue wraps a PostgreSQL DSN value in single quotes, doubling any
// quote inside it.
func quoteKeywordValue(v string) string {
	return "'" + strings.ReplaceAll(v, "'", "''") + "'"
}

// sortedKeys returns the map keys in order, so a composed DSN is stable.
func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// dsn validates cfg and resolves the data source name to open with. It is the
// single gate Configure runs a configuration through, so a typo surfaces at
// startup rather than on the first query of the affected database.
//
// A configuration that brings its own Open needs neither a driver nor an
// address, because Open builds the connection itself. Whatever can still
// be resolved is passed through, so an Open that only wants to adjust the
// standard path can work from it.
func (c DBConfig) dsn() (string, error) {
	if c.Open != nil {
		if c.DSN == "" && c.Host == "" && c.Port == 0 && c.Username == "" && c.DBName == "" {
			// No target was named, so there is nothing to pass on. Open
			// sees the driver name and an empty data source name.
			return "", nil
		}
		dsn, err := c.BuildDSN()
		if err != nil {
			// The driver syntax is unknown to this package, but Open may
			// well know it. Pass the driver name and leave the data source
			// name empty; Open decides what to do.
			return "", nil
		}
		return dsn, nil
	}
	if c.Driver == "" {
		return "", errorf("a driver name is required")
	}
	if c.DSN == "" && c.Host == "" && c.Port == 0 && c.Username == "" && c.DBName == "" {
		return "", errorf("neither dsn nor an address (host, port, username, database) is set")
	}
	return c.BuildDSN()
}

// dbEntry is one registered name. The resolved data source name is stored so
// the open path does not repeat the work, and the mutex guards lazy opening:
// sql.Open is deliberately not run under the registry lock, so configuring or
// listing other databases never waits for a slow driver.
type dbEntry struct {
	cfg DBConfig
	dsn string

	// opened publishes the pooled handle once it exists, so the common case —
	// asking for a database that is already open — costs one atomic load and
	// takes no lock at all. It holds a *dbHandle rather than a bare *sql.DB
	// because an atomic.Value cannot store nil, and "closed" has to be
	// distinguishable from "open".
	opened atomic.Value

	// mu guards the open and close transitions. It is taken once per
	// database, not once per lookup.
	mu sync.Mutex

	// db is the handle the entry owns, nil until the first open and nil again
	// after a close.
	db *sql.DB

	// closed records that the entry has been closed for good, which happens
	// when Configure replaces it or Drop removes it. A reader that loaded the
	// entry just before the swap can still reach open, and without this it
	// would reopen a handle nobody owns.
	closed bool
}

// errReplaced reports that an entry was closed — replaced by Configure or
// removed by Drop — while a caller was on its way to it. It never reaches a
// caller of Use, which retries against the current registry instead: the name
// is usually still configured, so saying so would be wrong.
var errReplaced = errors.New("the registered database was replaced")

// dbHandle is what an opened entry publishes. The wrapper exists only because
// an atomic.Value cannot hold a nil interface: an entry that has been closed
// publishes an empty handle, which the fast path reads as "not open".
type dbHandle struct {
	db *sql.DB
}

// dbRegistry holds the configured databases.
//
// The entry map is published as an immutable snapshot: a writer copies the map,
// changes the copy and publishes it, and a reader loads the published map and
// reads it without taking a lock. Reads are the hot path — every Use call — and
// writes are startup work, so the copy is paid where it is cheap.
type dbRegistry struct {
	// mu serialises the writers, which are the only ones that touch the map
	// itself.
	mu sync.Mutex

	// snapshot holds the current map[string]*dbEntry. A map is never written
	// to after it is published, which is what lets a reader range over it
	// with no lock at all.
	snapshot atomic.Value
}

// entries returns the published map, which the caller must not modify. It is
// nil until the first Configure, and every read of a nil map is empty.
func (r *dbRegistry) entries() map[string]*dbEntry {
	m, _ := r.snapshot.Load().(map[string]*dbEntry)
	return m
}

// put publishes a copy of the map with name set to e and returns the entry it
// replaced, if any. The returned entry is no longer reachable through the
// registry, so the caller owns closing it.
func (r *dbRegistry) put(name string, e *dbEntry) *dbEntry {
	r.mu.Lock()
	defer r.mu.Unlock()

	old := r.entries()
	next := make(map[string]*dbEntry, len(old)+1)
	for k, v := range old {
		next[k] = v
	}
	prev := old[name]
	next[name] = e
	r.snapshot.Store(next)
	return prev
}

// remove publishes a copy of the map without name and returns the entry it
// removed, if any. The caller owns closing it.
func (r *dbRegistry) remove(name string) *dbEntry {
	r.mu.Lock()
	defer r.mu.Unlock()

	old := r.entries()
	prev, ok := old[name]
	if !ok {
		return nil
	}
	next := make(map[string]*dbEntry, len(old))
	for k, v := range old {
		if k != name {
			next[k] = v
		}
	}
	r.snapshot.Store(next)
	return prev
}

// registry is the package-wide set of configured databases.
var registry = &dbRegistry{}

// Configure registers the configuration for a database under name. It does not
// connect: sql.Open runs on the first Use, so a program can declare every
// database it might touch at startup and still pay only for the ones it uses.
//
// The configuration is validated here, which catches a bad driver name or an
// empty target at startup. Reading it from a file is the intended use:
//
//	type appConfig struct {
//	    Databases map[string]dbx.DBConfig `toml:"database"`
//	}
//
//	for name, cfg := range loaded.Databases {
//	    if err := dbx.Configure(name, cfg); err != nil {
//	        return err
//	    }
//	}
//
// Reconfiguring an existing name replaces its configuration and closes the
// connection opened from the old one; the next Use reopens. Configure returns
// ErrInvalidConfig for an empty name or a configuration that cannot be turned
// into a data source name.
//
// A configuration that brings its own Open is exempt from the data source name
// check: Open supplies the handle, so no driver or address is required.
func Configure(name string, cfg DBConfig) error {
	if name == "" {
		return errorf("%w: the database name is empty", ErrInvalidConfig)
	}
	dsn, err := cfg.dsn()
	if err != nil {
		return errorf("%w: database %q: %v", ErrInvalidConfig, name, err)
	}

	e := &dbEntry{cfg: cfg, dsn: dsn}

	old := registry.put(name, e)

	// The close runs outside the lock: it may block on draining connections,
	// and nothing reading the registry needs it to finish first.
	if old != nil {
		old.close()
	}
	return nil
}

// Use returns the *sql.DB registered under name, opening it on first call.
// Every later call returns the same value, so the pool is shared process-wide:
//
//	db, err := dbx.Use("main")
//	if err != nil {
//	    return err
//	}
//	err = UserModel.GetContext(ctx, db, &u, "42", "")
//
// The returned handle is owned by the registry. Do not Close it; call Drop to
// release it. Use reports ErrNotConfigured for an unknown name, and wraps the
// driver error if opening fails.
//
// Resolving a name takes no lock: the entry map is read from an atomic
// snapshot and an already-open handle is read the same way, which is what makes
// Use cheap enough to call on every request.
func Use(name string) (*sql.DB, error) {
	for {
		e := registry.entries()[name]
		if e == nil {
			return nil, errorf("%w: %q", ErrNotConfigured, name)
		}

		db, err := e.open(name)
		if errors.Is(err, errReplaced) {
			// The entry was replaced or dropped between the lookup and
			// the open, so read the registry again: the name is either
			// configured under a new entry now, or not configured.
			continue
		}
		return db, err
	}
}

// Drop closes the connection registered under name and forgets its
// configuration, reversing Configure. A later Use for that name reports
// ErrNotConfigured.
//
// Queries already running against a handle obtained from Use are not cancelled,
// but they will fail once the pool is closed, so Drop belongs in teardown, not
// in request handling. It reports ErrNotConfigured for an unknown name.
func Drop(name string) error {
	e := registry.remove(name)
	if e == nil {
		return errorf("%w: %q", ErrNotConfigured, name)
	}
	e.close()
	return nil
}

// List returns the names of the configured databases in sorted order. It
// reports configured names whether or not they have been opened yet, so it is
// safe to call before any Use.
func List() []string {
	entries := registry.entries()
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}

	sort.Strings(names)
	return names
}

// Open turns the configuration into a live handle, without going through the
// registry. It is the one-shot form of Configure plus Use, for a program that
// owns one database and has no use for a named pool.
//
// The handle belongs to the caller, which must Close it; Open never caches it,
// so each call builds a fresh pool.
//
//	db, err := dbx.Open(cfg)
//	if err != nil {
//	    return err
//	}
//	defer db.Close()
//
// Open reports ErrInvalidConfig when cfg cannot name a database, and wraps the
// driver or open error otherwise.
func Open(cfg DBConfig) (*sql.DB, error) {
	dsn, err := cfg.dsn()
	if err != nil {
		return nil, errorf("%w: %v", ErrInvalidConfig, err)
	}
	return cfg.openWith(dsn)
}

// open returns the pooled handle, opening it on first call.
//
// The already-open case is answered by an atomic load and takes no lock, which
// is what makes a Use call cheap enough to sit in a hot path. Only the first
// caller of a name — and any caller racing it — reaches the mutex, where the
// handle is built once and then published.
//
// It reports errReplaced if the entry was closed while the caller was getting
// here, which is the caller's cue to look the name up again.
func (e *dbEntry) open(name string) (*sql.DB, error) {
	if h, _ := e.opened.Load().(*dbHandle); h != nil && h.db != nil {
		return h.db, nil
	}

	e.mu.Lock()
	defer e.mu.Unlock()

	// The entry was replaced or dropped while this caller was on its way
	// here. Reopening would build a handle no one owns.
	if e.closed {
		return nil, errReplaced
	}

	// Rechecked under the lock: another goroutine may have opened it while
	// this one waited.
	if e.db != nil {
		e.opened.Store(&dbHandle{db: e.db})
		return e.db, nil
	}

	db, err := e.cfg.openWith(e.dsn)
	if err != nil {
		// Leave e.db nil so a later Use can retry rather than caching a
		// permanently broken handle.
		return nil, errorf("dbx: open database %q: %w", name, err)
	}

	e.db = db
	e.opened.Store(&dbHandle{db: db})
	return db, nil
}

// openWith opens an already-resolved data source name and returns the pooled
// handle. It is shared by the registry's lazy open and DBConfig.Open so both
// behave the same.
//
// The dsn argument is the resolved data source name; it is empty when the
// configuration could not produce one, which only happens when the config
// brings its own Open.
func (c DBConfig) openWith(dsn string) (*sql.DB, error) {
	var (
		db  *sql.DB
		err error
	)
	if c.Open != nil {
		db, err = c.Open(c.Driver, dsn)
		if err != nil {
			return nil, errorf("custom open: %w", err)
		}
	} else {
		db, err = sql.Open(c.Driver, dsn)
		if err != nil {
			return nil, errorf("open with driver %q: %w", c.Driver, err)
		}
	}

	c.applyPool(db)
	return db, nil
}

// applyPool applies the pool settings to db. A zero value leaves the
// corresponding database/sql default untouched.
func (c DBConfig) applyPool(db *sql.DB) {
	if c.MaxOpenConns > 0 {
		db.SetMaxOpenConns(c.MaxOpenConns)
	}
	if c.MaxIdleConns > 0 {
		db.SetMaxIdleConns(c.MaxIdleConns)
	}
	// The two lifetimes are configured in seconds; database/sql wants a
	// time.Duration.
	if c.ConnMaxLifetime > 0 {
		db.SetConnMaxLifetime(time.Duration(c.ConnMaxLifetime) * time.Second)
	}
	if c.ConnMaxIdleTime > 0 {
		db.SetConnMaxIdleTime(time.Duration(c.ConnMaxIdleTime) * time.Second)
	}
}

// close closes the pooled handle if one was opened and marks the entry as
// needing to reopen. It is safe to call more than once.
func (e *dbEntry) close() {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.db != nil {
		e.db.Close()
		e.db = nil
	}
	e.closed = true
	// The published handle is closed now, so it must not be handed out
	// again. An atomic.Value cannot be cleared, so an empty handle stands
	// for "not open" and sends the next lookup back through the mutex.
	e.opened.Store(&dbHandle{})
}
