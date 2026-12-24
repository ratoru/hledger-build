package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ratoru/hledger-build/internal/config"
)

func TestWriteDefaultStylesheet(t *testing.T) {
	cfg := &config.Config{ProjectRoot: t.TempDir()}
	cfg.Directories.Reports = "reports"
	path := filepath.Join(cfg.ProjectRoot, "reports", "hledger.css")

	if err := writeDefaultStylesheet(cfg); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(defaultStylesheet) {
		t.Errorf("hledger.css = %q, want the default stylesheet", got)
	}

	// A user's own stylesheet, even an empty one, is left alone.
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeDefaultStylesheet(cfg); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); len(got) != 0 {
		t.Errorf("hledger.css was overwritten: %q", got)
	}
}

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
