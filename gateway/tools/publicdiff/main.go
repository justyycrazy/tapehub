package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
)

func main() {
	base := flag.String("base", "", "基线 public_v1 目录")
	current := flag.String("current", "contracts/public_v1", "当前 public_v1 目录")
	flag.Parse()
	if *base == "" {
		fmt.Fprintln(os.Stderr, "必须指定 -base")
		os.Exit(2)
	}
	changes, err := publiccontract.ComparePublicContracts(*base, *current)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	breaking := 0
	for _, change := range changes {
		level := "REVIEW"
		if change.Breaking {
			level = "BREAKING"
			breaking++
		} else if strings.HasPrefix(change.File, "schemas/") {
			level = "COMPAT"
		}
		location := change.File
		if change.Path != "" {
			location += " " + change.Path
		}
		fmt.Printf("%s %s: %s\n", level, location, change.Detail)
	}
	if breaking > 0 {
		fmt.Fprintf(os.Stderr, "公共响应 schema 含 %d 处不兼容变化\n", breaking)
		os.Exit(1)
	}
	if len(changes) == 0 {
		fmt.Println("公共契约无变化")
	}
}
