package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/contract"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func newRegistrationServer(t *testing.T, provider string) (*httptest.Server, *atomic.Bool) {
	t.Helper()
	healthy := &atomic.Bool{}
	healthy.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/health" || !healthy.Load() {
			writer.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"status": "ok", "service": "tapehub-" + provider + "-adapter", "version": "test",
			"api_version": AdapterProtocolVersion, "timestamp": time.Now(),
		})
	}))
	t.Cleanup(server.Close)
	return server, healthy
}

func newRegistrationAdapter(t *testing.T, provider string, client *http.Client) *Adapter {
	t.Helper()
	adapter := NewWithClient(provider, akshareManifest(t), client)
	adapter.registrationValidationTimeout = time.Second
	t.Cleanup(func() { _ = adapter.Close() })
	return adapter
}

func registrationFor(t *testing.T, server *httptest.Server, instanceID string) providers.AdapterRegistration {
	t.Helper()
	return providers.AdapterRegistration{InstanceID: instanceID, BaseURL: server.URL, ProtocolVersion: AdapterProtocolVersion, ManifestDigest: contract.ManifestDigest(akshareManifest(t))}
}

func TestRegistrationLifecycleAndLeaseRecovery(t *testing.T) {
	server, healthy := newRegistrationServer(t, "akshare")
	adapter := newRegistrationAdapter(t, "akshare", server.Client())
	ctx := context.Background()
	session, err := adapter.Register(ctx, registrationFor(t, server, "instance-a"), 20*time.Millisecond, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if availability := adapter.Availability(); !availability.Enabled || availability.RuntimeStatus != providers.RemoteStatusReady {
		t.Fatalf("unexpected availability %+v", availability)
	}
	duplicate, err := adapter.Register(ctx, registrationFor(t, server, "instance-a"), 20*time.Millisecond, time.Hour)
	if err != nil || duplicate.RegistrationID == session.RegistrationID {
		t.Fatalf("same-instance registration must rotate the session: %+v, %v", duplicate, err)
	}
	err = adapter.Heartbeat(ctx, session.RegistrationID, time.Hour)
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeAdapterNotRegistered {
		t.Fatalf("stale heartbeat error = %+v", err)
	}
	if adapter.Unregister(session.RegistrationID) {
		t.Fatal("stale registration must not unregister the current session")
	}
	if !adapter.Availability().Enabled {
		t.Fatal("stale session changed availability")
	}

	adapter.mu.Lock()
	adapter.expiresAt = time.Now().Add(-time.Second)
	adapter.mu.Unlock()
	if availability := adapter.Availability(); availability.Enabled || availability.RuntimeStatus != providers.RemoteStatusExpired || availability.Reason != "adapter_heartbeat_expired" {
		t.Fatalf("unexpected expired availability %+v", availability)
	}
	if _, err := adapter.endpoint(); err == nil {
		t.Fatal("expired adapter must reject execution")
	}
	if err := adapter.Heartbeat(ctx, duplicate.RegistrationID, time.Hour); err != nil {
		t.Fatal(err)
	}
	if !adapter.Availability().Enabled {
		t.Fatal("heartbeat must recover an expired known session")
	}

	healthy.Store(false)
	adapter.mu.RLock()
	before := adapter.expiresAt
	adapter.mu.RUnlock()
	if err := adapter.Heartbeat(ctx, duplicate.RegistrationID, time.Hour); err == nil {
		t.Fatal("failed reverse health check must reject heartbeat")
	}
	adapter.mu.RLock()
	after := adapter.expiresAt
	adapter.mu.RUnlock()
	if !after.Equal(before) {
		t.Fatal("failed health check extended the lease")
	}
	healthy.Store(true)
	if err := adapter.Heartbeat(ctx, duplicate.RegistrationID, time.Hour); err != nil {
		t.Fatal(err)
	}
	if !adapter.Unregister(duplicate.RegistrationID) || adapter.Availability().RuntimeStatus != providers.RemoteStatusUnregistered {
		t.Fatal("current session must unregister cleanly")
	}
}

func TestRegistrationInstanceConflict(t *testing.T) {
	server, _ := newRegistrationServer(t, "akshare")
	adapter := newRegistrationAdapter(t, "akshare", server.Client())
	first, err := adapter.Register(context.Background(), registrationFor(t, server, "instance-a"), time.Second, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, err = adapter.Register(context.Background(), registrationFor(t, server, "instance-b"), time.Second, time.Hour)
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeAdapterInstanceConflict {
		t.Fatalf("unexpected conflict error %+v", err)
	}
	adapter.mu.Lock()
	adapter.expiresAt = time.Now().Add(-time.Second)
	adapter.mu.Unlock()
	second, err := adapter.Register(context.Background(), registrationFor(t, server, "instance-b"), time.Second, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := adapter.Heartbeat(context.Background(), first.RegistrationID, time.Hour); err == nil {
		t.Fatal("replaced instance heartbeat must fail")
	}
	if !adapter.Unregister(second.RegistrationID) {
		t.Fatal("replacement session must be active")
	}
}

func TestRegistrationRejectsInvalidEndpoints(t *testing.T) {
	adapter := newRegistrationAdapter(t, "akshare", http.DefaultClient)
	for _, baseURL := range []string{"", "ftp://adapter:8000", "http://adapter:8000/path", "http://user:secret@adapter:8000", "http://adapter:8000?x=1"} {
		t.Run(baseURL, func(t *testing.T) {
			_, err := adapter.Register(context.Background(), providers.AdapterRegistration{
				InstanceID: "instance-a", BaseURL: baseURL, ProtocolVersion: AdapterProtocolVersion, ManifestDigest: contract.ManifestDigest(akshareManifest(t)),
			}, time.Second, 2*time.Second)
			var domainErr *domain.Error
			if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeInvalidRequest {
				t.Fatalf("unexpected error for %q: %+v", baseURL, err)
			}
		})
	}
}

func TestRegistrationConcurrentReaders(t *testing.T) {
	server, _ := newRegistrationServer(t, "akshare")
	adapter := newRegistrationAdapter(t, "akshare", server.Client())
	session, err := adapter.Register(context.Background(), registrationFor(t, server, "instance-a"), time.Second, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var wait sync.WaitGroup
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for range 50 {
				_ = adapter.Availability()
				_, _ = adapter.endpoint()
			}
		}()
	}
	for range 20 {
		if err := adapter.Heartbeat(context.Background(), session.RegistrationID, time.Hour); err != nil {
			t.Error(err)
		}
	}
	wait.Wait()
}

func TestRegistrationManifestDigestRequiredAndVerified(t *testing.T) {
	server, _ := newRegistrationServer(t, "akshare")
	adapter := newRegistrationAdapter(t, "akshare", server.Client())
	registration := registrationFor(t, server, "instance-a")
	registration.ManifestDigest = ""
	_, err := adapter.Register(context.Background(), registration, time.Second, time.Hour)
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeAdapterManifestRequired {
		t.Fatalf("missing digest error = %+v", err)
	}
	availability := adapter.Availability()
	if availability.Enabled || availability.ContractStatus != providers.RemoteContractUnverified || availability.Reason != "adapter_manifest_digest_required" {
		t.Fatalf("unexpected missing digest availability %+v", availability)
	}

	registration.ManifestDigest = "sha256:" + strings.Repeat("0", 64)
	_, err = adapter.Register(context.Background(), registration, time.Second, time.Hour)
	if !errors.As(err, &domainErr) || domainErr.Code != domain.CodeAdapterManifestMismatch {
		t.Fatalf("mismatch error = %+v", err)
	}
	availability = adapter.Availability()
	if availability.Enabled || availability.ContractStatus != providers.RemoteContractMismatch || availability.Reason != "adapter_manifest_mismatch" {
		t.Fatalf("unexpected mismatch availability %+v", availability)
	}
	if _, err := adapter.endpoint(); err == nil {
		t.Fatal("unverified adapter must not execute")
	}

	registration = registrationFor(t, server, "instance-a")
	if _, err := adapter.Register(context.Background(), registration, time.Second, time.Hour); err != nil {
		t.Fatal(err)
	}
	if availability := adapter.Availability(); !availability.Enabled || availability.ContractStatus != providers.RemoteContractVerified {
		t.Fatalf("unexpected verified availability %+v", availability)
	}
	registration = registrationFor(t, server, "instance-b")
	registration.ManifestDigest = "sha256:" + strings.Repeat("0", 64)
	if _, err := adapter.Register(context.Background(), registration, time.Second, time.Hour); err == nil {
		t.Fatal("mismatched replacement must fail")
	}
	if availability := adapter.Availability(); !availability.Enabled || availability.ContractStatus != providers.RemoteContractVerified {
		t.Fatalf("failed replacement damaged valid session %+v", availability)
	}
}

func TestRegistrationRejectsNonPositiveHeartbeatWithCorrectParameter(t *testing.T) {
	adapter := newRegistrationAdapter(t, "akshare", &http.Client{})
	_, err := adapter.Register(context.Background(), providers.AdapterRegistration{
		InstanceID: "instance-a", ProtocolVersion: AdapterProtocolVersion,
		ManifestDigest: contract.ManifestDigest(akshareManifest(t)),
	}, 0, time.Second)
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) || domainErr.Details["param"] != "heartbeat_interval_seconds" {
		t.Fatalf("unexpected registration error %+v", err)
	}
}
