package main

import (
	"os"
	"testing"
)

// TestExampleAgentsMD keeps the example project's AGENTS.md identical to the
// one 'init' writes.
func TestExampleAgentsMD(t *testing.T) {
	got, err := os.ReadFile("../../example/AGENTS.md")
	if err != nil {
		t.Fatalf("reading example/AGENTS.md: %v", err)
	}
	if string(got) != agentsMD {
		t.Error("example/AGENTS.md differs from cmd/hledger-build/agents.md.tmpl; copy the template over it")
	}
}
