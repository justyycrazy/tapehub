package schemacheck

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCompileDoesNotDependOnWorkingDirectory(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "含 空格 的目录")
	if err := os.Mkdir(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(directory)
	documents, err := compile()
	if err != nil {
		t.Fatalf("特殊字符工作目录下编译失败：%v", err)
	}
	if len(documents) == 0 || documents["bars"] == nil || documents["stream"] == nil {
		t.Fatalf("schema 编译结果不完整：%v", documents)
	}
}
