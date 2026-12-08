// Package golden 维护 Go 与 Python 测试共同对照的契约夹具，各夹具的写入方与更新流程见 AGENTS.md。
// 夹具位于 contracts/<name>/golden/<file>.json，按 JSON 值比较（忽略键序与数字写法）。
package golden

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// Check 比较 v 与 adapter_v1 夹具；设置 UPDATE_GOLDEN=1 时改为把 v 写入夹具。
func Check(t testing.TB, name string, v any) {
	t.Helper()
	check(t, adapterDir(), name, v)
}

// CheckPublic 与 Check 相同，夹具取自公共 API 的 public_v1 目录。
func CheckPublic(t testing.TB, name string, v any) {
	t.Helper()
	check(t, publicDir(), name, v)
}

// Raw 返回 adapter_v1 夹具原文，供需要严格解码为具体类型的测试使用。
func Raw(t testing.TB, name string) []byte {
	t.Helper()
	return raw(t, adapterDir(), name)
}

// RawPublic 与 Raw 相同，夹具取自公共 API 的 public_v1 目录。
func RawPublic(t testing.TB, name string) []byte {
	t.Helper()
	return raw(t, publicDir(), name)
}

func check(t testing.TB, dir, name string, v any) {
	t.Helper()
	value, err := normalize(v)
	if err != nil {
		t.Fatalf("golden %s: %v", name, err)
	}
	update, err := updateRequested(name)
	if err != nil {
		t.Fatal(err)
	}
	if update {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("golden %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), encode(value), 0o644); err != nil {
			t.Fatalf("golden %s: %v", name, err)
		}
		return
	}
	want, err := read(dir, name)
	if err != nil {
		t.Fatalf("golden %s: %v", name, err)
	}
	if !reflect.DeepEqual(want, value) {
		t.Fatalf("golden %s 与当前实现不一致，确认变更无误后用 UPDATE_GOLDEN=1 重新生成：\n%s", name, diff(want, value))
	}
}

// updateRequested 报告是否处于更新模式；CI 里夹具只能被比较，环境变量一旦残留就会让所有比较变成回写。
func updateRequested(name string) (bool, error) {
	if os.Getenv("UPDATE_GOLDEN") != "1" {
		return false, nil
	}
	if os.Getenv("CI") != "" {
		return false, fmt.Errorf("golden %s: UPDATE_GOLDEN 不能在 CI 中设置", name)
	}
	return true, nil
}

func raw(t testing.TB, dir, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil {
		t.Fatalf("golden %s: %v", name, err)
	}
	return content
}

func adapterDir() string { return contractsDir("adapter_v1", "golden") }

func publicDir() string { return contractsDir("public_v1", "golden") }

// contractsDir 相对本文件定位：夹具被不同目录深度的包共用，不能依赖工作目录；代价是 go test -trimpath 下不可用。
func contractsDir(parts ...string) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(append([]string{filepath.Dir(file), "..", "..", "contracts"}, parts...)...)
}

func read(dir, name string) (any, error) {
	content, err := os.ReadFile(filepath.Join(dir, name+".json"))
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
