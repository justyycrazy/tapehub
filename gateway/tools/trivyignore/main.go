package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var sourceFiles = []string{"security/trivy/debian.yaml", "security/trivy/tqsdk-sm.yaml"}

type finding struct {
	ID        string    `yaml:"id"`
	PURLs     []string  `yaml:"purls"`
	Paths     []string  `yaml:"paths,omitempty"`
	ExpiredAt time.Time `yaml:"expired_at"`
	Statement string    `yaml:"statement"`
}

type document struct {
	UpstreamIssue   string    `yaml:"upstream_issue,omitempty"`
	Vulnerabilities []finding `yaml:"vulnerabilities"`
}

func main() {
	root := flag.String("root", "..", "仓库根目录")
	check := flag.Bool("check", false, "只校验聚合文件，不写文件")
	flag.Parse()
	if err := run(*root, *check); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(root string, check bool) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	findings, err := load(root)
	if err != nil {
		return err
	}
	content, err := yaml.Marshal(document{Vulnerabilities: findings})
	if err != nil {
		return err
	}
	content = append([]byte("# 由 security/trivy/ 下的独立清单生成，不得手改。\n"), content...)
	output := filepath.Join(root, ".trivyignore.yaml")
	if check {
		current, err := os.ReadFile(output) //nolint:gosec // output 由维护者指定根目录与固定 .trivyignore.yaml 组成。
		if err != nil {
			return err
		}
		if !bytes.Equal(current, content) {
			return fmt.Errorf("%s 与独立 Trivy 例外源不一致", output)
		}
		return nil
	}
	return os.WriteFile(output, content, 0o644) //nolint:gosec // 公开的 Trivy 聚合配置需要保持仓库可读的 0644 权限。
}

func load(root string) ([]finding, error) {
	merged := []finding{}
	seen := map[string]bool{}
	for _, name := range sourceFiles {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name))) //nolint:gosec // 路径由维护者指定根目录与固定例外源清单构造。
		if err != nil {
			return nil, err
		}
		var document document
		if err := yaml.Unmarshal(content, &document); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		issue := strings.TrimSpace(document.UpstreamIssue)
		for _, item := range document.Vulnerabilities {
			if seen[item.ID] {
				return nil, fmt.Errorf("trivy 例外 %s 重复声明", item.ID)
			}
			if issue != "" {
				item.Statement = strings.TrimSpace(item.Statement) + " 上游重编译请求：" + issue
			}
			if err := validateFinding(item); err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			seen[item.ID] = true
			merged = append(merged, item)
		}
	}
	return merged, nil
}

func validateFinding(item finding) error {
	if item.ID == "" || strings.TrimSpace(item.Statement) == "" || item.ExpiredAt.IsZero() {
		return fmt.Errorf("trivy 例外必须包含 ID、说明和到期日")
	}
	if len(item.PURLs) == 0 {
		return fmt.Errorf("%s 未使用 purls 限定具体包", item.ID)
	}
	for _, purl := range item.PURLs {
		at := strings.LastIndex(purl, "@")
		if !strings.HasPrefix(purl, "pkg:") || at <= len("pkg:") || at == len(purl)-1 {
			return fmt.Errorf("%s 的 PURL 必须包含包名和版本：%q", item.ID, purl)
		}
	}
	for _, path := range item.Paths {
		if strings.TrimSpace(path) == "" {
			return fmt.Errorf("%s 包含空路径", item.ID)
		}
	}
	return nil
}
