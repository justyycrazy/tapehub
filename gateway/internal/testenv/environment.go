// Package testenv 为 httpapi 测试与公共示例生成工具提供共享的离线端到端环境。
package testenv

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/application"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/alphafeed"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/futunn"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/remote"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/ths"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tickflow"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tiingo"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tushare"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/twelvedata"
)

// Options 调整离线环境，不改变默认上游样本。
type Options struct {
	Overrides          map[string]bool
	MissingCredentials []string
	Tune               func(*config.Settings, map[string]providers.Adapter)
}

// Environment 持有离线上游与网关依赖；Close 先关闭 Registry，再释放上游和临时文件。
type Environment struct {
	Settings    config.Settings
	Registry    *providers.Registry
	Instruments *application.InstrumentResolver
	AdapterURLs map[string]string

	cleanups  []func()
	closeOnce sync.Once
	closeErr  error
}

func (e *Environment) addUpstream(handler http.Handler) *httptest.Server {
	server := httptest.NewServer(handler)
	e.cleanups = append(e.cleanups, server.Close)
	return server
}

func writeAdapterHealth(writer http.ResponseWriter, provider string) {
	_ = json.NewEncoder(writer).Encode(map[string]any{
		"status": "ok", "service": "tapehub-" + provider + "-adapter", "version": "test",
		"api_version": "adapter_v1", "timestamp": time.Now().In(domain.Beijing),
	})
}

// alphafeedKlines 紧凑列式响应（官方文档形态）。
func alphafeedKlines() map[string]any {
	ms := time.Date(2026, 1, 5, 0, 0, 0, 0, domain.Beijing).UnixMilli()
	return map[string]any{"data": map[string]any{
		"timestamp": []any{ms}, "open": []any{20.0}, "high": []any{20.3}, "low": []any{19.9},
		"close": []any{20.2}, "volume": []any{200}, "amount": []any{4040.0}, "prev_close": []any{20.1},
	}}
}

// New 构造不访问外网的 Provider、Registry 与标的解析器。
func New(options Options) (_ *Environment, returnErr error) {
	e := &Environment{AdapterURLs: map[string]string{}}
	defer func() {
		if returnErr != nil {
			_ = e.Close()
		}
	}()

	thsUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(writer).Encode(map[string]any{"code": 0, "data": map[string]any{"item": []any{map[string]any{"date_ms": 1767225600000, "open_price": 10, "high_price": 11, "low_price": 9, "close_price": 10.5, "volume": 100, "turnover": 1050}}}})
	}))
	futunnUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(writer).Encode(map[string]any{"ret_code": 0, "data": map[string]any{"quote_list": []any{map[string]any{"code": "US.AAPL", "data_time": 1767225600000, "last_price": 200.5, "volume": 20, "turnover": 4010}}}})
	}))
	tiingoUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write([]byte(`[{"date":"2026-01-01T00:00:00Z","open":1.1,"high":1.2,"low":1.0,"close":1.15}]`))
	}))
	alphafeedUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/klines":
			_ = json.NewEncoder(writer).Encode(alphafeedKlines())
		case "/v1/quotes":
			_ = json.NewEncoder(writer).Encode(map[string]any{"data": []any{map[string]any{"symbol": "600519.SH", "region": "CN", "last_price": 20.25, "prev_close": 20.1, "open": 20.0, "high": 20.3, "low": 19.9, "volume": 200, "amount": 4040.0, "timestamp": time.Date(2026, 1, 5, 0, 0, 0, 0, domain.Beijing).UnixMilli(), "ext": map[string]any{"name": "贵州茅台", "change_pct": 0.00746, "type": "cn_equity"}}}})
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	tickflowUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/v1/klines":
			_ = json.NewEncoder(writer).Encode(alphafeedKlines())
		case "/v1/quotes":
			_ = json.NewEncoder(writer).Encode(map[string]any{"data": []any{map[string]any{"symbol": "600519.SH", "region": "CN", "session": "regular", "last_price": 20.25, "prev_close": 20.1, "open": 20.0, "high": 20.3, "low": 19.9, "volume": 200, "amount": 4040.0, "timestamp": time.Date(2026, 1, 5, 0, 0, 0, 0, domain.Beijing).UnixMilli(), "ext": map[string]any{"name": "贵州茅台", "change_pct": 0.00746, "type": "cn_equity"}}}})
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	tushareUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		var frame struct {
			APIName string `json:"api_name"`
		}
		if json.Unmarshal(body, &frame) != nil {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		rows := []map[string]any{}
		switch frame.APIName {
		case "daily", "weekly", "monthly":
			rows = []map[string]any{{"ts_code": "600000.SH", "trade_date": "20260105", "open": 10.0, "high": 10.3, "low": 9.9, "close": 10.2, "pre_close": 10.1, "change": 0.1, "pct_chg": 1.0, "vol": 12345.0, "amount": 12345.0}}
		case "adj_factor":
			rows = []map[string]any{{"trade_date": "20260105", "adj_factor": 1.0}}
		case "fund_daily":
			rows = []map[string]any{{"ts_code": "510050.SH", "trade_date": "20260105", "open": 2.80, "high": 2.81, "low": 2.78, "close": 2.795, "pre_close": 2.79, "change": 0.005, "pct_chg": 0.179, "vol": 7351361.18, "amount": 2068149.774}}
		}
		fields := []any{}
		if len(rows) > 0 {
			for name := range rows[0] {
				fields = append(fields, name)
			}
		}
		items := []any{}
		for _, row := range rows {
			values := []any{}
			for _, name := range fields {
				values = append(values, row[name.(string)])
			}
			items = append(items, values)
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"code": 0, "msg": nil, "data": map[string]any{"fields": fields, "items": items}})
	}))
	twelvedataUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/time_series":
			_ = json.NewEncoder(writer).Encode(map[string]any{"meta": map[string]any{}, "values": []any{map[string]any{"datetime": "2026-01-05", "open": "1.0850", "high": "1.0860", "low": "1.0840", "close": "1.0855"}}})
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	akshareUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			writeAdapterHealth(writer, "akshare")
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload["operation"] != "stock_zh_a_hist_em" || payload["variant"] != "eastmoney" {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"bars": []any{map[string]any{"timestamp": "2026-01-05T00:00:00+08:00", "open": 10.0, "high": 10.3, "low": 9.9, "close": 10.2, "volume": 1234500.0, "amount": 12345678.0, "extensions": map[string]any{"pct_change": 2.0}}}, "source_time": nil, "partial": false})
	}))
	baostockUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			writeAdapterHealth(writer, "baostock")
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload["operation"] != "history_k_data_plus" || (payload["interval"] != "PT5M" && payload["interval"] != "P1D") {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		timestamp := "2026-01-05T09:35:00+08:00"
		if payload["interval"] == "P1D" {
			timestamp = "2026-01-05T00:00:00+08:00"
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"bars": []any{map[string]any{"timestamp": timestamp, "open": 12.64, "high": 12.7, "low": 12.5, "close": 12.56, "volume": 38778949.0, "amount": 486264672.0, "extensions": nil}}, "source_time": nil, "partial": false})
	}))
	tqsdkUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/health" {
			writeAdapterHealth(writer, "tqsdk")
			return
		}
		var payload map[string]any
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil || payload["operation"] != "get_quote" {
			writer.WriteHeader(http.StatusBadRequest)
			return
		}
		quote := map[string]any{"timestamp": "2026-11-04T10:14:46.5+08:00", "last_price": 848.24, "bid_price1": 848.26, "bid_volume1": 2.0, "ask_price1": 848.3, "ask_volume1": 2.0, "volume": 200250.0, "amount": 169906871060.0, "extensions": map[string]any{"open_interest": 160306.0}}
		if request.URL.Path == "/internal/v1/quotes/stream" {
			writer.Header().Set("Content-Type", "text/event-stream")
			if payload["instrument"] == "CN-DCE-M2705" {
				_, _ = io.WriteString(writer, "event: status\ndata: {\"status\":\"subscription_failed\"}\n\n")
				writer.(http.Flusher).Flush()
				return
			}
			if payload["instrument"] != "CN-INE-SC2706" {
				_, _ = io.WriteString(writer, "event: status\ndata: {\"status\":\"subscribed\"}\n\n")
				content, _ := json.Marshal(map[string]any{"quote": quote})
				_, _ = fmt.Fprintf(writer, "event: quote\ndata: %s\n\n", content)
				if payload["instrument"] == "CN-SHFE-AU2612" {
					_, _ = io.WriteString(writer, "event: status\ndata: {\"status\":\"recycling\"}\n\nevent: status\ndata: {\"status\":\"subscribed\"}\n\n")
					_, _ = fmt.Fprintf(writer, "event: quote\ndata: %s\n\n", content)
				}
			}
			writer.(http.Flusher).Flush()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-request.Context().Done():
					return
				case now := <-ticker.C:
					_, _ = fmt.Fprintf(writer, "event: heartbeat\ndata: {\"type\":\"heartbeat\",\"ts\":%q}\n\n", now.In(domain.Beijing).Format(time.RFC3339))
					writer.(http.Flusher).Flush()
				}
			}
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"quote": quote})
	}))
	wsUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := websocketAccept(writer, request)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, content, err := conn.Read(request.Context())
			if err != nil {
				return
			}
			var frame map[string]any
			if json.Unmarshal(content, &frame) != nil || frame["eventName"] != "subscribe" {
				continue
			}
			ticker := ""
			eventData, _ := frame["eventData"].(map[string]any)
			tickers, _ := eventData["tickers"].([]any)
			if len(tickers) > 0 {
				ticker, _ = tickers[0].(string)
			}
			if ticker == "" {
				continue
			}
			_ = conn.WriteJSON(request.Context(), map[string]any{"messageType": "A", "data": []any{"Q", ticker, "2026-01-01T00:00:00Z", 2, 1.1, 1.105, 3, 1.11}})
		}
	}))
	tdWSUpstream := e.addUpstream(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		conn, err := websocketAccept(writer, request)
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			_, content, err := conn.Read(request.Context())
			if err != nil {
				return
			}
			var frame map[string]any
			if json.Unmarshal(content, &frame) != nil || frame["action"] != "subscribe" {
				continue
			}
			params, _ := frame["params"].(map[string]any)
			symbol, _ := params["symbols"].(string)
			price := "1.12183"
			if symbol == "BTC/USD" {
				price = "43120.75"
			}
			if err := conn.WriteJSON(request.Context(), map[string]any{"event": "subscribe-status", "status": "OK", "subscribes": []any{map[string]any{"symbol": symbol}}, "fails": []any{}}); err != nil {
				return
			}
			if err := conn.WriteJSON(request.Context(), map[string]any{"event": "price", "symbol": symbol, "timestamp": 1793887260, "price": price, "currency_base": "Euro", "currency_quote": "US Dollar", "type": "Physical Currency"}); err != nil {
				return
			}
		}
	}))

	keyDir, err := os.MkdirTemp("", "tapehub-testenv-")
	if err != nil {
		return nil, err
	}
	e.cleanups = append(e.cleanups, func() { _ = os.RemoveAll(keyDir) })
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return nil, err
	}
	keyPath := filepath.Join(keyDir, "futunn.pem")
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return nil, err
	}
	settings := config.Settings{Version: "test", APIVersion: configs.PublicAPIVersion, CatalogVersion: configs.PublicAPIVersion, DeploymentMode: "single", MaxLimit: 5000, //nolint:gosec // 以下均为合成离线测试凭据，不对应真实上游或部署。
		APIKeys: []string{"client-key"}, ProviderEnabledOverrides: options.Overrides, AdapterRegistrationToken: "adapter-test-token",
		AdapterHeartbeatInterval: 50 * time.Millisecond, AdapterLease: time.Hour,
		THSAPIKey: "ths-key", FutunnAppKey: "futunn-app", FutunnPrivateKeyPath: keyPath, TiingoAPIKey: "tiingo-key",
		AlphafeedAPIKey: "alphafeed-key", TickflowAPIKey: "tickflow-key", TushareToken: "tushare-token", TwelvedataAPIKey: "twelvedata-key",
		UpstreamTimeout: 2 * time.Second, TiingoSubscriptionLimit: 8, TiingoFirstSnapshotTimeout: 2 * time.Second, TwelvedataSubscriptionLimit: 8, TwelvedataFirstSnapshotTimeout: 2 * time.Second, StreamMaxClients: 8, StreamQueueSize: 64, StreamHeartbeat: 50 * time.Millisecond, StreamIdleTimeout: 5 * time.Second}
	for _, name := range options.MissingCredentials {
		switch name {
		case "ths":
			settings.THSAPIKey = ""
		case "tiingo":
			settings.TiingoAPIKey = ""
		case "alphafeed":
			settings.AlphafeedAPIKey = ""
		case "tickflow":
			settings.TickflowAPIKey = ""
		case "tushare":
			settings.TushareToken = ""
		case "twelvedata":
			settings.TwelvedataAPIKey = ""
		}
	}
	names := []string{"ths", "futunn", "tiingo", "alphafeed", "tickflow", "tushare", "twelvedata", "akshare", "baostock", "tqsdk"}
	manifests := map[string]providers.Manifest{}
	for _, name := range names {
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
		if err != nil {
			return nil, err
		}
		manifests[name] = manifest
	}
	routing, err := providers.LoadRouting(configs.FS, "routing.yaml")
	if err != nil {
		return nil, err
	}
	tiingoAdapter := tiingo.NewWithClient(manifests["tiingo"], settings, tiingoUpstream.URL, tiingoUpstream.Client())
	tiingoAdapter.SetWSEndpoint(domain.MustAssetType("forex"), "ws"+strings.TrimPrefix(wsUpstream.URL, "http"))
	tiingoAdapter.SetWSEndpoint(domain.MustAssetType("crypto"), "ws"+strings.TrimPrefix(wsUpstream.URL, "http"))
	twelvedataAdapter := twelvedata.NewWithClient(manifests["twelvedata"], settings, twelvedataUpstream.URL, twelvedataUpstream.Client())
	twelvedataAdapter.SetWSEndpoint("ws" + strings.TrimPrefix(tdWSUpstream.URL, "http"))
	adapters := map[string]providers.Adapter{
		"ths":        ths.NewWithClient(manifests["ths"], settings, thsUpstream.URL, thsUpstream.Client()),
		"futunn":     futunn.NewWithClient(manifests["futunn"], settings, futunnUpstream.URL, futunnUpstream.Client()),
		"tiingo":     tiingoAdapter,
		"alphafeed":  alphafeed.NewWithClient(manifests["alphafeed"], settings, alphafeedUpstream.URL, alphafeedUpstream.Client()),
		"tickflow":   tickflow.NewWithClient(manifests["tickflow"], settings, tickflowUpstream.URL, tickflowUpstream.Client()),
		"tushare":    tushare.NewWithClient(manifests["tushare"], settings, tushareUpstream.URL, tushareUpstream.Client()),
		"twelvedata": twelvedataAdapter,
		"akshare":    remote.NewWithClient("akshare", manifests["akshare"], akshareUpstream.Client()),
		"baostock":   remote.NewWithClient("baostock", manifests["baostock"], baostockUpstream.Client()),
		"tqsdk":      remote.NewWithClient("tqsdk", manifests["tqsdk"], tqsdkUpstream.Client()),
	}
	if options.Tune != nil {
		options.Tune(&settings, adapters)
	}
	manifestList := make([]providers.Manifest, 0, len(names))
	for _, name := range names {
		manifestList = append(manifestList, manifests[name])
	}
	registry, err := providers.NewRegistry(settings, manifestList, adapters, routing)
	if err != nil {
		return nil, err
	}
	e.Registry = registry
	instruments, err := application.LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		return nil, err
	}
	e.Settings = settings
	e.Instruments = instruments
	e.AdapterURLs = map[string]string{"akshare": akshareUpstream.URL, "baostock": baostockUpstream.URL, "tqsdk": tqsdkUpstream.URL}
	return e, nil
}

// Close 释放 Registry、全部离线上游与临时密钥。
func (e *Environment) Close() error {
	e.closeOnce.Do(func() {
		if e.Registry != nil {
			e.closeErr = e.Registry.Close()
		}
		for _, v := range slices.Backward(e.cleanups) {
			v()
		}
	})
	return e.closeErr
}
