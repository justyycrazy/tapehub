package main

import (
	"bufio"
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/application"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
)

func TestProviderRegistrationsCoverEmbeddedManifests(t *testing.T) {
	entries, err := fs.ReadDir(configs.FS, "providers")
	if err != nil {
		t.Fatal(err)
	}
	manifestNames := map[string]bool{}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".yaml") {
			manifestNames[strings.TrimSuffix(entry.Name(), ".yaml")] = true
		}
	}
	registered := map[string]bool{}
	for _, registration := range providerRegistrations() {
		if registration.newAdapter == nil {
			t.Fatalf("provider %s has no factory", registration.name)
		}
		if registered[registration.name] {
			t.Fatalf("duplicate provider registration %s", registration.name)
		}
		registered[registration.name] = true
		if !manifestNames[registration.name] {
			t.Errorf("provider %s has no embedded manifest", registration.name)
		}
	}
	for name := range manifestNames {
		if !registered[name] {
			t.Errorf("provider manifest %s has no registration", name)
		}
	}
}

func TestEmbeddedOperationsHaveAdapterMappings(t *testing.T) {
	instruments, err := application.LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	settings := config.Settings{
		UpstreamTimeout: time.Second, StreamQueueSize: 1,
		ProviderEnabledOverrides: map[string]bool{}, ProviderConcurrencyLimits: map[string]int{},
	}
	registry, err := buildRegistry(settings, instruments)
	if err != nil {
		t.Fatal(err)
	}
	if err := registry.Close(); err != nil {
		t.Fatal(err)
	}
}

func startHTTPTestServer(t *testing.T, handler http.Handler, closeStreams func(), shutdownTimeout time.Duration, stopOverrides ...context.CancelFunc) (context.CancelFunc, <-chan error, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	ctx, cancel := context.WithCancel(context.Background())
	stop := cancel
	if len(stopOverrides) > 0 && stopOverrides[0] != nil {
		stop = stopOverrides[0]
	}
	result := make(chan error, 1)
	go func() {
		result <- runHTTPServer(ctx, stop, server, func() error { return server.Serve(listener) }, closeStreams, shutdownTimeout, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	t.Cleanup(func() {
		cancel()
		_ = server.Close()
		_ = listener.Close()
	})
	return cancel, result, "http://" + listener.Addr().String()
}

func TestRunHTTPServerWaitsForInflightRequest(t *testing.T) {
	started := make(chan struct{})
	finish := make(chan struct{})
	streamsClosed := make(chan struct{})
	signalStopped := make(chan struct{})
	handler := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		close(started)
		<-finish
		writer.WriteHeader(http.StatusOK)
		_, _ = writer.Write([]byte("complete"))
	})
	cancel, result, baseURL := startHTTPTestServer(t, handler, func() { close(streamsClosed) }, time.Second, func() { close(signalStopped) })
	type responseResult struct {
		status  int
		content string
		err     error
	}
	responseDone := make(chan responseResult, 1)
	go func() {
		response, err := (&http.Client{Timeout: 2 * time.Second}).Get(baseURL)
		if err != nil {
			responseDone <- responseResult{err: err}
			return
		}
		content, readErr := io.ReadAll(response.Body)
		closeErr := response.Body.Close()
		if readErr == nil {
			readErr = closeErr
		}
		responseDone <- responseResult{status: response.StatusCode, content: string(content), err: readErr}
	}()
	<-started
	cancel()
	select {
	case <-signalStopped:
	case <-time.After(time.Second):
		t.Fatal("signal notification was not stopped before draining")
	}
	select {
	case <-streamsClosed:
	case <-time.After(time.Second):
		t.Fatal("streams were not closed")
	}
	select {
	case err := <-result:
		t.Fatalf("server returned before the in-flight request completed: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(finish)
	response := <-responseDone
	if response.err != nil {
		t.Fatal(response.err)
	}
	if response.content != "complete" || response.status != http.StatusOK {
		t.Fatalf("in-flight response = %q, status %d", response.content, response.status)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestRunHTTPServerDeliversStreamCloseBeforeReturning(t *testing.T) {
	stop := make(chan struct{})
	handler := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "text/event-stream")
		writer.WriteHeader(http.StatusOK)
		flusher := writer.(http.Flusher)
		_, _ = writer.Write([]byte("event: status\ndata: {\"status\":\"subscribed\"}\n\n"))
		flusher.Flush()
		<-stop
		_, _ = writer.Write([]byte("event: status\ndata: {\"status\":\"stream_closed\",\"reason\":\"server_shutdown\"}\n\n"))
		flusher.Flush()
	})
	cancel, result, baseURL := startHTTPTestServer(t, handler, func() { close(stop) }, time.Second)
	response, err := (&http.Client{Timeout: 2 * time.Second}).Get(baseURL)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(response.Body)
	if _, err := reader.ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	cancel()
	content, err := io.ReadAll(reader)
	closeErr := response.Body.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil || !strings.Contains(string(content), "server_shutdown") {
		t.Fatalf("stream ending = %q, error %v", content, err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestRunHTTPServerForcesCloseAfterShutdownTimeout(t *testing.T) {
	started := make(chan struct{})
	handler := http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		close(started)
		<-request.Context().Done()
	})
	cancel, result, baseURL := startHTTPTestServer(t, handler, func() {}, 20*time.Millisecond)
	requestDone := make(chan error, 1)
	go func() {
		response, err := (&http.Client{Timeout: time.Second}).Get(baseURL)
		if response != nil {
			// 请求预期失败，关闭错误不影响强制断连判定。
			_ = response.Body.Close()
		}
		requestDone <- err
	}()
	<-started
	cancel()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("server did not honor the shutdown timeout")
	}
	if err := <-requestDone; err == nil {
		t.Fatal("expected the forced close to terminate the blocked request")
	}
}
