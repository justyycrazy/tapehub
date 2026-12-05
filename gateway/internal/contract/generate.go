package contract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

type manifestArtifact struct {
	SchemaVersion   int                         `json:"schema_version"`
	ProtocolVersion string                      `json:"protocol_version"`
	Providers       map[string]manifestProvider `json:"providers"`
}

type manifestProvider struct {
	Manifest       CanonicalManifest `json:"manifest"`
	ManifestDigest string            `json:"manifest_digest"`
}

func remoteManifestArtifact() (manifestArtifact, error) {
	artifact := manifestArtifact{SchemaVersion: 1, ProtocolVersion: "adapter_v1", Providers: map[string]manifestProvider{}}
	for _, name := range providers.RemoteProviderNames() {
		manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
		if err != nil {
			return manifestArtifact{}, err
		}
		artifact.Providers[name] = manifestProvider{Manifest: NormalizeManifest(manifest), ManifestDigest: ManifestDigest(manifest)}
	}
	return artifact, nil
}

func schemaDocuments() map[string]any {
	definitions := map[string]any{}
	for _, model := range modelDefinitions() {
		name := model.GoName
		if name == "GeneratedBar" {
			name = "Bar"
		}
		if name == "GeneratedQuote" {
			name = "Quote"
		}
		definitions[name] = schemaForModel(model)
	}
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema", "$defs": definitions,
	}
}

func registrationSchema() map[string]any {
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type":    "object", "additionalProperties": false,
		"required": []string{"provider", "instance_id", "base_url", "protocol_version", "manifest_digest"},
		"properties": map[string]any{
			"provider":         map[string]any{"type": "string", "minLength": 1},
			"instance_id":      map[string]any{"type": "string", "minLength": 1},
			"base_url":         map[string]any{"type": "string", "format": "uri"},
			"protocol_version": map[string]any{"const": "adapter_v1"},
			"manifest_digest":  map[string]any{"type": "string", "pattern": "^sha256:[0-9a-f]{64}$"},
		},
	}
}

func healthSchema() map[string]any {
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object", "additionalProperties": false,
		"required": []string{"status", "service", "version", "api_version", "timestamp"},
		"properties": map[string]any{
			"status": map[string]any{"const": "ok"}, "service": map[string]any{"type": "string", "minLength": 1},
			"version": map[string]any{"type": "string", "minLength": 1}, "api_version": map[string]any{"const": "adapter_v1"},
			"timestamp": timeSchema,
		},
	}
}

func errorSchema() map[string]any {
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object", "additionalProperties": false,
		"required": []string{"error"},
		"properties": map[string]any{"error": map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []string{"code", "message", "request_id", "details"},
			"properties": map[string]any{
				"code": map[string]any{"type": "string", "minLength": 1}, "message": map[string]any{"type": "string"},
				"request_id": map[string]any{"type": "string"}, "details": map[string]any{"type": "object"},
			},
		}},
	}
}

func goldenDocuments(artifact manifestArtifact) map[string]any {
	return map[string]any{
		"registration": map[string]any{
			"provider": "akshare", "instance_id": "adapter_contract", "base_url": "http://tapehub-akshare-adapter:8000",
			"protocol_version": "adapter_v1", "manifest_digest": artifact.Providers["akshare"].ManifestDigest,
		},
		"registration_response": map[string]any{"registration_id": "reg_contract", "heartbeat_interval_seconds": 5.0, "lease_seconds": 15.0},
		"bars": map[string]any{
			"bars": []any{map[string]any{
				"timestamp": "2026-01-05T00:00:00+08:00", "open": 10.0, "high": nil, "low": nil,
				"close": 10.5, "volume": nil, "amount": nil, "extensions": nil,
			}},
			"source_time": nil, "partial": false,
		},
		"quote": map[string]any{"quote": map[string]any{
			"timestamp": "2026-01-05T09:30:00+08:00", "last_price": 10.5,
			"bid_price1": nil, "bid_volume1": nil, "bid_price2": nil, "bid_volume2": nil,
			"bid_price3": nil, "bid_volume3": nil, "bid_price4": nil, "bid_volume4": nil,
			"bid_price5": nil, "bid_volume5": nil, "ask_price1": nil, "ask_volume1": nil,
			"ask_price2": nil, "ask_volume2": nil, "ask_price3": nil, "ask_volume3": nil,
			"ask_price4": nil, "ask_volume4": nil, "ask_price5": nil, "ask_volume5": nil,
			"volume": nil, "amount": nil, "extensions": nil,
		}},
		"errors": []any{
			map[string]any{"status": 422, "code": "INVALID_REQUEST"},
			map[string]any{"status": 422, "code": "UNSUPPORTED_CAPABILITY"},
			map[string]any{"status": 409, "code": "PROVIDER_DISABLED"},
			map[string]any{"status": 501, "code": "PROVIDER_NOT_IMPLEMENTED"},
			map[string]any{"status": 408, "code": "QUOTE_NOT_READY"},
			map[string]any{"status": 429, "code": "UPSTREAM_RATE_LIMITED"},
			map[string]any{"status": 429, "code": "CONCURRENCY_LIMIT"},
			map[string]any{"status": 504, "code": "UPSTREAM_TIMEOUT"},
			map[string]any{"status": 502, "code": "UPSTREAM_ERROR"},
		},
		"frames": []any{
			map[string]any{"event": "heartbeat", "data": map[string]any{"type": "heartbeat", "ts": "2026-01-05T09:30:00+08:00"}},
			map[string]any{"event": "status", "data": map[string]any{"status": "subscribed"}},
			map[string]any{"event": "status", "data": map[string]any{"status": "recycling"}},
		},
		"invalid": map[string]any{
			"naive_time": "2026-01-05T09:30:00", "nan": "NaN", "infinity": "Infinity",
			"unknown_event": "unknown", "unknown_status": "idle_unsubscribed",
		},
	}
}

func writeOrCheck(path string, content []byte, check bool) error {
	if check {
		actual, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read generated file %s: %w", path, err)
		}
		if !bytes.Equal(actual, content) {
			return fmt.Errorf("generated file is stale: %s", path)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, content, 0o644)
}

func writeJSONOrCheck(path string, value any, check bool) error {
	content, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	return writeOrCheck(path, append(content, '\n'), check)
}

func GenerateAll(output, goOutput, pythonOutput string, check bool) error {
	artifact, err := remoteManifestArtifact()
	if err != nil {
		return err
	}
	files := map[string]any{
		"manifest.json":                               artifact,
		filepath.Join("schemas", "market.json"):       schemaDocuments(),
		filepath.Join("schemas", "registration.json"): registrationSchema(),
		filepath.Join("schemas", "health.json"):       healthSchema(),
		filepath.Join("schemas", "error.json"):        errorSchema(),
		filepath.Join("golden", "protocol.json"):      goldenDocuments(artifact),
	}
	for name, value := range files {
		if err := writeJSONOrCheck(filepath.Join(output, name), value, check); err != nil {
			return err
		}
	}
	if goOutput != "" {
		if err := writeOrCheck(goOutput, generateGoModels(), check); err != nil {
			return err
		}
	}
	if pythonOutput != "" {
		if err := writeOrCheck(pythonOutput, generatePythonModels(), check); err != nil {
			return err
		}
	}
	return nil
}
