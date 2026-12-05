package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/contract"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

type remoteSiblingOperationCase struct {
	ID       string         `json:"id"`
	Provider string         `json:"provider"`
	Query    map[string]any `json:"query"`
}

type remoteSiblingOperationResult struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

func remoteSiblingFailure(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv("TAPEHUB_REQUIRE_SIBLING_CONTRACT") == "1" {
		t.Fatalf(format, args...)
	}
	t.Skipf(format, args...)
}

func remoteSiblingRepository(t *testing.T) (string, string) {
	t.Helper()
	repository := os.Getenv("TAPEHUB_ADAPTER_REPO")
	if repository == "" {
		repository = filepath.Join("..", "..", "..", "..", "adapters")
	}
	if info, err := os.Stat(repository); err != nil || !info.IsDir() {
		remoteSiblingFailure(t, "adapters workspace is unavailable")
	}
	uv, err := exec.LookPath("uv")
	if err != nil {
		remoteSiblingFailure(t, "uv is unavailable for the sibling contract test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	probe := exec.CommandContext(ctx, uv, "run", "--no-sync", "python", "-c", "import tapehub_adapter_common.models")
	probe.Dir = repository
	if output, err := probe.CombinedOutput(); err != nil {
		remoteSiblingFailure(t, "sibling Python environment is unavailable without sync: %v: %s", err, output)
	}
	return repository, uv
}

func runRemoteSiblingDriver(t *testing.T, mode string, payload any) []byte {
	t.Helper()
	repository, uv := remoteSiblingRepository(t)
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, uv, "run", "--no-sync", "python", "common/tests/sibling_driver.py", mode)
	command.Dir = repository
	command.Stdin = bytes.NewReader(encoded)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("sibling %s driver failed: %v: %s", mode, err, output)
	}
	return output
}

func remoteSiblingExchangeDefaults(market string, asset domain.AssetType) []string {
	if market == "HK" {
		return []string{"HKEX"}
	}
	if market == "US" {
		return []string{"NYSE", "NASDAQ"}
	}
	if market == "GLOBAL" {
		if asset == domain.MustAssetType("forex") {
			return []string{"OTC"}
		}
		return []string{"CRYPTO"}
	}
	switch asset {
	case domain.MustAssetType("stock"), domain.MustAssetType("index"):
		return []string{"SSE", "SZSE", "BSE"}
	case domain.MustAssetType("etf"):
		return []string{"SSE", "SZSE"}
	case domain.MustAssetType("etf-option"):
		return []string{"SSE", "SZSE"}
	case domain.MustAssetType("index-option"):
		return []string{"CFFEX"}
	case domain.MustAssetType("commodity-option"):
		return []string{"SHFE", "INE", "DCE", "CZCE", "GFEX"}
	default:
		return []string{"SHFE", "INE", "DCE", "CZCE", "GFEX", "CFFEX"}
	}
}

func remoteSiblingOperationExchanges(manifest providers.Manifest, operation providers.Operation) []string {
	for _, capability := range manifest.Capabilities {
		match := operation.Match
		if capability.DataType != match.DataType || !slices.Contains(capability.Markets, match.Market) || !slices.Contains(capability.AssetTypes, match.AssetType) || !slices.Contains(capability.Variants, match.Variant) {
			continue
		}
		if match.Interval == nil {
			if len(capability.Intervals) != 0 {
				continue
			}
		} else {
			found := false
			for _, entry := range capability.Intervals {
				found = found || entry.Code == *match.Interval
			}
			if !found {
				continue
			}
		}
		if match.Adjust == nil {
			if len(capability.Adjustments) != 0 {
				continue
			}
		} else if !slices.Contains(capability.Adjustments, *match.Adjust) {
			continue
		}
		if exchanges, restricted := capability.Exchanges[match.Market]; restricted {
			return exchanges
		}
		return remoteSiblingExchangeDefaults(match.Market, match.AssetType)
	}
	return nil
}

func remoteSiblingInstrument(market, exchange string, asset domain.AssetType) string {
	if market == "HK" {
		return "HK-HKEX-00700"
	}
	if market == "US" {
		return "US-" + exchange + "-AAPL"
	}
	if market == "GLOBAL" && asset == domain.MustAssetType("forex") {
		return "GLOBAL-OTC-AUDUSD"
	}
	if market == "GLOBAL" {
		return "GLOBAL-CRYPTO-BTCUSD"
	}
	if exchange == "SSE" || exchange == "SZSE" || exchange == "BSE" {
		symbols := map[string]map[domain.AssetType]string{
			"SSE":  {domain.MustAssetType("stock"): "600000", domain.MustAssetType("index"): "000001", domain.MustAssetType("etf"): "510050", domain.MustAssetType("etf-option"): "10000001"},
			"SZSE": {domain.MustAssetType("stock"): "000001", domain.MustAssetType("index"): "399001", domain.MustAssetType("etf"): "159915", domain.MustAssetType("etf-option"): "90000001"},
			"BSE":  {domain.MustAssetType("stock"): "920001", domain.MustAssetType("index"): "899001"},
		}
		return domain.FormatInstrumentCode("CN", exchange, symbols[exchange][asset])
	}
	product := map[string]string{"SHFE": "CU", "INE": "SC", "DCE": "M", "CZCE": "MA", "GFEX": "LC", "CFFEX": "IF"}[exchange]
	switch asset {
	case domain.MustAssetType("contract"):
		return domain.FormatInstrumentCode("CN", exchange, product+"2701")
	case domain.MustAssetType("continuous"), domain.MustAssetType("weighted-index"):
		return domain.FormatInstrumentCode("CN", exchange, product)
	case domain.MustAssetType("commodity-option"):
		return domain.FormatInstrumentCode("CN", exchange, product+"2701C3500.5")
	case domain.MustAssetType("index-option"):
		return domain.FormatInstrumentCode("CN", exchange, "IO2701C4000")
	}
	return ""
}

func remoteSiblingOperations(t *testing.T, manifest providers.Manifest) []remoteSiblingOperationCase {
	t.Helper()
	cases := []remoteSiblingOperationCase{}
	for index, operation := range manifest.Operations {
		exchanges := remoteSiblingOperationExchanges(manifest, operation)
		if len(exchanges) == 0 {
			t.Fatalf("%s operation %d has no capability exchange scope", manifest.Provider, index)
		}
		for _, exchange := range exchanges {
			match := operation.Match
			instrument := remoteSiblingInstrument(match.Market, exchange, match.AssetType)
			if instrument == "" {
				t.Fatalf("%s operation %d has no sample instrument for %s/%s/%s", manifest.Provider, index, match.Market, exchange, match.AssetType)
			}
			query := map[string]any{
				"operation": operation.Operation, "asset_type": match.AssetType,
				"instrument": instrument, "variant": match.Variant,
			}
			if match.DataType == domain.MustDataType("bars") {
				query["interval"] = *match.Interval
				query["start"] = "2026-01-01T00:00:00+08:00"
				query["end"] = "2026-01-31T00:00:00+08:00"
				query["adjust"] = *match.Adjust
			}
			cases = append(cases, remoteSiblingOperationCase{
				ID: fmt.Sprintf("%s/%d/%s", manifest.Provider, index, exchange), Provider: manifest.Provider, Query: query,
			})
		}
	}
	return cases
}

func TestSiblingRemoteOperationMatrix(t *testing.T) {
	cases := []remoteSiblingOperationCase{}
	for _, name := range providers.RemoteProviderNames() {
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
		if err != nil {
			t.Fatal(err)
		}
		cases = append(cases, remoteSiblingOperations(t, manifest)...)
	}
	output := runRemoteSiblingDriver(t, "operations", cases)
	var results []remoteSiblingOperationResult
	if err := json.Unmarshal(output, &results); err != nil {
		t.Fatalf("invalid operation driver output %q: %v", output, err)
	}
	if len(results) != len(cases) {
		t.Fatalf("operation result count = %d, want %d", len(results), len(cases))
	}
	for _, result := range results {
		if !result.OK {
			t.Errorf("%s: %s", result.ID, result.Error)
		}
	}
}

func TestSiblingRemoteOperationRejectsUnknown(t *testing.T) {
	manifest, err := providers.LoadManifest(configs.FS, "providers/akshare.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cases := remoteSiblingOperations(t, manifest)
	cases[0].Query["operation"] = "definitely_not_an_operation"
	output := runRemoteSiblingDriver(t, "operations", cases[:1])
	var results []remoteSiblingOperationResult
	if err := json.Unmarshal(output, &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].OK {
		t.Fatalf("unknown operation was accepted: %+v", results)
	}
}

type remoteSiblingProtocolResult struct {
	ProtocolVersion string         `json:"protocol_version"`
	Health          healthResponse `json:"health"`
	Registration    struct {
		RegistrationID           string  `json:"registration_id"`
		HeartbeatIntervalSeconds float64 `json:"heartbeat_interval_seconds"`
		LeaseSeconds             float64 `json:"lease_seconds"`
	} `json:"registration"`
	RegistrationRequest struct {
		Provider       string `json:"provider"`
		ManifestDigest string `json:"manifest_digest"`
	} `json:"registration_request"`
	GoRegistrationAccepted bool            `json:"go_registration_accepted"`
	Bars                   json.RawMessage `json:"bars"`
	Quote                  json.RawMessage `json:"quote"`
	Errors                 []struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	} `json:"errors"`
	Frames []struct {
		Event string          `json:"event"`
		Data  json.RawMessage `json:"data"`
	} `json:"frames"`
}

func TestSiblingAdapterProtocol(t *testing.T) {
	session := providers.NewAdapterSessionResponse(providers.AdapterSession{
		RegistrationID: "reg_go_contract", HeartbeatInterval: 5 * time.Second, Lease: 15 * time.Second,
	})
	output := runRemoteSiblingDriver(t, "protocol", map[string]any{"go_registration": session})
	var result remoteSiblingProtocolResult
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("invalid protocol driver output %q: %v", output, err)
	}
	if result.ProtocolVersion != AdapterProtocolVersion || result.Health.APIVersion != AdapterProtocolVersion {
		t.Fatalf("protocol version mismatch: %+v", result)
	}
	if result.Health.Status != "ok" || result.Health.Service != "tapehub-akshare-adapter" || result.Health.Version == "" || result.Health.Timestamp.IsZero() {
		t.Fatalf("invalid health contract: %+v", result.Health)
	}
	if result.Registration.RegistrationID != "reg_contract" || result.Registration.HeartbeatIntervalSeconds != 5 || result.Registration.LeaseSeconds != 15 || !result.GoRegistrationAccepted {
		t.Fatalf("registration contract mismatch: %+v", result.Registration)
	}
	if result.RegistrationRequest.Provider != "akshare" || result.RegistrationRequest.ManifestDigest != contract.ManifestDigest(akshareManifest(t)) {
		t.Fatalf("registration request digest mismatch: %+v", result.RegistrationRequest)
	}
	var bars barsResponse
	if err := decodeStrict(result.Bars, &bars); err != nil || len(bars.Bars) != 1 || bars.Bars[0].Timestamp.IsZero() {
		t.Fatalf("bars contract mismatch: %v, %+v", err, bars)
	}
	var quote quoteResponse
	if err := decodeStrict(result.Quote, &quote); err != nil || quote.Quote.Timestamp.IsZero() {
		t.Fatalf("quote contract mismatch: %v, %+v", err, quote)
	}
	if len(result.Errors) != 9 {
		t.Fatalf("error contract count = %d", len(result.Errors))
	}
	for _, item := range result.Errors {
		var envelope errorEnvelope
		if err := decodeStrict(item.Body, &envelope); err != nil {
			t.Fatal(err)
		}
		err := remoteError("akshare", item.Status, item.Body)
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != envelope.Error.Code || domainErr.HTTPStatus != item.Status {
			t.Errorf("unexpected mapped error: %+v", err)
		}
		if _, leaked := domainErr.Details["raw"]; leaked {
			t.Errorf("unsafe error detail escaped: %+v", domainErr.Details)
		}
	}
	buffer := providers.NewStreamBuffer(8)
	subscribed := false
	for _, frame := range result.Frames {
		next, err := (&Adapter{}).handleStreamFrame(frame.Event, string(frame.Data), subscribed, buffer)
		if err != nil {
			t.Fatalf("%s frame rejected: %v", frame.Event, err)
		}
		subscribed = next
	}
	for index, want := range []domain.StreamStatus{domain.StatusSubscribed, "quote", domain.StatusRecycling} {
		event, err := buffer.Get(context.Background())
		if err != nil || event.Kind != want {
			t.Fatalf("frame %d = %+v, %v; want %s", index, event, err, want)
		}
	}
	if !strings.Contains(string(result.Bars), `"source_time"`) {
		t.Fatal("source_time null contract was not preserved")
	}
}

func TestSiblingCalendarWindowNormalization(t *testing.T) {
	baseQuery := func(asset, instrument, interval, end string) map[string]any {
		return map[string]any{
			"operation": "test_window", "asset_type": asset, "instrument": instrument,
			"interval": interval, "start": "2026-01-02T00:00:00+08:00", "end": end,
			"adjust": "none", "variant": "eastmoney",
		}
	}
	cases := []struct {
		ID        string         `json:"id"`
		Query     map[string]any `json:"query"`
		Timestamp string         `json:"timestamp"`
		Expected  bool           `json:"expected"`
	}{
		{ID: "us-daily-end-midnight", Query: baseQuery("stock", "US-NASDAQ-AAPL", "P1D", "2026-01-05T00:00:00+08:00"), Timestamp: "2026-01-05T13:00:00+08:00", Expected: true},
		{ID: "us-daily-before-date", Query: baseQuery("stock", "US-NASDAQ-AAPL", "P1D", "2026-01-04T23:59:59+08:00"), Timestamp: "2026-01-05T13:00:00+08:00", Expected: false},
		{ID: "cn-daily-end-midnight", Query: baseQuery("stock", "CN-SSE-600000", "P1D", "2026-01-05T00:00:00+08:00"), Timestamp: "2026-01-05T00:00:00+08:00", Expected: true},
		{ID: "us-weekly", Query: baseQuery("stock", "US-NASDAQ-AAPL", "P1W", "2026-01-05T00:00:00+08:00"), Timestamp: "2026-01-05T13:00:00+08:00", Expected: true},
		{ID: "us-monthly", Query: baseQuery("stock", "US-NASDAQ-AAPL", "P1M", "2026-01-05T00:00:00+08:00"), Timestamp: "2026-01-05T13:00:00+08:00", Expected: true},
		{ID: "intraday-remains-instant", Query: baseQuery("stock", "US-NASDAQ-AAPL", "PT1H", "2026-01-05T00:00:00+08:00"), Timestamp: "2026-01-05T13:00:00+08:00", Expected: false},
		{ID: "forex-remains-instant", Query: baseQuery("forex", "GLOBAL-OTC-EURUSD", "P1D", "2026-01-05T00:00:00+08:00"), Timestamp: "2026-01-05T13:00:00+08:00", Expected: false},
	}
	output := runRemoteSiblingDriver(t, "window", cases)
	var results []struct {
		ID       string `json:"id"`
		Accepted bool   `json:"accepted"`
	}
	if err := json.Unmarshal(output, &results); err != nil {
		t.Fatalf("invalid window driver output %q: %v", output, err)
	}
	if len(results) != len(cases) {
		t.Fatalf("window result count = %d, want %d", len(results), len(cases))
	}
	for index, result := range results {
		if result.ID != cases[index].ID || result.Accepted != cases[index].Expected {
			t.Errorf("%s accepted = %v, want %v", result.ID, result.Accepted, cases[index].Expected)
		}
	}
}
