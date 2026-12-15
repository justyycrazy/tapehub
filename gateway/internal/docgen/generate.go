// Package docgen 从机器契约生成文档中的受管区块。
package docgen

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/fileio"
)

func DefaultRoot() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..")
}

func Generate(check bool) error {
	return GenerateAll(DefaultRoot(), check)
}

func GenerateAll(root string, check bool) error {
	apiBlocks, err := apiDocumentBlocks(root)
	if err != nil {
		return err
	}
	operationBlocks, err := operationDocumentBlocks()
	if err != nil {
		return err
	}
	documents := map[string]map[string]string{
		"docs/api.md":        apiBlocks,
		"docs/operations.md": operationBlocks,
	}
	// 每份 manifest 对应一份 Provider 文档：新增 Provider 而没有补文档锚点时，下面的渲染会失败。
	names, err := providerDocumentNames()
	if err != nil {
		return err
	}
	for _, name := range names {
		blocks, err := providerDocumentBlocks(name)
		if err != nil {
			return err
		}
		documents["docs/providers/"+name+".md"] = blocks
	}
	paths := make([]string, 0, len(documents))
	for name := range documents {
		paths = append(paths, name)
	}
	slices.Sort(paths)
	outputs := map[string]string{}
	current := map[string]string{}
	for _, name := range paths {
		path := filepath.Join(root, filepath.FromSlash(name))
		content, err := fileio.ReadFile(filepath.Dir(path), filepath.Base(path))
		if err != nil {
			return err
		}
		current[path] = strings.ReplaceAll(string(content), "\r\n", "\n")
		rendered, err := replaceBlocks(current[path], documents[name])
		if err != nil {
			return fmt.Errorf("render %s: %w", name, err)
		}
		outputs[path] = rendered
	}
	var stale []string
	for _, name := range paths {
		path := filepath.Join(root, filepath.FromSlash(name))
		if check {
			if outputs[path] != current[path] {
				stale = append(stale, staleBlocks(name, current[path], documents[name]))
			}
			continue
		}
		if err := writeAtomic(path, []byte(outputs[path])); err != nil {
			return err
		}
	}
	if len(stale) > 0 {
		return fmt.Errorf("%srun just gateway-gen-docs", strings.Join(stale, ""))
	}
	return nil
}

// staleBlocks 描述一份陈旧文档：逐块比较现有内容与期望内容，先列消失的行，再列新增的行。
func staleBlocks(path, document string, blocks map[string]string) string {
	ids := make([]string, 0, len(blocks))
	for id := range blocks {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var report strings.Builder
	fmt.Fprintf(&report, "generated file is stale: %s\n", path)
	for _, id := range ids {
		current, expected := blockLines(blockContent(document, id)), blockLines(blocks[id])
		removed, added := changedLines(current, expected), changedLines(expected, current)
		if len(removed) == 0 && len(added) == 0 {
			continue
		}
		fmt.Fprintf(&report, "  %s:\n", id)
		for _, line := range removed {
			fmt.Fprintf(&report, "  - %s\n", line)
		}
		for _, line := range added {
			fmt.Fprintf(&report, "  + %s\n", line)
		}
	}
	return report.String()
}

func blockLines(block string) []string {
	return strings.Split(strings.Trim(block, "\n"), "\n")
}

// changedLines 返回 lines 中未被 other 抵消的行并保持原顺序；两侧各调用一次即得到消失与新增的行。
func changedLines(lines, other []string) []string {
	remaining := map[string]int{}
	for _, line := range other {
		remaining[line]++
	}
	var changed []string
	for _, line := range lines {
		if remaining[line] > 0 {
			remaining[line]--
			continue
		}
		changed = append(changed, line)
	}
	return changed
}

func writeAtomic(path string, content []byte) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".docgen-*")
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
	if err := os.Chmod(name, 0o644); err != nil { //nolint:gosec // 公开生成文档需要保持仓库可读的 0644 权限。
		return err
	}
	return os.Rename(name, path)
}

func readJSON[T any](path string) (T, error) {
	var value T
	content, err := fileio.ReadFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(content, &value); err != nil {
		return value, fmt.Errorf("decode %s: %w", path, err)
	}
	return value, nil
}
