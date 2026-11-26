package configs

import "embed"

// FS 包含内置 Provider 能力声明、缺省路由和标的解析规则。
//
//go:embed providers/*.yaml routing.yaml instrument_rules.yaml
var FS embed.FS
