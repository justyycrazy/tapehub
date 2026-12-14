package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func (e *testEnvironment) adapterRequest(t *testing.T, method, path, token string, payload any) (int, []byte, http.Header) {
	t.Helper()
	var body io.Reader
	if payload != nil {
		content, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		body = strings.NewReader(string(content))
	}
	request, _ := http.NewRequest(method, e.server.URL+path, body)
	request.Header.Set("X-Adapter-Token", token)
	response, err := e.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
	}()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, content, response.Header
}

func (e *testEnvironment) registrationPayload(t *testing.T, provider, instanceID string) map[string]any {
	t.Helper()
	payload, err := e.fixture.RegistrationPayload(provider, instanceID)
	if err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestAdapterRegistrationAuthenticationAndContract(t *testing.T) {
	environment := newTestEnvironment(t)
	status, content, _ := environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/register", "wrong", environment.registrationPayload(t, "akshare", "other"))
	if status != 401 || !strings.Contains(string(content), domain.CodeUnauthorized) {
		t.Fatalf("wrong token: status=%d body=%s", status, content)
	}
	status, content, headers := environment.adapterRequest(t, http.MethodGet, "/internal/v1/adapters/register", environment.adapterToken(), nil)
	if status != 405 || headers.Get("Allow") != http.MethodPost || !strings.Contains(string(content), domain.CodeMethodNotAllowed) {
		t.Fatalf("wrong method: status=%d allow=%q body=%s", status, headers.Get("Allow"), content)
	}
	payload := environment.registrationPayload(t, "akshare", "other")
	payload["unknown"] = true
	status, content, _ = environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/register", environment.adapterToken(), payload)
	if status != 422 || !strings.Contains(string(content), domain.CodeInvalidRequest) {
		t.Fatalf("unknown field: status=%d body=%s", status, content)
	}
	status, content, _ = environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/heartbeat", environment.adapterToken(), map[string]any{"provider": "akshare", "registration_id": "reg_unknown"})
	if status != 404 || !strings.Contains(string(content), domain.CodeAdapterNotRegistered) {
		t.Fatalf("unknown session: status=%d body=%s", status, content)
	}

	disabled := newTestEnvironmentTuned(t, nil, nil, func(settings *config.Settings, _ map[string]providers.Adapter) {
		settings.AdapterRegistrationToken = ""
	})
	status, content, _ = disabled.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/register", disabled.adapterToken(), disabled.registrationPayload(t, "akshare", "instance-a"))
	if status != 503 || !strings.Contains(string(content), domain.CodeAdapterRegistrationDisabled) {
		t.Fatalf("disabled registration: status=%d body=%s", status, content)
	}
}

func TestAdapterInstanceConflictAndUnregister(t *testing.T) {
	environment := newTestEnvironment(t)
	oldSession := environment.adapterSessions["tqsdk"]
	status, content, _ := environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/register", environment.adapterToken(), environment.registrationPayload(t, "tqsdk", "instance-new"))
	if status != 409 || !strings.Contains(string(content), domain.CodeAdapterInstanceConflict) {
		t.Fatalf("instance conflict: status=%d body=%s", status, content)
	}
	status, _, _ = environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/unregister", environment.adapterToken(), map[string]any{"provider": "tqsdk", "registration_id": oldSession})
	if status != 200 {
		t.Fatalf("unregister status=%d", status)
	}
	_, content, _ = environment.request(t, "/v1/providers/tqsdk/capabilities", nil)
	if !strings.Contains(string(content), `"enabled":false`) || !strings.Contains(string(content), `"runtime_status":"unregistered"`) {
		t.Fatalf("unexpected unregistered catalog %s", content)
	}
	newSession := environment.registerAdapter(t, "tqsdk", "instance-new")
	status, _, _ = environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/unregister", environment.adapterToken(), map[string]any{"provider": "tqsdk", "registration_id": oldSession})
	if status != 404 {
		t.Fatalf("stale unregister status=%d", status)
	}
	status, content, _ = environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/heartbeat", environment.adapterToken(), map[string]any{"provider": "tqsdk", "registration_id": newSession})
	if status != 200 {
		t.Fatalf("current heartbeat status=%d body=%s", status, content)
	}
}

func TestAdapterOfflineRoutingAndRecovery(t *testing.T) {
	environment := newTestEnvironmentTuned(t, nil, nil, func(settings *config.Settings, _ map[string]providers.Adapter) {
		settings.AdapterHeartbeatInterval = 20 * time.Millisecond
		settings.AdapterLease = 100 * time.Millisecond
	})
	status, _, _ := environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/unregister", environment.adapterToken(), map[string]any{"provider": "baostock", "registration_id": environment.adapterSessions["baostock"]})
	if status != 200 {
		t.Fatalf("unregister baostock status=%d", status)
	}
	params := url.Values{"provider": {"auto"}, "asset_type": {"stock"}, "instrument": {"CN-SSE-600000"}, "interval": {"P1D"}, "adjust": {"none"}, "start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-06T00:00:00+08:00"}}
	status, content, _ := environment.request(t, "/v1/market/bars", params)
	if status != 200 || !strings.Contains(string(content), `"provider":"ths"`) {
		t.Fatalf("auto must skip offline baostock: status=%d body=%s", status, content)
	}

	// 轮询目录直到 tqsdk 的租约自然过期，不依赖固定睡眠与机器负载。
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, catalog, _ := environment.request(t, "/v1/providers/tqsdk/capabilities", nil)
		if strings.Contains(string(catalog), `"runtime_status":"expired"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tqsdk lease did not expire: %s", catalog)
		}
		time.Sleep(10 * time.Millisecond)
	}
	status, content, _ = environment.request(t, "/v1/market/quotes", url.Values{"provider": {"tqsdk"}, "asset_type": {"contract"}, "instrument": {"CN-SHFE-CU2701"}})
	if status != 409 || !strings.Contains(string(content), "adapter_heartbeat_expired") {
		t.Fatalf("expired explicit request: status=%d body=%s", status, content)
	}
	status, content, _ = environment.request(t, "/v1/market/bars", url.Values{
		"provider": {"auto"}, "asset_type": {"weighted-index"}, "instrument": {"CN-CFFEX-IF"}, "interval": {"P1D"}, "adjust": {"none"},
		"start": {"2026-01-01T00:00:00+08:00"}, "end": {"2026-01-06T00:00:00+08:00"},
	})
	if status != 409 || !strings.Contains(string(content), domain.CodeNoProviderAvailable) {
		t.Fatalf("sole provider offline: status=%d body=%s", status, content)
	}
	_, content, _ = environment.request(t, "/v1/providers/tqsdk/capabilities", nil)
	if !strings.Contains(string(content), `"runtime_status":"expired"`) {
		t.Fatalf("expired catalog %s", content)
	}

	environment.registerAdapter(t, "tqsdk", "instance-recovered")
	status, content, _ = environment.request(t, "/v1/market/quotes", url.Values{"provider": {"tqsdk"}, "asset_type": {"contract"}, "instrument": {"CN-SHFE-CU2701"}})
	if status != 200 || !strings.Contains(string(content), `"provider":"tqsdk"`) {
		t.Fatalf("recovered request: status=%d body=%s", status, content)
	}
}

func TestAdapterManifestDigestIsRequired(t *testing.T) {
	environment := newTestEnvironment(t)
	status, _, _ := environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/unregister", environment.adapterToken(), map[string]any{"provider": "akshare", "registration_id": environment.adapterSessions["akshare"]})
	if status != 200 {
		t.Fatalf("prepare unregistered adapter: %d", status)
	}
	payload := environment.registrationPayload(t, "akshare", "instance-missing")
	delete(payload, "manifest_digest")
	status, content, _ := environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/register", environment.adapterToken(), payload)
	if status != 409 || !strings.Contains(string(content), domain.CodeAdapterManifestRequired) {
		t.Fatalf("missing digest: status=%d body=%s", status, content)
	}
	payload = environment.registrationPayload(t, "akshare", "instance-mismatch")
	payload["manifest_digest"] = "sha256:" + strings.Repeat("0", 64)
	status, content, _ = environment.adapterRequest(t, http.MethodPost, "/internal/v1/adapters/register", environment.adapterToken(), payload)
	if status != 409 || !strings.Contains(string(content), domain.CodeAdapterManifestMismatch) {
		t.Fatalf("mismatch digest: status=%d body=%s", status, content)
	}
	status, content, _ = environment.request(t, "/v1/providers/akshare/capabilities", nil)
	if status != 200 || !strings.Contains(string(content), `"contract_status":"mismatch"`) || !strings.Contains(string(content), `"enabled":false`) {
		t.Fatalf("unexpected mismatch catalog %d %s", status, content)
	}
}
