package domain

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

var intervalPatterns = map[string]string{
	"day": "P{n}D", "week": "P{n}W", "month": "P{n}M",
	"second": "PT{n}S", "minute": "PT{n}M", "hour": "PT{n}H",
}

// IntervalLimits 给出的上限必须与 ValidateInterval 的判定一致。
func TestIntervalLimitsMatchValidation(t *testing.T) {
	limits := IntervalLimits()
	if len(limits) != len(intervalLimits) {
		t.Fatalf("IntervalLimits() = %d 项, want %d", len(limits), len(intervalLimits))
	}
	for name, limit := range limits {
		for number, wantValid := range map[int]bool{0: false, limit: true, limit + 1: false} {
			interval := strings.ReplaceAll(intervalPatterns[name], "{n}", strconv.Itoa(number))
			if valid := ValidateInterval(interval) == nil; valid != wantValid {
				t.Errorf("interval 写法 %s：n=%d 被接受=%v, want %v", intervalPatterns[name], number, valid, wantValid)
			}
		}
	}
}

// 导出的注册表视图必须有序，且每次返回新切片，调用方改动不影响后续读取。
func TestRegistryAccessorsAreSortedCopies(t *testing.T) {
	tests := []struct {
		name string
		got  []string
		want int
	}{
		{"asset_types", AssetTypes(), len(assetTypes)},
		{"data_types", DataTypes(), len(dataTypes)},
		{"adjustments", Adjustments(), len(adjustments)},
	}
	for _, test := range tests {
		if len(test.got) != test.want || !slices.IsSorted(test.got) {
			t.Errorf("%s = %v, want %d 项且按字典序", test.name, test.got, test.want)
		}
		test.got[0] = "tampered"
	}
	if AssetTypes()[0] == "tampered" || DataTypes()[0] == "tampered" || Adjustments()[0] == "tampered" {
		t.Error("修改导出的注册表视图影响了后续读取")
	}
	ErrorStatuses()["TAMPERED"] = 1
	if _, ok := ErrorHTTPStatus("TAMPERED"); ok {
		t.Error("修改导出的错误码映射影响了原始表")
	}
}
