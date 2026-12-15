// Package fileio 以 os.Root 限制文件操作只能访问指定目录内的相对路径。
package fileio

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ReadFile 读取 directory 下的 name，name 必须是目录内的相对路径。
func ReadFile(directory, name string) ([]byte, error) {
	root, err := openRoot(directory, name)
	if err != nil {
		return nil, err
	}
	defer closeRoot(root)
	return root.ReadFile(name)
}

// Open 打开 directory 下的 name，调用方负责关闭返回的文件。
func Open(directory, name string) (*os.File, error) {
	root, err := openRoot(directory, name)
	if err != nil {
		return nil, err
	}
	defer closeRoot(root)
	return root.Open(name)
}

// OpenFile 以 flag 和 perm 打开 directory 下的 name，调用方负责关闭返回的文件。
func OpenFile(directory, name string, flag int, perm fs.FileMode) (*os.File, error) {
	root, err := openRoot(directory, name)
	if err != nil {
		return nil, err
	}
	defer closeRoot(root)
	return root.OpenFile(name, flag, perm)
}

func openRoot(directory, name string) (*os.Root, error) {
	if !filepath.IsLocal(name) {
		return nil, fmt.Errorf("invalid relative file path %q", name)
	}
	return os.OpenRoot(directory)
}

func closeRoot(root *os.Root) {
	// 文件已打开或读取完成，Root 的关闭错误不影响操作结果。
	_ = root.Close()
}
