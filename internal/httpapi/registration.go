package httpapi

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
)

const maxRegistrationBodyBytes = 64 << 10

type adapterRegistrationRequest struct {
	Provider        string `json:"provider"`
	InstanceID      string `json:"instance_id"`
	BaseURL         string `json:"base_url"`
	ProtocolVersion string `json:"protocol_version"`
}

type adapterSessionRequest struct {
	Provider       string `json:"provider"`
	RegistrationID string `json:"registration_id"`
}

func (s *Server) registerAdapter(writer http.ResponseWriter, request *http.Request) {
	var payload adapterRegistrationRequest
	if err := decodeInternalRequest(writer, request, &payload); err != nil {
		writeError(writer, request, domain.InvalidRequest("body", "invalid registration JSON"))
		return
	}
	remote, err := s.remoteAdapter(payload.Provider)
	if err != nil {
		writeError(writer, request, err)
		return
	}
	session, err := remote.Register(request.Context(), providers.AdapterRegistration{
		InstanceID: payload.InstanceID, BaseURL: payload.BaseURL, ProtocolVersion: payload.ProtocolVersion,
	}, s.settings.AdapterHeartbeatInterval, s.settings.AdapterLease)
	if err != nil {
		writeError(writer, request, err)
		return
	}
	s.logger.Info("adapter registered", "provider", payload.Provider)
	writeJSON(writer, http.StatusOK, map[string]any{
		"registration_id":            session.RegistrationID,
		"heartbeat_interval_seconds": session.HeartbeatInterval.Seconds(),
		"lease_seconds":              session.Lease.Seconds(),
	})
}

func (s *Server) heartbeatAdapter(writer http.ResponseWriter, request *http.Request) {
	var payload adapterSessionRequest
	if err := decodeInternalRequest(writer, request, &payload); err != nil {
		writeError(writer, request, domain.InvalidRequest("body", "invalid heartbeat JSON"))
		return
	}
	remote, err := s.remoteAdapter(payload.Provider)
	if err != nil {
		writeError(writer, request, err)
		return
	}
	if payload.RegistrationID == "" {
		writeError(writer, request, domain.InvalidRequest("registration_id", "must not be empty"))
		return
	}
	if err := remote.Heartbeat(request.Context(), payload.RegistrationID, s.settings.AdapterLease); err != nil {
		writeError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) unregisterAdapter(writer http.ResponseWriter, request *http.Request) {
	var payload adapterSessionRequest
	if err := decodeInternalRequest(writer, request, &payload); err != nil {
		writeError(writer, request, domain.InvalidRequest("body", "invalid unregister JSON"))
		return
	}
	remote, err := s.remoteAdapter(payload.Provider)
	if err != nil {
		writeError(writer, request, err)
		return
	}
	if !remote.Unregister(payload.RegistrationID) {
		writeError(writer, request, domain.NewError(domain.CodeAdapterNotRegistered, "Adapter registration is unknown.", 404, map[string]any{"provider": payload.Provider}))
		return
	}
	s.logger.Info("adapter unregistered", "provider", payload.Provider)
	writeJSON(writer, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) remoteAdapter(provider string) (providers.RemoteAdapter, error) {
	if provider == "" {
		return nil, domain.InvalidRequest("provider", "must not be empty")
	}
	record, ok := s.registry.Record(provider)
	if !ok {
		return nil, domain.NewError(domain.CodeProviderNotFound, "Provider not found.", 404, map[string]any{"provider": provider})
	}
	remote, ok := record.Remote()
	if !ok {
		return nil, domain.InvalidRequest("provider", "provider is not a remote adapter")
	}
	return remote, nil
}

func decodeInternalRequest(writer http.ResponseWriter, request *http.Request, target any) error {
	request.Body = http.MaxBytesReader(writer, request.Body, maxRegistrationBodyBytes)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return io.ErrUnexpectedEOF
	}
	return nil
}
