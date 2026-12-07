package domain

import (
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/golden"
)

// intervalLimitNames 把 durationRE 的捕获组下标映射为分量名。
var intervalLimitNames = map[int]string{1: "day", 2: "week", 3: "month", 4: "second", 5: "minute", 6: "hour"}

// 公共 API 词表写入 public_v1 夹具：api.md 的表格与 probes 的常量都对照这一份。
func TestPublicVocabularyGolden(t *testing.T) {
	limits := map[string]int{}
	for index, limit := range intervalLimits {
		limits[intervalLimitNames[index]] = limit
	}
	golden.CheckPublic(t, "vocabulary", map[string]any{
		"asset_types":          registryNames(assetTypes),
		"data_types":           registryNames(dataTypes),
		"adjustments":          registryNames(adjustments),
		"interval_limits":      limits,
		"stream_statuses":      AllStreamStatuses,
		"stream_close_reasons": AllStreamCloseReasons,
		"error_status":         errorHTTPStatus,
	})
}
