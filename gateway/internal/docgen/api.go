package docgen

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/fileio"
	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
)

type vocabulary struct {
	AssetTypes         []string       `json:"asset_types"`
	Adjustments        []string       `json:"adjustments"`
	IntervalExamples   []string       `json:"interval_examples"`
	IntervalLimits     map[string]int `json:"interval_limits"`
	StreamStatuses     []string       `json:"stream_statuses"`
	StreamCloseReasons []string       `json:"stream_close_reasons"`
	ErrorStatus        map[string]int `json:"error_status"`
}

type instrumentNamespaces struct {
	Markets         map[string][]string      `json:"markets"`
	Options         map[string][]string      `json:"options"`
	CNSecurities    []instrumentSecurityRule `json:"cn_securities"`
	ForexCurrencies []string                 `json:"forex_currencies"`
}

type instrumentSecurityRule struct {
	Prefix     string `json:"prefix"`
	Candidates []struct {
		Exchange  string `json:"exchange"`
		AssetType string `json:"asset_type"`
	} `json:"candidates"`
}

func goldenBlock(root, name string) (string, error) {
	path := filepath.Join(root, "contracts", "public_v1", "examples", name+".json")
	content, err := fileio.ReadFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return "", err
	}
	var value any
	if err := json.Unmarshal(content, &value); err != nil {
		return "", fmt.Errorf("decode %s: %w", path, err)
	}
	return fenced("json", string(content)), nil
}

func apiDocumentBlocks(root string) (map[string]string, error) {
	contract, err := publiccontract.Load(filepath.Join(root, "contracts", "public_v1", "api.json"))
	if err != nil {
		return nil, err
	}
	contracts := filepath.Join(root, "contracts", "public_v1")
	vocabulary, err := readJSON[vocabulary](filepath.Join(contracts, "vocabulary.json"))
	if err != nil {
		return nil, err
	}
	fields, err := fieldBlocks(root)
	if err != nil {
		return nil, err
	}
	instruments, err := readJSON[instrumentNamespaces](filepath.Join(contracts, "instrument.json"))
	if err != nil {
		return nil, err
	}
	blocks := map[string]string{}
	addRequests := func(id string, names ...string) error {
		content, err := requestBlock(contract, names...)
		if err != nil {
			return err
		}
		blocks[id] = content
		return nil
	}
	if err := addRequests("health-request", "health"); err != nil {
		return nil, err
	}
	if err := addRequests("capabilities-requests", "capabilities_filtered", "provider_capabilities"); err != nil {
		return nil, err
	}
	if err := addRequests("bars-request", "bars"); err != nil {
		return nil, err
	}
	if err := addRequests("quote-request", "quote"); err != nil {
		return nil, err
	}
	if err := addRequests("stream-request", "stream"); err != nil {
		return nil, err
	}
	if err := addRequests("resolve-requests", "resolve_index", "resolve_us_exchange", "resolve_continuous", "resolve_contract"); err != nil {
		return nil, err
	}
	for _, item := range []struct {
		id     string
		sample string
	}{{"health-response", "health"}, {"bars-response", "bars"}, {"error-response", "error"}} {
		content, err := goldenBlock(root, item.sample)
		if err != nil {
			return nil, err
		}
		blocks[item.id] = content
	}

	// SSE 帧由 stream schema 声明：event 常量决定 data 的字段。
	frames, err := streamFrames(root)
	if err != nil {
		return nil, err
	}
	eventLabels := map[string]string{
		"status": "状态通知，取值见下方状态表", "quote": "与快照同构", "heartbeat": "空闲保活，含冷订阅等待期",
	}
	events := make([]string, 0, len(frames))
	for _, frame := range frames {
		events = append(events, frame.event)
	}
	if err := ensureLabels("SSE event", events, eventLabels); err != nil {
		return nil, err
	}
	rows := [][]string{}
	for _, frame := range frames {
		rows = append(rows, []string{frame.event, "`{" + strings.Join(frame.fields, ",") + "}`", eventLabels[frame.event]})
	}
	blocks["stream-events"] = table([]string{"event", "data", "语义"}, rows)

	type statusLabel struct {
		terminal string
		meaning  string
	}
	statusLabels := map[string]statusLabel{
		"subscribed":            {"否", "首个业务事件及恢复确认"},
		"upstream_disconnected": {"否", "过渡态"},
		"recycling":             {"否", "TqSdk 代际重建"},
		"idle_unsubscribed":     {"是", "空闲退订"},
		"stream_closed":         {"是", "可含 reason"},
	}
	if err := ensureLabels("stream status", vocabulary.StreamStatuses, statusLabels); err != nil {
		return nil, err
	}
	rows = [][]string{}
	for _, status := range vocabulary.StreamStatuses {
		label := statusLabels[status]
		rows = append(rows, []string{"`" + status + "`", label.terminal, label.meaning})
	}
	blocks["stream-statuses"] = table([]string{"status", "是否终态", "含义"}, rows)

	reasonLabels := map[string]string{
		"provider_disabled":   "Provider 被禁用",
		"subscription_failed": "标的权限、存在性等确定性订阅失败",
		"reconnect_exhausted": "内部 SSE 冷流重连耗尽",
		"server_shutdown":     "服务停机",
		"quote_not_ready":     "冷流首个 `subscribed` 超时",
		"upstream_error":      "上游错误",
	}
	if err := ensureLabels("stream close reason", vocabulary.StreamCloseReasons, reasonLabels); err != nil {
		return nil, err
	}
	rows = [][]string{}
	for _, reason := range vocabulary.StreamCloseReasons {
		rows = append(rows, []string{"`" + reason + "`", reasonLabels[reason]})
	}
	blocks["stream-close-reasons"] = table([]string{"reason", "含义"}, rows)

	markets := make([]string, 0, len(instruments.Markets))
	for market := range instruments.Markets {
		markets = append(markets, market)
	}
	slices.Sort(markets)
	rows = [][]string{}
	for _, market := range markets {
		exchanges := slices.Clone(instruments.Markets[market])
		slices.Sort(exchanges)
		rows = append(rows, []string{market, strings.Join(exchanges, "、")})
	}
	blocks["instrument-markets"] = table([]string{"market", "exchanges"}, rows)
	options := make([]string, 0, len(instruments.Options))
	for option := range instruments.Options {
		options = append(options, option)
	}
	slices.Sort(options)
	rows = [][]string{}
	for _, option := range options {
		exchanges := slices.Clone(instruments.Options[option])
		slices.Sort(exchanges)
		rows = append(rows, []string{"`" + option + "`", strings.Join(exchanges, "、")})
	}
	blocks["instrument-options"] = table([]string{"asset_type", "exchanges"}, rows)

	// 号段规则按候选合并：同一组候选的号段写成一行，行与行内都保持解析时的匹配顺序。
	prefixGroups := map[string][]string{}
	groupOrder := []string{}
	for _, rule := range instruments.CNSecurities {
		candidates := make([]string, 0, len(rule.Candidates))
		for _, candidate := range rule.Candidates {
			candidates = append(candidates, "`"+candidate.Exchange+"` / `"+candidate.AssetType+"`")
		}
		text := strings.Join(candidates, "、")
		if _, seen := prefixGroups[text]; !seen {
			groupOrder = append(groupOrder, text)
		}
		prefixGroups[text] = append(prefixGroups[text], "`"+rule.Prefix+"`")
	}
	rows = [][]string{}
	for _, text := range groupOrder {
		rows = append(rows, []string{strings.Join(prefixGroups[text], "、"), text})
	}
	blocks["instrument-cn-securities"] = table([]string{"号段", "候选（交易所 / asset_type）"}, rows)

	currencies := make([]string, 0, len(instruments.ForexCurrencies))
	for _, currency := range instruments.ForexCurrencies {
		currencies = append(currencies, "`"+currency+"`")
	}
	blocks["instrument-forex-currencies"] = table([]string{"Forex 允许的币种"}, [][]string{{strings.Join(currencies, "、")}})

	assetLabels := map[string]string{
		"stock": "股票", "index": "指数", "etf": "ETF", "contract": "期货合约",
		"continuous": "主连", "weighted-index": "加权指数", "commodity-option": "商品期权",
		"index-option": "股指期权", "etf-option": "ETF 期权", "forex": "外汇", "crypto": "加密货币",
	}
	if err := ensureLabels("asset_type", vocabulary.AssetTypes, assetLabels); err != nil {
		return nil, err
	}
	rows = [][]string{}
	for _, asset := range vocabulary.AssetTypes {
		rows = append(rows, []string{"`" + asset + "`", assetLabels[asset]})
	}
	blocks["asset-types"] = table([]string{"asset_type", "含义"}, rows)

	adjustLabels := map[string]string{"none": "不复权", "qfq": "前复权", "hfq": "后复权"}
	if err := ensureLabels("adjust", vocabulary.Adjustments, adjustLabels); err != nil {
		return nil, err
	}
	rows = [][]string{}
	for _, adjust := range vocabulary.Adjustments {
		rows = append(rows, []string{"`" + adjust + "`", adjustLabels[adjust]})
	}
	blocks["adjustments"] = table([]string{"adjust", "含义"}, rows)

	intervalLabels := map[string]string{
		"PT1S": "秒", "PT1M": "分钟", "PT1H": "小时", "P1D": "日", "P1W": "周", "P1M": "月",
	}
	if err := ensureLabels("interval 示例", vocabulary.IntervalExamples, intervalLabels); err != nil {
		return nil, err
	}
	rows = [][]string{}
	for _, interval := range vocabulary.IntervalExamples {
		rows = append(rows, []string{"`" + interval + "`", intervalLabels[interval]})
	}
	blocks["interval-examples"] = table([]string{"interval", "周期"}, rows)

	type intervalLimitLabel struct {
		name    string
		pattern string
	}
	limitLabels := map[string]intervalLimitLabel{
		"second": {"秒", "PT{n}S"}, "minute": {"分钟", "PT{n}M"}, "hour": {"小时", "PT{n}H"},
		"day": {"日", "P{n}D"}, "week": {"周", "P{n}W"}, "month": {"月", "P{n}M"},
	}
	limits := make([]string, 0, len(vocabulary.IntervalLimits))
	for name := range vocabulary.IntervalLimits {
		limits = append(limits, name)
	}
	slices.Sort(limits)
	if err := ensureLabels("interval 上限", limits, limitLabels); err != nil {
		return nil, err
	}
	rows = [][]string{}
	for _, name := range limits {
		label := limitLabels[name]
		rows = append(rows, []string{label.name, "`" + label.pattern + "`", strconv.Itoa(vocabulary.IntervalLimits[name])})
	}
	blocks["interval-limits"] = table([]string{"分量", "写法", "上限"}, rows)

	errorLabels := map[string]string{
		"INVALID_REQUEST":             "参数或标准代码校验失败",
		"UNAUTHORIZED":                "入站 API Key 缺失/错误",
		"PROVIDER_NOT_FOUND":          "Provider 不存在",
		"PROVIDER_DISABLED":           "Provider 被禁用、凭据不完整，或远程 adapter 未注册/租约过期（后两者 `details.reason` 为 `adapter_not_registered` 或 `adapter_heartbeat_expired`）",
		"PROVIDER_NOT_IMPLEMENTED":    "显式启用后运行前提仍缺失，如私钥不可读",
		"UNSUPPORTED_CAPABILITY":      "能力/operation/流不支持",
		"NO_PROVIDER_AVAILABLE":       "auto 无可用候选",
		"UPSTREAM_TIMEOUT":            "上游整体超时",
		"UPSTREAM_RATE_LIMITED":       "上游限频",
		"UPSTREAM_ERROR":              "上游其他错误或契约违背",
		"QUOTE_NOT_READY":             "Tiingo/Twelve Data/TqSdk 冷订阅首包未就绪",
		"CONCURRENCY_LIMIT":           "网关侧在飞上游调用达到上限（可按 Provider 分组），或 Python adapter/TqSdk Runtime 侧在飞请求达到上限",
		"STREAM_LIMIT_REACHED":        "SSE 客户端达到上限",
		"CLIENT_RATE_LIMITED":         "入站固定窗口限流",
		"UPSTREAM_SUBSCRIPTION_LIMIT": "Tiingo/Twelve Data 并发订阅 symbol 达到软上限",
		"NOT_FOUND":                   "未知路径",
		"METHOD_NOT_ALLOWED":          "已知路径但方法不匹配，响应携带端点允许的 `Allow` 方法",
	}
	errorCodes := make([]string, 0, len(vocabulary.ErrorStatus))
	for code := range vocabulary.ErrorStatus {
		if !strings.HasPrefix(code, "ADAPTER_") {
			errorCodes = append(errorCodes, code)
		}
	}
	slices.Sort(errorCodes)
	if err := ensureLabels("公共错误码", errorCodes, errorLabels); err != nil {
		return nil, err
	}
	rows = [][]string{}
	for _, code := range errorCodes {
		rows = append(rows, []string{code, strconv.Itoa(vocabulary.ErrorStatus[code]), errorLabels[code]})
	}
	blocks["error-codes"] = table([]string{"错误码", "HTTP", "含义"}, rows)
	maps.Copy(blocks, fields)
	variants, err := variantDefaultsTable()
	if err != nil {
		return nil, err
	}
	blocks["variant-defaults"] = variants
	return blocks, nil
}
