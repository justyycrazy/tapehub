package providers

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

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
	if err := response.Body.Close(); err != nil {
		t.Fatal(err)
	}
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

func TestRetryAfterSeconds(t *testing.T) {
	tests := []struct {
		value any
		want  float64
		ok    bool
	}{
		{value: "30", want: 30, ok: true},
		{value: json.Number("12.5"), want: 12.5, ok: true},
		{value: 0, want: 0, ok: true},
		{value: "-3"},
		{value: json.Number("-1")},
		{value: math.NaN()},
		{value: math.Inf(1)},
		{value: "Wed, 21 Oct 2015 07:28:00 GMT"},
		{value: true},
	}
	for _, test := range tests {
		seconds, ok := RetryAfterSeconds(test.value)
		if ok != test.ok || seconds != test.want {
			t.Errorf("RetryAfterSeconds(%v) = (%v, %v), want (%v, %v)", test.value, seconds, ok, test.want, test.ok)
		}
	}
}

func TestTruncateMessagePreservesUTF8(t *testing.T) {
	exact := strings.Repeat("x", 509) + "界"
	if result := TruncateMessage(exact); result != exact {
		t.Fatalf("exact-boundary text changed: %q", result)
	}
	result := TruncateMessage(strings.Repeat("x", 511) + "界tail")
	if !utf8.ValidString(result) {
		t.Fatalf("truncated text is invalid UTF-8: %q", result)
	}
	if result != strings.Repeat("x", 511)+"..." {
		t.Fatalf("unexpected truncation result: %q", result)
	}
}
