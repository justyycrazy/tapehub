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

	"github.com/YYCrazy/tapehub/internal/application"
	"github.com/YYCrazy/tapehub/internal/config"
	"github.com/YYCrazy/tapehub/internal/domain"
	"github.com/YYCrazy/tapehub/internal/providers"
)

type contextKey string

const requestIDKey contextKey = "request_id"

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
	server := &Server{settings: settings, registry: registry, market: application.NewMarketService(router, settings.UpstreamTimeout, settings.UpstreamConcurrencyLimit, settings.ProviderConcurrencyLimits), streams: application.NewStreamService(router, settings.StreamMaxClients, settings.StreamHeartbeat, settings.StreamIdleTimeout), instruments: instruments, mux: http.NewServeMux(), logger: logger, limiter: newFixedWindowLimiter()}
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
	{method: http.MethodGet, pattern: "/v1/capabilities", handler: (*Server).capabilities},
	{method: http.MethodGet, pattern: "/v1/providers/{provider}/capabilities", handler: (*Server).providerCapabilities},
	{method: http.MethodGet, pattern: "/v1/market/bars", handler: (*Server).bars},
	{method: http.MethodGet, pattern: "/v1/market/quotes", handler: (*Server).quotes},
	{method: http.MethodGet, pattern: "/v1/market/quotes/stream", handler: (*Server).quoteStream},
	{method: http.MethodGet, pattern: "/v1/instruments/resolve", handler: (*Server).resolveInstruments},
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
		writeError(writer, request, domain.NotFound())
	})
}

func knownRoute(path string) (string, bool) {
	for _, route := range routeDefinitions {
		if route.pattern == path {
			return route.method, true
		}
	}
	rest, ok := strings.CutPrefix(path, "/v1/providers/")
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
		s.logger.Info("http request", "request_id", requestID, "method", request.Method, "path", request.URL.Path, "status", tracked.status, "duration_ms", time.Since(started).Milliseconds())
	}()
	if adapterInternalRoute(request.URL.Path) {
		if s.settings.AdapterRegistrationToken == "" {
			writeError(tracked, request, domain.NewError(domain.CodeAdapterRegistrationDisabled, "Adapter registration is disabled.", 503, nil))
			return
		}
		if !s.authenticateAdapter(request) {
			writeError(tracked, request, domain.NewError(domain.CodeUnauthorized, "Adapter token is missing or invalid.", 401, nil))
			return
		}
	} else if request.URL.Path != "/health" {
		identity, ok := s.authenticate(request)
		if !ok {
			writeError(tracked, request, domain.NewError(domain.CodeUnauthorized, "API key is missing or invalid.", 401, nil))
			return
		}
		if s.settings.ClientRateLimitPerMinute > 0 {
			retry, limited := s.limiter.hit(identity, s.settings.ClientRateLimitPerMinute, time.Now())
			if limited {
				tracked.Header().Set("Retry-After", retry)
				writeError(tracked, request, domain.NewError(domain.CodeClientRateLimited, "Client rate limit exceeded.", 429, map[string]any{"retry_after": retry}))
				return
			}
		}
	}
	if method, ok := knownRoute(request.URL.Path); ok && request.Method != method {
		tracked.Header().Set("Allow", method)
		writeError(tracked, request, domain.MethodNotAllowed())
		return
	}
	s.mux.ServeHTTP(tracked, request)
}

func (s *Server) authenticate(request *http.Request) (string, bool) {
	if len(s.settings.APIKeys) == 0 {
		return "anonymous", true
	}
	provided := request.Header.Get("X-Api-Key")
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
	status int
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

func writeError(writer http.ResponseWriter, request *http.Request, err error) {
	var domainErr *domain.Error
	if !errors.As(err, &domainErr) {
		domainErr = domain.NewError(domain.CodeUpstreamError, "Upstream request failed.", 502, nil)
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
func (l *fixedWindowLimiter) hit(identity string, limit int, now time.Time) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	current := l.windows[identity]
	if current.started.IsZero() || now.Sub(current.started) >= time.Minute {
		current = window{started: now}
	}
	current.count++
	l.windows[identity] = current
	if current.count <= limit {
		return "", false
	}
	retry := max(1, int((time.Minute-now.Sub(current.started)).Seconds()+0.5))
	return strconv.Itoa(retry), true
}
