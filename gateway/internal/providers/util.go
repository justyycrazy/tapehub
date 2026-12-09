package providers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

func DecodeJSON(content []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	return decoder.Decode(target)
}

func Float(value any) *float64 {
	var number float64
	switch typed := value.(type) {
	case nil:
		return nil
	case float64:
		number = typed
	case float32:
		number = float64(typed)
	case int:
		number = float64(typed)
	case int64:
		number = float64(typed)
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return nil
		}
		number = parsed
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err != nil {
			return nil
		}
		number = parsed
	default:
		return nil
	}
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return nil
	}
	return &number
}

func RetryAfterSeconds(value any) (float64, bool) {
	seconds := Float(value)
	if seconds == nil || *seconds < 0 {
		return 0, false
	}
	return *seconds, true
}

func Int64(value any) (int64, bool) {
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Int64()
		return parsed, err == nil
	case float64:
		if math.Trunc(typed) != typed || math.IsInf(typed, 0) || math.IsNaN(typed) {
			return 0, false
		}
		return int64(typed), true
	case int64:
		return typed, true
	case int:
		return int64(typed), true
	case string:
		parsed, err := strconv.ParseInt(typed, 10, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func PaginateBars(bars []domain.Bar, offset, limit int) []domain.Bar {
	sort.SliceStable(bars, func(i, j int) bool { return bars[i].Timestamp.Before(bars[j].Timestamp) })
	if offset >= len(bars) {
		return []domain.Bar{}
	}
	end := min(offset+limit, len(bars))
	return bars[offset:end]
}

func FilterWindow(bars []domain.Bar, query domain.BarQuery) []domain.Bar {
	result := make([]domain.Bar, 0, len(bars))
	calendarPeriod := query.Interval == "P1D" || query.Interval == "P1W" || query.Interval == "P1M"
	security := query.AssetType == domain.MustAssetType("stock") || query.AssetType == domain.MustAssetType("index") || query.AssetType == domain.MustAssetType("etf")
	for _, bar := range bars {
		if calendarPeriod && security {
			local := bar.Timestamp.In(domain.Beijing)
			bar.Timestamp = time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, domain.Beijing)
		}
		if !bar.Timestamp.Before(query.Start) && !bar.Timestamp.After(query.End) {
			result = append(result, bar)
		}
	}
	return result
}

func UpstreamTransportError(provider, message string, err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	var networkError net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkError) && networkError.Timeout()) {
		return domain.WrapError(err, domain.CodeUpstreamTimeout, message, map[string]any{"provider": provider})
	}
	return domain.WrapError(err, domain.CodeUpstreamError, message, map[string]any{"provider": provider})
}

func TruncateMessage(value any) string {
	if value == nil {
		return ""
	}
	text := fmt.Sprint(value)
	if len(text) > 512 {
		end := 512
		for end > 0 && !utf8.ValidString(text[:end]) {
			end--
		}
		return text[:end] + "..."
	}
	return text
}

func Scrub(text string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "***")
		}
	}
	return text
}

func HTTPClientWithoutRedirects(client *http.Client) *http.Client {
	if client == nil {
		client = &http.Client{}
	}
	cloned := *client
	cloned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &cloned
}

// SnapshotAgeExtension 是网关注入快照 extensions 的字段名：读取时刻距 Runtime 收到该行情的毫秒数。
// 它由网关计算而非来自上游，各 Runtime 直接写入，并随各自的 DocumentedFacts 发布。
const SnapshotAgeExtension = "snapshot_age_ms"

func ReadResponseBody(provider string, body io.Reader, limit int64) ([]byte, error) {
	content, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, UpstreamTransportError(provider, "Failed to read upstream response.", err)
	}
	if int64(len(content)) > limit {
		return nil, domain.Upstream(provider, "Upstream response exceeded the size limit.", map[string]any{"limit_bytes": limit})
	}
	return content, nil
}

func SanitizeMessage(value any, secrets []string) string {
	if value == nil {
		return ""
	}
	return TruncateMessage(Scrub(fmt.Sprint(value), secrets))
}

func SafeUpstreamCode(value any) any {
	switch typed := value.(type) {
	case string:
		return TruncateMessage(typed)
	case json.Number:
		if len(typed.String()) <= 128 {
			return typed
		}
	}
	return nil
}
