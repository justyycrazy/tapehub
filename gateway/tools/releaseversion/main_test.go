package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var fixturePaths = []string{
	"gateway/configs/version.txt",
	"compose.yaml",
	".env.example",
	"adapters/pyproject.toml",
	"adapters/common/pyproject.toml",
	"adapters/akshare/pyproject.toml",
	"adapters/baostock/pyproject.toml",
	"adapters/tqsdk/pyproject.toml",
	"probes/pyproject.toml",
	"probes/src/tapehub_probes/__init__.py",
	"adapters/common/src/tapehub_adapter_common/app.py",
}

func writeFixture(t *testing.T, root string) {
	t.Helper()
	for _, name := range fixturePaths {
		content := "version = \"0.1.0\"\n"
		switch name {
		case "gateway/configs/version.txt":
			content = "0.1.0\n"
		case "compose.yaml":
			content = "services:\n  tapehub:\n    environment:\n      TAPEHUB_VERSION: \"${TAPEHUB_VERSION:-0.1.0}\"\n"
		case ".env.example":
			content = "TAPEHUB_VERSION=0.1.0\n"
		case "probes/src/tapehub_probes/__init__.py":
			content = "__version__ = \"0.1.0\"\n"
		case "adapters/common/src/tapehub_adapter_common/app.py":
			content = "def create_app(\n    *,\n    version: str = \"0.1.0\",\n):\n    pass\n"
		}
		if strings.HasSuffix(name, "pyproject.toml") {
			content = "[project]\n" + content + "\n[tool.ruff]\nversion = \"unchanged\"\n"
		}
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUpdateAllVersionConsumers(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root)
	version := "0.2.0-rc.1+build.2"
	if err := update(root, version); err != nil {
		t.Fatal(err)
	}
	for _, name := range fixturePaths {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(content), version) {
			t.Fatalf("%s 未更新到 %s：%s", name, version, content)
		}
	}
	content, err := os.ReadFile(filepath.Join(root, "adapters", "pyproject.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "[tool.ruff]\nversion = \"unchanged\"") {
		t.Fatal("其他段落的 version 被误改")
	}
	adapterSource, err := os.ReadFile(filepath.Join(root, "adapters", "common", "src", "tapehub_adapter_common", "app.py"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(adapterSource), "version: str = \""+version+"\",") {
		t.Fatalf("adapter 参数行缺少尾随逗号：%s", adapterSource)
	}
	if err := update(root, version); err != nil {
		t.Fatalf("重复更新不是幂等操作：%v", err)
	}
}

func TestUpdateRejectsInvalidVersionWithoutWriting(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root)
	if err := update(root, "0.1"); err == nil {
		t.Fatal("非法 SemVer 未被拒绝")
	}
	content, err := os.ReadFile(filepath.Join(root, "gateway", "configs", "version.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "0.1.0\n" {
		t.Fatalf("失败后版本文件被修改：%q", content)
	}
}
