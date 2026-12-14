package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/justyycrazy/tapehub/gateway/configs"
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
			content = "services:\n"
			for _, image := range []string{"tapehub", "tapehub-akshare-adapter", "tapehub-baostock-adapter", "tapehub-tqsdk-adapter"} {
				content += fmt.Sprintf("  %s:\n    image: \"${TAPEHUB_IMAGE_REGISTRY:-ghcr.io/justyycrazy}/%s:${TAPEHUB_IMAGE_TAG:-0.1.0}\"\n", image, image)
			}
		case ".env.example":
			content = "TAPEHUB_IMAGE_TAG=0.1.0\n"
		case "probes/src/tapehub_probes/__init__.py":
			content = "__version__ = \"0.1.0\"\n"
		case "adapters/common/src/tapehub_adapter_common/app.py":
			content = "def create_app(\n    *,\n    version: str = \"0.1.0\",\n):\n    pass\n"
		}
		if strings.HasSuffix(name, "pyproject.toml") {
			content = "[project]\n" + content + "\n[tool.ruff]\nversion = \"unchanged\"\n"
		}
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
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
	info, err := configs.DescribeRelease(version)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range fixturePaths {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name))) //nolint:gosec // 路径由 t.TempDir 和固定测试相对路径组成。
		if err != nil {
			t.Fatal(err)
		}
		expected := version
		if name == "compose.yaml" || name == ".env.example" {
			expected = info.ImageTag
		}
		if !strings.Contains(string(content), expected) {
			t.Fatalf("%s 未更新到 %s：%s", name, expected, content)
		}
	}
	compose, err := os.ReadFile(filepath.Join(root, "compose.yaml")) //nolint:gosec // 路径由 t.TempDir 和固定测试文件名组成。
	if err != nil {
		t.Fatal(err)
	}
	if count := strings.Count(string(compose), "${TAPEHUB_IMAGE_TAG:-"+info.ImageTag+"}"); count != 4 {
		t.Fatalf("Compose 版本化镜像数量 = %d，应为 4", count)
	}
	content, err := os.ReadFile(filepath.Join(root, "adapters", "pyproject.toml")) //nolint:gosec // 路径由 t.TempDir 和固定测试相对路径组成。
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "[tool.ruff]\nversion = \"unchanged\"") {
		t.Fatal("其他段落的 version 被误改")
	}
	adapterSource, err := os.ReadFile(filepath.Join(root, "adapters", "common", "src", "tapehub_adapter_common", "app.py")) //nolint:gosec // 路径由 t.TempDir 和固定测试相对路径组成。
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(adapterSource), "version: str = \""+version+"\",") {
		t.Fatalf("adapter 参数行缺少尾随逗号：%s", adapterSource)
	}
	if err := update(root, version); err != nil {
		t.Fatalf("重复更新不是幂等操作：%v", err)
	}
	if err := checkVersion(root, version); err != nil {
		t.Fatalf("更新后只读校验失败：%v", err)
	}
}

func TestUpdateRejectsInvalidVersionWithoutWriting(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root)
	if err := update(root, "0.1"); err == nil {
		t.Fatal("非法 SemVer 未被拒绝")
	}
	content, err := os.ReadFile(filepath.Join(root, "gateway", "configs", "version.txt")) //nolint:gosec // 路径由 t.TempDir 和固定测试相对路径组成。
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != "0.1.0\n" {
		t.Fatalf("失败后版本文件被修改：%q", content)
	}
}

func TestCheckVersionDoesNotWriteOnMismatch(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root)
	before := map[string]string{}
	for _, name := range fixturePaths {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name))) //nolint:gosec // 路径由 t.TempDir 和固定测试相对路径组成。
		if err != nil {
			t.Fatal(err)
		}
		before[name] = string(content)
	}
	if err := checkVersion(root, "0.2.0"); err == nil {
		t.Fatal("版本不一致未被拒绝")
	}
	for _, name := range fixturePaths {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name))) //nolint:gosec // 路径由 t.TempDir 和固定测试相对路径组成。
		if err != nil {
			t.Fatal(err)
		}
		if string(content) != before[name] {
			t.Fatalf("只读校验修改了 %s", name)
		}
	}
}

func TestResolveReleaseTag(t *testing.T) {
	info, err := resolveRelease("", "v0.2.0-rc.1+build.2")
	if err != nil {
		t.Fatal(err)
	}
	if info.Version != "0.2.0-rc.1+build.2" || info.ImageTag != "0.2.0-rc.1_build.2" || !info.Prerelease {
		t.Fatalf("unexpected release info: %+v", info)
	}
	if _, err := resolveRelease("0.2.0", "v0.2.1"); err == nil {
		t.Fatal("Git 标签与版本不一致未被拒绝")
	}
	if _, err := resolveRelease("", "0.2.0"); err == nil {
		t.Fatal("缺少 v 前缀的 Git 标签未被拒绝")
	}
	stable, err := resolveRelease("0.2.0+build-2", "v0.2.0+build-2")
	if err != nil {
		t.Fatal(err)
	}
	if stable.Prerelease {
		t.Fatal("构建元数据中的连字符不应被判定为预发布")
	}
}

func TestWriteReleaseMetadata(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metadata.txt")
	info, err := configs.DescribeRelease("0.2.0-rc.1+build.2")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeReleaseMetadata(path, info); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path) //nolint:gosec // 路径由 t.TempDir 和固定测试文件名组成。
	if err != nil {
		t.Fatal(err)
	}
	expected := "version=0.2.0-rc.1+build.2\nimage_tag=0.2.0-rc.1_build.2\nprerelease=true\n"
	if string(content) != expected {
		t.Fatalf("metadata = %q，应为 %q", content, expected)
	}
}
