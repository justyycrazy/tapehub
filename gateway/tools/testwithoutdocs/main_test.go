package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestVerifyCopiesWorktreeAndRunsWithoutDocuments(t *testing.T) {
	root := t.TempDir()
	files := []string{
		"README.md",
		"adapters/pyproject.toml",
		"gateway/docs/api.md",
		"gateway/go.mod",
		"probes/pyproject.toml",
	}
	for _, name := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var commands []string
	runner := func(directory, name string, arguments ...string) error {
		commands = append(commands, filepath.Base(directory)+": "+name+" "+strings.Join(arguments, " "))
		if name == "uv" && arguments[0] == "sync" {
			environmentDocument := filepath.Join(directory, ".venv", "README.md")
			if err := os.MkdirAll(filepath.Dir(environmentDocument), 0o750); err != nil {
				return err
			}
			return os.WriteFile(environmentDocument, []byte("环境文档"), 0o600)
		}
		for _, document := range []string{"README.md", "gateway/docs/api.md"} {
			if _, err := os.Stat(filepath.Join(directory, "..", filepath.FromSlash(document))); !os.IsNotExist(err) {
				t.Fatalf("测试命令执行时文档仍存在：%s", document)
			}
		}
		for _, component := range []string{"adapters", "probes"} {
			if _, err := os.Stat(filepath.Join(directory, "..", component, ".venv", "README.md")); err != nil {
				t.Fatalf("虚拟环境文档不应删除：%v", err)
			}
		}
		return nil
	}
	lister := func(string) ([]string, error) { return files, nil }
	if err := verify(root, lister, runner); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"adapters: uv sync --locked",
		"probes: uv sync --locked",
		"gateway: go test -count=1 ./...",
		"adapters: uv run --no-sync pytest",
		"probes: uv run --no-sync pytest",
	}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("命令顺序不符：\n%v\nwant\n%v", commands, want)
	}
}

func TestCopyFilesRejectsEscapingPath(t *testing.T) {
	if err := copyFiles(t.TempDir(), t.TempDir(), []string{"../outside"}); err == nil {
		t.Fatal("目录逃逸路径未被拒绝")
	}
}

func TestRunCommandRejectsUnsupportedCommand(t *testing.T) {
	if err := runCommand(t.TempDir(), "echo", "hello"); err == nil {
		t.Fatal("未登记的测试命令应被拒绝")
	}
}
