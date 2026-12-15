package testguard

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGuardRejectsExternalRequests(t *testing.T) {
	request, err := http.NewRequest(http.MethodGet, "https://example.com/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		recovered := recover()
		if recovered == nil || !strings.Contains(recovered.(string), "external HTTP request") {
			t.Fatalf("external request was not rejected: %v", recovered)
		}
	}()
	response, _ := http.DefaultClient.Do(request)
	if response != nil {
		// 外部请求必须被 guard 拦截；此处仅兜底清理意外响应。
		_ = response.Body.Close()
	}
}

func TestGuardAllowsLoopbackRequests(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(writer, "ok")
	}))
	defer server.Close()
	response, err := http.Get(server.URL)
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
	if string(content) != "ok" {
		t.Fatalf("response = %q", content)
	}
}
