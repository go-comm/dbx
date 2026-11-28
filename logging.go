package dbx

import (
	"io"
	"log"
	"os"
	"sync/atomic"
	"time"
)

// SQLLoggerFunc is the callback signature for SQL logging.
//
// query is the SQL statement as sent to the driver. args are the actual
// parameter values. duration measures the whole operation — for a read that
// includes row scanning, not just the round-trip to the driver — and err is
// the final error the method returns (nil on success), including any scan-time
// failure.
//
// ErrNoRows is reported through err like any other outcome: a "not found" is
// not a driver fault, so a caller that only wants real problems can skip it.
type SQLLoggerFunc func(query string, args []interface{}, duration time.Duration, err error)

// logger holds the installed SQLLoggerFunc as a typed value in an atomic.Value,
// so reading it needs no mutex: a load is a single lock-free atomic load and
// does not make every goroutine write a shared counter the way RWMutex.RLock
// does. The zero state (nothing stored yet) type-asserts to a nil func, which
// the code below treats exactly like SetLogger(nil).
//
// Every Store passes the same SQLLoggerFunc type, satisfying atomic.Value's
// single-concrete-type requirement; a typed nil (SetLogger(nil)) is storable
// and never trips the "store of nil value" panic because the interface itself
// still carries a type.
var logger atomic.Value

// SetLogger installs the package-wide SQL logger. Pass nil to disable logging;
// while no logger is installed every helper below is a no-op that costs one
// atomic load, and no statement is even timed (startTimer skips time.Now()).
//
// The callback runs synchronously after each completed statement, including
// failed ones, so it should be cheap (or hand off to an async logger):
//
//	dbx.SetLogger(func(query string, args []interface{}, d time.Duration, err error) {
//	    slog.Info("SQL", "query", query, "args", args, "duration", d, "err", err)
//	})
//
// Set it during program init: statements run through the logger installed at
// execution time, so toggling it mid-flight is allowed but statements already
// in progress report through the logger they started with.
func SetLogger(f SQLLoggerFunc) {
	logger.Store(f)
}

// StdLogger returns a SQLLoggerFunc that writes each statement to w using the
// standard library log package. Pass nil for standard error (the default).
//
//	dbx.SetLogger(dbx.StdLogger(os.Stderr))  // or just StdLogger(nil)
//
// Output format (one line per statement):
//
//	2024/01/01 12:00:00 SQL SELECT id FROM t WHERE id=? args=[1] 3.214ms err=<nil>
func StdLogger(w io.Writer) SQLLoggerFunc {
	if w == nil {
		w = os.Stderr
	}
	lg := log.New(w, "SQL ", log.LstdFlags)
	return func(query string, args []interface{}, d time.Duration, err error) {
		errStr := "<nil>"
		if err != nil {
			errStr = err.Error()
		}
		lg.Printf("%s args=%v %v err=%s", query, args, d, errStr)
	}
}

// sqlTimer snapshots the installed logger and the statement start time.
//
// It exists so a statement pays for logging exactly once: startTimer does a
// single atomic load, and only records time.Now() when a logger is actually
// installed — so with logging off there is neither a mutex read nor a clock
// read on the hot path. It is a value type; finish is safe to defer through a
// closure because it only reads its own fields.
type sqlTimer struct {
	log   SQLLoggerFunc
	start time.Time
}

// startTimer loads the logger and records the statement start time in one
// step. When no logger is installed it returns the zero timer, whose finish is
// a no-op.
func startTimer() sqlTimer {
	f, _ := logger.Load().(SQLLoggerFunc)
	if f == nil {
		return sqlTimer{}
	}
	return sqlTimer{log: f, start: time.Now()}
}

// finish reports the statement to the logger captured at start.
//
// It is the single logging entry point: each query method captures startTimer()
// once its statement is built and calls finish via defer on the named error
// return, so duration spans query and scan and err is the value the caller
// actually sees. Keeping the wrapper here (rather than wrapping the DB
// interface) is what lets read paths log their scan errors and total latency —
// a *sql.Rows returned by QueryContext has not been consumed yet, so an
// interface-level wrapper could only ever observe the un-sampled round-trip.
//
// A nil logger on the timer (logging disabled, or disabled again since the
// statement started) makes this a no-op.
func (t sqlTimer) finish(query string, args []interface{}, err error) {
	if t.log == nil {
		return
	}
	t.log(query, args, time.Since(t.start), err)
}
