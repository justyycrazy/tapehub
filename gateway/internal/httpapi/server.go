package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/application"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

type contextKey string

const (
	requestIDKey      contextKey = "request_id"
	publicRoutePrefix            = "/" + configs.PublicAPIVersion
)

type Server struct {
	settings    config.Settings
	registry    *providers.Registry
	market      *application.MarketService
	streams     *application.StreamService
	instruments *application.InstrumentResolver
	mux         *http.ServeMux
	logger      *slog.Logger
	limiter     *fixedWindowLimiter
}

func NewServer(settings config.Settings, registry *providers.Registry, instruments *application.InstrumentResolver, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	router := application.NewProviderRouter(registry)
	server := &Server{settings: settings, registry: registry, market: application.NewMarketService(router, settings.UpstreamTimeout, settings.UpstreamConcurrencyLimit, settings.ProviderConcurrencyLimits), streams: application.NewStreamService(router, settings.StreamMaxClients, settings.StreamHeartbeat, settings.StreamFirstStatusTimeout, settings.StreamIdleTimeout), instruments: instruments, mux: http.NewServeMux(), logger: logger, limiter: newFixedWindowLimiter()}
	server.routes()
	return server
}

type routeDefinition struct {
	method   string
	pattern  string
	handler  func(*Server, http.ResponseWriter, *http.Request)
	internal bool
}

var routeDefinitions = []routeDefinition{
	{method: http.MethodGet, pattern: "/health", handler: (*Server).health},
	{method: http.MethodGet, pattern: publicRoutePrefix + "/capabilities", handler: (*Server).capabilities},
	{method: http.MethodGet, pattern: publicRoutePrefix + "/providers/{provider}/capabilities", handler: (*Server).providerCapabilities},
	{method: http.MethodGet, pattern: publicRoutePrefix + "/market/bars", handler: (*Server).bars},
	{method: http.MethodGet, pattern: publicRoutePrefix + "/market/quotes", handler: (*Server).quotes},
	{method: http.MethodGet, pattern: publicRoutePrefix + "/market/quotes/stream", handler: (*Server).quoteStream},
	{method: http.MethodGet, pattern: publicRoutePrefix + "/instruments/resolve", handler: (*Server).resolveInstruments},
	{method: http.MethodPost, pattern: "/internal/v1/adapters/register", handler: (*Server).registerAdapter, internal: true},
	{method: http.MethodPost, pattern: "/internal/v1/adapters/heartbeat", handler: (*Server).heartbeatAdapter, internal: true},
	{method: http.MethodPost, pattern: "/internal/v1/adapters/unregister", handler: (*Server).unregisterAdapter, internal: true},
}

func (s *Server) routes() {
	for _, route := range routeDefinitions {
		s.mux.HandleFunc(route.method+" "+route.pattern, func(writer http.ResponseWriter, request *http.Request) {
			route.handler(s, writer, request)
		})
	}
	// 兜底 404：mux 的路径清洗/尾斜杠重定向发生在树匹配之前，不受影响。
	s.mux.HandleFunc("/", func(writer http.ResponseWriter, request *http.Request) {
		s.writeError(writer, request, domain.NotFound())
	})
}

func knownRoute(path string) (string, bool) {
	for _, route := range routeDefinitions {
		if route.pattern == path {
			return route.method, true
		}
	}
	rest, ok := strings.CutPrefix(path, publicRoutePrefix+"/providers/")
	if !ok {
		return "", false
	}
	provider, ok := strings.CutSuffix(rest, "/capabilities")
	return http.MethodGet, ok && provider != "" && !strings.Contains(provider, "/")
}

func adapterInternalRoute(path string) bool {
	for _, route := range routeDefinitions {
		if route.pattern == path {
			return route.internal
		}
	}
	return false
}

func (s *Server) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	started := time.Now()
	requestID := newRequestID()
	request = request.WithContext(context.WithValue(request.Context(), requestIDKey, requestID))
	writer.Header().Set("X-Request-ID", requestID)
	tracked := &statusWriter{ResponseWriter: writer, status: http.StatusOK}
	defer func() {
		if request.URL.Path != "/health" || tracked.status >= 400 {
			attributes := []any{"request_id", requestID, "method", request.Method, "path", request.URL.Path, "status", tracked.status, "duration_ms", time.Since(started).Milliseconds()}
			if tracked.errorCode != "" {
				attributes = append(attributes, "error_code", tracked.errorCode)
			}
			if tracked.provider != "" {
				attributes = append(attributes, "provider", tracked.provider)
			}
			s.logger.Info("http request", attributes...)
		}
	}()
	if adapterInternalRoute(request.URL.Path) {
		if s.settings.AdapterRegistrationToken == "" {
			s.writeError(tracked, request, domain.NewError(domain.CodeAdapterRegistrationDisabled, "Adapter registration is disabled.", nil))
			return
		}
		if !s.authenticateAdapter(request) {
			s.writeError(tracked, request, domain.NewError(domain.CodeUnauthorized, "Adapter token is missing or invalid.", nil))
			return
		}
	} else if request.URL.Path != "/health" {
		identity, ok := s.authenticate(request)
		if !ok {
			s.writeError(tracked, request, domain.NewError(domain.CodeUnauthorized, "API key is missing or invalid.", nil))
			return
		}
		if s.settings.ClientRateLimitPerMinute > 0 {
			retry, limited := s.limiter.hit(identity, s.settings.ClientRateLimitPerMinute, time.Now())
			if limited {
				tracked.Header().Set("Retry-After", strconv.Itoa(retry))
				s.writeError(tracked, request, domain.NewError(domain.CodeClientRateLimited, "Client rate limit exceeded.", map[string]any{"retry_after": retry}))
				return
			}
		}
	}
	if method, ok := knownRoute(request.URL.Path); ok && request.Method != method {
		tracked.Header().Set("Allow", method)
		s.writeError(tracked, request, domain.MethodNotAllowed())
		return
	}
	s.mux.ServeHTTP(tracked, request)
}

func (s *Server) authenticate(request *http.Request) (string, bool) {
	if len(s.settings.APIKeys) == 0 {
		return "anonymous", true
	}
	provided := request.Header.Get("X-Api-Key")
	if provided == "" {
		return "anonymous", false
	}
	for _, key := range s.settings.APIKeys {
		if subtle.ConstantTimeCompare([]byte(provided), []byte(key)) == 1 {
			return key, true
		}
	}
	return "anonymous", false
}

func (s *Server) authenticateAdapter(request *http.Request) bool {
	provided := request.Header.Get("X-Adapter-Token")
	return subtle.ConstantTimeCompare([]byte(provided), []byte(s.settings.AdapterRegistrationToken)) == 1
}

func newRequestID() string {
	content := make([]byte, 12)
	if _, err := rand.Read(content); err != nil {
		return "req_" + hex.EncodeToString([]byte(time.Now().String()))[:24]
	}
	return "req_" + hex.EncodeToString(content)
}

type statusWriter struct {
	http.ResponseWriter
	status    int
	errorCode string
	provider  string
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func requestID(request *http.Request) string {
	value, _ := request.Context().Value(requestIDKey).(string)
	return value
}

func writeJSON(writer http.ResponseWriter, status int, payload any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(payload)
}

func (s *Server) writeError(writer http.ResponseWriter, request *http.Request, err error) {
	if errors.Is(err, context.Canceled) && request.Context().Err() != nil {
		return
	}
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) {
		domainErr = domain.NewError(domain.CodeUpstreamError, "Upstream request failed.", nil)
	}
	provider, _ := domainErr.Details["provider"].(string)
	if provider == "" {
		provider = request.URL.Query().Get("provider")
	}
	if tracked, ok := writer.(*statusWriter); ok {
		tracked.errorCode = domainErr.Code
		tracked.provider = provider
	}
	if domainErr.HTTPStatus >= 500 {
		dataType := ""
		switch request.URL.Path {
		case publicRoutePrefix + "/market/bars":
			dataType = "bars"
		case publicRoutePrefix + "/market/quotes", publicRoutePrefix + "/market/quotes/stream":
			dataType = "quotes"
		}
		attributes := []any{
			"request_id", requestID(request),
			"provider", provider,
			"data_type", dataType,
			"instrument", providers.TruncateMessage(request.URL.Query().Get("instrument")),
			"error_code", domainErr.Code,
			"status_code", domainErr.Details["status_code"],
			"upstream_code", domainErr.Details["upstream_code"],
		}
		if domainErr.Cause != nil {
			cause := providers.Scrub(domainErr.Cause.Error(), s.settings.CredentialValues())
			attributes = append(attributes, "cause", providers.TruncateMessage(cause))
		}
		s.logger.Warn("upstream request failed", attributes...)
	}
	writeJSON(writer, domainErr.HTTPStatus, map[string]any{"error": map[string]any{"code": domainErr.Code, "message": domainErr.Message, "request_id": requestID(request), "details": domainErr.Details}})
}

func (s *Server) CloseStreams() { s.streams.Close() }

type window struct {
	started time.Time
	count   int
}
type fixedWindowLimiter struct {
	mu      sync.Mutex
	windows map[string]window
}

func newFixedWindowLimiter() *fixedWindowLimiter {
	return &fixedWindowLimiter{windows: map[string]window{}}
}
func (l *fixedWindowLimiter) hit(identity string, limit int, now time.Time) (int, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	current := l.windows[identity]
	if current.started.IsZero() || now.Sub(current.started) >= time.Minute {
		current = window{started: now}
	}
	current.count++
	l.windows[identity] = current
	if current.count <= limit {
		return 0, false
	}
	retry := max(1, int((time.Minute-now.Sub(current.started)).Seconds()+0.5))
	return retry, true
}
