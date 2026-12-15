package artifact

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/testfs"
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
	if got := testfs.ReadFile(t, testfs.Open(t, filepath.Dir(path)), filepath.Base(path)); string(got) != "a\n" {
		t.Fatalf("check 改写了制品: %q", got)
	}
}
