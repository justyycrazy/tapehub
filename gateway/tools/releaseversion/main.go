package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/configs"
)

type fileUpdate struct {
	path    string
	content []byte
}

func main() {
	root := flag.String("root", "..", "仓库根目录")
	version := flag.String("version", "", "SemVer 发布版本")
	tag := flag.String("tag", "", "可选的 Git 发布标签，格式为 v<SemVer>")
	check := flag.Bool("check", false, "只校验版本及派生声明，不写文件")
	output := flag.String("output", "", "可选的发布元数据输出文件")
	flag.Parse()
	info, err := resolveRelease(*version, *tag)
	if err == nil {
		if *check {
			err = checkVersion(*root, info.Version)
		} else {
			err = update(*root, info.Version)
		}
	}
	if err == nil && *output != "" {
		err = writeReleaseMetadata(*output, info)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *check {
		fmt.Printf("发布版本 %s 及派生声明校验通过\n", info.Version)
		return
	}
	fmt.Printf("发布版本及派生文件已更新为 %s\n", info.Version)
}

func resolveRelease(version, tag string) (configs.ReleaseInfo, error) {
	version = strings.TrimSpace(version)
	tag = strings.TrimSpace(tag)
	if tag != "" {
		if !strings.HasPrefix(tag, "v") {
			return configs.ReleaseInfo{}, fmt.Errorf("git 发布标签 %q 必须采用 v<SemVer> 格式", tag)
		}
		tagVersion := strings.TrimPrefix(tag, "v")
		if _, err := configs.DescribeRelease(tagVersion); err != nil {
			return configs.ReleaseInfo{}, fmt.Errorf("git 发布标签无效: %w", err)
		}
		if version != "" && version != tagVersion {
			return configs.ReleaseInfo{}, fmt.Errorf("git 发布标签 %q 与发布版本 %q 不一致", tag, version)
		}
		version = tagVersion
	}
	if version == "" {
		return configs.ReleaseInfo{}, fmt.Errorf("必须提供发布版本或 Git 发布标签")
	}
	return configs.DescribeRelease(version)
}

func update(root, version string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	version = strings.TrimSpace(version)
	if _, err := configs.DescribeRelease(version); err != nil {
		return err
	}
	updates, err := planUpdates(root, version)
	if err != nil {
		return err
	}
	for _, item := range updates {
		if err := writeAtomic(item.path, item.content); err != nil {
			return err
		}
	}
	return nil
}

func checkVersion(root, version string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	info, err := configs.DescribeRelease(strings.TrimSpace(version))
	if err != nil {
		return err
	}
	updates, err := planUpdates(root, info.Version)
	if err != nil {
		return err
	}
	for _, item := range updates {
		content, err := os.ReadFile(item.path)
		if err != nil {
			return err
		}
		if !bytes.Equal(content, item.content) {
			return fmt.Errorf("%s 与发布版本 %s 不一致", item.path, info.Version)
		}
	}
	return nil
}

func planUpdates(root, version string) ([]fileUpdate, error) {
	info, err := configs.DescribeRelease(version)
	if err != nil {
		return nil, err
	}
	versionPath := filepath.Join(root, "gateway", "configs", "version.txt")
	if _, err := os.Stat(versionPath); err != nil {
		return nil, err
	}
	updates := []fileUpdate{{path: versionPath, content: []byte(version + "\n")}}
	for _, name := range []string{
		"adapters/pyproject.toml",
		"adapters/common/pyproject.toml",
		"adapters/akshare/pyproject.toml",
		"adapters/baostock/pyproject.toml",
		"adapters/tqsdk/pyproject.toml",
		"probes/pyproject.toml",
	} {
		content, err := replaceFromFile(root, name, "[project]", regexp.MustCompile(`^version\s*=\s*"[^"]*"$`), fmt.Sprintf("version = %q", version))
		if err != nil {
			return nil, err
		}
		updates = append(updates, fileUpdate{path: filepath.Join(root, filepath.FromSlash(name)), content: content})
	}
	compose, err := replaceAllFromFile(root, "compose.yaml", regexp.MustCompile(`\$\{TAPEHUB_IMAGE_TAG:-[^}]*\}`), "${TAPEHUB_IMAGE_TAG:-"+info.ImageTag+"}", 4)
	if err != nil {
		return nil, err
	}
	updates = append(updates, fileUpdate{path: filepath.Join(root, "compose.yaml"), content: compose})
	for _, item := range []struct {
		name        string
		pattern     *regexp.Regexp
		replacement string
	}{
		{".env.example", regexp.MustCompile(`^TAPEHUB_IMAGE_TAG\s*=\s*[^#\s]+$`), "TAPEHUB_IMAGE_TAG=" + info.ImageTag},
		{"probes/src/tapehub_probes/__init__.py", regexp.MustCompile(`^__version__\s*=\s*"[^"]*"$`), fmt.Sprintf("__version__ = %q", version)},
		{"adapters/common/src/tapehub_adapter_common/app.py", regexp.MustCompile(`^version:\s*str\s*=\s*"[^"]*"\s*,?$`), fmt.Sprintf("version: str = %q,", version)},
	} {
		content, err := replaceFromFile(root, item.name, "", item.pattern, item.replacement)
		if err != nil {
			return nil, err
		}
		updates = append(updates, fileUpdate{path: filepath.Join(root, filepath.FromSlash(item.name)), content: content})
	}
	return updates, nil
}

func replaceFromFile(root, name, section string, pattern *regexp.Regexp, replacement string) ([]byte, error) {
	path := filepath.Join(root, filepath.FromSlash(name))
	content, err := os.ReadFile(path) //nolint:gosec // 路径由仓库根目录与 releaseversion 的固定相对路径清单构造。
	if err != nil {
		return nil, err
	}
	updated, err := replaceLine(string(content), section, pattern, replacement)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return []byte(updated), nil
}

func replaceAllFromFile(root, name string, pattern *regexp.Regexp, replacement string, count int) ([]byte, error) {
	path := filepath.Join(root, filepath.FromSlash(name))
	content, err := os.ReadFile(path) //nolint:gosec // 路径由仓库根目录与 releaseversion 的固定相对路径清单构造。
	if err != nil {
		return nil, err
	}
	matches := pattern.FindAllIndex(content, -1)
	if len(matches) != count {
		return nil, fmt.Errorf("%s: 目标镜像标签数量为 %d，应为 %d", name, len(matches), count)
	}
	return pattern.ReplaceAll(content, []byte(replacement)), nil
}

func replaceLine(content, section string, pattern *regexp.Regexp, replacement string) (string, error) {
	lines := strings.SplitAfter(content, "\n")
	currentSection := ""
	matches := 0
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			currentSection = trimmed
		}
		if (section == "" || currentSection == section) && pattern.MatchString(trimmed) {
			ending := ""
			if strings.HasSuffix(line, "\n") {
				ending = "\n"
			}
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			lines[index] = indent + replacement + ending
			matches++
		}
	}
	if matches != 1 {
		return "", fmt.Errorf("目标赋值行数量为 %d，应为 1", matches)
	}
	return strings.Join(lines, ""), nil
}

func writeReleaseMetadata(path string, info configs.ReleaseInfo) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // 输出路径由维护者显式指定，文件以 0600 追加写入。
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(file, "version=%s\nimage_tag=%s\nprerelease=%t\n", info.Version, info.ImageTag, info.Prerelease); err != nil {
		// 保留原始写入错误。
		_ = file.Close()
		return err
	}
	return file.Close()
}

func writeAtomic(path string, content []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".release-version-*")
	if err != nil {
		return err
	}
	name := temporary.Name()
	defer func() {
		// 临时文件删除失败不覆盖写入或重命名结果。
		_ = os.Remove(name)
	}()
	if _, err := temporary.Write(content); err != nil {
		// 保留原始写入错误。
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(name, path)
}
