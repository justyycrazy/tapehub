// Package schematest 把 schemacheck 的错误转换为测试断言，只被 _test.go 引用。
package schematest

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/schemacheck"
)

// Validate 用 public_v1/schemas/<document>.json 校验 value，不符合即测试失败。
func Validate(t testing.TB, document string, value any) {
	t.Helper()
	if err := schemacheck.Validate(document, value); err != nil {
		t.Fatal(err)
	}
}

// MustReject 断言 value 不符合 <document>.json，用来证明校验确实生效。
func MustReject(t testing.TB, document string, value any) {
	t.Helper()
	err := schemacheck.Validate(document, value)
	if err == nil {
		rendered, _ := json.MarshalIndent(value, "", "  ")
		t.Fatalf("值意外符合 %s schema:\n%s", document, rendered)
	}
	if !errors.Is(err, schemacheck.ErrInvalid) {
		t.Fatal(err)
	}
}

// Documents 返回已编译 schema 的名称，供测试遍历。
func Documents(t testing.TB) []string {
	t.Helper()
	names, err := schemacheck.Documents()
	if err != nil {
		t.Fatal(err)
	}
	return names
}
