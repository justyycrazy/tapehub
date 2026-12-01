package main

import (
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/configs"
	"github.com/justyycrazy/tapehub/internal/application"
	"github.com/justyycrazy/tapehub/internal/config"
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
