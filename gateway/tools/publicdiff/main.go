package main

import (
	"archive/tar"
	"bytes"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"github.com/justyycrazy/tapehub/gateway/internal/fileio"
	"github.com/justyycrazy/tapehub/gateway/internal/publiccontract"
)

const contractArchivePrefix = "gateway/contracts/public_v1/"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(arguments []string, stdout, stderr io.Writer) int {
	// 返回码是主要错误通道，诊断输出写入失败时保留原返回码。
	flags := flag.NewFlagSet("publicdiff", flag.ContinueOnError)
	flags.SetOutput(stderr)
	base := flags.String("base", "", "基线 public_v1 目录")
	baseRevision := flags.String("base-rev", "", "基线 Git revision")
	current := flags.String("current", "contracts/public_v1", "当前 public_v1 目录")
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	if (*base == "") == (*baseRevision == "") {
		_, _ = fmt.Fprintln(stderr, "必须且只能指定 -base 或 -base-rev")
		return 2
	}
	if *baseRevision != "" {
		temporary, err := os.MkdirTemp("", "tapehub-publicdiff-")
		if err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
		defer func() {
			// 临时目录删除失败不覆盖比较结果。
			_ = os.RemoveAll(temporary)
		}()
		if err := extractGitBaseline(*baseRevision, temporary); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
		*base = filepath.Join(temporary, filepath.FromSlash(contractArchivePrefix))
	}
	changes, err := publiccontract.ComparePublicContracts(*base, *current)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	breaking := 0
	for _, change := range changes {
		level := "REVIEW"
		if change.Breaking {
			level = "BREAKING"
			breaking++
		} else if strings.HasPrefix(change.File, "schemas/") {
			level = "COMPAT"
		}
		location := change.File
		if change.Path != "" {
			location += " " + change.Path
		}
		if _, err := fmt.Fprintf(stdout, "%s %s: %s\n", level, location, change.Detail); err != nil {
			_, _ = fmt.Fprintf(stderr, "写入比较报告失败：%v\n", err)
			return 1
		}
	}
	if breaking > 0 {
		_, _ = fmt.Fprintf(stderr, "公共响应 schema 含 %d 处不兼容变化\n", breaking)
		return 1
	}
	if len(changes) == 0 {
		if _, err := fmt.Fprintln(stdout, "公共契约无变化"); err != nil {
			_, _ = fmt.Fprintf(stderr, "写入比较报告失败：%v\n", err)
			return 1
		}
	}
	return 0
}

func extractGitBaseline(revision, destination string) error {
	if strings.HasPrefix(revision, "-") {
		return fmt.Errorf("非法 Git revision %q", revision)
	}
	output, err := exec.Command("git", "rev-parse", "--show-toplevel").CombinedOutput()
	if err != nil {
		return fmt.Errorf("定位仓库根目录失败：%w：%s", err, strings.TrimSpace(string(output)))
	}
	root := strings.TrimSpace(string(output))
	command := exec.Command("git", "archive", "--format=tar", revision, "--", contractArchivePrefix) //nolint:gosec // revision 已拒绝选项前缀且不经 shell，归档路径固定。
	command.Dir = root
	var errorOutput bytes.Buffer
	command.Stderr = &errorOutput
	archive, err := command.Output()
	if err != nil {
		return fmt.Errorf("读取 Git 基线失败：%w：%s", err, strings.TrimSpace(errorOutput.String()))
	}
	return extractContractArchive(bytes.NewReader(archive), destination)
}

func extractContractArchive(input io.Reader, destination string) error {
	reader := tar.NewReader(input)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if header.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name := path.Clean(header.Name)
		root := strings.TrimSuffix(contractArchivePrefix, "/")
		if header.Typeflag == tar.TypeDir && (name == root || strings.HasPrefix(root, name+"/")) {
			continue
		}
		if !strings.HasPrefix(name, contractArchivePrefix) {
			return fmt.Errorf("git 基线归档含意外路径 %q", header.Name)
		}
		target := filepath.Join(destination, filepath.FromSlash(name))
		switch header.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o750); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
				return err
			}
			if err := writeArchiveFile(destination, filepath.FromSlash(name), reader); err != nil {
				return err
			}
		default:
			return fmt.Errorf("git 基线归档含不支持的文件类型 %q", header.Name)
		}
	}
}

func writeArchiveFile(root, name string, input io.Reader) error {
	output, err := fileio.OpenFile(root, name, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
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
