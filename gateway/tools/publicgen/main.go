package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
)

func main() {
	output := flag.String("out", "contracts/public_v1", "公共契约制品输出目录")
	check := flag.Bool("check", false, "仅检查生成物，不写文件")
	flag.Parse()
	if err := publiccontract.GenerateAll(*output, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
