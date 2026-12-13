// Package testutil holds helpers shared by tests.
package testutil

import (
	"os"
	"os/exec"
	"testing"
)

// Hledger returns the hledger binary for tests that run it. Without hledger
// in PATH the test is skipped, except in CI (CI set), where it fails.
func Hledger(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("hledger"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("hledger not found in PATH")
		}
		t.Skip("hledger not found in PATH")
	}
	return "hledger"
}
