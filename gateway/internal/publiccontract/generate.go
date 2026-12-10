package publiccontract

import (
	"path/filepath"
	"slices"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/application"
	"github.com/justyycrazy/tapehub/gateway/internal/artifact"
)

// GenerateAll 从实现导出 public_v1 的机器制品：词表、标的命名空间与 JSON Schema；check 时只比对，不写文件。
func GenerateAll(output string, check bool) error {
	resolver, err := application.LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		return err
	}
	schemas, err := SchemaDocuments()
	if err != nil {
		return err
	}
	files := map[string]any{
		"vocabulary.json": Vocabulary(),
		"instrument.json": InstrumentNamespace(resolver.StandardCombinations(), resolver.CNSecurityPrefixRules(), resolver.ForexCurrencies()),
	}
	for name, document := range schemas {
		files[filepath.Join("schemas", name+".json")] = document
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if err := artifact.WriteJSONOrCheck(filepath.Join(output, name), files[name], check); err != nil {
			return err
		}
	}
	return nil
}
