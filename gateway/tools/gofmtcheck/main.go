package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

func run(arguments []string, stderr io.Writer) int {
	// 返回码是唯一错误通道，诊断输出写入失败时保留原返回码。
	if len(arguments) == 0 {
		_, _ = fmt.Fprintln(stderr, "必须指定要检查的 Go 路径")
		return 2
	}
	command := exec.Command("gofmt", append([]string{"-l"}, arguments...)...) //nolint:gosec // 固定执行 gofmt，参数仅由开发者作为本地文件路径传入且不经 shell。
	command.Stderr = stderr
	output, err := command.Output()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gofmt 执行失败：%v\n", err)
		return 1
	}
	if len(bytes.TrimSpace(output)) != 0 {
		_, _ = fmt.Fprintf(stderr, "未格式化：\n%s", output)
		return 1
	}
	return 0
}
