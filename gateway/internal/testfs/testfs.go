// Package testfs 为测试提供带生命周期管理的根目录文件访问。
package testfs

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Open 打开测试目录，并在测试清理时关闭 Root。
func Open(t testing.TB, directory string) *os.Root {
	t.Helper()
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Errorf("close test root: %v", err)
		}
	})
	return root
}

// ReadFile 读取测试 Root 内的相对路径文件。
func ReadFile(t testing.TB, root *os.Root, name string) []byte {
	t.Helper()
	content, err := readFile(root, name)
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func readFile(root *os.Root, name string) ([]byte, error) {
	if !filepath.IsLocal(name) {
		return nil, fmt.Errorf("invalid test file path %q", name)
	}
	return root.ReadFile(name)
}
