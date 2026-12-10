package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/justyycrazy/tapehub/gateway/internal/artifact"
	"github.com/justyycrazy/tapehub/gateway/internal/contract"
)

func main() {
	output := flag.String("out", "contracts/adapter_v1", "契约制品输出目录")
	goOutput := flag.String("go-out", "", "Go 模型输出文件")
	pythonOutput := flag.String("python-out", "", "Python 模型输出文件")
	check := flag.Bool("check", false, "仅检查生成物，不写文件")
	flag.Parse()
	if err := contract.GenerateAll(*output, *goOutput, *pythonOutput, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, artifact.ErrStale) {
			fmt.Fprintln(os.Stderr, "run just gateway-gen-contract")
		}
		os.Exit(1)
	}
}
