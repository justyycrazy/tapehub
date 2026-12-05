package providers

import (
	"context"
	"time"
)

const (
	RemoteStatusUnregistered = "unregistered"
	RemoteStatusReady        = "ready"
	RemoteStatusExpired      = "expired"

	RemoteContractUnverified = "unverified"
	RemoteContractVerified   = "verified"
	RemoteContractMismatch   = "mismatch"
)

type AdapterRegistration struct {
	InstanceID      string
	BaseURL         string
	ProtocolVersion string
	ManifestDigest  string
}

type AdapterSession struct {
	RegistrationID    string
	HeartbeatInterval time.Duration
	Lease             time.Duration
}

type AdapterSessionResponse struct {
	RegistrationID           string  `json:"registration_id"`
	HeartbeatIntervalSeconds float64 `json:"heartbeat_interval_seconds"`
	LeaseSeconds             float64 `json:"lease_seconds"`
}

func NewAdapterSessionResponse(session AdapterSession) AdapterSessionResponse {
	return AdapterSessionResponse{
		RegistrationID: session.RegistrationID, HeartbeatIntervalSeconds: session.HeartbeatInterval.Seconds(), LeaseSeconds: session.Lease.Seconds(),
	}
}

type AdapterAvailability struct {
	Enabled        bool
	RuntimeStatus  string
	Reason         string
	ContractStatus string
}

type RemoteAdapter interface {
	Adapter
	Register(context.Context, AdapterRegistration, time.Duration, time.Duration) (AdapterSession, error)
	Heartbeat(context.Context, string, time.Duration) error
	Unregister(string) bool
	Availability() AdapterAvailability
}
