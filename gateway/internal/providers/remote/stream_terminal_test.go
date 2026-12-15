package remote

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func TestStreamQuoteTerminalSubscriptionFailureDoesNotReconnect(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		connections.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		writeRemoteStreamFrame(writer, "status", `{"status":"subscription_failed"}`)
	}))
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	adapter.streamReconnectBackoff = time.Millisecond
	events, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	event := nextRemoteStreamEvent(t, events)
	if event.Kind != domain.StatusStreamClosed || event.Reason != domain.StreamCloseSubscriptionFailed {
		t.Fatalf("unexpected terminal event %+v", event)
	}
	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("terminal stream produced an extra event")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("terminal stream did not close")
	}
	if got := connections.Load(); got != 1 {
		t.Fatalf("terminal stream reconnected %d times", got)
	}
	closeTestResource(t, adapter)
	server.Close()
}

func TestStreamQuoteStopsAfterRepeatedColdEOF(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		connections.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		writer.(http.Flusher).Flush()
	}))
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	adapter.streamReconnectBackoff = time.Millisecond
	events, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	statuses := 0
	terminal := false
	for {
		select {
		case event, ok := <-events:
			if !ok {
				goto closed
			}
			if terminal {
				t.Fatalf("event after terminal status: %+v", event)
			}
			if event.Kind == domain.StatusUpstreamDisconnected {
				statuses++
			}
			if event.Kind == domain.StatusStreamClosed {
				terminal = true
				if event.Reason != domain.StreamCloseReconnectExhausted {
					t.Fatalf("unexpected close reason %+v", event)
				}
			}
		case <-time.After(2 * time.Second):
			t.Fatal("cold EOF stream did not stop")
		}
	}
closed:
	if got := connections.Load(); got != maxColdStreamFailures {
		t.Fatalf("cold connections = %d, want %d", got, maxColdStreamFailures)
	}
	if statuses != maxColdStreamFailures {
		t.Fatalf("disconnect statuses = %d, want %d", statuses, maxColdStreamFailures)
	}
	if !terminal {
		t.Fatal("cold EOF stream closed without a terminal status")
	}
	closeTestResource(t, adapter)
	server.Close()
}

func TestStreamQuoteReconnectProviderDisabledEmitsTerminalStatus(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		if connections.Add(1) > 1 {
			writer.WriteHeader(http.StatusConflict)
			_, _ = writer.Write([]byte(`{"error":{"code":"PROVIDER_DISABLED","message":"disabled","request_id":"req","details":{}}}`))
			return
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
	}))
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	adapter.streamReconnectBackoff = time.Millisecond
	events, err := adapter.StreamQuote(context.Background(), remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.StreamStatus{domain.StatusSubscribed, domain.StatusUpstreamDisconnected, domain.StatusStreamClosed}
	for _, kind := range want {
		event := nextRemoteStreamEvent(t, events)
		if event.Kind != kind {
			t.Fatalf("got status %q, want %q", event.Kind, kind)
		}
		if kind == domain.StatusStreamClosed && event.Reason != domain.StreamCloseProviderDisabled {
			t.Fatalf("unexpected close reason %+v", event)
		}
	}
	if _, ok := <-events; ok {
		t.Fatal("terminal status was not the last event")
	}
	if got := connections.Load(); got != 2 {
		t.Fatalf("connections = %d, want 2", got)
	}
	closeTestResource(t, adapter)
	server.Close()
}

func TestStreamQuoteReconnectBackoffCapsAndResetsAfterQuote(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		connection := connections.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		writeRemoteStreamFrame(writer, "status", `{"status":"subscribed"}`)
		if connection >= 5 {
			writeRemoteStreamFrame(writer, "quote", `{"quote":`+remoteStreamQuote+`}`)
		}
	}))
	defer server.Close()
	adapter := newBoundAdapter("tqsdk", remoteStreamManifest("rest", "sse"), server.Client(), server.URL)
	defer closeTestResource(t, adapter)
	adapter.streamReconnectBackoff = time.Millisecond
	adapter.streamMaxReconnectBackoff = 3 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	delays := []time.Duration{}
	adapter.streamSleep = func(_ context.Context, delay time.Duration) bool {
		delays = append(delays, delay)
		if len(delays) == 5 {
			cancel()
			return false
		}
		return true
	}
	events, err := adapter.StreamQuote(ctx, remoteStreamQuery())
	if err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case _, ok := <-events:
			if !ok {
				goto closed
			}
		case <-time.After(2 * time.Second):
			t.Fatal("stream did not stop")
		}
	}
closed:
	want := []time.Duration{time.Millisecond, 2 * time.Millisecond, 3 * time.Millisecond, 3 * time.Millisecond, time.Millisecond}
	if !slices.Equal(delays, want) {
		t.Fatalf("backoff sequence = %v, want %v", delays, want)
	}
	if connections.Load() != 5 {
		t.Fatalf("connections = %d", connections.Load())
	}
}
