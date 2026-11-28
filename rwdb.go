package dbx

import (
	"context"
	"database/sql"
	"sync/atomic"
)

// ReadWriteDB routes reads to a pool of read databases and writes to a single
// write database.
//
// It is built in one call and used like any other database:
//
//	db := dbx.ReadWrite(writeDB, read1, read2, read3)
//
//	err := UserModel.GetContext(ctx, db, &u, "", "id=?", 42)   // a read replica
//	_, err = UserModel.InsertContext(ctx, db, u)               // the write database
//	err = dbx.Transact(ctx, db, func(tx *sql.Tx) error { … }) // the write database
//
// The routing is by operation, not by inspection of the SQL:
//
//   - QueryContext and QueryRowContext go to one of the read databases,
//     picked round-robin.
//   - ExecContext goes to the write database.
//   - BeginTx goes to the write database, so a transaction — and everything
//     read or written inside it — stays on one database.
//
// The last point is what makes the value safe to hand to Transact: a
// transaction that began on a read database could not commit, and one that
// began on the write database but read from a read database would not see its
// own writes.
//
// # Where the routing is visible
//
// The value hides which database served a statement, so WriteDB stays
// reachable on purpose: for a statement the routing would place wrong. A
// SELECT … FOR UPDATE is a read, but it has to run where it can take a lock,
// and a read that must see what the caller just wrote has to run on the write
// database, because a read database may still be catching up.
//
//	var u User
//	err := dbx.QueryRowContext(ctx, db.WriteDB(), &u,
//	    "SELECT id FROM t_user WHERE id=? FOR UPDATE", 42)
//
// ReadDBs returns the read databases in the order they were given, for code
// that wants them individually.
//
// ReadDB returns the next read database in round-robin order, for code that
// wants to run a statement on a read database itself — a health check, or a
// query the routing would otherwise place on the write database.
//
// # Consistency
//
// A read served by a read database can be stale: the write that just
// committed may not have reached it yet. Nothing here hides that, and nothing
// here can remove it — it is a property of replication. Code that must read
// its own writes reads from the write database.
//
// With no read databases configured, reads go to the write database as well,
// which makes ReadWrite(w) a plain single-database handle.
//
// A *ReadWriteDB is safe for concurrent use.
type ReadWriteDB struct {
	write DB
	reads []DB

	// next is the round-robin cursor over reads. It is an atomic counter
	// rather than a mutex so that picking a reader does not serialise
	// concurrent reads against each other.
	next uint64
}

// ReadWrite returns a database that sends reads to the read databases and
// writes to writeDB.
//
// The read databases are used round-robin. Passing none makes every statement
// go to writeDB, so ReadWrite(w) is a plain single-database handle.
//
// The arguments are the DB interface, so *sql.DB, *sql.Conn and *sql.Tx all
// qualify, as does another *ReadWriteDB.
func ReadWrite(writeDB DB, readDBs ...DB) *ReadWriteDB {
	// Copy the slice so a later change to the caller's slice cannot alter the
	// pool underneath.
	reads := make([]DB, len(readDBs))
	copy(reads, readDBs)
	return &ReadWriteDB{write: writeDB, reads: reads}
}

// WriteDB returns the write database. Use it for a statement the routing would
// send to a read database but that must not run there — a locking read, or a
// read that has to see what the caller just wrote.
func (d *ReadWriteDB) WriteDB() DB {
	return d.write
}

// ReadDBs returns the read databases in the order they were given. The
// returned slice is a copy; the databases themselves are shared.
func (d *ReadWriteDB) ReadDBs() []DB {
	out := make([]DB, len(d.reads))
	copy(out, d.reads)
	return out
}

// QueryContext runs a query on one of the read databases, picked round-robin.
// With no read databases it runs on the write database.
func (d *ReadWriteDB) QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error) {
	return d.ReadDB().QueryContext(ctx, query, args...)
}

// QueryRowContext runs a query on one of the read databases, picked
// round-robin. With no read databases it runs on the write database.
func (d *ReadWriteDB) QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row {
	return d.ReadDB().QueryRowContext(ctx, query, args...)
}

// ExecContext runs a statement on the write database.
func (d *ReadWriteDB) ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	return d.write.ExecContext(ctx, query, args...)
}

// BeginTx starts a transaction on the write database.
//
// This is what makes the value usable with Transact: the transaction runs on
// one database, so it can read its own writes and it can commit.
func (d *ReadWriteDB) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	b, ok := d.write.(Beginer)
	if !ok {
		return nil, errorf("dbx: ReadWriteDB: the write database cannot begin a transaction")
	}
	return b.BeginTx(ctx, opts)
}

// ReadDB returns the next read database in round-robin order, falling back
// to the write database when none is configured.
//
// It is the same selection QueryContext and QueryRowContext make, exposed for
// code that needs to run a statement on a read database itself. Each call
// advances the round-robin cursor, so it also decides which database the
// next QueryContext goes to.
func (d *ReadWriteDB) ReadDB() DB {
	if len(d.reads) == 0 {
		return d.write
	}
	// The counter is incremented before the index is taken, so two concurrent
	// readers get different databases even when they race.
	i := atomic.AddUint64(&d.next, 1) - 1
	return d.reads[i%uint64(len(d.reads))]
}
