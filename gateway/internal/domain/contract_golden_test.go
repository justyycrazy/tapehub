package domain

import (
	"sort"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/golden"
)

// 词表与三段式词法同时由 adapters 的 Python 测试对照同一份夹具。
func TestContractVocabularyGolden(t *testing.T) {
	instruments := map[string]*string{}
	for _, input := range []string{
		"cn-shfe-cu2701", "global-otc-audusd", "US-NASDAQ-BRK.B", "CN-DCE-M2701C3500.5",
		"CN-SSE", "1CN-SSE-600000", "CN-SSE-600 000", "CN-SSE-600000-EXTRA",
	} {
		var code *string
		if instrument, err := ParseInstrument(input); err == nil {
			value := instrument.Code()
			code = &value
		}
		instruments[input] = code
	}
	golden.Check(t, "vocabulary", map[string]any{
		"asset_types": registryNames(assetTypes),
		"adjustments": registryNames(adjustments),
		"instruments": instruments,
	})
}

func registryNames[T ~string](registry map[T]struct{}) []string {
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, string(name))
	}
	sort.Strings(names)
	return names
}
