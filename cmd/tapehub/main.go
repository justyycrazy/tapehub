package main

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/YYCrazy/tapehub/configs"
	"github.com/YYCrazy/tapehub/internal/application"
	"github.com/YYCrazy/tapehub/internal/config"
	"github.com/YYCrazy/tapehub/internal/httpapi"
	"github.com/YYCrazy/tapehub/internal/providers"
	"github.com/YYCrazy/tapehub/internal/providers/alphafeed"
	"github.com/YYCrazy/tapehub/internal/providers/futunn"
	"github.com/YYCrazy/tapehub/internal/providers/remote"
	"github.com/YYCrazy/tapehub/internal/providers/ths"
	"github.com/YYCrazy/tapehub/internal/providers/tickflow"
	"github.com/YYCrazy/tapehub/internal/providers/tiingo"
	"github.com/YYCrazy/tapehub/internal/providers/tushare"
	"github.com/YYCrazy/tapehub/internal/providers/twelvedata"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)
	settings, err := config.Load()
	if err != nil {
		logger.Error("configuration failed", "error", err)
		os.Exit(1)
	}
	instruments, err := application.LoadInstrumentResolver(configs.FS, "instrument_rules.yaml")
	if err != nil {
		logger.Error("instrument resolver initialization failed", "error", err)
		os.Exit(1)
	}
	registry, err := buildRegistry(settings)
	if err != nil {
		logger.Error("provider initialization failed", "error", err)
		os.Exit(1)
	}
	api := httpapi.NewServer(settings, registry, instruments, logger)
	server := &http.Server{Addr: settings.ListenAddress, Handler: api, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		api.CloseStreams()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), settings.ShutdownTimeout)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Error("http shutdown failed", "error", err)
		}
	}()
	logger.Info("tapehub started", "address", settings.ListenAddress, "inbound_auth", len(settings.APIKeys) > 0)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("http server failed", "error", err)
		os.Exit(1)
	}
	if err := registry.Close(); err != nil {
		logger.Error("provider shutdown failed", "error", err)
	}
}

func buildRegistry(settings config.Settings) (*providers.Registry, error) {
	names := []string{"ths", "futunn", "tiingo", "alphafeed", "tickflow", "tushare", "twelvedata", "akshare", "baostock", "tqsdk"}
	manifests := make([]providers.Manifest, 0, len(names))
	for _, name := range names {
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
		if err != nil {
			return nil, err
		}
		manifests = append(manifests, manifest)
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
	adapters := map[string]providers.Adapter{
		"ths": ths.New(manifests[0], settings), "futunn": futunn.New(manifests[1], settings), "tiingo": tiingo.New(manifests[2], settings),
		"alphafeed": alphafeed.New(manifests[3], settings), "tickflow": tickflow.New(manifests[4], settings),
		"tushare": tushare.New(manifests[5], settings), "twelvedata": twelvedata.New(manifests[6], settings),
		"akshare":  remote.New("akshare", manifests[7], settings.UpstreamTimeout, settings.StreamQueueSize),
		"baostock": remote.New("baostock", manifests[8], settings.UpstreamTimeout, settings.StreamQueueSize),
		"tqsdk":    remote.New("tqsdk", manifests[9], settings.UpstreamTimeout, settings.StreamQueueSize),
	}
	return providers.NewRegistry(settings, manifests, adapters, routing)
}
