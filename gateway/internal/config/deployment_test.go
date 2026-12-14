package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/justyycrazy/tapehub/gateway/configs"
)

// repositoryRoot 相对本文件定位：部署文件在仓库根，不能依赖测试的工作目录。
func repositoryRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..")
}

type composeBuild struct {
	Context    string            `yaml:"context"`
	Dockerfile string            `yaml:"dockerfile"`
	Args       map[string]string `yaml:"args"`
}

type composeService struct {
	Image           string         `yaml:"image"`
	Build           *composeBuild  `yaml:"build"`
	Environment     map[string]any `yaml:"environment"`
	Ports           []any          `yaml:"ports"`
	StopGracePeriod string         `yaml:"stop_grace_period"`
}

func composeServices(t *testing.T) map[string]composeService {
	t.Helper()
	return readComposeServices(t, "compose.yaml")
}

func readComposeServices(t *testing.T, name string) map[string]composeService {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(repositoryRoot(), name)) //nolint:gosec // 相对路径来自固定测试清单，根目录由 repositoryRoot 确定。
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Services map[string]composeService `yaml:"services"`
	}
	if err := yaml.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	return document.Services
}

func gatewayEnvironment(t *testing.T) map[string]any {
	t.Helper()
	return composeServices(t)["tapehub"].Environment
}

func exampleEnvironment(t *testing.T) map[string]string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(repositoryRoot(), ".env.example"))
	if err != nil {
		t.Fatal(err)
	}
	values := map[string]string{}
	for line := range strings.SplitSeq(string(content), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if ok {
			values[name] = value
		}
	}
	return values
}

func emptySettings(t *testing.T) Settings {
	t.Helper()
	settings, err := LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func TestSettingDefinitionsAreDeclaredOnce(t *testing.T) {
	seen := map[string]bool{}
	for _, definition := range settingDefinitions {
		name := "TAPEHUB_" + definition.environment
		if seen[name] {
			t.Errorf("环境变量 %s 重复声明", name)
		}
		seen[name] = true
		if definition.description == "" {
			t.Errorf("环境变量 %s 缺少文档说明", name)
		}
	}
	for _, definition := range credentialDefinitions {
		name := "TAPEHUB_" + definition.environment
		if seen[name] {
			t.Errorf("环境变量 %s 重复声明", name)
		}
		seen[name] = true
	}
}

func TestCredentialDeploymentCoverage(t *testing.T) {
	compose := gatewayEnvironment(t)
	example := exampleEnvironment(t)
	for _, definition := range credentialDefinitions {
		name := "TAPEHUB_" + definition.environment
		if _, ok := compose[name]; !ok {
			t.Errorf("%s is not injected by compose", name)
		}
		if _, ok := example[name]; !ok {
			t.Errorf("%s is missing from .env.example", name)
		}
	}
}

func TestCredentialEnvironmentsDeriveFromDefinitions(t *testing.T) {
	metadata := CredentialEnvironments()
	count := 0
	for _, provider := range metadata {
		count += len(provider.Variables)
		for _, name := range provider.Variables {
			found := false
			for _, definition := range credentialDefinitions {
				if definition.provider == provider.Provider && name == "TAPEHUB_"+definition.environment {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s / %s is not backed by credentialDefinitions", provider.Provider, name)
			}
		}
	}
	if count != len(credentialDefinitions) {
		t.Errorf("credential metadata contains %d variables, want %d", count, len(credentialDefinitions))
	}
}

func TestDeploymentMatchesDeclarations(t *testing.T) {
	settings := emptySettings(t)
	compose := gatewayEnvironment(t)
	example := exampleEnvironment(t)
	for _, definition := range settingDefinitions {
		name, value := "TAPEHUB_"+definition.environment, definition.defaultValue(settings)
		switch definition.deploy {
		case deployDefault:
			if actual := fmt.Sprint(compose[name]); actual != "${"+name+":-"+value+"}" {
				t.Errorf("%s compose default = %q, want %q", name, actual, value)
			}
			if actual := example[name]; actual != value {
				t.Errorf("%s example default = %q, want %q", name, actual, value)
			}
		case deployFixed:
			if actual := fmt.Sprint(compose[name]); actual != definition.compose {
				t.Errorf("%s compose value = %q, want %q", name, actual, definition.compose)
			}
			if actual := example[name]; actual != value {
				t.Errorf("%s example default = %q, want %q", name, actual, value)
			}
		case deployOptional:
			if actual, _ := compose[name].(string); actual != "${"+name+":-}" {
				t.Errorf("%s compose value = %q, want it forwarded without a default", name, actual)
			}
		}
	}
}

// 注册令牌为空即禁止注册，.env.example 必须显式列出并保持为空。
func TestRegistrationTokenIsListedEmpty(t *testing.T) {
	if value, ok := exampleEnvironment(t)["TAPEHUB_ADAPTER_REGISTRATION_TOKEN"]; !ok || value != "" {
		t.Error("registration token must be explicitly listed with an empty default")
	}
}

func TestDeclaredEnvironmentIsForwardedByCompose(t *testing.T) {
	compose := gatewayEnvironment(t)
	for _, definition := range settingDefinitions {
		if _, ok := compose["TAPEHUB_"+definition.environment]; !ok {
			t.Errorf("setting %s is not injected by compose", definition.environment)
		}
	}
	for _, definition := range credentialDefinitions {
		if _, ok := compose["TAPEHUB_"+definition.environment]; !ok {
			t.Errorf("credential %s is not injected by compose", definition.environment)
		}
	}
}

func TestComposeEnvironmentHasExplicitCoverage(t *testing.T) {
	covered := map[string]bool{}
	for _, definition := range settingDefinitions {
		covered["TAPEHUB_"+definition.environment] = true
	}
	for _, definition := range credentialDefinitions {
		covered["TAPEHUB_"+definition.environment] = true
	}
	for name := range gatewayEnvironment(t) {
		if !covered[name] {
			t.Errorf("compose environment %s has no declaration coverage", name)
		}
	}
}

// Compose 的停止宽限期必须覆盖网关的排空时限，否则容器会在优雅停机完成前被强杀。
func TestComposeGracePeriodCoversShutdown(t *testing.T) {
	grace, err := time.ParseDuration(composeServices(t)["tapehub"].StopGracePeriod)
	if err != nil {
		t.Fatal(err)
	}
	if grace <= emptySettings(t).ShutdownTimeout {
		t.Errorf("compose stop_grace_period = %s, must exceed ShutdownTimeout %s", grace, emptySettings(t).ShutdownTimeout)
	}
}

// Compose 栈的形状：adapter 只随栈部署，网关不接收静态 adapter 地址，也不接收声明表以外的 adapter 变量。
func TestComposeStackShape(t *testing.T) {
	services := composeServices(t)
	gateway, ok := services["tapehub"]
	if !ok {
		t.Fatal("compose tapehub service is missing")
	}
	for name := range gateway.Environment {
		if name == "TAPEHUB_ADAPTER_API_KEY" {
			t.Fatal("tapehub must not receive TAPEHUB_ADAPTER_API_KEY")
		}
		if strings.HasSuffix(name, "_ADAPTER_URL") {
			t.Fatalf("tapehub must not receive static adapter URL %s", name)
		}
	}
	for _, name := range []string{"tapehub-akshare-adapter", "tapehub-baostock-adapter", "tapehub-tqsdk-adapter"} {
		service, ok := services[name]
		if !ok {
			t.Fatalf("compose %s service is missing", name)
		}
		if len(service.Ports) > 0 {
			t.Fatalf("%s must not publish host ports", name)
		}
		for _, required := range []string{"TAPEHUB_GATEWAY_URL", "TAPEHUB_ADVERTISE_URL", "TAPEHUB_ADAPTER_REGISTRATION_TOKEN"} {
			if _, exists := service.Environment[required]; !exists {
				t.Fatalf("%s is missing %s", name, required)
			}
		}
	}
}

func TestComposeReleaseAndDevelopmentImages(t *testing.T) {
	release := composeServices(t)
	development := readComposeServices(t, "compose.dev.yaml")
	info, err := configs.DescribeRelease(configs.ReleaseVersion)
	if err != nil {
		t.Fatal(err)
	}
	services := map[string]struct {
		dockerfile string
		argument   string
	}{
		"tapehub":                  {dockerfile: "gateway/Dockerfile", argument: "GOPROXY"},
		"tapehub-akshare-adapter":  {dockerfile: "adapters/akshare/Dockerfile", argument: "UV_INDEX"},
		"tapehub-baostock-adapter": {dockerfile: "adapters/baostock/Dockerfile", argument: "UV_INDEX"},
		"tapehub-tqsdk-adapter":    {dockerfile: "adapters/tqsdk/Dockerfile", argument: "UV_INDEX"},
	}
	for name, expected := range services {
		releaseService, ok := release[name]
		if !ok {
			t.Fatalf("正式 Compose 缺少服务 %s", name)
		}
		if releaseService.Build != nil {
			t.Errorf("正式 Compose 服务 %s 不得包含 build", name)
		}
		expectedImage := "${TAPEHUB_IMAGE_REGISTRY:-ghcr.io/justyycrazy}/" + name + ":${TAPEHUB_IMAGE_TAG:-" + info.ImageTag + "}"
		if releaseService.Image != expectedImage {
			t.Errorf("正式镜像 = %q，应为 %q", releaseService.Image, expectedImage)
		}
		developmentService, ok := development[name]
		if !ok {
			t.Fatalf("开发 Compose 缺少服务 %s", name)
		}
		if developmentService.Image != name+":dev" {
			t.Errorf("开发镜像 = %q，应为 %s:dev", developmentService.Image, name)
		}
		if developmentService.Build == nil {
			t.Fatalf("开发 Compose 服务 %s 缺少 build", name)
		}
		if developmentService.Build.Context != "." || developmentService.Build.Dockerfile != expected.dockerfile {
			t.Errorf("开发构建 = %+v", developmentService.Build)
		}
		if _, ok := developmentService.Build.Args[expected.argument]; !ok {
			t.Errorf("开发构建 %s 缺少参数 %s", name, expected.argument)
		}
	}
}

func TestTrivyIgnoreFindingsArePackageAndVersionScoped(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(repositoryRoot(), ".trivyignore.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Vulnerabilities []struct {
			ID        string    `yaml:"id"`
			PURLs     []string  `yaml:"purls"`
			ExpiredAt time.Time `yaml:"expired_at"`
			Statement string    `yaml:"statement"`
		} `yaml:"vulnerabilities"`
	}
	if err := yaml.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Vulnerabilities) == 0 {
		t.Fatal("Trivy 例外清单为空")
	}
	for _, finding := range document.Vulnerabilities {
		if finding.ID == "" || finding.Statement == "" || finding.ExpiredAt.IsZero() {
			t.Errorf("Trivy 例外缺少 ID、说明或到期日：%+v", finding)
		}
		if len(finding.PURLs) == 0 {
			t.Errorf("%s 未使用 purls 限定具体包", finding.ID)
		}
		for _, purl := range finding.PURLs {
			at := strings.LastIndex(purl, "@")
			if !strings.HasPrefix(purl, "pkg:") || at <= len("pkg:") || at == len(purl)-1 {
				t.Errorf("%s 的 PURL 必须包含包名和版本：%q", finding.ID, purl)
			}
		}
	}
}

func TestTrivyTqSdkRiskAcceptanceIsIndependentAndScoped(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(repositoryRoot(), "security", "trivy", "tqsdk-sm.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Vulnerabilities []struct {
			ID        string   `yaml:"id"`
			PURLs     []string `yaml:"purls"`
			Paths     []string `yaml:"paths"`
			Statement string   `yaml:"statement"`
		} `yaml:"vulnerabilities"`
	}
	if err := yaml.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	if len(document.Vulnerabilities) != 33 {
		t.Fatalf("TqSdk 例外数量 = %d，应为逐项审查的 33 项", len(document.Vulnerabilities))
	}
	expectedPaths := map[string]bool{
		"opt/venv/lib/python3.12/site-packages/tqsdk_sm/sm/smf": true,
		"opt/venv/lib/python3.12/site-packages/tqsdk_sm/sm/smi": true,
		"opt/venv/lib/python3.12/site-packages/tqsdk_sm/sm/sms": true,
	}
	for _, finding := range document.Vulnerabilities {
		if len(finding.PURLs) != 1 || finding.PURLs[0] != "pkg:golang/stdlib@v1.19.9" {
			t.Errorf("%s 未限定到 SM 的 Go stdlib 版本：%v", finding.ID, finding.PURLs)
		}
		if len(finding.Paths) != len(expectedPaths) {
			t.Errorf("%s 未逐项限定三个 SM 二进制：%v", finding.ID, finding.Paths)
			continue
		}
		for _, path := range finding.Paths {
			if !expectedPaths[path] {
				t.Errorf("%s 包含非 SM 路径：%s", finding.ID, path)
			}
		}
		if !strings.Contains(finding.Statement, "知情") {
			t.Errorf("%s 缺少维护者知情风险接受说明", finding.ID)
		}
	}
}

func TestTrivyTqSdkStatementsLinkUpstream(t *testing.T) {
	content, err := os.ReadFile(filepath.Join(repositoryRoot(), ".trivyignore.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Vulnerabilities []struct {
			Statement string   `yaml:"statement"`
			Paths     []string `yaml:"paths"`
		} `yaml:"vulnerabilities"`
	}
	if err := yaml.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, finding := range document.Vulnerabilities {
		if len(finding.Paths) == 0 {
			continue
		}
		count++
		if !strings.Contains(finding.Statement, "https://github.com/shinnytech/tqsdk-python/issues/555") {
			t.Errorf("TqSdk 例外缺少上游链接：%s", finding.Statement)
		}
	}
	if count != 33 {
		t.Fatalf("聚合文件中的 TqSdk 例外数量 = %d，应为 33", count)
	}
}
