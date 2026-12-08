package docgen

import (
	"fmt"
	"io/fs"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/alphafeed"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/futunn"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/ths"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tickflow"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tiingo"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tushare"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/twelvedata"
)

// notApplicable 表示该维度对此能力无意义（manifest 中声明为空）。
const notApplicable = "—"

// providerFacts 是发布实现事实的 Provider 及其声明入口；未列入的 Provider 文档没有事实表区块。
var providerFacts = map[string]func() []providers.Fact{
	"alphafeed":  alphafeed.DocumentedFacts,
	"futunn":     futunn.DocumentedFacts,
	"ths":        ths.DocumentedFacts,
	"tickflow":   tickflow.DocumentedFacts,
	"tiingo":     tiingo.DocumentedFacts,
	"tushare":    tushare.DocumentedFacts,
	"twelvedata": twelvedata.DocumentedFacts,
}

// providerDocumentNames 列出每份 manifest 对应的 Provider 文档名；新增 Provider 必须同时补上文档锚点。
func providerDocumentNames() ([]string, error) {
	paths, err := fs.Glob(configs.FS, "providers/*.yaml")
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(paths))
	for _, path := range paths {
		names = append(names, strings.TrimSuffix(strings.TrimPrefix(path, "providers/"), ".yaml"))
	}
	slices.Sort(names)
	return names, nil
}

// variantDefaultsTable 汇总各 Provider 的 variant 集合与缺省 variant：variant 集合取自能力的并集，
// 缺省值与按资产类型的覆盖取自 manifest，公共文档不再手抄这份清单。
func variantDefaultsTable() (string, error) {
	names, err := providerDocumentNames()
	if err != nil {
		return "", err
	}
	rows := make([][]string, 0, len(names))
	for _, name := range names {
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
		if err != nil {
			return "", err
		}
		variants := map[string]bool{}
		for _, capability := range manifest.Capabilities {
			for _, variant := range capability.Variants {
				variants[variant] = true
			}
		}
		overrides := make([]string, 0, len(manifest.DefaultVariantByAsset))
		for asset, variant := range manifest.DefaultVariantByAsset {
			overrides = append(overrides, asset+" → "+variant)
		}
		slices.Sort(overrides)
		rows = append(rows, []string{name, strings.Join(sortedNames(variants), "、"), manifest.DefaultVariant, strings.Join(overrides, "、")})
	}
	return table([]string{"Provider", "variant 集合", "default_variant", "按资产类型的覆盖"}, rows), nil
}

// providerDocumentBlocks 从 manifest 渲染某份 Provider 文档的受管区块：能力声明、历史覆盖与实现事实。
func providerDocumentBlocks(name string) (map[string]string, error) {
	manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
	if err != nil {
		return nil, err
	}
	blocks := map[string]string{
		name + "-capabilities": table([]string{
			"data_type", "market", "asset_type", "variant", "interval", "adjust", "delivery", "exchanges", "operation", "标准字段",
		}, capabilityRows(manifest)),
		name + "-history": table([]string{"data_type", "market", "asset_type", "variant", "历史覆盖"}, historyRows(manifest)),
	}
	if documented, ok := providerFacts[name]; ok {
		content, err := factsTable(documented())
		if err != nil {
			return nil, fmt.Errorf("provider %s: %w", name, err)
		}
		blocks[name+"-facts"] = content
	}
	return blocks, nil
}

func joinAssets(values []domain.AssetType) string {
	if len(values) == 0 {
		return notApplicable
	}
	items := make([]string, 0, len(values))
	for _, value := range values {
		items = append(items, string(value))
	}
	return strings.Join(items, "、")
}

func joinIntervals(entries []providers.IntervalEntry) string {
	if len(entries) == 0 {
		return notApplicable
	}
	items := make([]string, 0, len(entries))
	for _, entry := range entries {
		items = append(items, entry.Code)
	}
	return strings.Join(items, "、")
}

func joinAdjusts(values []domain.Adjust) string {
	if len(values) == 0 {
		return notApplicable
	}
	items := make([]string, 0, len(values))
	for _, value := range values {
		items = append(items, string(value))
	}
	return strings.Join(items, "、")
}

// exchangeScope 写出按市场收窄的交易所范围；未声明时留空，表示继承公共命名空间。
func exchangeScope(exchanges map[string][]string) string {
	markets := make([]string, 0, len(exchanges))
	for market := range exchanges {
		markets = append(markets, market)
	}
	slices.Sort(markets)
	items := make([]string, 0, len(markets))
	for _, market := range markets {
		items = append(items, market+"："+strings.Join(exchanges[market], "、"))
	}
	return strings.Join(items, "；")
}

func sortedNames(names map[string]bool) []string {
	items := make([]string, 0, len(names))
	for name := range names {
		items = append(items, name)
	}
	slices.Sort(items)
	return items
}

// capabilityOperations 列出解析到该能力的 operation 名，判定口径与启动校验的六维展开一致：
// 无意义的维度必须同为空，有意义的维度必须落在能力声明的取值之内。
func capabilityOperations(manifest providers.Manifest, capability providers.Capability) []string {
	names := map[string]bool{}
	for _, operation := range manifest.Operations {
		match := operation.Match
		if match.DataType != capability.DataType || !slices.Contains(capability.Markets, match.Market) ||
			!slices.Contains(capability.AssetTypes, match.AssetType) || !slices.Contains(capability.Variants, match.Variant) {
			continue
		}
		intervalDeclared := match.Interval != nil && slices.ContainsFunc(capability.Intervals, func(entry providers.IntervalEntry) bool {
			return entry.Code == *match.Interval
		})
		adjustDeclared := match.Adjust != nil && slices.Contains(capability.Adjustments, *match.Adjust)
		if (match.Interval != nil) == (len(capability.Intervals) > 0) && (match.Interval == nil || intervalDeclared) &&
			(match.Adjust != nil) == (len(capability.Adjustments) > 0) && (match.Adjust == nil || adjustDeclared) {
			names[operation.Operation] = true
		}
	}
	return sortedNames(names)
}

// capabilityRows 把能力声明逐条展开；周期、复权为空表示该维度对此能力无意义。
func capabilityRows(manifest providers.Manifest) [][]string {
	rows := make([][]string, 0, len(manifest.Capabilities))
	for _, capability := range manifest.Capabilities {
		rows = append(rows, []string{
			string(capability.DataType), strings.Join(capability.Markets, "、"), joinAssets(capability.AssetTypes),
			strings.Join(capability.Variants, "、"), joinIntervals(capability.Intervals), joinAdjusts(capability.Adjustments),
			strings.Join(capability.Delivery, "、"), exchangeScope(capability.Exchanges),
			strings.Join(capabilityOperations(manifest, capability), "、"), strings.Join(capability.Fields, "、"),
		})
	}
	return rows
}

type historyGroup struct {
	text  string
	codes []string
}

// historyCoverage 把同一能力下历史覆盖相同的周期归为一组，写成「P1D、P1W → 2005-01-01 起」。
func historyCoverage(intervals []providers.IntervalEntry) string {
	groups := []historyGroup{}
	for _, entry := range intervals {
		text := historyText(entry.History)
		index := slices.IndexFunc(groups, func(group historyGroup) bool { return group.text == text })
		if index < 0 {
			groups = append(groups, historyGroup{text: text})
			index = len(groups) - 1
		}
		groups[index].codes = append(groups[index].codes, entry.Code)
	}
	items := make([]string, 0, len(groups))
	for _, group := range groups {
		items = append(items, strings.Join(group.codes, "、")+" → "+group.text)
	}
	return strings.Join(items, "；")
}

func historyText(history providers.History) string {
	parts := []string{}
	if history.Start != nil {
		parts = append(parts, moment(*history.Start)+" 起")
	}
	if history.End != nil {
		parts = append(parts, "至 "+moment(*history.End))
	}
	if history.RetentionDays != nil {
		parts = append(parts, fmt.Sprintf("滚动 %d 天", *history.RetentionDays))
	}
	if len(parts) == 0 {
		return "未声明"
	}
	return strings.Join(parts, "，")
}

// moment 把零点时刻写成日期，其余保留完整时间戳。
func moment(value time.Time) string {
	if hour, minute, second := value.Clock(); hour == 0 && minute == 0 && second == 0 {
		return value.Format("2006-01-02")
	}
	return value.Format(time.RFC3339)
}

// historyRows 逐条能力写出历史覆盖；没有周期维度的能力不适用。
func historyRows(manifest providers.Manifest) [][]string {
	rows := make([][]string, 0, len(manifest.Capabilities))
	for _, capability := range manifest.Capabilities {
		coverage := notApplicable
		if len(capability.Intervals) > 0 {
			coverage = historyCoverage(capability.Intervals)
		}
		rows = append(rows, []string{
			string(capability.DataType), strings.Join(capability.Markets, "、"), joinAssets(capability.AssetTypes),
			strings.Join(capability.Variants, "、"), coverage,
		})
	}
	return rows
}

// factsTable 把实现事实渲染成表；缺标签或缺取值即失败，避免文档出现空泛的行。
func factsTable(facts []providers.Fact) (string, error) {
	rows := make([][]string, 0, len(facts))
	for _, fact := range facts {
		if fact.Label == "" || fact.Value == nil {
			return "", fmt.Errorf("实现事实 %q 缺少标签或取值", fact.Label)
		}
		value := factValue(fact.Value)
		if fact.Unit != "" && isNumber(fact.Value) {
			value += " " + fact.Unit
		}
		rows = append(rows, []string{fact.Label, value})
	}
	return table([]string{"项目", "取值"}, rows), nil
}

func isNumber(value any) bool {
	switch reflect.ValueOf(value).Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

func isContainer(value reflect.Value) bool {
	switch value.Kind() {
	case reflect.Map, reflect.Slice, reflect.Array:
		return true
	}
	return false
}

// factValue 把声明的取值渲染成一格：映射按键排序写成 k → v，切片逐项连接，时长换算为易读单位。
func factValue(value any) string {
	return renderScalar(reflect.ValueOf(value))
}

func renderScalar(value reflect.Value) string {
	if !value.IsValid() {
		return "None"
	}
	// time.Duration 的底层类型是 int64，要先于数值分支识别。
	if value.Type() == reflect.TypeOf(time.Duration(0)) {
		return durationText(time.Duration(value.Int()))
	}
	switch value.Kind() {
	case reflect.Map:
		keys := value.MapKeys()
		slices.SortFunc(keys, func(left, right reflect.Value) int {
			return strings.Compare(mapKey(left), mapKey(right))
		})
		items := make([]string, 0, len(keys))
		for _, key := range keys {
			item := value.MapIndex(key)
			text := renderScalar(item)
			if isContainer(item) {
				text = "{" + text + "}"
			}
			items = append(items, mapKey(key)+" → "+text)
		}
		return strings.Join(items, "、")
	case reflect.Slice, reflect.Array:
		items := make([]string, 0, value.Len())
		for index := 0; index < value.Len(); index++ {
			items = append(items, renderScalar(value.Index(index)))
		}
		return strings.Join(items, "、")
	case reflect.String:
		if value.Len() == 0 {
			return "`\"\"`"
		}
		return "`" + value.String() + "`"
	case reflect.Bool:
		return strconv.FormatBool(value.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(value.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(value.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(value.Float(), 'f', -1, 64)
	case reflect.Struct, reflect.Pointer, reflect.Interface:
		return fmt.Sprint(value.Interface())
	}
	return fmt.Sprint(value.Interface())
}

func mapKey(key reflect.Value) string {
	if key.Kind() == reflect.String {
		return "`" + key.String() + "`"
	}
	return fmt.Sprint(key.Interface())
}

func durationText(value time.Duration) string {
	switch {
	case value%time.Hour == 0:
		return strconv.FormatInt(int64(value/time.Hour), 10) + " 小时"
	case value%time.Minute == 0:
		return strconv.FormatFloat(value.Minutes(), 'f', -1, 64) + " 分钟"
	}
	return strconv.FormatFloat(value.Seconds(), 'f', -1, 64) + " 秒"
}
