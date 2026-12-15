package main

import (
	"flag"
	"fmt"
	"net/http/httptest"
	"os"

	"github.com/justyycrazy/tapehub/gateway/internal/config"
	"github.com/justyycrazy/tapehub/gateway/internal/golden"
	"github.com/justyycrazy/tapehub/gateway/internal/httpapi"
	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
	"github.com/justyycrazy/tapehub/gateway/internal/publicsample"
	"github.com/justyycrazy/tapehub/gateway/internal/testenv"
)

func run(output string) (returnErr error) {
	if os.Getenv("CI") != "" {
		return fmt.Errorf("公共示例不能在 CI 中生成")
	}
	contract, err := publiccontract.LoadDefault()
	if err != nil {
		return err
	}
	settings, err := config.LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		return err
	}
	fixture, err := testenv.New(testenv.Options{})
	if err != nil {
		return err
	}
	defer func() {
		if err := fixture.Close(); returnErr == nil && err != nil {
			returnErr = err
		}
	}()
	api := httpapi.NewServer(fixture.Settings, fixture.Registry, fixture.Instruments, nil)
	server := httptest.NewServer(api)
	defer func() {
		server.Close()
		api.CloseStreams()
	}()
	for _, provider := range []string{"akshare", "baostock", "tqsdk"} {
		if _, err := fixture.RegisterAdapter(server.URL, server.Client(), provider, "instance-"+provider); err != nil {
			return err
		}
	}
	samples, err := publicsample.Collect(server.URL, server.Client(), contract, settings.Version, fixture.Settings.APIKeys[0])
	if err != nil {
		return err
	}
	if err := publicsample.Validate(samples); err != nil {
		return err
	}
	for _, sample := range samples {
		if err := golden.WritePublicExample(output, sample.Name, sample.Value); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	output := flag.String("out", "contracts/public_v1/examples", "公共响应示例输出目录")
	flag.Parse()
	if err := run(*output); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
