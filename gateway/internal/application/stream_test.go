package application

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func TestDriveFirstStatusTimeoutIgnoresHeartbeats(t *testing.T) {
	service := NewStreamService(nil, 1, 5*time.Millisecond, 20*time.Millisecond, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := make(chan domain.StreamEvent)
	output := make(chan domain.StreamEvent)
	slot := &streamSlot{done: make(chan struct{})}
	go service.drive(ctx, cancel, slot, upstream, output)
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case event := <-output:
			if event.Heartbeat {
				continue
			}
			if event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseQuoteNotReady {
				t.Fatalf("unexpected first-status event %+v", event)
			}
			if _, ok := <-output; ok {
				t.Fatal("first-status timeout was not the last event")
			}
			return
		case <-deadline:
			t.Fatal("first status timer did not expire")
		}
	}
}

func TestDriveSubscribedStopsFirstStatusTimeout(t *testing.T) {
	service := NewStreamService(nil, 1, 5*time.Millisecond, 20*time.Millisecond, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := make(chan domain.StreamEvent, 2)
	upstream <- domain.StreamEvent{Kind: domain.StatusSubscribed}
	output := make(chan domain.StreamEvent)
	slot := &streamSlot{done: make(chan struct{})}
	go service.drive(ctx, cancel, slot, upstream, output)
	if event := <-output; event.Kind != domain.StatusSubscribed {
		t.Fatalf("unexpected first event %+v", event)
	}
	time.AfterFunc(50*time.Millisecond, func() { upstream <- domain.StreamEvent{Kind: "quote", Quote: &domain.Quote{}} })
	deadline := time.After(500 * time.Millisecond)
	for {
		select {
		case event := <-output:
			if event.Heartbeat {
				continue
			}
			if event.Quote == nil {
				t.Fatalf("first status timer fired after subscription: %+v", event)
			}
			return
		case <-deadline:
			t.Fatal("quote did not arrive after subscription")
		}
	}
}

func TestStreamServiceCloseEmitsTerminalStatus(t *testing.T) {
	service := NewStreamService(nil, 1, time.Hour, time.Hour, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := make(chan domain.StreamEvent)
	output := make(chan domain.StreamEvent)
	slot := &streamSlot{done: make(chan struct{})}
	service.slots[slot] = true
	go service.drive(ctx, cancel, slot, upstream, output)
	service.Close()
	event := <-output
	if event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseServerShutdown {
		t.Fatalf("unexpected terminal event %+v", event)
	}
	if _, ok := <-output; ok {
		t.Fatal("terminal status was not the last event")
	}
}

func TestDriveStopsAfterUpstreamTerminalStatus(t *testing.T) {
	service := NewStreamService(nil, 1, time.Hour, time.Hour, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := make(chan domain.StreamEvent, 2)
	upstream <- domain.StreamEvent{Kind: domain.StatusStreamClosed, Reason: domain.StreamCloseSubscriptionFailed}
	upstream <- domain.StreamEvent{Kind: domain.StatusUpstreamDisconnected}
	output := make(chan domain.StreamEvent)
	slot := &streamSlot{done: make(chan struct{})}
	go service.drive(ctx, cancel, slot, upstream, output)
	event := <-output
	if event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseSubscriptionFailed {
		t.Fatalf("unexpected terminal event %+v", event)
	}
	if _, ok := <-output; ok {
		t.Fatal("upstream terminal status was not the last event")
	}
}

func TestStreamStatusDoesNotRefreshIdleTimer(t *testing.T) {
	service := NewStreamService(nil, 1, 5*time.Millisecond, time.Hour, 30*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	upstream := make(chan domain.StreamEvent)
	output := make(chan domain.StreamEvent)
	slot := &streamSlot{done: make(chan struct{})}
	go service.drive(ctx, cancel, slot, upstream, output)
	deadline := time.NewTimer(300 * time.Millisecond)
	defer deadline.Stop()
	for {
		select {
		case event := <-output:
			if event.Kind == domain.StatusIdleUnsubscribed {
				return
			}
		case upstream <- domain.StreamEvent{Kind: domain.StatusSubscribed}:
		case <-deadline.C:
			t.Fatal("status events must not keep an idle stream alive")
		}
	}
}

func TestDriveReplacesNonPositiveHeartbeat(t *testing.T) {
	service := NewStreamService(nil, 1, 0, time.Hour, time.Hour)
	if service.heartbeat != 15*time.Second {
		t.Fatalf("heartbeat = %v", service.heartbeat)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		service.drive(ctx, cancel, &streamSlot{done: make(chan struct{})}, nil, make(chan domain.StreamEvent))
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("drive did not stop")
	}
}

type streamTestAdapter struct {
	routerTestAdapter
	events chan domain.StreamEvent
	calls  int
}

func (a *streamTestAdapter) StreamQuote(context.Context, domain.QuoteQuery) (<-chan domain.StreamEvent, error) {
	a.calls++
	return a.events, nil
}

func TestStreamClientLimitAndCancellationRelease(t *testing.T) {
	adapter := &streamTestAdapter{events: make(chan domain.StreamEvent)}
	asset := domain.MustAssetType("stock")
	manifest := providers.Manifest{
		Provider: "demo", DefaultVariant: "demo",
		Capabilities: []providers.Capability{{
			DataType: domain.MustDataType("quotes"), Markets: []string{"CN"}, AssetTypes: []domain.AssetType{asset},
			Delivery: []string{"rest", "sse"}, Variants: []string{"demo"},
		}},
		Operations: []providers.Operation{{
			Match:     providers.OperationMatch{DataType: domain.MustDataType("quotes"), Market: "CN", AssetType: asset, Variant: "demo"},
			Operation: "quote",
		}},
	}
	routing := providers.RoutingConfig{Version: 1}
	entry := providers.RoutingEntry{}
	entry.Match.DataType = domain.MustDataType("quotes")
	entry.Match.Market = "CN"
	entry.Match.AssetType = asset
	entry.Order = []string{"demo"}
	routing.Defaults = []providers.RoutingEntry{entry}
	registry, err := providers.NewRegistry(
		config.Settings{ProviderEnabledOverrides: map[string]bool{"demo": true}, ProviderConcurrencyLimits: map[string]int{}},
		[]providers.Manifest{manifest}, map[string]providers.Adapter{"demo": adapter}, routing,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.Close() })
	service := NewStreamService(NewProviderRouter(registry), 1, time.Hour, time.Hour, time.Hour)
	instrument, err := domain.ParseInstrument("CN-SSE-600000")
	if err != nil {
		t.Fatal(err)
	}
	query := domain.QuoteQuery{Provider: "demo", AssetType: asset, Instrument: instrument, Variant: "demo"}
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := service.Open(ctx, query)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.Open(context.Background(), query); err != nil {
		var domainErr *domain.Error
		if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeStreamLimitReached || domainErr.HTTPStatus != 429 {
			t.Fatalf("second stream error = %+v", err)
		}
	} else {
		t.Fatal("second stream exceeded the client limit")
	}
	if adapter.calls != 1 {
		t.Fatalf("limited stream reached upstream %d times", adapter.calls)
	}
	cancel()
	for range stream.Events {
	}
	if count := service.ClientCount(); count != 0 {
		t.Fatalf("client count after cancellation = %d", count)
	}
	reopenedCtx, reopenedCancel := context.WithCancel(context.Background())
	reopened, err := service.Open(reopenedCtx, query)
	if err != nil {
		t.Fatalf("slot was not reusable: %v", err)
	}
	reopenedCancel()
	for range reopened.Events {
	}
}
