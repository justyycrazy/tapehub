// 由 internal/contract 生成，禁止手改。

package remote

import (
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

type barRequest struct {
	Operation  string `json:"operation"`
	AssetType  string `json:"asset_type"`
	Instrument string `json:"instrument"`
	Interval   string `json:"interval"`
	Start      string `json:"start"`
	End        string `json:"end"`
	Adjust     string `json:"adjust"`
	Variant    string `json:"variant"`
}

type quoteRequest struct {
	Operation  string `json:"operation"`
	AssetType  string `json:"asset_type"`
	Instrument string `json:"instrument"`
	Variant    string `json:"variant"`
}

type barsResponse struct {
	Bars       []domain.Bar `json:"bars"`
	SourceTime *time.Time   `json:"source_time"`
	Partial    bool         `json:"partial"`
}

type quoteResponse struct {
	Quote domain.Quote `json:"quote"`
}

type errorEnvelope struct {
	Error struct {
		Code      string         `json:"code"`
		Message   string         `json:"message"`
		RequestID string         `json:"request_id"`
		Details   map[string]any `json:"details"`
	} `json:"error"`
}

type healthResponse struct {
	Status     string    `json:"status"`
	Service    string    `json:"service"`
	Version    string    `json:"version"`
	APIVersion string    `json:"api_version"`
	Timestamp  time.Time `json:"timestamp"`
}

type streamStatusFrame struct {
	Status domain.StreamStatus `json:"status"`
}

type streamQuoteFrame struct {
	Quote domain.Quote `json:"quote"`
}

type streamHeartbeatFrame struct {
	Type string    `json:"type"`
	TS   time.Time `json:"ts"`
}
