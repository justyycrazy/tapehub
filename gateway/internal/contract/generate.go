package contract

import (
	"path/filepath"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/artifact"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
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

// goldenDocuments 的 errors 是受控错误的跨语言样本，与词表同源，状态由 domain 的映射给出。
func goldenDocuments(artifact manifestArtifact, errorSamples []any) map[string]any {
	return map[string]any{
		"registration": map[string]any{
			"provider": "akshare", "instance_id": "adapter_contract", "base_url": "http://tapehub-akshare-adapter:8000",
			"protocol_version": "adapter_v1", "manifest_digest": artifact.Providers["akshare"].ManifestDigest,
		},
		"registration_response": map[string]any{"registration_id": "reg_contract", "heartbeat_interval_seconds": 5.0, "lease_seconds": 15.0},
		// 协议文档直接渲染的请求与错误包络样本。
		"bars_request": map[string]any{
			"operation": "stock_zh_a_hist_em", "asset_type": "stock", "instrument": "CN-SSE-600000",
			"interval": "P1D", "start": "2026-01-01T00:00:00+08:00", "end": "2026-01-31T00:00:00+08:00",
			"adjust": "qfq", "variant": "eastmoney",
		},
		"error_envelope": map[string]any{"error": map[string]any{
			"code": domain.CodeUpstreamError, "message": "Adapter upstream request failed.",
			"request_id": "req_contract", "details": map[string]any{},
		}},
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
		"errors": errorSamples,
		"frames": []any{
			map[string]any{"event": ProtocolEventHeartbeat, "data": map[string]any{"type": "heartbeat", "ts": "2026-01-05T09:30:00+08:00"}},
			map[string]any{"event": ProtocolEventStatus, "data": map[string]any{"status": string(domain.StatusSubscribed)}},
			map[string]any{"event": ProtocolEventStatus, "data": map[string]any{"status": string(domain.StatusRecycling)}},
		},
		"invalid": map[string]any{
			"naive_time": "2026-01-05T09:30:00", "nan": "NaN", "infinity": "Infinity",
			"unknown_event": "unknown", "unknown_status": "idle_unsubscribed",
		},
	}
}

func GenerateAll(output, goOutput, pythonOutput string, check bool) error {
	manifests, err := remoteManifestArtifact()
	if err != nil {
		return err
	}
	vocabulary, errorSamples, err := protocolVocabulary()
	if err != nil {
		return err
	}
	files := map[string]any{
		"manifest.json":                               manifests,
		"vocabulary.json":                             vocabulary,
		filepath.Join("schemas", "market.json"):       schemaDocuments(),
		filepath.Join("schemas", "registration.json"): registrationSchema(),
		filepath.Join("schemas", "health.json"):       healthSchema(),
		filepath.Join("schemas", "error.json"):        errorSchema(),
		filepath.Join("golden", "protocol.json"):      goldenDocuments(manifests, errorSamples),
	}
	for name, value := range files {
		if err := artifact.WriteJSONOrCheck(filepath.Join(output, name), value, check); err != nil {
			return err
		}
	}
	if goOutput != "" {
		if err := artifact.WriteOrCheck(goOutput, generateGoModels(), check); err != nil {
			return err
		}
	}
	if pythonOutput != "" {
		if err := artifact.WriteOrCheck(pythonOutput, generatePythonModels(), check); err != nil {
			return err
		}
	}
	return nil
}
