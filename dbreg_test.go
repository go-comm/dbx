package dbx

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

// regDriver is a minimal driver used to observe when a pooled connection is
// actually established. The standard library opens a connection lazily, so the
// counter tells apart "the registry built a handle" from "the server was
// contacted".
type regDriver struct {
	mu    sync.Mutex
	opens map[string]int
}

func (d *regDriver) Open(dsn string) (driver.Conn, error) {
	d.mu.Lock()
	if d.opens == nil {
		d.opens = map[string]int{}
	}
	d.opens[dsn]++
	d.mu.Unlock()
	return &regConn{}, nil
}

func (d *regDriver) openCount(dsn string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.opens[dsn]
}

type regConn struct{}

func (c *regConn) Prepare(query string) (driver.Stmt, error) {
	return nil, errors.New("dbxreg: prepare is not supported")
}
func (c *regConn) Close() error { return nil }
func (c *regConn) Begin() (driver.Tx, error) {
	return nil, errors.New("dbxreg: transactions are not supported")
}
func (c *regConn) Ping(ctx context.Context) error {
	return nil
}

var regDrv = &regDriver{}

func init() {
	sql.Register("dbxreg", regDrv)
}

// swapRegistry replaces the published entry map and returns the previous one.
// Tests use it to start from a known state without disturbing the registry's
// own locking.
func swapRegistry(entries map[string]*dbEntry) map[string]*dbEntry {
	registry.mu.Lock()
	defer registry.mu.Unlock()

	prev := registry.entries()
	registry.snapshot.Store(entries)
	return prev
}

// resetRegistry swaps in an empty registry for the duration of the test and
// restores the previous one afterwards, so the tests in this file cannot leak
// state into each other. Connections opened during the test are closed.
func resetRegistry(t *testing.T) {
	t.Helper()

	prev := swapRegistry(map[string]*dbEntry{})
	t.Cleanup(func() {
		for _, e := range swapRegistry(prev) {
			e.close()
		}
	})
}

// newFakeDSN registers a fake database state and returns its DSN, so the
// registry can open it through the "dbxfake" driver like any other database.
func newFakeDSN(t *testing.T) (string, *fakeState) {
	t.Helper()
	fakesMu.Lock()
	fakeSeq++
	dsn := "fake-reg-" + itoa(fakeSeq)
	st := &fakeState{Affected: 1}
	fakes[dsn] = st
	fakesMu.Unlock()
	return dsn, st
}

// TestConfigure_InvalidConfig rejects a configuration that cannot possibly
// open a database.
func TestConfigure_InvalidConfig(t *testing.T) {
	resetRegistry(t)

	cases := []struct {
		label string
		db    string
		cfg   DBConfig
	}{
		{"empty name", "", DBConfig{Driver: "dbxreg", DSN: "d"}},
		{"empty driver", "main", DBConfig{DSN: "d"}},
		{"empty dsn", "main", DBConfig{Driver: "dbxreg"}},
	}
	for _, c := range cases {
		if err := Configure(c.db, c.cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("Configure(%q) error = %v, want ErrInvalidConfig (%s)", c.db, err, c.label)
		}
	}
}

// TestConfigure_DoesNotOpen checks that registering a database does not touch
// the driver: the configuration is stored, the connection is not built.
func TestConfigure_DoesNotOpen(t *testing.T) {
	resetRegistry(t)

	if err := Configure("main", DBConfig{Driver: "dbxreg", DSN: "lazy"}); err != nil {
		t.Fatalf("Configure error: %v", err)
	}

	e := registry.entries()["main"]
	if e == nil {
		t.Fatal("Configure did not store the entry")
	}
	if e.db != nil {
		t.Error("Configure opened a connection, want the open deferred to Use")
	}
	if n := regDrv.openCount("lazy"); n != 0 {
		t.Errorf("driver opened %d connection(s) during Configure, want 0", n)
	}
}

// TestUse_OpensOnce checks that the first Use builds the handle and later
// calls reuse it instead of opening a second pool.
func TestUse_OpensOnce(t *testing.T) {
	resetRegistry(t)

	if err := Configure("main", DBConfig{Driver: "dbxreg", DSN: "once"}); err != nil {
		t.Fatalf("Configure error: %v", err)
	}

	db1, err := Use("main")
	if err != nil {
		t.Fatalf("Use error: %v", err)
	}
	db2, err := Use("main")
	if err != nil {
		t.Fatalf("second Use error: %v", err)
	}
	if db1 != db2 {
		t.Error("Use returned two different handles, want the same pooled one")
	}

	// The handle exists, but the standard library has not contacted the
	// server yet; only a real query does that.
	if n := regDrv.openCount("once"); n != 0 {
		t.Errorf("driver opened %d connection(s) before any query, want 0", n)
	}
	if err := db1.Ping(); err != nil {
		t.Fatalf("Ping error: %v", err)
	}
	if n := regDrv.openCount("once"); n != 1 {
		t.Errorf("driver opened %d connection(s) after Ping, want 1", n)
	}
}

// TestUse_NotConfigured reports an unknown name with a sentinel error, so a
// caller can test for it with errors.Is.
func TestUse_NotConfigured(t *testing.T) {
	resetRegistry(t)

	db, err := Use("missing")
	if !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Use error = %v, want ErrNotConfigured", err)
	}
	if db != nil {
		t.Error("Use returned a handle for an unknown name, want nil")
	}
}

// TestUse_UnknownDriver wraps the driver error, so the cause survives.
func TestUse_UnknownDriver(t *testing.T) {
	resetRegistry(t)

	if err := Configure("bad", DBConfig{Driver: "no-such-driver", DSN: "d"}); err != nil {
		t.Fatalf("Configure error: %v", err)
	}
	db, err := Use("bad")
	if err == nil {
		t.Fatal("Use succeeded with an unregistered driver, want an error")
	}
	if db != nil {
		t.Error("Use returned a handle after a failed open, want nil")
	}
}

// TestUse_RetriesAfterFailedOpen checks that a failed Open is not cached: the
// next Use tries again instead of handing out a permanently broken handle.
func TestUse_RetriesAfterFailedOpen(t *testing.T) {
	resetRegistry(t)

	if err := Configure("bad", DBConfig{Driver: "no-such-driver", DSN: "d"}); err != nil {
		t.Fatalf("Configure error: %v", err)
	}
	if _, err := Use("bad"); err == nil {
		t.Fatal("expected an error for an unregistered driver")
	}

	e := registry.entries()["bad"]
	if e == nil {
		t.Fatal("the entry disappeared after a failed open")
	}
	if e.db != nil {
		t.Error("a failed open was cached, want the entry left unopened")
	}
}

// TestUse_AppliesPoolSettings checks that the pool limits reach the handle.
func TestUse_AppliesPoolSettings(t *testing.T) {
	resetRegistry(t)

	cfg := DBConfig{
		Driver:          "dbxreg",
		DSN:             "pool",
		MaxOpenConns:    7,
		MaxIdleConns:    3,
		ConnMaxLifetime: 60, // seconds
		ConnMaxIdleTime: 30, // seconds
	}
	if err := Configure("pooled", cfg); err != nil {
		t.Fatalf("Configure error: %v", err)
	}
	db, err := Use("pooled")
	if err != nil {
		t.Fatalf("Use error: %v", err)
	}
	if got := db.Stats().MaxOpenConnections; got != 7 {
		t.Errorf("MaxOpenConnections = %d, want 7", got)
	}
}

// TestDrop_Removes checks that Drop forgets the name and closes the pool, so
// the name is unknown afterwards.
func TestDrop_Removes(t *testing.T) {
	resetRegistry(t)

	if err := Configure("main", DBConfig{Driver: "dbxreg", DSN: "drop"}); err != nil {
		t.Fatalf("Configure error: %v", err)
	}
	db, err := Use("main")
	if err != nil {
		t.Fatalf("Use error: %v", err)
	}

	if err := Drop("main"); err != nil {
		t.Fatalf("Drop error: %v", err)
	}
	if _, err := Use("main"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Use after Drop error = %v, want ErrNotConfigured", err)
	}
	if err := db.Ping(); err == nil {
		t.Error("the handle still works after Drop, want it closed")
	}
}

// TestDrop_NotConfigured reports an unknown name with a sentinel error.
func TestDrop_NotConfigured(t *testing.T) {
	resetRegistry(t)

	if err := Drop("missing"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("Drop error = %v, want ErrNotConfigured", err)
	}
}

// TestConfigure_Reconfigure checks that a second Configure for the same name
// replaces the configuration and closes the connection built from the old one.
func TestConfigure_Reconfigure(t *testing.T) {
	resetRegistry(t)

	if err := Configure("main", DBConfig{Driver: "dbxreg", DSN: "old"}); err != nil {
		t.Fatalf("Configure error: %v", err)
	}
	old, err := Use("main")
	if err != nil {
		t.Fatalf("Use error: %v", err)
	}

	if err := Configure("main", DBConfig{Driver: "dbxreg", DSN: "new"}); err != nil {
		t.Fatalf("second Configure error: %v", err)
	}
	if err := old.Ping(); err == nil {
		t.Error("the old handle still works after reconfiguration, want it closed")
	}

	fresh, err := Use("main")
	if err != nil {
		t.Fatalf("Use after reconfigure error: %v", err)
	}
	if fresh == old {
		t.Error("Use returned the closed handle after reconfiguration, want a new one")
	}
	if err := fresh.Ping(); err != nil {
		t.Fatalf("Ping error: %v", err)
	}
	if n := regDrv.openCount("new"); n != 1 {
		t.Errorf("driver opened %d connection(s) for the new dsn, want 1", n)
	}
}

// TestList checks that the configured names are reported in sorted order,
// including names that were never opened.
func TestList(t *testing.T) {
	resetRegistry(t)

	for _, name := range []string{"report", "main", "archive"} {
		if err := Configure(name, DBConfig{Driver: "dbxreg", DSN: name}); err != nil {
			t.Fatalf("Configure(%q) error: %v", name, err)
		}
	}
	if _, err := Use("main"); err != nil {
		t.Fatalf("Use error: %v", err)
	}

	got := List()
	want := []string{"archive", "main", "report"}
	if len(got) != len(want) {
		t.Fatalf("List = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("List = %v, want %v", got, want)
		}
	}
}

// TestUse_Concurrent checks that racing Use calls produce exactly one handle
// and one pooled connection.
func TestUse_Concurrent(t *testing.T) {
	resetRegistry(t)

	if err := Configure("main", DBConfig{Driver: "dbxreg", DSN: "race"}); err != nil {
		t.Fatalf("Configure error: %v", err)
	}

	const n = 16
	var wg sync.WaitGroup
	handles := make([]*sql.DB, n)
	errs := make([]error, n)
	wg.Add(n)
	for i := 0; i < n; i++ {
		go func(i int) {
			defer wg.Done()
			handles[i], errs[i] = Use("main")
		}(i)
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("Use error in goroutine %d: %v", i, err)
		}
	}
	for i := 1; i < n; i++ {
		if handles[i] != handles[0] {
			t.Fatalf("goroutine %d got a different handle, want one shared pool", i)
		}
	}
	if err := handles[0].Ping(); err != nil {
		t.Fatalf("Ping error: %v", err)
	}
	if got := regDrv.openCount("race"); got != 1 {
		t.Errorf("driver opened %d connection(s), want 1", got)
	}
}

// TestRegistry_EndToEnd drives a model query through a handle taken from the
// registry, which is the way the registry is meant to be used.
func TestRegistry_EndToEnd(t *testing.T) {
	resetRegistry(t)

	dsn, st := newFakeDSN(t)
	st.Cols = []string{"id", "username"}
	st.Rows = [][]driver.Value{{int64(1), "bob"}}

	if err := Configure("main", DBConfig{Driver: "dbxfake", DSN: dsn}); err != nil {
		t.Fatalf("Configure error: %v", err)
	}
	db, err := Use("main")
	if err != nil {
		t.Fatalf("Use error: %v", err)
	}

	m := MustModel(new(userModel))
	var out []userInfo
	if err := m.ListContext(context.Background(), db, &out, "", ""); err != nil {
		t.Fatalf("ListContext error: %v", err)
	}
	if len(out) != 1 || out[0].Username != "bob" {
		t.Errorf("out = %+v, want one row for bob", out)
	}
}

// TestBuildDSN covers the per-driver data source names assembled from the
// addressing fields.
func TestBuildDSN(t *testing.T) {
	cases := []struct {
		label string
		cfg   DBConfig
		want  string
	}{
		{
			label: "mysql full",
			cfg:   DBConfig{Driver: "mysql", Host: "10.0.0.5", Port: 3307, Username: "app", Password: "s3cret", DBName: "orders"},
			want:  "app:s3cret@tcp(10.0.0.5:3307)/orders",
		},
		{
			label: "mysql default port",
			cfg:   DBConfig{Driver: "mysql", Host: "db", Username: "app", Password: "pw", DBName: "orders"},
			want:  "app:pw@tcp(db:3306)/orders",
		},
		{
			label: "mysql no credentials",
			cfg:   DBConfig{Driver: "mysql", Host: "127.0.0.1", Port: 3306, DBName: "orders"},
			want:  "tcp(127.0.0.1:3306)/orders",
		},
		{
			label: "mysql unix socket",
			cfg:   DBConfig{Driver: "mysql", Host: "/var/run/mysqld/mysqld.sock", Username: "root", DBName: "orders"},
			want:  "root@unix(/var/run/mysqld/mysqld.sock)/orders",
		},
		{
			label: "mysql database only",
			cfg:   DBConfig{Driver: "mysql", DBName: "orders"},
			want:  "/orders",
		},
		{
			label: "mysql escapes credentials",
			cfg:   DBConfig{Driver: "mysql", Host: "h", Username: "u@x", Password: "p:a/s", DBName: "d"},
			want:  "u%40x:p%3Aa%2Fs@tcp(h:3306)/d",
		},
		{
			label: "mysql params sorted",
			cfg:   DBConfig{Driver: "mysql", Host: "h", Username: "u", Password: "p", DBName: "d", Params: map[string]string{"parseTime": "true", "charset": "utf8mb4"}},
			want:  "u:p@tcp(h:3306)/d?charset=utf8mb4&parseTime=true",
		},
		{
			label: "postgres full",
			cfg:   DBConfig{Driver: "postgres", Host: "10.0.0.6", Port: 5433, Username: "app", Password: "s3cret", DBName: "orders", Params: map[string]string{"sslmode": "disable"}},
			want:  "host='10.0.0.6' port=5433 user='app' password='s3cret' dbname='orders' sslmode='disable'",
		},
		{
			label: "postgres omits empty fields",
			cfg:   DBConfig{Driver: "postgresql", Host: "db", Username: "app", DBName: "orders"},
			want:  "host='db' user='app' dbname='orders'",
		},
		{
			label: "pgx alias",
			cfg:   DBConfig{Driver: "pgx", Host: "db", DBName: "orders"},
			want:  "host='db' dbname='orders'",
		},
		{
			label: "postgres quotes specials",
			cfg:   DBConfig{Driver: "postgres", Host: "db", Username: "u", Password: "a b'c", DBName: "d"},
			want:  "host='db' user='u' password='a b''c' dbname='d'",
		},
		{
			label: "sqlite path",
			cfg:   DBConfig{Driver: "sqlite3", DBName: "/var/lib/app.db"},
			want:  "/var/lib/app.db",
		},
		{
			label: "sqlite memory default",
			cfg:   DBConfig{Driver: "sqlite3"},
			want:  ":memory:",
		},
		{
			label: "sqlite pragmas",
			cfg:   DBConfig{Driver: "sqlite3", DBName: "app.db", Params: map[string]string{"_journal_mode": "WAL"}},
			want:  "app.db?_journal_mode=WAL",
		},
		{
			label: "sqlserver full",
			cfg:   DBConfig{Driver: "sqlserver", Host: "10.0.0.7", Port: 1434, Username: "app", Password: "s3cret", DBName: "orders"},
			want:  "sqlserver://app:s3cret@10.0.0.7:1434?database=orders",
		},
		{
			label: "sqlserver default port and localhost",
			cfg:   DBConfig{Driver: "mssql", Username: "sa", Password: "pw", DBName: "d"},
			want:  "sqlserver://sa:pw@localhost?database=d",
		},
		{
			label: "sqlserver params sorted after database",
			cfg:   DBConfig{Driver: "sqlserver", Host: "h", Username: "u", Password: "p", DBName: "d", Params: map[string]string{"encrypt": "disable", "appname": "dbx"}},
			want:  "sqlserver://u:p@h?database=d&appname=dbx&encrypt=disable",
		},
		{
			label: "sqlserver escapes credentials",
			cfg:   DBConfig{Driver: "sqlserver", Host: "h", Username: "u@x", Password: "p:a/b", DBName: "d"},
			want:  "sqlserver://u%40x:p%3Aa%2Fb@h?database=d",
		},
		{
			label: "explicit dsn wins",
			cfg:   DBConfig{Driver: "mysql", DSN: "user@tcp(custom:1234)/db", Host: "ignored", DBName: "ignored"},
			want:  "user@tcp(custom:1234)/db",
		},
	}

	for _, c := range cases {
		got, err := c.cfg.BuildDSN()
		if err != nil {
			t.Errorf("%s: BuildDSN error = %v, want none", c.label, err)
			continue
		}
		if got != c.want {
			t.Errorf("%s: BuildDSN = %q, want %q", c.label, got, c.want)
		}
	}
}

// TestBuildDSN_UnknownDriver requires an explicit DSN for a driver whose syntax
// the package does not know, rather than guessing one.
func TestBuildDSN_UnknownDriver(t *testing.T) {
	if _, err := (DBConfig{Driver: "dbxreg", Host: "h", DBName: "d"}).BuildDSN(); err == nil {
		t.Fatal("BuildDSN succeeded for an unknown driver, want an error")
	}
	// With DSN set there is nothing to compose, so the driver is irrelevant.
	const raw = "custom://connection"
	got, err := (DBConfig{Driver: "dbxreg", DSN: raw}).BuildDSN()
	if err != nil || got != raw {
		t.Errorf("BuildDSN = %q, %v, want the raw DSN back", got, err)
	}
}

// TestConfigure_ResolvesDSN checks that Configure resolves the data source name
// once and stores it, so the open path repeats no work.
func TestConfigure_ResolvesDSN(t *testing.T) {
	resetRegistry(t)

	cfg := DBConfig{
		Driver:   "mysql",
		Host:     "10.0.0.5",
		Port:     3307,
		Username: "app",
		Password: "pw",
		DBName:   "orders",
	}
	if err := Configure("main", cfg); err != nil {
		t.Fatalf("Configure error: %v", err)
	}

	e := registry.entries()["main"]
	if e == nil {
		t.Fatal("Configure did not store the entry")
	}
	if want := "app:pw@tcp(10.0.0.5:3307)/orders"; e.dsn != want {
		t.Errorf("entry dsn = %q, want %q", e.dsn, want)
	}
}

// TestConfigure_RejectsEmptyTarget checks that a configuration naming no
// database at all fails at Configure, not on the first query.
func TestConfigure_RejectsEmptyTarget(t *testing.T) {
	resetRegistry(t)

	if err := Configure("main", DBConfig{Driver: "mysql"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("Configure error = %v, want ErrInvalidConfig", err)
	}
	// A driver the package cannot write a DSN for is rejected the same way,
	// unless an explicit DSN carries it.
	if err := Configure("main", DBConfig{Driver: "dbxreg", Host: "h"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("Configure error = %v, want ErrInvalidConfig", err)
	}
	if err := Configure("main", DBConfig{Driver: "dbxreg", Host: "h", DSN: "d"}); err != nil {
		t.Errorf("Configure with an explicit DSN error = %v, want none", err)
	}
}

// TestDBConfig_JSONRoundTrip proves the struct tags carry the configuration
// through a configuration file, which is what they exist for. encoding/json is
// used because it needs no third-party decoder.
func TestDBConfig_JSONRoundTrip(t *testing.T) {
	const src = `{
		"driver":   "mysql",
		"host":     "10.0.0.5",
		"port":     3307,
		"username": "app",
		"password": "s3cret",
		"dbname":   "orders",
		"params":   {"charset": "utf8mb4", "parseTime": "true"},
		"max_open_conns": 20,
		"max_idle_conns": 5,
		"conn_max_lifetime": 300
	}`

	var cfg DBConfig
	if err := json.Unmarshal([]byte(src), &cfg); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if cfg.Driver != "mysql" || cfg.Host != "10.0.0.5" || cfg.Port != 3307 {
		t.Errorf("decoded %+v, want the driver, host and port from the document", cfg)
	}
	if cfg.Username != "app" || cfg.Password != "s3cret" || cfg.DBName != "orders" {
		t.Errorf("decoded %+v, want the credentials and dbname from the document", cfg)
	}
	if cfg.Params["charset"] != "utf8mb4" || cfg.Params["parseTime"] != "true" {
		t.Errorf("params = %v, want charset and parseTime", cfg.Params)
	}
	if cfg.MaxOpenConns != 20 || cfg.MaxIdleConns != 5 {
		t.Errorf("pool limits = %d/%d, want 20/5", cfg.MaxOpenConns, cfg.MaxIdleConns)
	}
	if cfg.ConnMaxLifetime != 300 {
		t.Errorf("ConnMaxLifetime = %v, want 300", cfg.ConnMaxLifetime)
	}

	// The decoded configuration then yields the DSN a hand-written one would.
	want := "app:s3cret@tcp(10.0.0.5:3307)/orders?charset=utf8mb4&parseTime=true"
	got, err := cfg.BuildDSN()
	if err != nil || got != want {
		t.Errorf("BuildDSN = %q, %v, want %q", got, err, want)
	}
}

// customDriver counts the handles its Open produced, so a test can
// tell a bespoke open apart from the package's own sql.Open.
type customCounter struct {
	mu    sync.Mutex
	calls int
}

func (c *customCounter) bump() {
	c.mu.Lock()
	c.calls++
	c.mu.Unlock()
}

func (c *customCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// TestUse_OpenOnly checks that a configuration carrying an Open is
// registered without a driver or DSN, and that Use takes the handle from that
// function instead of calling sql.Open.
func TestUse_OpenOnly(t *testing.T) {
	resetRegistry(t)

	var counter customCounter
	cfg := DBConfig{
		MaxOpenConns: 4,
		Open: func(driver, dsn string) (*sql.DB, error) {
			counter.bump()
			return sql.Open("dbxreg", "custom-open")
		},
	}
	// No Driver and no DSN: an Open alone must satisfy Configure.
	if err := Configure("custom", cfg); err != nil {
		t.Fatalf("Configure with only an Open error = %v, want none", err)
	}

	db, err := Use("custom")
	if err != nil {
		t.Fatalf("Use error: %v", err)
	}
	defer db.Close()

	if n := counter.count(); n != 1 {
		t.Errorf("Open called %d time(s), want 1", n)
	}
	// The pool fields still apply to a handle the caller built.
	if got := db.Stats().MaxOpenConnections; got != 4 {
		t.Errorf("MaxOpenConnections = %d, want 4", got)
	}
	// The custom handle works like any other.
	if err := db.Ping(); err != nil {
		t.Fatalf("Ping error: %v", err)
	}
	if n := regDrv.openCount("custom-open"); n != 1 {
		t.Errorf("driver opened %d connection(s), want 1", n)
	}
}

// TestDBConfig_OpenReceivesResolved checks that an Open composes with the
// rest of the config: the driver name and the assembled data source name reach
// it, rather than the addressing fields being ignored.
func TestDBConfig_OpenReceivesResolved(t *testing.T) {
	resetRegistry(t)

	var gotDriver, gotDSN string
	cfg := DBConfig{
		Driver:   "mysql",
		Host:     "10.0.0.5",
		Port:     3307,
		Username: "app",
		Password: "pw",
		DBName:   "orders",
		Open: func(driver, dsn string) (*sql.DB, error) {
			gotDriver, gotDSN = driver, dsn
			return sql.Open("dbxreg", "via-open")
		},
	}
	if err := Configure("resolved", cfg); err != nil {
		t.Fatalf("Configure error: %v", err)
	}
	defer Drop("resolved")

	if _, err := Use("resolved"); err != nil {
		t.Fatalf("Use error: %v", err)
	}
	if gotDriver != "mysql" {
		t.Errorf("Open got driver %q, want %q", gotDriver, "mysql")
	}
	if want := "app:pw@tcp(10.0.0.5:3307)/orders"; gotDSN != want {
		t.Errorf("Open got dsn %q, want %q (the assembled one)", gotDSN, want)
	}
}

// TestDBConfig_OpenUnknownDriver checks that a driver this package cannot
// write a DSN for still reaches the Open, with an empty data source
// name for Open to fill in.
func TestDBConfig_OpenUnknownDriver(t *testing.T) {
	resetRegistry(t)

	var gotDriver, gotDSN string
	cfg := DBConfig{
		Driver: "custom-driver",
		Open: func(driver, dsn string) (*sql.DB, error) {
			gotDriver, gotDSN = driver, dsn
			return sql.Open("dbxreg", "via-open")
		},
	}
	if err := Configure("unknown", cfg); err != nil {
		t.Fatalf("Configure error: %v, want none for the Open", err)
	}
	defer Drop("unknown")

	if _, err := Use("unknown"); err != nil {
		t.Fatalf("Use error: %v", err)
	}
	if gotDriver != "custom-driver" {
		t.Errorf("Open got driver %q, want %q", gotDriver, "custom-driver")
	}
	if gotDSN != "" {
		t.Errorf("Open got dsn %q, want an empty string", gotDSN)
	}
}

// TestDBConfig_OpenNoTarget checks that a driver with no address
// reaches Open without a degenerate data source name.
func TestDBConfig_OpenNoTarget(t *testing.T) {
	resetRegistry(t)

	var gotDriver, gotDSN string
	cfg := DBConfig{
		Driver: "mysql",
		Open: func(driver, dsn string) (*sql.DB, error) {
			gotDriver, gotDSN = driver, dsn
			return sql.Open("dbxreg", "via-open")
		},
	}
	if err := Configure("notarget", cfg); err != nil {
		t.Fatalf("Configure error: %v, want none for the Open", err)
	}
	defer Drop("notarget")

	if _, err := Use("notarget"); err != nil {
		t.Fatalf("Use error: %v", err)
	}
	if gotDriver != "mysql" {
		t.Errorf("Open got driver %q, want %q", gotDriver, "mysql")
	}
	if gotDSN != "" {
		t.Errorf("Open got dsn %q, want an empty string", gotDSN)
	}
}

// TestUse_OpenRunsOnce checks the registry path runs the Open on
// the lazy open only, not on every Use.
func TestUse_OpenRunsOnce(t *testing.T) {
	resetRegistry(t)

	var counter customCounter
	cfg := DBConfig{
		Open: func(driver, dsn string) (*sql.DB, error) {
			counter.bump()
			return sql.Open("dbxreg", "hooked")
		},
	}
	if err := Configure("hk", cfg); err != nil {
		t.Fatalf("Configure error: %v", err)
	}
	for i := 0; i < 3; i++ {
		if _, err := Use("hk"); err != nil {
			t.Fatalf("Use %d error: %v", i, err)
		}
	}
	if n := counter.count(); n != 1 {
		t.Errorf("Open ran %d time(s), want 1", n)
	}
}

// TestDBConfig_OpenErrorAborts checks an Open that refuses the database stops
// Open and hands out nothing.
func TestDBConfig_OpenErrorAborts(t *testing.T) {
	wanted := errors.New("refused by open")
	cfg := DBConfig{
		Driver: "dbxreg",
		DSN:    "refuse",
		Open: func(driver, dsn string) (*sql.DB, error) {
			return nil, wanted
		},
	}
	db, err := Open(cfg)
	if err == nil {
		t.Fatal("Open succeeded despite a failing open")
	}
	if db != nil {
		t.Error("Open returned a handle after a failing open, want nil")
	}
	if !errors.Is(err, wanted) {
		t.Errorf("error = %v, want it to wrap %v", err, wanted)
	}
}

// deadConnector is a connector whose Connect always fails, standing in for a
// server that does not answer.
type deadConnector struct{}

func (deadConnector) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("server unreachable")
}
func (deadConnector) Driver() driver.Driver { return deadDriver{} }

type deadDriver struct{}

func (deadDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("server unreachable")
}

// TestDBConfig_OpenChecksConnection is the recommended shape of a checking open:
// Open pings what it built, releases it when the server does not answer,
// and the failure surfaces as Open failing rather than as a handle that
// breaks on the first query.
func TestDBConfig_OpenChecksConnection(t *testing.T) {
	var built *sql.DB
	cfg := DBConfig{
		Driver: "dbxreg",
		DSN:    "dead-server",
		Open: func(driver, dsn string) (*sql.DB, error) {
			db := sql.OpenDB(deadConnector{})
			built = db
			if err := db.Ping(); err != nil {
				db.Close()
				return nil, err
			}
			return db, nil
		},
	}

	db, err := Open(cfg)
	if err == nil {
		t.Fatal("Open succeeded against a server that never answers")
	}
	if db != nil {
		t.Error("Open returned a handle for a dead server, want nil")
	}
	if !strings.Contains(err.Error(), "server unreachable") {
		t.Errorf("error = %v, want it to report the unreachable server", err)
	}
	if built == nil {
		t.Fatal("Open never built a handle")
	}
	// A closed pool refuses new work, which is how we know Open
	// released what it built instead of leaking it.
	if err := built.Ping(); err == nil {
		t.Error("the handle Open built is still live, want it closed")
	}
}

// TestUse_OpenCheckAbortsUse checks the same open failure reaches a registry
// Use, and that the entry stays openable rather than caching the failure.
func TestUse_OpenCheckAbortsUse(t *testing.T) {
	resetRegistry(t)

	var attempts int
	cfg := DBConfig{
		Driver: "dbxreg",
		DSN:    "dead-server-reg",
		Open: func(driver, dsn string) (*sql.DB, error) {
			attempts++
			db := sql.OpenDB(deadConnector{})
			if err := db.Ping(); err != nil {
				db.Close()
				return nil, err
			}
			return db, nil
		},
	}
	if err := Configure("dead", cfg); err != nil {
		t.Fatalf("Configure error: %v", err)
	}

	for i := 0; i < 2; i++ {
		if db, err := Use("dead"); err == nil {
			db.Close()
			t.Fatalf("Use %d succeeded against a dead server", i)
		}
	}
	if attempts != 2 {
		t.Errorf("Open ran %d time(s), want 2 (a failed Open is not cached)", attempts)
	}
}

// TestDBConfig_OpenUnusableDriver checks that a driver whose syntax the
// package cannot write is still openable by an Open that knows it, while the
// same configuration without an Open stays rejected.
func TestDBConfig_OpenUnusableDriver(t *testing.T) {
	resetRegistry(t)

	// Without an Open the package has no way to name the target.
	if err := Configure("bespoke", DBConfig{Driver: "custom-driver"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("Configure error = %v, want ErrInvalidConfig", err)
	}

	var gotDriver, gotDSN string
	cfg := DBConfig{
		Driver: "custom-driver",
		Open: func(driver, dsn string) (*sql.DB, error) {
			gotDriver, gotDSN = driver, dsn
			return sql.Open("dbxreg", "bespoke-target")
		},
	}
	if err := Configure("bespoke", cfg); err != nil {
		t.Fatalf("Configure with an Open error = %v, want none", err)
	}
	defer Drop("bespoke")

	db, err := Use("bespoke")
	if err != nil {
		t.Fatalf("Use error: %v", err)
	}
	defer db.Close()
	if gotDriver != "custom-driver" {
		t.Errorf("Open got driver %q, want %q", gotDriver, "custom-driver")
	}
	if gotDSN != "" {
		t.Errorf("Open got dsn %q, want an empty string to fill in", gotDSN)
	}
}

// TestOpen_Standalone checks Open returns a live, usable handle without
// registering a name.
func TestOpen_Standalone(t *testing.T) {
	resetRegistry(t)

	db, err := Open(DBConfig{Driver: "dbxreg", DSN: "standalone"})
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		t.Fatalf("Ping error: %v", err)
	}
	// Open must not touch the registry.
	if names := List(); len(names) != 0 {
		t.Errorf("List = %v after Open, want no registered names", names)
	}
}

// TestOpen_StandaloneIsFresh checks each Open call builds its own pool, so a
// caller cannot mistake one handle for another.
func TestOpen_StandaloneIsFresh(t *testing.T) {
	cfg := DBConfig{Driver: "dbxreg", DSN: "fresh"}
	db1, err := Open(cfg)
	if err != nil {
		t.Fatalf("first Open error: %v", err)
	}
	defer db1.Close()
	db2, err := Open(cfg)
	if err != nil {
		t.Fatalf("second Open error: %v", err)
	}
	defer db2.Close()
	if db1 == db2 {
		t.Error("two Open calls returned the same handle, want independent pools")
	}
}

// TestOpen_InvalidConfig checks Open rejects a configuration that names no
// database, with the same sentinel Configure uses.
func TestOpen_InvalidConfig(t *testing.T) {
	if _, err := Open(DBConfig{Driver: "dbxreg"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("Open error = %v, want ErrInvalidConfig", err)
	}
	if _, err := Open(DBConfig{}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("Open error = %v, want ErrInvalidConfig", err)
	}
}

// TestOpen_PoolSettings checks the pool fields reach a handle opened outside
// the registry, and that the seconds-based lifetimes convert.
func TestOpen_PoolSettings(t *testing.T) {
	cfg := DBConfig{
		Driver:          "dbxreg",
		DSN:             "pool-solo",
		MaxOpenConns:    11,
		MaxIdleConns:    6,
		ConnMaxLifetime: 120,
		ConnMaxIdleTime: 30,
	}
	db, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open error: %v", err)
	}
	defer db.Close()
	if got := db.Stats().MaxOpenConnections; got != 11 {
		t.Errorf("MaxOpenConnections = %d, want 11", got)
	}
}

// TestDBConfig_OpenIsNotData checks the Open field is skipped by
// a configuration decoder, so an Open function cannot smuggle itself
// into a file format.
func TestDBConfig_OpenIsNotData(t *testing.T) {
	cfg := DBConfig{
		Driver: "mysql",
		Host:   "h",
		Open:   func(driver, dsn string) (*sql.DB, error) { return nil, nil },
	}
	out, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}
	// The func field carries json:"-", so its key never appears. The check
	// is for the quoted key rather than the bare word, which would also
	// match max_open_conns.
	const banned = `"Open":`
	if strings.Contains(string(out), banned) {
		t.Errorf("marshalled config contains %q, want the func fields skipped: %s", banned, out)
	}
	// The data fields still survive.
	for _, want := range []string{`"driver":"mysql"`, `"host":"h"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("marshalled config lacks %s: %s", want, out)
		}
	}

	// Decoding a document that has no such keys leaves them nil.
	var back DBConfig
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatalf("unmarshal error: %v", err)
	}
	if back.Open != nil {
		t.Error("decoded an Open function from JSON, want it nil")
	}
}
