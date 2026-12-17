package db

import "testing"

func TestPostgresParameters(t *testing.T) {
	tests := []struct {
		input string
		want  string
		bad   bool
	}{
		{"SELECT ?, '?', \"?\", ? -- ?\n, ?", "SELECT $1, '?', \"?\", $2 -- ?\n, $3", false},
		{"SELECT 'it''s ?', $$?$$, $tag$?$tag$, /* ? */ ?", "SELECT 'it''s ?', $$?$$, $tag$?$tag$, /* ? */ $1", false},
		{"'", "", true},
		{"'abc", "", true},
		{"/* ?", "", true},
		{"$tag$?", "", true},
	}
	for _, test := range tests {
		got, err := postgresParameters(test.input)
		if (err != nil) != test.bad || got != test.want {
			t.Errorf("postgresParameters(%q) = %q, %v; want %q (error: %v)", test.input, got, err, test.want, test.bad)
		}
	}
}

func TestPostgresConfigValidation(t *testing.T) {
	for _, settings := range []PostgresConfig{
		{},
		{Host: "host", Port: "invalid", Database: "db", User: "user", Password: "password", SSLMode: "require"},
		{Host: "host", Port: "5432", Database: "db", User: "user", Password: "password", SSLMode: "invalid"},
	} {
		if database, err := OpenPostgres(settings); err == nil {
			database.Close()
			t.Fatal("invalid configuration accepted")
		}
	}
}
