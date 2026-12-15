package fileio

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestReadFile(t *testing.T) {
	directory := t.TempDir()
	name := "sample.json"
	want := []byte(`{"ok":true}`)
	if err := os.WriteFile(filepath.Join(directory, name), want, 0o600); err != nil {
		t.Fatal(err)
	}
	content, err := ReadFile(directory, name)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != string(want) {
		t.Fatalf("ReadFile() = %q, want %q", content, want)
	}
}

func TestOpenFilesRemainUsableAfterRootClose(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "input.txt"), []byte("input"), 0o600); err != nil {
		t.Fatal(err)
	}
	input, err := Open(directory, "input.txt")
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := input.Close(); err != nil {
		t.Fatal(err)
	}
	if string(content) != "input" {
		t.Fatalf("Open() content = %q, want input", content)
	}

	output, err := OpenFile(directory, "output.txt", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := output.WriteString("output"); err != nil {
		t.Fatal(err)
	}
	if err := output.Close(); err != nil {
		t.Fatal(err)
	}
	content, err = ReadFile(directory, "output.txt")
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "output" {
		t.Fatalf("OpenFile() content = %q, want output", content)
	}
}

func TestRejectsEscapingPath(t *testing.T) {
	if _, err := ReadFile(t.TempDir(), "../secret"); err == nil {
		t.Fatal("expected an escaping path to be rejected")
	}
}
