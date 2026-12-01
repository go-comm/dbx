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

// TestBuildFields_TagPaths pins the tag pipeline of buildFields: one tag read
// and one parse per field, then the skip / flatten / map decisions that follow.
func TestBuildFields_TagPaths(t *testing.T) {
	type Base struct {
		ID   string `db:"id"`
		Note string `db:"note"`
	}
	type inner struct {
		Inner string `db:"inner"`
	}
	type privCol int

	type embedFlat struct{ Base } // untagged value embed: flattened in place
	type namedEmbed struct {
		Base `db:"base"` // tag names it: exported embed becomes one column
	}
	type droppedEmbed struct {
		Base  `db:"-"` // the whole embed is skipped
		Extra string
	}
	type taggedInner struct {
		inner `db:"inner_col"` // unexported embed: flattened, never one column
	}
	type optionsOnly struct {
		inner `db:",omitempty"` // options without a name still leave the embed unnamed
	}
	type unexportedField struct {
		ID   string
		priv string // named unexported field: skipped
	}
	type unexportedEmbed struct {
		privCol // unexported non-struct embed: skipped
		Extra   string
	}

	cases := []struct {
		name  string
		model interface{}
		want  []string
	}{
		{"untagged embed flattened", new(embedFlat), []string{"id", "note"}},
		{"named embed is one column", new(namedEmbed), []string{"base"}},
		{"db:\"-\" drops the embed", new(droppedEmbed), []string{"extra"}},
		{"tagged unexported embed flattens", new(taggedInner), []string{"inner"}},
		{"options-only tag still flattens", new(optionsOnly), []string{"inner"}},
		{"unexported named field skipped", new(unexportedField), []string{"id"}},
		{"unexported non-struct embed skipped", new(unexportedEmbed), []string{"extra"}},
	}
	for _, c := range cases {
		m, err := NewModel(c.model)
		if err != nil {
			t.Errorf("%s: NewModel: %v", c.name, err)
			continue
		}
		if got := m.Columns(); !equalStrSlice(got, c.want) {
			t.Errorf("%s: Columns() = %v, want %v", c.name, got, c.want)
		}
	}
}
