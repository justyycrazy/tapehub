// Package docgen 从机器契约生成文档中的受管区块。
package docgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

func DefaultRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

func Generate(check bool) error {
	return GenerateAll(DefaultRoot(), check)
}

func GenerateAll(root string, check bool) error {
	apiBlocks, err := apiDocumentBlocks(root)
	if err != nil {
		return err
	}
	operationBlocks, err := operationDocumentBlocks(root)
	if err != nil {
		return err
	}
	documents := map[string]map[string]string{
		"docs/api.md":        apiBlocks,
		"docs/operations.md": operationBlocks,
	}
	paths := make([]string, 0, len(documents))
	for name := range documents {
		paths = append(paths, name)
	}
	slices.Sort(paths)
	outputs := map[string][]byte{}
	for _, name := range paths {
		path := filepath.Join(root, filepath.FromSlash(name))
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rendered, err := replaceBlocks(strings.ReplaceAll(string(content), "\r\n", "\n"), documents[name])
		if err != nil {
			return fmt.Errorf("render %s: %w", name, err)
		}
		outputs[path] = []byte(rendered)
	}
	for _, name := range paths {
		path := filepath.Join(root, filepath.FromSlash(name))
		if check {
			actual, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			actual = bytes.ReplaceAll(actual, []byte("\r\n"), []byte("\n"))
			if !bytes.Equal(actual, outputs[path]) {
				return fmt.Errorf("generated file is stale: %s", path)
			}
			continue
		}
		if err := writeAtomic(path, outputs[path]); err != nil {
			return err
		}
	}
	return nil
}

func writeAtomic(path string, content []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".docgen-*")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer os.Remove(name)
	if _, err := temporary.Write(content); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func readJSON[T any](path string) (T, error) {
	var value T
	content, err := os.ReadFile(path)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(content, &value); err != nil {
		return value, fmt.Errorf("decode %s: %w", path, err)
	}
	return value, nil
}
