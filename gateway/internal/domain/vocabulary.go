package domain

import "sort"

// registryNames 按字典序返回注册表的全部合法值。
func registryNames[T ~string](registry map[T]struct{}) []string {
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, string(name))
	}
	sort.Strings(names)
	return names
}

// AssetTypes 返回全部合法资产类型，按字典序。
func AssetTypes() []string { return registryNames(assetTypes) }

// DataTypes 返回全部合法数据类型，按字典序。
func DataTypes() []string { return registryNames(dataTypes) }

// Adjustments 返回全部合法复权类型，按字典序。
func Adjustments() []string { return registryNames(adjustments) }

// ErrorStatuses 返回错误码到 HTTP 状态映射的副本。
func ErrorStatuses() map[string]int {
	statuses := make(map[string]int, len(errorHTTPStatus))
	for code, status := range errorHTTPStatus {
		statuses[code] = status
	}
	return statuses
}
