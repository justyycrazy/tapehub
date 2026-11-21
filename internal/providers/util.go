package providers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/YYCrazy/tapehub/internal/domain"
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
	for _, bar := range bars {
		if !bar.Timestamp.Before(query.Start) && !bar.Timestamp.After(query.End) {
			result = append(result, bar)
		}
	}
	return result
}

func TruncateMessage(value any) string {
	if value == nil {
		return ""
	}
	text := fmt.Sprint(value)
	if len(text) > 512 {
		return text[:512] + "..."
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
