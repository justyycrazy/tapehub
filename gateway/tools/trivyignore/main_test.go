package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const validFinding = `  - id: CVE-2026-10001
    purls: ["pkg:deb/debian/demo@1.0.0"]
    expired_at: 2026-12-31
    statement: 维护者知情接受，按期复审。
`

func writeSource(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateAndCheck(t *testing.T) {
	root := t.TempDir()
	writeSource(t, root, sourceFiles[0], "vulnerabilities:\n"+validFinding)
	writeSource(t, root, sourceFiles[1], "upstream_issue: https://example.com/issues/1\nvulnerabilities:\n"+strings.Replace(validFinding, "CVE-2026-10001", "CVE-2026-10002", 1))
	if err := run(root, false); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(root, ".trivyignore.yaml")) //nolint:gosec // 路径由 t.TempDir 与固定输出文件名组成。
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "CVE-2026-10001") || !strings.Contains(string(content), "CVE-2026-10002") {
		t.Fatalf("聚合文件缺少独立例外：%s", content)
	}
	if !strings.Contains(string(content), "expired_at: 2026-12-31T00:00:00Z") {
		t.Fatalf("到期日未输出为 Trivy 可解析的时间戳：%s", content)
	}
	if !strings.Contains(string(content), "上游重编译请求：https://example.com/issues/1") {
		t.Fatal("上游问题链接未写入例外说明")
	}
	if strings.Contains(string(content), "upstream_issue:") {
		t.Fatal("聚合文件不得包含仅用于生成器的 upstream_issue 键")
	}
	if err := run(root, true); err != nil {
		t.Fatalf("生成后校验失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(root, ".trivyignore.yaml"), []byte("stale\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(root, true); err == nil {
		t.Fatal("陈旧聚合文件未被拒绝")
	}
	content, err = os.ReadFile(filepath.Join(root, ".trivyignore.yaml")) //nolint:gosec // 路径由 t.TempDir 与固定输出文件名组成。
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "stale\n" {
		t.Fatal("只读校验修改了聚合文件")
	}
}

func TestValidateFinding(t *testing.T) {
	valid := finding{ID: "CVE-2026-10001", PURLs: []string{"pkg:golang/stdlib@v1.19.9"}, Paths: []string{"/opt/sm/smf"}, ExpiredAt: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), Statement: "维护者知情接受"}
	if err := validateFinding(valid); err != nil {
		t.Fatal(err)
	}
	tests := []finding{
		{ID: "", PURLs: valid.PURLs, ExpiredAt: valid.ExpiredAt, Statement: valid.Statement},
		{ID: valid.ID, ExpiredAt: valid.ExpiredAt, Statement: valid.Statement},
		{ID: valid.ID, PURLs: []string{"pkg:golang/stdlib"}, ExpiredAt: valid.ExpiredAt, Statement: valid.Statement},
		{ID: valid.ID, PURLs: valid.PURLs, ExpiredAt: time.Time{}, Statement: valid.Statement},
		{ID: valid.ID, PURLs: valid.PURLs, ExpiredAt: valid.ExpiredAt},
	}
	for _, item := range tests {
		if err := validateFinding(item); err == nil {
			t.Errorf("无效例外未被拒绝：%+v", item)
		}
	}
}

func TestDuplicateFindingRejected(t *testing.T) {
	root := t.TempDir()
	for _, name := range sourceFiles {
		writeSource(t, root, name, "vulnerabilities:\n"+validFinding)
	}
	if err := run(root, false); err == nil {
		t.Fatal("重复 CVE 未被拒绝")
	}
}
