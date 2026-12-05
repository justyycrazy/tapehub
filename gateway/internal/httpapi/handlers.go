package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/application"
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func (s *Server) health(writer http.ResponseWriter, request *http.Request) {
	writeJSON(writer, http.StatusOK, map[string]any{"status": "ok", "service": "tapehub", "version": s.settings.Version, "api_version": s.settings.APIVersion, "timestamp": time.Now().In(domain.Beijing)})
}

func (s *Server) capabilities(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query()
	result := []map[string]any{}
	for _, record := range s.registry.Records() {
		if provider := query.Get("provider"); provider != "" && provider != record.Name {
			continue
		}
		view := capabilityView(record)
		capabilities := []providers.Capability{}
		for _, capability := range record.Manifest.Capabilities {
			if query.Get("data_type") != "" && string(capability.DataType) != query.Get("data_type") {
				continue
			}
			if query.Get("market") != "" && !stringIn(query.Get("market"), capability.Markets) {
				continue
			}
			if query.Get("asset_type") != "" && !assetIn(domain.AssetType(query.Get("asset_type")), capability.AssetTypes) {
				continue
			}
			if query.Get("interval") != "" && !intervalIn(query.Get("interval"), capability.Intervals) {
				continue
			}
			if query.Get("variant") != "" && !stringIn(query.Get("variant"), capability.Variants) {
				continue
			}
			capabilities = append(capabilities, capability)
		}
		if len(capabilities) == 0 && (query.Get("data_type") != "" || query.Get("market") != "" || query.Get("asset_type") != "" || query.Get("interval") != "" || query.Get("variant") != "") {
			continue
		}
		view["capabilities"] = capabilities
		result = append(result, view)
	}
	writeJSON(writer, http.StatusOK, map[string]any{"data": result, "meta": s.catalogMeta(request)})
}

func (s *Server) providerCapabilities(writer http.ResponseWriter, request *http.Request) {
	record, ok := s.registry.Record(request.PathValue("provider"))
	if !ok {
		s.writeError(writer, request, domain.NewError(domain.CodeProviderNotFound, "Provider not found.", 404, map[string]any{"provider": request.PathValue("provider")}))
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"data": capabilityView(record), "meta": s.catalogMeta(request)})
}

func capabilityView(record *providers.Record) map[string]any {
	defaults := map[string]string{}
	for _, capability := range record.Manifest.Capabilities {
		for _, asset := range capability.AssetTypes {
			if _, ok := defaults[string(asset)]; !ok {
				defaults[string(asset)] = record.Manifest.DefaultVariantFor(asset)
			}
		}
	}
	view := map[string]any{"provider": record.Name, "enabled": record.Enabled(), "runtime_status": record.RuntimeStatus(), "default_variant": defaults, "capabilities": record.Manifest.Capabilities}
	if _, ok := record.Remote(); ok {
		view["contract_status"] = record.ContractStatus()
	}
	return view
}
func (s *Server) catalogMeta(request *http.Request) map[string]any {
	return map[string]any{"request_id": requestID(request), "generated_at": time.Now().In(domain.Beijing), "catalog_version": s.settings.CatalogVersion}
}

func (s *Server) bars(writer http.ResponseWriter, request *http.Request) {
	query, err := parseBarsQuery(request, s.settings.MaxLimit, s.instruments, s.registry)
	if err != nil {
		s.writeError(writer, request, err)
		return
	}
	batch, query, err := s.market.FetchBars(request.Context(), query)
	if err != nil {
		s.writeError(writer, request, err)
		return
	}
	warnings := []string{}
	if batch.Partial {
		warnings = append(warnings, "upstream returned the maximum number of bars; result may be truncated")
	}
	if batch.Bars == nil {
		batch.Bars = []domain.Bar{}
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"data": map[string]any{"instrument": batch.Instrument.Code(), "asset_type": query.AssetType, "interval": batch.Interval, "bars": batch.Bars},
		"meta": map[string]any{"request_id": requestID(request), "provider": batch.Provider, "variant": query.Variant, "source_time": batch.SourceTime, "received_at": batch.ReceivedAt, "offset": batch.Offset, "limit": batch.Limit, "count": len(batch.Bars), "partial": batch.Partial}, "warnings": warnings,
	})
}

func (s *Server) quotes(writer http.ResponseWriter, request *http.Request) {
	query, err := parseQuoteQuery(request, s.instruments, s.registry)
	if err != nil {
		s.writeError(writer, request, err)
		return
	}
	quote, query, err := s.market.FetchQuote(request.Context(), query)
	if err != nil {
		s.writeError(writer, request, err)
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"data": map[string]any{"instrument": query.Instrument.Code(), "asset_type": query.AssetType, "quote": quote},
		"meta": map[string]any{"request_id": requestID(request), "provider": quote.Provider, "variant": query.Variant, "received_at": quote.ReceivedAt},
	})
}

func (s *Server) quoteStream(writer http.ResponseWriter, request *http.Request) {
	query, err := parseQuoteQuery(request, s.instruments, s.registry)
	if err != nil {
		s.writeError(writer, request, err)
		return
	}
	stream, err := s.streams.Open(request.Context(), query)
	if err != nil {
		s.writeError(writer, request, err)
		return
	}
	writer.Header().Set("Content-Type", "text/event-stream")
	writer.Header().Set("Cache-Control", "no-cache")
	writer.Header().Set("Connection", "keep-alive")
	writer.Header().Set("X-Accel-Buffering", "no")
	writer.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(writer)
	if err := controller.Flush(); err != nil {
		return
	}
	for event := range stream.Events {
		name, payload := streamFrame(event, stream, requestID(request))
		content, err := json.Marshal(payload)
		if err != nil {
			return
		}
		if err := controller.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return
		}
		if _, err := fmt.Fprintf(writer, "event: %s\ndata: %s\n\n", name, content); err != nil {
			return
		}
		if err := controller.Flush(); err != nil {
			return
		}
	}
}

func streamFrame(event domain.StreamEvent, stream application.QuoteStream, id string) (string, any) {
	if event.Heartbeat {
		return "heartbeat", map[string]any{"type": "heartbeat", "request_id": id, "ts": time.Now().In(domain.Beijing)}
	}
	if event.Quote != nil {
		return "quote", map[string]any{"instrument": stream.Query.Instrument.Code(), "asset_type": stream.Query.AssetType, "quote": event.Quote, "provider": event.Quote.Provider, "variant": stream.Query.Variant, "received_at": event.Quote.ReceivedAt}
	}
	payload := map[string]any{"status": event.Kind, "instrument": stream.Query.Instrument.Code(), "asset_type": stream.Query.AssetType, "provider": stream.Provider}
	if event.Reason != "" {
		payload["reason"] = event.Reason
	}
	return "status", payload
}

func (s *Server) resolveInstruments(writer http.ResponseWriter, request *http.Request) {
	query := request.URL.Query().Get("q")
	if query == "" {
		s.writeError(writer, request, domain.InvalidRequest("q", "q is required"))
		return
	}
	result := s.instruments.Resolve(query, request.URL.Query().Get("asset_type"), request.URL.Query().Get("exchange"))
	candidates := make([]map[string]any, 0, len(result.Candidates))
	for _, candidate := range result.Candidates {
		candidates = append(candidates, map[string]any{"instrument": candidate.Instrument.Code(), "market": candidate.Instrument.Market, "exchange": candidate.Instrument.Exchange, "symbol": candidate.Instrument.Symbol, "asset_type": candidate.AssetType})
	}
	writeJSON(writer, http.StatusOK, map[string]any{"data": map[string]any{"query": result.Query, "ambiguous": len(candidates) > 1, "candidates": candidates}, "meta": map[string]any{"request_id": requestID(request), "generated_at": time.Now().In(domain.Beijing)}})
}

func stringIn(target string, values []string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
func assetIn(target domain.AssetType, values []domain.AssetType) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
func intervalIn(target string, values []providers.IntervalEntry) bool {
	for _, value := range values {
		if value.Code == target {
			return true
		}
	}
	return false
}
