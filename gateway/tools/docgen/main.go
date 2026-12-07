package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/justyycrazy/tapehub/gateway/internal/docgen"
)

func main() {
	check := flag.Bool("check", false, "仅检查生成文档，不写文件")
	flag.Parse()
	if err := docgen.Generate(*check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
