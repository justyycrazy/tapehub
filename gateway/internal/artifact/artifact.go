// Package artifact 写出或校验生成制品：check 时逐字节比对，不一致即报告陈旧。
package artifact

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// WriteOrCheck 把 content 写到 path；check 时不写文件，要求现有内容逐字节一致。
func WriteOrCheck(path string, content []byte, check bool) error {
	if check {
		actual, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read generated file %s: %w", path, err)
		}
		if !bytes.Equal(actual, content) {
			return fmt.Errorf("generated file is stale: %s", path)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o644)
}

// WriteJSONOrCheck 以两空格缩进、对象键排序写出 JSON，末尾带换行。
func WriteJSONOrCheck(path string, value any, check bool) error {
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return WriteOrCheck(path, append(content, '\n'), check)
}
