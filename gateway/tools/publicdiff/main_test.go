package main

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractContractArchive(t *testing.T) {
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writer.WriteHeader(&tar.Header{Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader}); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteHeader(&tar.Header{Name: "gateway/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteHeader(&tar.Header{Name: contractArchivePrefix, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	content := []byte(`{"requests":[]}`)
	if err := writer.WriteHeader(&tar.Header{Name: contractArchivePrefix + "api.json", Mode: 0o600, Size: int64(len(content))}); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	destination := t.TempDir()
	if err := extractContractArchive(&archive, destination); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(filepath.Join(destination, filepath.FromSlash(contractArchivePrefix), "api.json")) //nolint:gosec // 路径由 t.TempDir 和固定契约相对路径组成。
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, content) {
		t.Fatalf("归档内容不一致：%q", actual)
	}
}

func TestExtractContractArchiveRejectsEscapingPath(t *testing.T) {
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writer.WriteHeader(&tar.Header{Name: contractArchivePrefix + "../outside", Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := extractContractArchive(&archive, t.TempDir()); err == nil {
		t.Fatal("目录逃逸路径未被拒绝")
	}
}

func TestRunRequiresExactlyOneBaseline(t *testing.T) {
	for _, arguments := range [][]string{nil, {"-base", "old", "-base-rev", "HEAD"}} {
		var stdout, stderr bytes.Buffer
		if code := run(arguments, &stdout, &stderr); code != 2 {
			t.Fatalf("基线参数 %v 应返回 2，实际 %d", arguments, code)
		}
	}
}
