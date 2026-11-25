package providers

import (
	"context"
	"time"
)

const (
	RemoteStatusUnregistered = "unregistered"
	RemoteStatusReady        = "ready"
	RemoteStatusExpired      = "expired"
)

type AdapterRegistration struct {
	InstanceID      string
	BaseURL         string
	ProtocolVersion string
}

type AdapterSession struct {
	RegistrationID    string
	HeartbeatInterval time.Duration
	Lease             time.Duration
}

type AdapterAvailability struct {
	Enabled       bool
	RuntimeStatus string
	Reason        string
}

type RemoteAdapter interface {
	Adapter
	Register(context.Context, AdapterRegistration, time.Duration, time.Duration) (AdapterSession, error)
	Heartbeat(context.Context, string, time.Duration) error
	Unregister(string) bool
	Availability() AdapterAvailability
}
