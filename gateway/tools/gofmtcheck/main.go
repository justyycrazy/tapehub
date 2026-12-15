package main

import (
	"bytes"
	"fmt"
	"go/format"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/fileio"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(arguments []string, stderr io.Writer) int {
	// 返回码是唯一错误通道，诊断输出写入失败时保留原返回码。
	if len(arguments) == 0 {
		_, _ = fmt.Fprintln(stderr, "必须指定要检查的 Go 路径")
		return 2
	}
	unformatted, err := findUnformatted(arguments)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gofmt 执行失败：%v\n", err)
		return 1
	}
	if len(unformatted) != 0 {
		_, _ = fmt.Fprintf(stderr, "未格式化：\n%s\n", strings.Join(unformatted, "\n"))
		return 1
	}
	return 0
}

func findUnformatted(arguments []string) ([]string, error) {
	var unformatted []string
	for _, root := range arguments {
		rootFS, err := os.OpenRoot(root)
		if err != nil {
			changed, fileErr := isUnformatted(filepath.Dir(root), filepath.Base(root))
			if fileErr != nil {
				return nil, err
			}
			if changed {
				unformatted = append(unformatted, root)
			}
			continue
		}
		walkErr := fs.WalkDir(rootFS.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || filepath.Ext(entry.Name()) != ".go" {
				return nil
			}
			changed, err := isUnformatted(root, path)
			if err != nil {
				return err
			}
			if changed {
				unformatted = append(unformatted, filepath.Join(root, path))
			}
			return nil
		})
		if walkErr != nil {
			// 保留原始遍历错误。
			_ = rootFS.Close()
			return nil, walkErr
		}
		if err := rootFS.Close(); err != nil {
			return nil, err
		}
	}
	return unformatted, nil
}

func isUnformatted(directory, name string) (bool, error) {
	content, err := fileio.ReadFile(directory, name)
	if err != nil {
		return false, err
	}
	formatted, err := format.Source(content)
	if err != nil {
		return false, fmt.Errorf("%s: %w", filepath.Join(directory, name), err)
	}
	return !bytes.Equal(content, formatted), nil
}
