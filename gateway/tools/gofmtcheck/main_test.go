package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunChecksFormatting(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "sample.go")
	if err := os.WriteFile(path, []byte("package sample\nfunc Value( ) int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run([]string{directory}, &stderr); code != 1 || !strings.Contains(stderr.String(), "未格式化") {
		t.Fatalf("未格式化文件未被拒绝：code=%d stderr=%s", code, stderr.String())
	}
	if err := os.WriteFile(path, []byte("package sample\n\nfunc Value() int { return 1 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := run([]string{directory}, &stderr); code != 0 {
		t.Fatalf("格式化文件未通过：code=%d stderr=%s", code, stderr.String())
	}
}

func TestRunRequiresPaths(t *testing.T) {
	var stderr bytes.Buffer
	if code := run(nil, &stderr); code != 2 {
		t.Fatalf("缺少路径应返回 2，实际 %d", code)
	}
}

func TestRunReportsInvalidGo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "invalid.go")
	if err := os.WriteFile(path, []byte("package sample\nfunc"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if code := run([]string{path}, &stderr); code != 1 || !strings.Contains(stderr.String(), "gofmt 执行失败") {
		t.Fatalf("非法 Go 源码未被正确报告：code=%d stderr=%s", code, stderr.String())
	}
}
