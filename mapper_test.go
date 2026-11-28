package dbx

import (
	"testing"
)

func TestToSnake(t *testing.T) {
	cases := []struct {
		in, out string
	}{
		{"ID", "id"},
		{"Username", "username"},
		{"HTTPCode", "http_code"},
		{"UserID", "user_id"},
		{"Md5", "md5"},
		{"V2Api", "v2_api"},
		{"A", "a"},
		{"a", "a"},
		{"ABC", "abc"},
		// "ABc": the run of capitals "AB" ends with a capital followed by a
		// lowercase letter, so that final capital starts a new word.
		{"ABc", "a_bc"},
		{"ABTest", "ab_test"},
		{"Url", "url"},
		{"URL", "url"},
		{"CreatedAt", "created_at"},
		{"CreatedAT", "created_at"},
		{"created_at", "created_at"},
		{"XMLHttpRequest", "xml_http_request"},
		{"JSONData", "json_data"},
	}
	for _, c := range cases {
		if got := ToSnake(c.in); got != c.out {
			t.Errorf("ToSnake(%q) = %q, want %q", c.in, got, c.out)
		}
	}
}
