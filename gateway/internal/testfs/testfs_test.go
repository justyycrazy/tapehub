package testfs

import "testing"

func TestReadFile(t *testing.T) {
	root := Open(t, t.TempDir())
	if err := root.WriteFile("sample.json", []byte(`{"ok":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ReadFile(t, root, "sample.json"); string(got) != `{"ok":true}` {
		t.Fatalf("ReadFile() = %q, want JSON fixture", got)
	}
}

func TestReadFileRejectsEscapingPath(t *testing.T) {
	root := Open(t, t.TempDir())
	if _, err := readFile(root, "../secret"); err == nil {
		t.Fatal("expected an escaping path to be rejected")
	}
}
