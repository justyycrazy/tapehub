package configs

import "embed"

// FS 包含内置 Provider 能力声明与缺省路由。
//
//go:embed providers/*.yaml routing.yaml
var FS embed.FS
