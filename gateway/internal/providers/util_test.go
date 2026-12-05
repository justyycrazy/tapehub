package providers

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestHTTPClientWithoutRedirectsDoesNotForwardRequest(t *testing.T) {
	var redirectedCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		redirectedCalls.Add(1)
	}))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Location", target.URL)
		writer.WriteHeader(http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	original := source.Client()
	client := HTTPClientWithoutRedirects(original)
	if client == original || original.CheckRedirect != nil {
		t.Fatal("client must be cloned without changing the caller's redirect policy")
	}
	response, err := client.Get(source.URL)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusTemporaryRedirect || redirectedCalls.Load() != 0 {
		t.Fatalf("status = %d, redirected calls = %d", response.StatusCode, redirectedCalls.Load())
	}
}

func TestReadResponseBodyDistinguishesOverflow(t *testing.T) {
	content, err := ReadResponseBody("ths", strings.NewReader("1234"), 4)
	if err != nil || string(content) != "1234" {
		t.Fatalf("exact-limit response = %q, %v", content, err)
	}
	_, err = ReadResponseBody("ths", strings.NewReader("12345"), 4)
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeUpstreamError {
		t.Fatalf("unexpected overflow error %v", err)
	}
	if domainErr.Details["provider"] != "ths" || domainErr.Details["limit_bytes"] != int64(4) || !strings.Contains(domainErr.Message, "size limit") {
		t.Fatalf("unexpected overflow details %+v", domainErr)
	}
}

func TestSanitizeMessageScrubsBeforeTruncating(t *testing.T) {
	secret := "super-secret"
	prefix := strings.Repeat("x", 510)
	result := SanitizeMessage(prefix+secret+"tail", []string{secret})
	if strings.Contains(result, secret) || strings.HasPrefix(result, prefix+"su") {
		t.Fatalf("secret fragment survived truncation: %q", result[len(result)-16:])
	}
	longSecret := strings.Repeat("s", 600)
	result = SanitizeMessage("before"+longSecret+"after", []string{longSecret})
	if strings.Contains(result, strings.Repeat("s", 32)) || !strings.Contains(result, "***") {
		t.Fatalf("long secret was not scrubbed: %q", result)
	}
}

func TestSafeUpstreamCodeRejectsStructuredValues(t *testing.T) {
	if value := SafeUpstreamCode(map[string]any{"secret": "value"}); value != nil {
		t.Fatalf("object code = %#v", value)
	}
	if value := SafeUpstreamCode(json.Number(strings.Repeat("1", 129))); value != nil {
		t.Fatalf("oversized numeric code = %#v", value)
	}
	if value := SafeUpstreamCode(json.Number("4001")); value != json.Number("4001") {
		t.Fatalf("numeric code = %#v", value)
	}
	if value := SafeUpstreamCode("bad-request"); value != "bad-request" {
		t.Fatalf("string code = %#v", value)
	}
}
