// Package schemacheck 为测试与公共示例生成工具提供离线 public_v1 Schema 校验。
package schemacheck

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// ErrInvalid 表示值不符合已加载的 Schema；Schema 加载和编译错误不属于此类。
var ErrInvalid = errors.New("值不符合 public_v1 schema")

const schemaBase = "file:///public_v1/schemas/"

var (
	once    sync.Once
	schemas map[string]*jsonschema.Schema
	problem error
)

// offlineLoader 拒绝加载任何外部 schema：资源只经 AddResource 在内存中登记。
type offlineLoader struct{}

func (offlineLoader) Load(string) (any, error) {
	return nil, fmt.Errorf("schemacheck 不加载外部 schema")
}

func compile() (map[string]*jsonschema.Schema, error) {
	// 文件定位和资源 URL 均不依赖工作目录；go test -trimpath 下文件定位不可用。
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
		handle, err := os.Open(filepath.Join(dir, entry.Name())) //nolint:gosec // 目录由 runtime.Caller 定位，文件名来自 os.ReadDir 的契约清单。
		if err != nil {
			return nil, err
		}
		document, decodeErr := jsonschema.UnmarshalJSON(handle)
		closeErr := handle.Close()
		if decodeErr != nil {
			return nil, fmt.Errorf("decode schema %s: %w", entry.Name(), decodeErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("close schema %s: %w", entry.Name(), closeErr)
		}
		if err := compiler.AddResource(schemaBase+entry.Name(), document); err != nil {
			return nil, fmt.Errorf("add schema %s: %w", entry.Name(), err)
		}
		names = append(names, strings.TrimSuffix(entry.Name(), ".json"))
	}
	slices.Sort(names)
	schemas := map[string]*jsonschema.Schema{}
	for _, name := range names {
		schema, err := compiler.Compile(schemaBase + name + ".json")
		if err != nil {
			return nil, fmt.Errorf("compile schema %s: %w", name, err)
		}
		schemas[name] = schema
	}
	return schemas, nil
}

func compiled(document string) (*jsonschema.Schema, error) {
	once.Do(func() { schemas, problem = compile() })
	if problem != nil {
		return nil, fmt.Errorf("加载 public_v1 schema: %w", problem)
	}
	schema, ok := schemas[document]
	if !ok {
		return nil, fmt.Errorf("public_v1 没有 schema %q", document)
	}
	return schema, nil
}

// Validate 校验 value；只有值不符合 Schema 时返回包裹 ErrInvalid 的错误。
func Validate(document string, value any) error {
	schema, err := compiled(document)
	if err != nil {
		return err
	}
	if err := schema.Validate(value); err != nil {
		rendered, _ := json.MarshalIndent(value, "", "  ")
		return fmt.Errorf("%w: 响应不符合 %s: %w\n%s", ErrInvalid, document, err, rendered)
	}
	return nil
}

// Documents 返回已编译 Schema 的名称。
func Documents() ([]string, error) {
	once.Do(func() { schemas, problem = compile() })
	if problem != nil {
		return nil, fmt.Errorf("加载 public_v1 schema: %w", problem)
	}
	names := make([]string, 0, len(schemas))
	for name := range schemas {
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}
