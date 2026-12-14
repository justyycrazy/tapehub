// Package golden 维护 adapter 契约夹具与 public_v1 公开示例的读写。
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

// Check 的夹具更新流程见 gateway/README.md。
func Check(t testing.TB, name string, v any) {
	t.Helper()
	check(t, adapterDir(), name, v)
}

// CheckPublicExample 的比较规则见 gateway/README.md。
func CheckPublicExample(t testing.TB, name string, v any) {
	t.Helper()
	checkPublicExample(t, publicExamplesDir(), name, v)
}

// WritePublicExample 的调用入口与 CI 限制见 gateway/README.md。
func WritePublicExample(dir, name string, v any) error {
	return writePublicExample(dir, name, v)
}

// Raw 返回 adapter_v1 夹具原文，供需要严格解码为具体类型的测试使用。
func Raw(t testing.TB, name string) []byte {
	t.Helper()
	return raw(t, adapterDir(), name)
}

// RawPublicExample 返回公共 API 示例原文，供需要严格解码为具体类型的测试使用。
func RawPublicExample(t testing.TB, name string) []byte {
	t.Helper()
	return raw(t, publicExamplesDir(), name)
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
		if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // 公开契约夹具的目录需要保持仓库可读的 0755 权限。
			t.Fatalf("golden %s: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), encode(value), 0o644); err != nil { //nolint:gosec // 公开契约夹具需要保持仓库可读的 0644 权限。
			t.Fatalf("golden %s: %v", name, err)
		}
		return
	}
	want, err := read(dir, name)
	if err != nil {
		t.Fatalf("golden %s: %v", name, err)
	}
	if !reflect.DeepEqual(want, value) {
		t.Fatalf("golden %s 与当前实现不一致，确认变更无误后运行 just gateway-golden-adapter 重新生成：\n%s", name, diff(want, value))
	}
}

func checkPublicExample(t testing.TB, dir, name string, v any) {
	t.Helper()
	value, err := normalize(v)
	if err != nil {
		t.Fatalf("public example %s: %v", name, err)
	}
	want, err := read(dir, name)
	if err != nil {
		t.Fatalf("public example %s: %v", name, err)
	}
	if !reflect.DeepEqual(want, value) {
		t.Fatalf("公共示例 %s 与当前实现不一致，确认变更无误后运行 just gateway-examples-public：\n%s", name, diff(want, value))
	}
}

func writePublicExample(dir, name string, v any) error {
	if os.Getenv("CI") != "" {
		return fmt.Errorf("公共示例 %s 不能在 CI 中生成", name)
	}
	value, err := normalize(v)
	if err != nil {
		return fmt.Errorf("public example %s: %w", name, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { //nolint:gosec // 公开契约夹具的目录需要保持仓库可读的 0755 权限。
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, name+".json"), encode(value), 0o644); err != nil { //nolint:gosec // 公开契约夹具需要保持仓库可读的 0644 权限。
		return fmt.Errorf("public example %s: %w", name, err)
	}
	return nil
}

// updateRequested 的 CI 防护见 gateway/README.md。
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
	content, err := os.ReadFile(filepath.Join(dir, name+".json")) //nolint:gosec // 路径由 contractsDir 与受控夹具名生成。
	if err != nil {
		t.Fatalf("golden %s: %v", name, err)
	}
	return content
}

func adapterDir() string { return contractsDir("adapter_v1", "golden") }

func publicExamplesDir() string { return contractsDir("public_v1", "examples") }

// contractsDir 相对本文件定位：夹具被不同目录深度的包共用，不能依赖工作目录；代价是 go test -trimpath 下不可用。
func contractsDir(parts ...string) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(append([]string{filepath.Dir(file), "..", "..", "contracts"}, parts...)...)
}

func read(dir, name string) (any, error) {
	content, err := os.ReadFile(filepath.Join(dir, name+".json")) //nolint:gosec // 路径由 contractsDir 与受控夹具名生成。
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
