package main

import (
	"os"
	"testing"
)

func TestRunGeneratesPublicExamples(t *testing.T) {
	t.Setenv("CI", "")
	output := t.TempDir()
	if err := run(output); err != nil {
		t.Fatalf("run(%q) error = %v, want nil", output, err)
	}
	entries, err := os.ReadDir(output)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) == 0 {
		t.Errorf("run(%q) generated %d examples, want at least one", output, len(entries))
	}
}
