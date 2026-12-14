package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/application"
	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/httpapi"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/alphafeed"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/futunn"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/remote"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/ths"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tickflow"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tiingo"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/tushare"
	"github.com/justyycrazy/tapehub/gateway/internal/providers/twelvedata"
)

func main() {
	os.Exit(runMain())
}

func runMain() int {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	settings, err := config.Load()
	if err != nil {
		logger.Error("configuration failed", "error", err)
		return 1
	}
	instruments, err := application.LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		logger.Error("instrument resolver initialization failed", "error", err)
		return 1
	}
	registry, err := buildRegistry(settings, instruments)
	if err != nil {
		logger.Error("provider initialization failed", "error", err)
		return 1
	}
	api := httpapi.NewServer(settings, registry, instruments, logger)
	server := &http.Server{Addr: settings.ListenAddress, Handler: api, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("tapehub started", "address", settings.ListenAddress, "inbound_auth", len(settings.APIKeys) > 0)
	exitCode := 0
	if err := runHTTPServer(ctx, stop, server, server.ListenAndServe, api.CloseStreams, settings.ShutdownTimeout, logger); err != nil {
		logger.Error("http server failed", "error", err)
		exitCode = 1
	}
	if err := registry.Close(); err != nil {
		logger.Error("provider shutdown failed", "error", err)
	}
	return exitCode
}

func runHTTPServer(ctx context.Context, stop context.CancelFunc, server *http.Server, serve func() error, closeStreams func(), shutdownTimeout time.Duration, logger *slog.Logger) error {
	shutdownDone := make(chan error, 1)
	go func() { //nolint:gosec // 停机阶段信号上下文已取消，必须使用独立上下文完成优雅停机。
		<-ctx.Done()
		stop()
		closeStreams()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		shutdownDone <- server.Shutdown(shutdownCtx)
	}()
	if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	if err := <-shutdownDone; err != nil {
		logger.Error("http shutdown failed", "error", err)
		if closeErr := server.Close(); closeErr != nil && !errors.Is(closeErr, http.ErrServerClosed) {
			logger.Error("http force close failed", "error", closeErr)
		}
	}
	return nil
}

type providerFactory func(string, config.Settings, providers.Manifest) providers.Adapter

type providerRegistration struct {
	name       string
	newAdapter providerFactory
}

func directProviderFactory[T providers.Adapter](constructor func(providers.Manifest, config.Settings) T) providerFactory {
	return func(_ string, settings config.Settings, manifest providers.Manifest) providers.Adapter {
		return constructor(manifest, settings)
	}
}

func remoteProviderFactory(name string, settings config.Settings, manifest providers.Manifest) providers.Adapter {
	return remote.New(name, manifest, settings.UpstreamTimeout, settings.StreamQueueSize)
}

func providerRegistrations() []providerRegistration {
	registrations := []providerRegistration{
		{name: "ths", newAdapter: directProviderFactory(ths.New)},
		{name: "futunn", newAdapter: directProviderFactory(futunn.New)},
		{name: "tiingo", newAdapter: directProviderFactory(tiingo.New)},
		{name: "alphafeed", newAdapter: directProviderFactory(alphafeed.New)},
		{name: "tickflow", newAdapter: directProviderFactory(tickflow.New)},
		{name: "tushare", newAdapter: directProviderFactory(tushare.New)},
		{name: "twelvedata", newAdapter: directProviderFactory(twelvedata.New)},
	}
	for _, name := range providers.RemoteProviderNames() {
		registrations = append(registrations, providerRegistration{name: name, newAdapter: remoteProviderFactory})
	}
	return registrations
}

func buildRegistry(settings config.Settings, instruments *application.InstrumentResolver) (*providers.Registry, error) {
	registrations := providerRegistrations()
	manifests := make([]providers.Manifest, 0, len(registrations))
	adapters := make(map[string]providers.Adapter, len(registrations))
	for _, registration := range registrations {
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+registration.name+".yaml")
		if err != nil {
			return nil, err
		}
		if manifest.Provider != registration.name {
			return nil, fmt.Errorf("provider manifest %s declares %s", registration.name, manifest.Provider)
		}
		manifests = append(manifests, manifest)
		adapters[registration.name] = registration.newAdapter(registration.name, settings, manifest)
	}
	var routingFS fs.FS = configs.FS
	routingPath := "routing.yaml"
	if settings.RoutingConfigPath != "" {
		routingFS = os.DirFS(filepath.Dir(settings.RoutingConfigPath))
		routingPath = filepath.Base(settings.RoutingConfigPath)
	}
	routing, err := providers.LoadRouting(routingFS, routingPath)
	if err != nil {
		return nil, err
	}
	if err := application.ValidateCatalogNamespaces(instruments, manifests, routing); err != nil {
		return nil, err
	}
	return providers.NewRegistry(settings, manifests, adapters, routing)
}
