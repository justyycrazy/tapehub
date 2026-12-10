package docgen

import (
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func blockRows(t *testing.T, block string) []string {
	t.Helper()
	lines := strings.Split(block, "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[1], "| ---") {
		t.Fatalf("block is not a table:\n%s", block)
	}
	return lines[2:]
}

// 每份 manifest 都有对应的 Provider 文档区块：能力表与历史覆盖表的行数等于能力条数，每个 operation 都被列出。
func TestProviderBlocksCoverEveryManifest(t *testing.T) {
	names, err := providerDocumentNames()
	if err != nil || len(names) == 0 {
		t.Fatalf("provider documents = %v, %v", names, err)
	}
	for _, name := range names {
		blocks, err := providerDocumentBlocks(name)
		if err != nil {
			t.Fatalf("provider %s: %v", name, err)
		}
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
		if err != nil {
			t.Fatal(err)
		}
		capabilities := blockRows(t, blocks[name+"-capabilities"])
		history := blockRows(t, blocks[name+"-history"])
		if len(capabilities) != len(manifest.Capabilities) || len(history) != len(manifest.Capabilities) {
			t.Errorf("%s: %d capability rows and %d history rows, want %d", name, len(capabilities), len(history), len(manifest.Capabilities))
		}
		for _, operation := range manifest.Operations {
			if !strings.Contains(blocks[name+"-capabilities"], operation.Operation) {
				t.Errorf("%s: operation %s is missing from the capability table", name, operation.Operation)
			}
		}
		// 实现事实表只在声明了入口的 Provider 上出现，标签不重复。
		facts, documented := blocks[name+"-facts"]
		if _, declared := providerFacts[name]; documented != declared {
			t.Errorf("%s: facts block present = %v, facts entry declared = %v", name, documented, declared)
		}
		if !documented {
			continue
		}
		seen := map[string]bool{}
		for _, row := range blockRows(t, facts) {
			label := strings.SplitN(strings.TrimPrefix(row, "| "), " | ", 2)[0]
			if seen[label] {
				t.Errorf("%s: duplicated fact %q", name, label)
			}
			seen[label] = true
		}
	}
}

// operation 归属能力的判定与启动校验的六维展开同口径：落在能力取值之外的组合不列出。
func TestCapabilityOperationsFollowSixDimensionExpansion(t *testing.T) {
	adjust := domain.MustAdjust("none")
	manifest := providers.Manifest{Capabilities: []providers.Capability{{
		DataType: domain.MustDataType("bars"), Markets: []string{"CN"}, AssetTypes: []domain.AssetType{domain.MustAssetType("stock")},
		Variants: []string{"a", "b"}, Intervals: []providers.IntervalEntry{{Code: "P1D"}, {Code: "P1W"}}, Adjustments: []domain.Adjust{adjust},
	}}, Operations: []providers.Operation{
		{Match: providers.OperationMatch{DataType: domain.MustDataType("bars"), Market: "CN", AssetType: domain.MustAssetType("stock"), Interval: ptr("P1D"), Adjust: &adjust, Variant: "a"}, Operation: "op_daily"},
		{Match: providers.OperationMatch{DataType: domain.MustDataType("bars"), Market: "CN", AssetType: domain.MustAssetType("stock"), Interval: ptr("P1W"), Adjust: &adjust, Variant: "b"}, Operation: "op_weekly"},
		{Match: providers.OperationMatch{DataType: domain.MustDataType("bars"), Market: "CN", AssetType: domain.MustAssetType("stock"), Interval: ptr("P1M"), Adjust: &adjust, Variant: "a"}, Operation: "op_outside"},
		{Match: providers.OperationMatch{DataType: domain.MustDataType("quotes"), Market: "CN", AssetType: domain.MustAssetType("stock"), Variant: "a"}, Operation: "op_quote"},
	}}

	got := capabilityOperations(manifest, manifest.Capabilities[0])

	if strings.Join(got, ",") != "op_daily,op_weekly" {
		t.Fatalf("capability operations = %v, want [op_daily op_weekly]", got)
	}
}

func TestHistoryCoverageGrouping(t *testing.T) {
	start := time.Date(2005, 1, 1, 0, 0, 0, 0, domain.Beijing)
	retention := 1825
	coverage := historyCoverage([]providers.IntervalEntry{
		{Code: "P1D", History: providers.History{Start: &start}},
		{Code: "P1M", History: providers.History{RetentionDays: &retention}},
		{Code: "P1W", History: providers.History{Start: &start}},
	})

	if coverage != "P1D、P1W → 2005-01-01 起；P1M → 滚动 1825 天" {
		t.Fatalf("history coverage = %q", coverage)
	}
	if historyText(providers.History{}) != "未声明" || historyText(providers.History{End: &start}) != "至 2005-01-01" {
		t.Error("history text does not describe start, end and retention")
	}
}

func TestFactValueRendersDeclarations(t *testing.T) {
	tests := map[string]struct {
		value any
		want  string
	}{
		"map sorted by key":  {map[string]int{"PT1M": 1, "P1D": 2, "PT5M": 6}, "`P1D` → 2、`PT1M` → 1、`PT5M` → 6"},
		"nested map":         {map[string][]string{"stock": {"SH", "SZ"}}, "`stock` → {`SH`、`SZ`}"},
		"named string type":  {map[domain.Adjust]string{domain.MustAdjust("qfq"): "forward"}, "`qfq` → `forward`"},
		"empty string value": {map[string]string{"none": ""}, "`none` → `\"\"`"},
		"slice keeps order":  {[]string{"open_oi", "close_oi"}, "`open_oi`、`close_oi`"},
		"duration seconds":   {20 * time.Second, "20 秒"},
		"duration minutes":   {30 * time.Minute, "30 分钟"},
		"duration hours":     {2 * time.Hour, "2 小时"},
		"float no exponent":  {100.0, "100"},
		"nil":                {nil, "None"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := factValue(test.value); got != test.want {
				t.Fatalf("factValue() = %q, want %q", got, test.want)
			}
		})
	}
	table, err := factsTable([]providers.Fact{
		{Label: "单次上限", Value: 2000, Unit: "行"},
		{Label: "后缀", Value: map[string]string{"SHFE": "SHF"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if table != "| 项目 | 取值 |\n| --- | --- |\n| 单次上限 | 2000 行 |\n| 后缀 | `SHFE` → `SHF` |" {
		t.Fatalf("facts table = %q", table)
	}
	if _, err := factsTable([]providers.Fact{{Value: 1}}); err == nil {
		t.Error("expected a fact without label to be rejected")
	}
}

func ptr(value string) *string { return &value }
