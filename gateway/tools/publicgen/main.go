package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/justyycrazy/tapehub/gateway/internal/artifact"
	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
)

func main() {
	output := flag.String("out", "contracts/public_v1", "公共契约制品输出目录")
	check := flag.Bool("check", false, "仅检查生成物，不写文件")
	flag.Parse()
	if err := publiccontract.GenerateAll(*output, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, artifact.ErrStale) {
			fmt.Fprintln(os.Stderr, "run just gateway-gen-public")
		}
		os.Exit(1)
	}
}
