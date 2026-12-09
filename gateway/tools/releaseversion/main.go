package main

import (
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
	version := flag.String("version", "", "新的 SemVer 发布版本")
	flag.Parse()
	if err := update(*root, *version); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("发布版本及派生文件已更新为 %s\n", strings.TrimSpace(*version))
}

func update(root, version string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	version = strings.TrimSpace(version)
	if err := configs.ValidateReleaseVersion(version); err != nil {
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

func planUpdates(root, version string) ([]fileUpdate, error) {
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
	for _, item := range []struct {
		name        string
		pattern     *regexp.Regexp
		replacement string
	}{
		{"compose.yaml", regexp.MustCompile(`^TAPEHUB_VERSION:\s*"\$\{TAPEHUB_VERSION:-[^"]*"\s*$`), fmt.Sprintf("TAPEHUB_VERSION: \"${TAPEHUB_VERSION:-%s}\"", version)},
		{".env.example", regexp.MustCompile(`^TAPEHUB_VERSION\s*=\s*[^#\s]+$`), "TAPEHUB_VERSION=" + version},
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
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	updated, err := replaceLine(string(content), section, pattern, replacement)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return []byte(updated), nil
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
	defer os.Remove(name)
	if _, err := temporary.Write(content); err != nil {
		temporary.Close()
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
