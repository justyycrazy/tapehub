package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/fileio"
)

type fileLister func(string) ([]string, error)
type commandRunner func(string, string, ...string) error

func main() {
	root, err := repositoryRoot()
	if err == nil {
		err = verify(root, trackedFiles, runCommand)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func repositoryRoot() (string, error) {
	output, err := exec.Command("git", "rev-parse", "--show-toplevel").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("定位仓库根目录失败：%w：%s", err, strings.TrimSpace(string(output)))
	}
	return strings.TrimSpace(string(output)), nil
}

func trackedFiles(root string) ([]string, error) {
	command := exec.Command("git", "ls-files", "-c", "-o", "--exclude-standard", "-z")
	command.Dir = root
	output, err := command.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("列出工作树文件失败：%w：%s", err, strings.TrimSpace(string(output)))
	}
	parts := strings.Split(string(output), "\x00")
	files := make([]string, 0, len(parts))
	for _, name := range parts {
		if name != "" {
			files = append(files, name)
		}
	}
	return files, nil
}

func verify(root string, list fileLister, run commandRunner) error {
	temporary, err := os.MkdirTemp("", "tapehub-test-without-docs-")
	if err != nil {
		return err
	}
	defer func() {
		// 临时目录删除失败不覆盖测试结果。
		_ = os.RemoveAll(temporary)
	}()
	files, err := list(root)
	if err != nil {
		return err
	}
	if err := copyFiles(root, temporary, files); err != nil {
		return err
	}
	for _, component := range []string{"adapters", "probes"} {
		if err := run(filepath.Join(temporary, component), "uv", "sync", "--locked"); err != nil {
			return err
		}
	}
	if err := removeMarkdown(temporary); err != nil {
		return err
	}
	if err := run(filepath.Join(temporary, "gateway"), "go", "test", "-count=1", "./..."); err != nil {
		return err
	}
	for _, component := range []string{"adapters", "probes"} {
		if err := run(filepath.Join(temporary, component), "uv", "run", "--no-sync", "pytest"); err != nil {
			return err
		}
	}
	return nil
}

func copyFiles(sourceRoot, destinationRoot string, files []string) error {
	for _, name := range files {
		clean := path.Clean(name)
		if name == "" || strings.HasPrefix(name, "/") || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || filepath.IsAbs(filepath.FromSlash(name)) {
			return fmt.Errorf("工作树清单含非法路径 %q", name)
		}
		source := filepath.Join(sourceRoot, filepath.FromSlash(clean))
		info, err := os.Lstat(source)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("只支持复制普通文件：%s", clean)
		}
		destination := filepath.Join(destinationRoot, filepath.FromSlash(clean))
		if err := os.MkdirAll(filepath.Dir(destination), 0o750); err != nil {
			return err
		}
		if err := copyFile(sourceRoot, destinationRoot, filepath.FromSlash(clean), info.Mode().Perm()); err != nil {
			return fmt.Errorf("复制 %s 失败：%w", clean, err)
		}
	}
	return nil
}

func copyFile(sourceRoot, destinationRoot, name string, mode fs.FileMode) error {
	input, err := fileio.Open(sourceRoot, name)
	if err != nil {
		return err
	}
	defer func() {
		// 关闭错误不覆盖复制结果。
		_ = input.Close()
	}()
	output, err := fileio.OpenFile(destinationRoot, name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(output, input); err != nil {
		// 保留原始复制错误。
		_ = output.Close()
		return err
	}
	return output.Close()
}

func removeMarkdown(rootPath string) error {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return err
	}
	defer func() {
		// 关闭 Root 不覆盖 Markdown 删除结果。
		_ = root.Close()
	}()
	return filepath.WalkDir(rootPath, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && entry.Name() == ".venv" {
			return filepath.SkipDir
		}
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
			relative, err := filepath.Rel(rootPath, name)
			if err != nil {
				return err
			}
			return root.Remove(relative)
		}
		return nil
	})
}

func runCommand(directory, name string, arguments ...string) error {
	var command *exec.Cmd
	switch name + " " + strings.Join(arguments, " ") {
	case "uv sync --locked":
		command = exec.Command("uv", "sync", "--locked")
	case "go test -count=1 ./...":
		command = exec.Command("go", "test", "-count=1", "./...")
	case "uv run --no-sync pytest":
		command = exec.Command("uv", "run", "--no-sync", "pytest")
	default:
		return fmt.Errorf("不支持的测试命令：%s %s", name, strings.Join(arguments, " "))
	}
	command.Dir = directory
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("%s %s 失败：%w", name, strings.Join(arguments, " "), err)
	}
	return nil
}
