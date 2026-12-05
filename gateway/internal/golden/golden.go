// Package golden 维护 Go 与 Python 测试共同对照的契约夹具。
//
// 夹具位于 contracts/adapter_v1/golden/<name>.json，按 JSON 值比较（忽略键序与数字写法）。
// 其中 protocol.json 由 contractgen 生成，protocol_result.json 由 adapters 的测试写入，
// 其余由 Go 测试写入；任何一侧改写夹具后，两侧测试都必须通过。
package golden

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// Check 比较 v 与夹具；设置 UPDATE_GOLDEN=1 时改为把 v 写入夹具。
func Check(t testing.TB, name string, v any) {
	t.Helper()
	path := filepath.Join(dir(), name+".json")
	value, err := normalize(v)
	if err != nil {
		t.Fatalf("golden %s: %v", name, err)
	}
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, encode(value), 0o644); err != nil {
			t.Fatalf("golden %s: %v", name, err)
		}
		return
	}
	want, err := read(name)
	if err != nil {
		t.Fatalf("golden %s: %v", name, err)
	}
	if !reflect.DeepEqual(want, value) {
		t.Fatalf("golden %s 与当前实现不一致，确认变更无误后用 UPDATE_GOLDEN=1 重新生成：\n%s", name, diff(want, value))
	}
}

// Raw 返回夹具原文，供需要严格解码为具体类型的测试使用。
func Raw(t testing.TB, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir(), name+".json"))
	if err != nil {
		t.Fatalf("golden %s: %v", name, err)
	}
	return content
}

// dir 相对本文件定位：夹具被不同目录深度的包共用，不能依赖工作目录；代价是 go test -trimpath 下不可用。
func dir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "contracts", "adapter_v1", "golden")
}

func read(name string) (any, error) {
	content, err := os.ReadFile(filepath.Join(dir(), name+".json"))
	if err != nil {
		return nil, err
	}
	var value any
	if err := json.Unmarshal(content, &value); err != nil {
		return nil, err
	}
	return value, nil
}

// normalize 经 JSON 往返把结构体、指针与整数值归一为通用 JSON 值。
func normalize(v any) (any, error) {
	content, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var value any
	if err := json.Unmarshal(content, &value); err != nil {
		return nil, err
	}
	return value, nil
}

// encode 以键排序、两空格缩进写出，保证夹具可审阅且逐字节稳定。
func encode(value any) []byte {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	_ = encoder.Encode(value)
	return buffer.Bytes()
}

func diff(want, got any) string {
	left := strings.Split(strings.TrimRight(string(encode(want)), "\n"), "\n")
	right := strings.Split(strings.TrimRight(string(encode(got)), "\n"), "\n")
	var lines []string
	for index := 0; index < len(left) || index < len(right); index++ {
		var a, b string
		if index < len(left) {
			a = left[index]
		}
		if index < len(right) {
			b = right[index]
		}
		if a != b {
			if len(lines) >= 16 {
				return strings.Join(append(lines, "\t..."), "\n")
			}
			lines = append(lines, "- 夹具: "+a, "+ 当前: "+b)
		}
	}
	return strings.Join(lines, "\n")
}
