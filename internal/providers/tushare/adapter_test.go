package tushare

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/configs"
	"github.com/justyycrazy/tapehub/internal/config"
	"github.com/justyycrazy/tapehub/internal/domain"
	"github.com/justyycrazy/tapehub/internal/providers"
)

func testManifest(t *testing.T) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/tushare.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func query(asset domain.AssetType, instrument, interval string, adjust domain.Adjust, start, end time.Time, offset, limit int) domain.BarQuery {
	parsed, _ := domain.ParseInstrument(instrument)
	return domain.BarQuery{AssetType: asset, Instrument: parsed, Interval: interval, Start: start, End: end, Adjust: adjust, Variant: "tushare", Offset: offset, Limit: limit}
}

func beijing(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339, value)
	return parsed
}

func mustInstrument(code string) domain.Instrument {
	instrument, _ := domain.ParseInstrument(code)
	return instrument
}

// stockRows pro_bar（daily）输出行：日线上游 vol 手、amount 千元。
func stockRows(days []string) []map[string]any {
	rows := make([]map[string]any, 0, len(days))
	for _, day := range days {
		rows = append(rows, map[string]any{
			"ts_code": "600000.SH", "trade_date": strings.ReplaceAll(day, "-", ""), "open": 10.0, "high": 10.3,
			"low": 9.9, "close": 10.2, "pre_close": 10.1, "change": 0.1, "pct_chg": 1.0, "vol": 12345.0, "amount": 12345.0,
		})
	}
	return rows
}

func futuresRows(days []string) []map[string]any {
	rows := make([]map[string]any, 0, len(days))
	for _, day := range days {
		rows = append(rows, map[string]any{
			"ts_code": "CU2401.SHF", "trade_date": strings.ReplaceAll(day, "-", ""), "pre_close": 68100.0, "pre_settle": 68150.0,
			"open": 68200.0, "high": 68400.0, "low": 68000.0, "close": 68300.0, "settle": 68250.0,
			"vol": 54321.0, "amount": 37100.0, "oi": 100000.0,
		})
	}
	return rows
}

func optionRows(days []string) []map[string]any {
	rows := make([]map[string]any, 0, len(days))
	for _, day := range days {
		rows = append(rows, map[string]any{
			"ts_code": "10012437.SH", "trade_date": strings.ReplaceAll(day, "-", ""), "exchange": "SSE",
			"pre_settle": 0.108, "pre_close": 0.1139, "open": 0.115, "high": 0.118, "low": 0.112,
			"close": 0.1139, "settle": 0.1139, "vol": 18942.0, "amount": 1737.033, "oi": 11987.0,
		})
	}
	return rows
}

func response(apiName string, rows []map[string]any) map[string]any {
	fields := make([]any, 0)
	if len(rows) > 0 {
		for name := range rows[0] {
			fields = append(fields, name)
		}
	}
	items := make([]any, 0, len(rows))
	for _, row := range rows {
		// 按 fields 顺序重排，模拟官方 fields×items 结构
		values := make([]any, 0, len(fields))
		for _, name := range fields {
			values = append(values, row[name.(string)])
		}
		items = append(items, values)
	}
	return map[string]any{"code": 0, "msg": nil, "data": map[string]any{"fields": fields, "items": items}}
}

// callRecord 记录一次上游调用（api_name + params）。
type callRecord struct {
	APIName string
	Params  map[string]any
	Token   string
}

// newUpstream 按 api_name 返回响应，并记录全部调用。
func newUpstream(t *testing.T, byAPIName map[string][]map[string]any, seen *[]callRecord) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read body: %v", err)
			return
		}
		var frame struct {
			APIName string         `json:"api_name"`
			Token   string         `json:"token"`
			Params  map[string]any `json:"params"`
		}
		if json.Unmarshal(body, &frame) != nil {
			t.Errorf("bad request body: %s", body)
			return
		}
		if seen != nil {
			*seen = append(*seen, callRecord{APIName: frame.APIName, Params: frame.Params, Token: frame.Token})
		}
		rows, ok := byAPIName[frame.APIName]
		if !ok {
			rows = nil
		}
		if encoded, err := json.Marshal(response(frame.APIName, rows)); err == nil {
			_, _ = writer.Write(encoded)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestStockRequestAndResponseMapping(t *testing.T) {
	var seen []callRecord
	server := newUpstream(t, map[string][]map[string]any{
		"daily":      stockRows([]string{"2026-01-05", "2026-01-06"}),
		"adj_factor": []map[string]any{{"trade_date": "20260105", "adj_factor": 1.0}, {"trade_date": "20260106", "adj_factor": 1.0}},
	}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "test-token"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	// qfq 触发两跳：daily 数据 + adj_factor 因子；REST 数据接口无 adj 参数，
	// 复权由 adj_factor 换算（见 docs/providers/tushare.md）
	if len(seen) != 2 || seen[0].Token != "test-token" || seen[0].APIName != "daily" || seen[1].APIName != "adj_factor" {
		t.Fatalf("unexpected calls %+v", seen)
	}
	for key, expected := range map[string]any{"ts_code": "600000.SH", "start_date": "20260101", "end_date": "20260110"} {
		if seen[0].Params[key] != expected {
			t.Fatalf("param %s = %v, want %v", key, seen[0].Params[key], expected)
		}
	}
	if batch.Provider != "tushare" || batch.Partial {
		t.Fatalf("unexpected batch meta %+v", batch)
	}
	if len(batch.Bars) != 2 {
		t.Fatalf("unexpected bars %+v", batch)
	}
	bar := batch.Bars[0]
	if !bar.Timestamp.Equal(beijing("2026-01-05T00:00:00+08:00")) || *bar.Close != 10.2 {
		t.Fatalf("unexpected bar %+v", bar)
	}
	// 单位换算：vol 手→股（×100）、amount 千元→元（×1000）
	if *bar.Volume != 1234500.0 || *bar.Amount != 12345000.0 {
		t.Fatalf("unexpected units %+v", bar)
	}
	if bar.Extensions == nil || bar.Extensions["pre_close"] != 10.1 || bar.Extensions["pct_chg"] != 1.0 {
		t.Fatalf("unexpected extensions %+v", bar.Extensions)
	}
}

func TestBSEStockSuffix(t *testing.T) {
	// 北交所 BSE→BJ 后缀映射（920000.BJ daily 可用）
	tsCode, err := TSCode(query(domain.MustAssetType("stock"), "CN-BSE-920000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil || tsCode != "920000.BJ" {
		t.Fatalf("unexpected ts_code %s err %v", tsCode, err)
	}
}

func TestAdjustCallsFactorAndAppliesFormula(t *testing.T) {
	// qfq/hfq：第二跳 adj_factor，按因子换算 OHLC
	var seen []callRecord
	rows := stockRows([]string{"2026-01-05", "2026-01-06"})
	factorRows := []map[string]any{
		{"trade_date": "20260105", "adj_factor": 2.0},
		{"trade_date": "20260106", "adj_factor": 2.2},
	}
	server := newUpstream(t, map[string][]map[string]any{"daily": rows, "adj_factor": factorRows}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[1].APIName != "adj_factor" {
		t.Fatalf("unexpected calls %+v", seen)
	}
	// qfq：价 × 因子 ÷ 窗口最新因子（20260106 的 2.2）：
	// 2026-01-05 close = 10.2 × 2.0 / 2.2 ≈ 9.2727；2026-01-06 = 10.2（锚定原始价）
	if first, second := batch.Bars[0].Close, batch.Bars[1].Close; first == nil || second == nil {
		t.Fatalf("missing adjusted closes")
	} else if !closeTo(*first, 10.2*2.0/2.2) || !closeTo(*second, 10.2) {
		t.Fatalf("unexpected qfq closes %v %v", *first, *second)
	}
	// hfq：价 × 因子
	batch, err = adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("hfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	if *batch.Bars[0].Close != 10.2*2.0 || *batch.Bars[1].Close != 10.2*2.2 {
		t.Fatalf("unexpected hfq closes %v %v", *batch.Bars[0].Close, *batch.Bars[1].Close)
	}
	// extensions 恒基于原始价（复权不改写 pre_close/change/pct_chg）
	if batch.Bars[0].Extensions == nil || batch.Bars[0].Extensions["pre_close"] != 10.1 {
		t.Fatalf("extensions must stay raw: %+v", batch.Bars[0].Extensions)
	}
}

// closeTo 浮点近似比较（复权换算存在除法误差）。
func closeTo(actual, expected float64) bool {
	return actual >= expected*0.9999 && actual <= expected*1.0001
}

func TestWeeklyMonthlyUnitsPassthrough(t *testing.T) {
	// 周/月线上游实数据已是股/元（同窗求和互证：官方文档声明「手/千元」
	// 与实数据矛盾，比率精确 ×100/×1000），如实透传不再换算；
	// 周/月线无原生 pre_close 列：按升序前一根原始收盘价计算，窗口首根为 null
	var seen []callRecord
	server := newUpstream(t, map[string][]map[string]any{"weekly": weeklyRows([]string{"2026-01-05", "2026-01-12"}), "monthly": weeklyRows([]string{"2026-01-05"})}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
	for interval, api := range map[string]string{"P1W": "weekly", "P1M": "monthly"} {
		batch, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", interval, domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-31T00:00:00+08:00"), 0, 500))
		if err != nil {
			t.Fatal(err)
		}
		if seen[len(seen)-1].APIName != api {
			t.Fatalf("api for %s = %s, want %s", interval, seen[len(seen)-1].APIName, api)
		}
		if *batch.Bars[0].Volume != 12345.0 || *batch.Bars[0].Amount != 12345.0 {
			t.Fatalf("weekly/monthly units must pass through: %+v", batch.Bars[0])
		}
		// 窗口首根无前收不冒充；第二根起计算 pre_close/change/pct_chg
		if batch.Bars[0].Extensions != nil {
			if _, ok := batch.Bars[0].Extensions["pre_close"]; ok {
				t.Fatalf("first bar must have no pre_close: %+v", batch.Bars[0].Extensions)
			}
		}
	}
}

// weeklyRows 周/月线上游行：无 pre_close/change/pct_chg 原生列。
func weeklyRows(days []string) []map[string]any {
	rows := make([]map[string]any, 0, len(days))
	for _, day := range days {
		rows = append(rows, map[string]any{
			"ts_code": "600000.SH", "trade_date": strings.ReplaceAll(day, "-", ""), "open": 10.0,
			"high": 10.3, "low": 9.9, "close": 10.2, "vol": 12345.0, "amount": 12345.0,
		})
	}
	return rows
}

func TestIndexMapping(t *testing.T) {
	// 指数经 index_daily/index_weekly/index_monthly：ts_code/接口按资产类型
	// 显式分流，量额换算与股票日线同口径（指数日线 vol 手/amount 千元）
	var seen []callRecord
	server := newUpstream(t, map[string][]map[string]any{"index_daily": stockRows([]string{"2026-01-05"}), "index_weekly": stockRows([]string{"2026-01-05"}), "index_monthly": stockRows([]string{"2026-01-05"})}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("index"), "CN-SSE-000001", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	if seen[0].APIName != "index_daily" || seen[0].Params["ts_code"] != "000001.SH" {
		t.Fatalf("unexpected call %+v", seen[0])
	}
	if *batch.Bars[0].Volume != 1234500.0 || *batch.Bars[0].Amount != 12345000.0 {
		t.Fatalf("index daily units mismatch: %+v", batch.Bars[0])
	}
	if _, err = adapter.FetchBars(context.Background(), query(domain.MustAssetType("index"), "CN-SZSE-399001", "P1W", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
		t.Fatal(err)
	}
	if seen[len(seen)-1].APIName != "index_weekly" || seen[len(seen)-1].Params["ts_code"] != "399001.SZ" {
		t.Fatalf("unexpected SZSE index call %+v", seen[len(seen)-1])
	}
	// 指数拒绝范围 {SSE, SZSE}：BSE 指数不在官方「沪深指数」枚举内
	if _, err = adapter.FetchBars(context.Background(), query(domain.MustAssetType("index"), "CN-BSE-899050", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("BSE index not rejected: %v", err)
	}
}

func TestETFMapping(t *testing.T) {
	// ETF 经 fund_daily（仅日线）：量额口径与股票日线同（doc_id=127 口径）
	rows := []map[string]any{{
		"ts_code": "510050.SH", "trade_date": "20260105", "pre_close": 2.79, "open": 2.80, "high": 2.81,
		"low": 2.78, "close": 2.795, "change": 0.005, "pct_chg": 0.179, "vol": 7351361.18, "amount": 2068149.774,
	}}
	server := newUpstream(t, map[string][]map[string]any{"fund_daily": rows}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("etf"), "CN-SSE-510050", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	if *batch.Bars[0].Volume != 735136118.0 || *batch.Bars[0].Amount != 2068149774.0 {
		t.Fatalf("unexpected units %+v", batch.Bars[0])
	}
	if batch.Bars[0].Extensions == nil || batch.Bars[0].Extensions["pct_chg"] != 0.179 {
		t.Fatalf("unexpected extensions %+v", batch.Bars[0].Extensions)
	}
	// ETF 拒绝范围 {SSE, SZSE} 之外的 exchange 段（如 BSE）：映射层明确拒绝
	if _, err = adapter.FetchBars(context.Background(), query(domain.MustAssetType("etf"), "CN-BSE-920000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("BSE ETF not rejected: %v", err)
	}
	// ETF 缺省复权为 qfq（能力过滤拒绝），显式 adjust=qfq 不可达
	if _, err = adapter.FetchBars(context.Background(), query(domain.MustAssetType("etf"), "CN-SSE-510050", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("ETF qfq not rejected by capability routing: %v", err)
	}
}

func TestOptionMapping(t *testing.T) {
	// 期权八所 ts_code 映射（统一式入参 → 逐所原生式 + 后缀分表）
	for asset, code := range map[domain.AssetType]map[string]string{
		domain.MustAssetType("etf-option"):       {"CN-SSE-10012437": "10012437.SH", "CN-SZSE-90008083": "90008083.SZ"},
		domain.MustAssetType("index-option"):     {"CN-CFFEX-IO2611C4150": "IO2611-C-4150.CFX"},
		domain.MustAssetType("commodity-option"): {"CN-DCE-M2612C3500": "M2612-C-3500.DCE", "CN-SHFE-FU2612C6100": "FU2612C6100.SHF", "CN-CZCE-SR2701C5900": "SR701C5900.ZCE", "CN-INE-SC2701C550": "SC2701C550.INE", "CN-GFEX-LC2701C90000": "LC2701-C-90000.GFE"},
	} {
		for instrument, expectedCode := range code {
			tsCode, err := TSCode(query(asset, instrument, "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
			if err != nil || tsCode != expectedCode {
				t.Fatalf("option %s = %s, want %s (err %v)", instrument, tsCode, expectedCode, err)
			}
		}
	}
	// 映射层防御纵深：期权后缀分表按子类收窄，BSE（北交所无期权）即使绕过
	// 域层校验也明确拒绝而非透传上游
	parsed := mustInstrument("CN-BSE-IO2601C4000")
	_, err := TSCode(domain.BarQuery{AssetType: domain.MustAssetType("commodity-option"), Instrument: parsed, Interval: "P1D", Start: beijing("2026-01-01T00:00:00+08:00"), End: beijing("2026-01-10T00:00:00+08:00"), Adjust: domain.MustAdjust("none"), Variant: "tushare", Limit: 500})
	if err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("BSE option not rejected: %v", err)
	}
	// opt_daily 响应：amount 万元→元（×10000），extensions settle/oi
	server := newUpstream(t, map[string][]map[string]any{"opt_daily": optionRows([]string{"2026-01-05"})}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("index-option"), "CN-CFFEX-IO2611C4150", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	if *batch.Bars[0].Volume != 18942.0 || *batch.Bars[0].Amount != 17370330.0 {
		t.Fatalf("unexpected units %+v", batch.Bars[0])
	}
	if batch.Bars[0].Extensions == nil || batch.Bars[0].Extensions["settle"] != 0.1139 || batch.Bars[0].Extensions["oi"] != 11987.0 {
		t.Fatalf("unexpected extensions %+v", batch.Bars[0].Extensions)
	}
}

func TestFuturesMapping(t *testing.T) {
	var seen []callRecord
	server := newUpstream(t, map[string][]map[string]any{"fut_daily": futuresRows([]string{"2026-01-05"})}, &seen)
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
	// 期货后缀 + 主力连续规则
	for code, item := range map[string]struct {
		asset    domain.AssetType
		expected string
	}{
		"CN-SHFE-CU2401":  {domain.MustAssetType("contract"), "CU2401.SHF"},
		"CN-DCE-V2601":    {domain.MustAssetType("contract"), "V2601.DCE"},
		"CN-INE-SC2409":   {domain.MustAssetType("contract"), "SC2409.INE"},
		"CN-CFFEX-IF2409": {domain.MustAssetType("contract"), "IF2409.CFX"},
		"CN-GFEX-LC2706":  {domain.MustAssetType("contract"), "LC2706.GFE"},
		"CN-CZCE-RM2701":  {domain.MustAssetType("contract"), "RM2701.ZCE"},
		"CN-SHFE-CU":      {domain.MustAssetType("continuous"), "CUL.SHF"},
		"CN-CZCE-SR":      {domain.MustAssetType("continuous"), "SRL.ZCE"},
		"CN-DCE-M":        {domain.MustAssetType("continuous"), "ML.DCE"},
		"CN-INE-SC":       {domain.MustAssetType("continuous"), "SCL.INE"},
		"CN-CFFEX-IF":     {domain.MustAssetType("continuous"), "IF.CFX"},
		"CN-GFEX-LC":      {domain.MustAssetType("continuous"), "LCL.GFE"},
	} {
		if _, err := adapter.FetchBars(context.Background(), query(item.asset, code, "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err != nil {
			t.Fatal(err)
		}
		if got := seen[len(seen)-1].Params["ts_code"]; got != item.expected {
			t.Fatalf("futures %s = %v, want %s", code, got, item.expected)
		}
	}
	// 六所期货交易所之外的 exchange 段在映射层明确拒绝，不透传上游
	if _, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("contract"), "CN-SSE-CU2401", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500)); err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("unexpected exchange not rejected: %v", err)
	}
	// 期货响应：vol 保持手；amount 万元→元（×10000）；extensions settle/oi
	batch, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("contract"), "CN-SHFE-CU2401", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil {
		t.Fatal(err)
	}
	bar := batch.Bars[0]
	if *bar.Volume != 54321.0 || *bar.Amount != 371000000.0 {
		t.Fatalf("unexpected units %+v", bar)
	}
	if bar.Extensions == nil || bar.Extensions["settle"] != 68250.0 || bar.Extensions["oi"] != 100000.0 {
		t.Fatalf("unexpected extensions %+v", bar.Extensions)
	}
}

func TestFuturesPartialOnRowLimit(t *testing.T) {
	rows := futuresRows([]string{"2026-01-05"})
	for index := 0; index < FutDailyMaxRows-1; index++ {
		rows = append(rows, rows[0])
	}
	server := newUpstream(t, map[string][]map[string]any{"fut_daily": rows}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("contract"), "CN-SHFE-CU2401", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	if err != nil || !batch.Partial {
		t.Fatalf("partial expected on %d rows, err %v", len(rows), err)
	}
}

func TestClosedIntervalFilterAndPagination(t *testing.T) {
	server := newUpstream(t, map[string][]map[string]any{"daily": stockRows([]string{"2025-12-31", "2026-01-02", "2026-01-03", "2026-02-01"})}, nil)
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
	batch, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-31T00:00:00+08:00"), 1, 1))
	if err != nil || batch.Offset != 1 || len(batch.Bars) != 1 {
		t.Fatalf("unexpected batch %+v err %v", batch, err)
	}
	if !batch.Bars[0].Timestamp.Equal(beijing("2026-01-03T00:00:00+08:00")) {
		t.Fatalf("unexpected paged bar %+v", batch.Bars[0])
	}
}

func TestEmptyBatchAndUpstreamErrors(t *testing.T) {
	assertCode := func(t *testing.T, err error, code string) {
		t.Helper()
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != code {
			t.Fatalf("expected %s, got %v", code, err)
		}
	}
	t.Run("empty rows", func(t *testing.T) {
		server := newUpstream(t, map[string][]map[string]any{"daily": nil}, nil)
		adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
		batch, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		if err != nil || len(batch.Bars) != 0 {
			t.Fatalf("expected empty batch, got %+v err %v", batch, err)
		}
	})
	t.Run("empty factor window with adj fails loudly", func(t *testing.T) {
		server := newUpstream(t, map[string][]map[string]any{"daily": stockRows([]string{"2026-01-05"}), "adj_factor": nil}, nil)
		adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
	t.Run("non-positive latest factor fails loudly", func(t *testing.T) {
		server := newUpstream(t, map[string][]map[string]any{"daily": stockRows([]string{"2026-01-05"}), "adj_factor": {{"trade_date": "20260105", "adj_factor": 0.0}}}, nil)
		adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
	t.Run("business error code", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = writer.Write([]byte(`{"code":2002,"msg":"抱歉，您每天最多访问该接口1次"}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamError {
			t.Fatalf("expected UPSTREAM_ERROR, got %v", err)
		}
	})
	for _, test := range []struct {
		name    string
		payload string
		want    string
	}{
		{name: "per-minute fingerprint", payload: `{"code":40203,"msg":"抱歉，您每分钟最多访问该接口200次"}`, want: domain.CodeUpstreamRateLimited},
		{name: "same code permission error", payload: `{"code":40203,"msg":"抱歉，您没有访问该接口的权限"}`, want: domain.CodeUpstreamError},
		{name: "40002 remains unclassified", payload: `{"code":40002,"msg":"抱歉，您没有访问该接口的权限"}`, want: domain.CodeUpstreamError},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				_, _ = writer.Write([]byte(test.payload))
			}))
			defer server.Close()
			adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
			_, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
			assertCode(t, err, test.want)
		})
	}
	t.Run("http 429", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			writer.WriteHeader(http.StatusTooManyRequests)
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamRateLimited)
	})
	t.Run("malformed response", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			_, _ = writer.Write([]byte(`{"code":0,"data":{"fields":["trade_date"],"items":[[1,2]]}}`))
		}))
		defer server.Close()
		adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
	t.Run("missing trade_date", func(t *testing.T) {
		// 缺少 trade_date 等身份字段 loud 失败
		rows := []map[string]any{{"ts_code": "600000.SH", "open": 10.0, "high": 10.3, "low": 9.9, "close": 10.2, "vol": 1.0, "amount": 1.0}}
		server := newUpstream(t, map[string][]map[string]any{"daily": rows}, nil)
		adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, server.URL, server.Client())
		_, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("none"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
		assertCode(t, err, domain.CodeUpstreamError)
	})
}

func TestMissingToken(t *testing.T) {
	adapter := NewWithClient(testManifest(t), config.Settings{}, "http://unused", http.DefaultClient)
	_, err := adapter.FetchBars(context.Background(), query(domain.MustAssetType("stock"), "CN-SSE-600000", "P1D", domain.MustAdjust("qfq"), beijing("2026-01-01T00:00:00+08:00"), beijing("2026-01-10T00:00:00+08:00"), 0, 500))
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeProviderNotImplemented {
		t.Fatalf("expected PROVIDER_NOT_IMPLEMENTED, got %v", err)
	}
}

func TestQuoteIsUnsupported(t *testing.T) {
	// tushare 未声明 quotes 能力：显式拒绝且不发起上游调用
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "k"}, "http://unused", http.DefaultClient)
	_, err := adapter.FetchQuote(context.Background(), domain.QuoteQuery{AssetType: domain.MustAssetType("stock"), Instrument: mustInstrument("CN-SSE-600000"), Variant: "tushare"})
	if err == nil || !strings.Contains(err.Error(), domain.CodeUnsupportedCapability) {
		t.Fatalf("expected UNSUPPORTED_CAPABILITY, got %v", err)
	}
}

func TestCallDoesNotForwardTokenBodyAcrossRedirect(t *testing.T) {
	var targetCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		targetCalls.Add(1)
		body, _ := io.ReadAll(request.Body)
		if strings.Contains(string(body), "test-token") {
			t.Error("token body was forwarded to the redirect target")
		}
		writer.WriteHeader(http.StatusBadGateway)
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Location", target.URL)
		writer.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	adapter := NewWithClient(testManifest(t), config.Settings{TushareToken: "test-token"}, source.URL, source.Client())
	if _, err := adapter.call(context.Background(), Call{APIName: "daily", Params: map[string]any{}}); err == nil {
		t.Fatal("redirect response unexpectedly succeeded")
	}
	if targetCalls.Load() != 0 {
		t.Fatalf("redirect target received %d requests", targetCalls.Load())
	}
}
