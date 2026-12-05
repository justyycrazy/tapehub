package application

import (
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestUpstreamGateDisabled(t *testing.T) {
	// limit<=0 且无分组时闸门关闭，nil 接收者恒放行。
	gate := newUpstreamGate(0, nil)
	if gate != nil {
		t.Fatal("gate should be disabled")
	}
	release, err := gate.tryAcquire("ths")
	if err != nil {
		t.Fatalf("disabled gate must allow, got %v", err)
	}
	release()
}

func TestUpstreamGateGlobalMode(t *testing.T) {
	gate := newUpstreamGate(1, nil)
	release, err := gate.tryAcquire("ths")
	if err != nil {
		t.Fatalf("first acquire failed: %v", err)
	}
	started := time.Now()
	denied, err := gate.tryAcquire("ths")
	if time.Since(started) > 50*time.Millisecond {
		t.Fatal("gate must reject immediately instead of queueing")
	}
	if err == nil || err.Code != domain.CodeConcurrencyLimit || err.HTTPStatus != 429 {
		t.Fatalf("expected 429 CONCURRENCY_LIMIT, got %v", err)
	}
	if denied != nil {
		t.Fatal("denied acquire must not return a release func")
	}
	if provider, _ := err.Details["provider"].(string); provider != "ths" {
		t.Fatalf("details provider = %v", err.Details["provider"])
	}
	if limit, _ := err.Details["limit"].(int); limit != 1 {
		t.Fatalf("details limit = %v", err.Details["limit"])
	}
	release()
	if _, err := gate.tryAcquire("ths"); err != nil {
		t.Fatalf("release must restore capacity: %v", err)
	}
}

func TestUpstreamGateGroupedMode(t *testing.T) {
	// 分组模式互斥：全局 limit 被忽略，按 provider 隔离。
	gate := newUpstreamGate(40, map[string]int{"slow": 1})
	release, err := gate.tryAcquire("slow")
	if err != nil {
		t.Fatalf("first acquire failed: %v", err)
	}
	_, err = gate.tryAcquire("slow")
	if err == nil || err.Code != domain.CodeConcurrencyLimit {
		t.Fatalf("expected slow provider to reject, got %v", err)
	}
	// 其他 provider 不受影响（未列出使用默认容量 4）。
	for range defaultProviderConcurrency {
		if _, err := gate.tryAcquire("other"); err != nil {
			t.Fatalf("other provider must be unaffected: %v", err)
		}
	}
	if _, err := gate.tryAcquire("other"); err == nil {
		t.Fatal("other provider should exhaust default capacity")
	}
	release()
	if _, err := gate.tryAcquire("slow"); err != nil {
		t.Fatalf("release must restore slow capacity: %v", err)
	}
}
