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
	if len(arguments) == 0 {
		fmt.Fprintln(stderr, "必须指定要检查的 Go 路径")
		return 2
	}
	command := exec.Command("gofmt", append([]string{"-l"}, arguments...)...)
	command.Stderr = stderr
	output, err := command.Output()
	if err != nil {
		fmt.Fprintf(stderr, "gofmt 执行失败：%v\n", err)
		return 1
	}
	if len(bytes.TrimSpace(output)) != 0 {
		fmt.Fprintf(stderr, "未格式化：\n%s", output)
		return 1
	}
	return 0
}
