package dbx

import (
	encjson "encoding/json"
)

// JSONer is the JSON (de)serializer the Null types use for their JSON columns:
// NullString for a single string, NullStrings, NullInts and NullInt64s for a
// list of them.
//
// SetJSON lets a program plug in a faster implementation. jsonx's API — the
// encoding/json default plus the jsoniter, goccy and sonic drivers — already
// satisfies this interface:
//
//	dbx.SetJSON(jsonx.StandardAPI)
//
// Set it once during init or main, before any query runs: the hook is read by
// every Scan and Value call, and replacing it while queries are in flight is a
// data race.
//
// NullString hands its value to the internal/jsonutil fast paths with the hook
// as the injected codec, so the whole Null family escapes the same way whatever
// library is installed; NullBool, NullInt, NullInt32 and NullInt64 build their
// output directly (literals / strconv), and NullFloat32 / NullFloat64 go
// through internal/jsonutil's float encoder. None of them appear in the hook's
// call path.
//
// StdJSON is plain encoding/json. The string fast paths sit in front of
// whichever JSONer is installed, so plugging in a faster library speeds up the
// escape path without giving up the fast path.
type JSONer interface {
	Marshal(v interface{}) ([]byte, error)
	Unmarshal(data []byte, v interface{}) error
}

// StdJSON is the default JSONer: encoding/json. Pass it to SetJSON to restore
// the default after plugging in another implementation.
var StdJSON JSONer = stdJSON{}

// jsonImpl is the JSONer the Null types route through.
var jsonImpl = StdJSON

// SetJSON replaces the JSON implementation used by the Null types. A nil
// argument restores encoding/json.
func SetJSON(j JSONer) {
	if j == nil {
		j = StdJSON
	}
	jsonImpl = j
}

type stdJSON struct{}

func (stdJSON) Marshal(v interface{}) ([]byte, error) {
	return encjson.Marshal(v)
}

func (stdJSON) Unmarshal(data []byte, v interface{}) error {
	return encjson.Unmarshal(data, v)
}
