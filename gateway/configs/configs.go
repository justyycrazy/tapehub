package configs

import (
	"embed"
	"strings"
)

// FS 包含内置 Provider 能力声明、缺省路由和标的解析规则。
//
//go:embed providers/*.yaml routing.yaml instrument_rules.yaml
var FS embed.FS

// version.txt 是全仓库发布版本号的单一事实源：网关默认值由此派生，
// Compose、.env.example 与各组件的一致性测试都对照它校验。
//
//go:embed version.txt
var versionText string

// ReleaseVersion 是 version.txt 声明的发布版本号。
var ReleaseVersion = strings.TrimSpace(versionText)
