package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCountTransactions(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	tests := []struct{ content, want string }{
		{"", "none"},
		{"2026-01-16 SUBWAY\n    expenses:unknown  $20.01\n    assets:checking\n\n", "1 transaction"},
		{
			"2026-03-05 A\n    expenses:unknown  $8.50\n    assets:checking\n\n2026-03-12 B\n    x  1\n    y\n",
			"2 transactions",
		},
	}
	for i, tc := range tests {
		if got := countTransactions(write(string(rune('a'+i)), tc.content)); got != tc.want {
			t.Errorf("countTransactions(%q) = %q, want %q", tc.content, got, tc.want)
		}
	}
	if got := countTransactions(filepath.Join(dir, "missing")); got != "" {
		t.Errorf("missing file: got %q, want none", got)
	}
}
