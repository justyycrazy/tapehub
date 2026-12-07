package domain

import (
	"strconv"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/internal/golden"
)

// intervalLimitNames 把 durationRE 的捕获组下标映射为分量名。
var intervalLimitNames = map[int]string{1: "day", 2: "week", 3: "month", 4: "second", 5: "minute", 6: "hour"}

var intervalExamples = []string{"PT1S", "PT1M", "PT1H", "P1D", "P1W", "P1M"}

var intervalPatterns = map[string]string{
	"day": "P{n}D", "week": "P{n}W", "month": "P{n}M",
	"second": "PT{n}S", "minute": "PT{n}M", "hour": "PT{n}H",
}

// 公共 API 词表写入 public_v1 夹具：文档生成器与 probes 都对照这一份。
func TestPublicVocabularyGolden(t *testing.T) {
	for _, interval := range intervalExamples {
		if err := ValidateInterval(interval); err != nil {
			t.Errorf("公共契约 interval 示例 %s 不被接受: %v", interval, err)
		}
	}
	limits := map[string]int{}
	for index, limit := range intervalLimits {
		name := intervalLimitNames[index]
		limits[name] = limit
		for number, wantValid := range map[int]bool{0: false, limit: true, limit + 1: false} {
			interval := strings.ReplaceAll(intervalPatterns[name], "{n}", strconv.Itoa(number))
			if valid := ValidateInterval(interval) == nil; valid != wantValid {
				t.Errorf("interval 写法 %s：n=%d 被接受=%v, want %v", intervalPatterns[name], number, valid, wantValid)
			}
		}
	}
	golden.CheckPublic(t, "vocabulary", map[string]any{
		"asset_types":          registryNames(assetTypes),
		"data_types":           registryNames(dataTypes),
		"adjustments":          registryNames(adjustments),
		"interval_examples":    intervalExamples,
		"interval_limits":      limits,
		"stream_statuses":      AllStreamStatuses,
		"stream_close_reasons": AllStreamCloseReasons,
		"error_status":         errorHTTPStatus,
	})
}
