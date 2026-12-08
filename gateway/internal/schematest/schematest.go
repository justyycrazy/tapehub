// Package schematest 供测试用 public_v1 的 JSON Schema 校验真实响应。
// 只被 _test.go 引用，校验库不进入服务二进制；schema 全部在启动时从仓库读入并编译，不访问网络。
package schematest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

var (
	once    sync.Once
	schemas map[string]*jsonschema.Schema
	problem error
)

// offlineLoader 拒绝加载任何外部 schema：资源只经 AddResource 在内存中登记。
type offlineLoader struct{}

func (offlineLoader) Load(string) (any, error) {
	return nil, fmt.Errorf("schematest 不加载外部 schema")
}

func compile() (map[string]*jsonschema.Schema, error) {
	// 相对本文件定位 contracts/public_v1/schemas；不能依赖工作目录，代价是 go test -trimpath 下不可用。
	_, file, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(file), "..", "..", "contracts", "public_v1", "schemas")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(offlineLoader{})
	names := []string{}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name()[0] == '.' || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		handle, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		document, err := jsonschema.UnmarshalJSON(handle)
		handle.Close()
		if err != nil {
			return nil, fmt.Errorf("decode schema %s: %w", entry.Name(), err)
		}
		if err := compiler.AddResource(entry.Name(), document); err != nil {
			return nil, fmt.Errorf("add schema %s: %w", entry.Name(), err)
		}
		names = append(names, strings.TrimSuffix(entry.Name(), ".json"))
	}
	slices.Sort(names)
	schemas := map[string]*jsonschema.Schema{}
	for _, name := range names {
		schema, err := compiler.Compile(name + ".json")
		if err != nil {
			return nil, fmt.Errorf("compile schema %s: %w", name, err)
		}
		schemas[name] = schema
	}
	return schemas, nil
}

func compiled(t testing.TB, document string) *jsonschema.Schema {
	t.Helper()
	once.Do(func() { schemas, problem = compile() })
	if problem != nil {
		t.Fatalf("加载 public_v1 schema: %v", problem)
	}
	schema, ok := schemas[document]
	if !ok {
		t.Fatalf("public_v1 没有 schema %q", document)
	}
	return schema
}

// Validate 用 public_v1/schemas/<document>.json 校验 value，不符合即测试失败。
func Validate(t testing.TB, document string, value any) {
	t.Helper()
	if err := compiled(t, document).Validate(value); err != nil {
		rendered, _ := json.MarshalIndent(value, "", "  ")
		t.Fatalf("响应不符合 %s schema: %v\n%s", document, err, rendered)
	}
}

// MustReject 断言 value 不符合 <document>.json，用来证明校验确实生效。
func MustReject(t testing.TB, document string, value any) {
	t.Helper()
	if err := compiled(t, document).Validate(value); err == nil {
		rendered, _ := json.MarshalIndent(value, "", "  ")
		t.Fatalf("值意外符合 %s schema:\n%s", document, rendered)
	}
}

// Documents 返回已编译 schema 的名称，供测试遍历。
func Documents(t testing.TB) []string {
	t.Helper()
	once.Do(func() { schemas, problem = compile() })
	if problem != nil {
		t.Fatalf("加载 public_v1 schema: %v", problem)
	}
	names := make([]string, 0, len(schemas))
	for name := range schemas {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
