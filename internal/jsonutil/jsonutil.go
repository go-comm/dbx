// Package jsonutil holds the JSON helpers dbx uses for its Null column types.
// They live in an internal package so dbx's public surface stays one hook
// (dbx.JSONer / dbx.SetJSON) while the default backend keeps its fast paths.
//
// The helpers are hand-rolled, with no encoding/json anywhere in this package:
// encoding/json builds a fresh encoder or decoder per call, which dominates the
// cost of quoting or unquoting one short value. Both string helpers keep a fast
// path for the common case and hand everything else to a codec the caller
// injects — in dbx that is the JSONer installed through SetJSON, by default
// encoding/json's Marshal/Unmarshal.
// MarshalString's fast path is pinned to encoding/json byte for byte by
// TestMarshalString_MatchesEncodingJSON. MarshalInt64 and the float pair cover the
// numeric side of the Null family, where strconv's digits and encoding/json's
// float encoder are byte for byte what the standard library emits — no codec
// to inject, so these helpers are called directly rather than through the
// JSONer hook.
package jsonutil

import (
	"errors"
	"math"
	"strconv"
	"unicode/utf8"
)

// MarshalString quotes s as a JSON string. When no rune needs escaping —
// printable ASCII without ", \, <, > and &, plus valid UTF-8 except U+2028 and
// U+2029 — encoding/json would emit s verbatim, so the quotes are added in one
// copy; anything else is handed to em, the encoder the caller injects.
func MarshalString(em func(v interface{}) ([]byte, error), s string) ([]byte, error) {
	if !needsEscape(s) {
		buf := make([]byte, 0, len(s)+2)
		buf = append(buf, '"')
		buf = append(buf, s...)
		return append(buf, '"'), nil
	}
	return em(s)
}

// UnmarshalString decodes a JSON string value. When the quoted content holds no
// backslash it is taken verbatim — the common case. Anything with escapes is
// handed to um, the decoder the caller injects; a non-string value or a
// malformed escape is an error.
func UnmarshalString(um func(data []byte, v interface{}) error, data []byte) (string, error) {
	if len(data) >= 2 && data[0] == '"' && data[len(data)-1] == '"' &&
		!hasBackslash(data[1:len(data)-1]) && utf8.Valid(data[1:len(data)-1]) {
		return string(data[1 : len(data)-1]), nil
	}
	var s string
	if err := um(data, &s); err != nil {
		return "", err
	}
	return s, nil
}

// MarshalInt64 writes n as a JSON number. There is nothing to delegate here:
// encoding/json has no escaping or HTML mode for an integer, and
// strconv.AppendInt is byte for byte what it emits (pinned by
// TestMarshalInt64_MatchesEncodingJSON).
func MarshalInt64(n int64) []byte {
	return strconv.AppendInt(make([]byte, 0, 24), n, 10)
}

// UnmarshalInt, UnmarshalInt32 and UnmarshalInt64 parse a JSON number into an
// int / int32 / int64, the read-side counterparts of MarshalInt64.
// encoding/json parses an integer target with strconv.ParseInt and bitSize 0 /
// 32 / 64, so these are thin wrappers over it. Two inputs differ from the
// standard decoder — "007" and "+5" are rejected by encoding/json but read
// here as 7 and 5 — yet no JSON encoder emits them, so a DB round-trip never
// sees that form.
func UnmarshalInt(data []byte) (int, error) {
	i, err := strconv.ParseInt(string(data), 10, 0)
	if err != nil {
		return 0, err
	}
	return int(i), nil
}

func UnmarshalInt32(data []byte) (int32, error) {
	i, err := strconv.ParseInt(string(data), 10, 32)
	if err != nil {
		return 0, err
	}
	return int32(i), nil
}

func UnmarshalInt64(data []byte) (int64, error) {
	return strconv.ParseInt(string(data), 10, 64)
}

// MarshalFloat32 and MarshalFloat64 write n as a JSON number, replicating
// encoding/json's float encoder exactly: 'f' format, 'e' for extreme
// magnitudes, and the exponent cleanup that turns 1e-09 into 1e-9. NaN and
// Inf are an error, as encoding/json rejects them. Pinned byte for byte by
// TestMarshalFloat_MatchesEncodingJSON.
func MarshalFloat32(n float32) ([]byte, error) {
	return appendJSONFloat(make([]byte, 0, 32), float64(n), 32)
}

func MarshalFloat64(n float64) ([]byte, error) {
	return appendJSONFloat(make([]byte, 0, 32), n, 64)
}

// appendJSONFloat is encoding/json's float encoder, verbatim: 'f' format,
// 'e' for extremes, then the e-09 → e-9 cleanup.
func appendJSONFloat(buf []byte, f float64, bits int) ([]byte, error) {
	if math.IsNaN(f) {
		return nil, errors.New("jsonutil: unsupported float NaN")
	}
	if math.IsInf(f, 0) {
		return nil, errors.New("jsonutil: unsupported float Inf")
	}
	abs := math.Abs(f)
	format := byte('f')
	if abs != 0 {
		if bits == 64 && (abs < 1e-6 || abs >= 1e21) ||
			bits == 32 && (float32(abs) < 1e-6 || float32(abs) >= 1e21) {
			format = 'e'
		}
	}
	buf = strconv.AppendFloat(buf, f, format, -1, bits)
	if format == 'e' {
		// clean up e-09 to e-9
		if n := len(buf); n >= 4 && buf[n-4] == 'e' && buf[n-3] == '-' && buf[n-2] == '0' {
			buf[n-2] = buf[n-1]
			buf = buf[:n-1]
		}
	}
	return buf, nil
}

// UnmarshalFloat32 and UnmarshalFloat64 parse a JSON number into a float32 /
// float64, the read-side counterparts of their Marshal twins. encoding/json
// parses a float target with strconv.ParseFloat and bitSize 32 / 64, so these
// are thin wrappers over it. ("NaN" and "Inf" are read here but rejected by
// the standard decoder; no encoder emits them.)
func UnmarshalFloat32(data []byte) (float32, error) {
	f, err := strconv.ParseFloat(string(data), 32)
	if err != nil {
		return 0, err
	}
	return float32(f), nil
}

func UnmarshalFloat64(data []byte) (float64, error) {
	return strconv.ParseFloat(string(data), 64)
}

// IsNull reports whether a JSON value is the null literal (surrounding
// whitespace tolerated), without the string allocation the comparison would
// otherwise need on every field.
func IsNull(data []byte) bool {
	d := trimSpace(data)
	return len(d) == 4 && d[0] == 'n' && d[1] == 'u' && d[2] == 'l' && d[3] == 'l'
}

func hasBackslash(s []byte) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			return true
		}
	}
	return false
}

// needsEscape reports whether encoding/json would rewrite any byte of s. The
// bytes it leaves alone are printable ASCII except " \ < > & (DEL included) and
// valid UTF-8 except U+2028/U+2029; control bytes, invalid UTF-8 and those two
// line separators are escaped or replaced, so they send s to the encoder.
func needsEscape(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == '"' || c == '\\' || c == '<' || c == '>' || c == '&' {
			return true
		}
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRuneInString(s[i:])
			if (r == utf8.RuneError && size == 1) || r == '\u2028' || r == '\u2029' {
				return true
			}
			i += size - 1
		}
	}
	return false
}

// trimSpace trims the bytes encoding/json accepts around a value: space,tab,
// newline, carriage return.
func trimSpace(data []byte) []byte {
	start, end := 0, len(data)
	for start < end && isSpace(data[start]) {
		start++
	}
	for end > start && isSpace(data[end-1]) {
		end--
	}
	return data[start:end]
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}
