package artifact

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteOrCheckReportsStale(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.json")
	if err := WriteOrCheck(path, []byte("a\n"), false); err != nil {
		t.Fatal(err)
	}
	if err := WriteOrCheck(path, []byte("a\n"), true); err != nil {
		t.Fatalf("一致的内容被判为陈旧: %v", err)
	}
	err := WriteOrCheck(path, []byte("b\n"), true)
	if !errors.Is(err, ErrStale) {
		t.Fatalf("陈旧的制品应返回 ErrStale，got %v", err)
	}
	// 比对模式不回写：调用方才能据此提示再生成入口。
	if content, err := os.ReadFile(path); err != nil || string(content) != "a\n" { //nolint:gosec // 路径由 t.TempDir 和固定文件名组成。
		t.Fatalf("check 改写了制品: %q, %v", content, err)
	}
}
