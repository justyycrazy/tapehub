package remote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

const (
	AdapterProtocolVersion = "adapter_v1"
	maxHealthResponseBytes = 64 << 10
)

func (a *Adapter) Register(ctx context.Context, registration providers.AdapterRegistration, heartbeat, lease time.Duration) (providers.AdapterSession, error) {
	if registration.InstanceID == "" {
		return providers.AdapterSession{}, domain.InvalidRequest("instance_id", "must not be empty")
	}
	if registration.ProtocolVersion != AdapterProtocolVersion {
		return providers.AdapterSession{}, domain.InvalidRequest("protocol_version", "must be "+AdapterProtocolVersion)
	}
	manifestDigest := strings.TrimSpace(registration.ManifestDigest)
	if manifestDigest == "" {
		a.setContractFailure(providers.RemoteContractUnverified, "adapter_manifest_digest_required")
		return providers.AdapterSession{}, domain.NewError(domain.CodeAdapterManifestRequired, "Adapter manifest digest is required.", 409, map[string]any{"provider": a.provider, "reason": "adapter_manifest_digest_required"})
	}
	if manifestDigest != a.expectedManifestDigest {
		a.setContractFailure(providers.RemoteContractMismatch, "adapter_manifest_mismatch")
		return providers.AdapterSession{}, domain.NewError(domain.CodeAdapterManifestMismatch, "Adapter manifest digest does not match the gateway contract.", 409, map[string]any{"provider": a.provider, "reason": "adapter_manifest_mismatch"})
	}
	if heartbeat <= 0 {
		return providers.AdapterSession{}, domain.InvalidRequest("heartbeat_interval_seconds", "must be greater than zero")
	}
	if lease <= heartbeat {
		return providers.AdapterSession{}, domain.InvalidRequest("lease_seconds", "must be greater than heartbeat_interval_seconds")
	}
	baseURL, err := normalizeAdapterBaseURL(registration.BaseURL)
	if err != nil {
		return providers.AdapterSession{}, domain.InvalidRequest("base_url", err.Error())
	}
	if a.hasInstanceConflict(registration.InstanceID) {
		return providers.AdapterSession{}, domain.NewError(domain.CodeAdapterInstanceConflict, "Another adapter instance has an active lease.", 409, map[string]any{"provider": a.provider})
	}
	if err := a.validateHealth(ctx, baseURL); err != nil {
		return providers.AdapterSession{}, err
	}
	registrationID, err := newRegistrationID()
	if err != nil {
		return providers.AdapterSession{}, domain.Upstream(a.provider, "Failed to create adapter registration.", nil)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hasInstanceConflictLocked(registration.InstanceID, time.Now()) {
		return providers.AdapterSession{}, domain.NewError(domain.CodeAdapterInstanceConflict, "Another adapter instance has an active lease.", 409, map[string]any{"provider": a.provider})
	}
	a.baseURL = baseURL
	a.instanceID = registration.InstanceID
	a.registrationID = registrationID
	a.expiresAt = time.Now().Add(lease)
	a.contractStatus = providers.RemoteContractVerified
	a.contractReason = ""
	return providers.AdapterSession{RegistrationID: registrationID, HeartbeatInterval: heartbeat, Lease: lease}, nil
}

func (a *Adapter) Heartbeat(ctx context.Context, registrationID string, lease time.Duration) error {
	a.mu.RLock()
	if registrationID == "" || a.registrationID != registrationID {
		a.mu.RUnlock()
		return adapterNotRegistered(a.provider)
	}
	baseURL := a.baseURL
	a.mu.RUnlock()
	if err := a.validateHealth(ctx, baseURL); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.registrationID != registrationID || a.baseURL != baseURL {
		return adapterNotRegistered(a.provider)
	}
	a.expiresAt = time.Now().Add(lease)
	return nil
}

func (a *Adapter) Unregister(registrationID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if registrationID == "" || a.registrationID != registrationID {
		return false
	}
	a.baseURL = ""
	a.instanceID = ""
	a.registrationID = ""
	a.expiresAt = time.Time{}
	a.contractStatus = providers.RemoteContractUnverified
	a.contractReason = ""
	return true
}

func (a *Adapter) Availability() providers.AdapterAvailability {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.registrationID == "" || a.baseURL == "" {
		reason := a.contractReason
		if reason == "" {
			reason = "adapter_not_registered"
		}
		return providers.AdapterAvailability{Enabled: false, RuntimeStatus: providers.RemoteStatusUnregistered, Reason: reason, ContractStatus: a.contractStatus}
	}
	if !time.Now().Before(a.expiresAt) {
		return providers.AdapterAvailability{Enabled: false, RuntimeStatus: providers.RemoteStatusExpired, Reason: "adapter_heartbeat_expired", ContractStatus: a.contractStatus}
	}
	if a.contractStatus != providers.RemoteContractVerified {
		return providers.AdapterAvailability{Enabled: false, RuntimeStatus: providers.RemoteStatusUnregistered, Reason: a.contractReason, ContractStatus: a.contractStatus}
	}
	return providers.AdapterAvailability{Enabled: true, RuntimeStatus: providers.RemoteStatusReady, ContractStatus: providers.RemoteContractVerified}
}

func (a *Adapter) endpoint() (string, error) {
	if a.ctx.Err() != nil {
		return "", domain.NewError(domain.CodeUpstreamError, "Remote adapter is closed.", 502, map[string]any{"provider": a.provider})
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.registrationID == "" || a.baseURL == "" {
		return "", domain.NewError(domain.CodeProviderDisabled, "Remote adapter is not registered.", 409, map[string]any{"provider": a.provider, "reason": "adapter_not_registered"})
	}
	if !time.Now().Before(a.expiresAt) {
		return "", domain.NewError(domain.CodeProviderDisabled, "Remote adapter lease has expired.", 409, map[string]any{"provider": a.provider, "reason": "adapter_heartbeat_expired"})
	}
	if a.contractStatus != providers.RemoteContractVerified {
		return "", domain.NewError(domain.CodeProviderDisabled, "Remote adapter manifest contract is not verified.", 409, map[string]any{"provider": a.provider, "reason": a.contractReason})
	}
	return a.baseURL, nil
}

func (a *Adapter) setContractFailure(status, reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.registrationID != "" {
		return
	}
	a.contractStatus = status
	a.contractReason = reason
}

func (a *Adapter) hasInstanceConflict(instanceID string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.hasInstanceConflictLocked(instanceID, time.Now())
}

func (a *Adapter) hasInstanceConflictLocked(instanceID string, now time.Time) bool {
	return a.registrationID != "" && a.instanceID != instanceID && now.Before(a.expiresAt)
}

func normalizeAdapterBaseURL(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return "", errors.New("must be an absolute HTTP(S) URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Path != "" && parsed.Path != "/") {
		return "", errors.New("must not contain userinfo, query, fragment, or a path")
	}
	return strings.TrimRight(parsed.Scheme+"://"+parsed.Host+parsed.Path, "/"), nil
}

func (a *Adapter) validateHealth(ctx context.Context, baseURL string) error {
	requestCtx, cancel := context.WithTimeout(ctx, a.registrationValidationTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, baseURL+"/health", nil)
	if err != nil {
		return domain.Upstream(a.provider, "Remote adapter health validation failed.", map[string]any{"reason": "invalid health request"})
	}
	response, err := a.registrationClient.Do(request)
	if err != nil {
		return domain.Upstream(a.provider, "Remote adapter health validation failed.", map[string]any{"reason": "health check failed"})
	}
	defer response.Body.Close()
	content, err := io.ReadAll(io.LimitReader(response.Body, maxHealthResponseBytes+1))
	if err != nil || len(content) > maxHealthResponseBytes {
		return domain.Upstream(a.provider, "Remote adapter health validation failed.", map[string]any{"reason": "invalid health response"})
	}
	if response.StatusCode != http.StatusOK {
		return domain.Upstream(a.provider, "Remote adapter health validation failed.", map[string]any{"status_code": response.StatusCode})
	}
	var decoded healthResponse
	if err := decodeStrict(content, &decoded); err != nil || decoded.Status != "ok" || decoded.Service != "tapehub-"+a.provider+"-adapter" || decoded.Version == "" || decoded.APIVersion != AdapterProtocolVersion || decoded.Timestamp.IsZero() {
		return domain.Upstream(a.provider, "Remote adapter health validation failed.", map[string]any{"reason": "invalid health contract"})
	}
	return nil
}

func newRegistrationID() (string, error) {
	content := make([]byte, 16)
	if _, err := rand.Read(content); err != nil {
		return "", err
	}
	return "reg_" + hex.EncodeToString(content), nil
}

func adapterNotRegistered(provider string) error {
	return domain.NewError(domain.CodeAdapterNotRegistered, "Adapter registration is unknown.", 404, map[string]any{"provider": provider})
}
