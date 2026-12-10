// Package publiccontract 定义公共 API 的机器契约：请求清单的读取、响应 schema 的声明，
// 以及词表与标的命名空间从实现的导出。
package publiccontract

import (
	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

// IntervalExamples 是公共契约列出的单分量周期示例。
var IntervalExamples = []string{"PT1S", "PT1M", "PT1H", "P1D", "P1W", "P1M"}

// Vocabulary 返回公共 API 词表：类型注册表、周期、流状态，以及错误码到 HTTP 状态的映射。
func Vocabulary() map[string]any {
	return map[string]any{
		"asset_types":          domain.AssetTypes(),
		"data_types":           domain.DataTypes(),
		"adjustments":          domain.Adjustments(),
		"interval_examples":    IntervalExamples,
		"interval_limits":      domain.IntervalLimits(),
		"stream_statuses":      domain.AllStreamStatuses,
		"stream_close_reasons": domain.AllStreamCloseReasons,
		"error_status":         domain.ErrorStatuses(),
	}
}
