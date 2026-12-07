// Package doctest 从 Markdown 文档取出可机械比对的区块：按标题分节、代码块与表格。
// 测试只解析这些结构，不匹配散文。
package doctest

import (
	"regexp"
	"slices"
	"strings"
)

var (
	fenceRE    = regexp.MustCompile("(?ms)^```(\\w+)[ \t]*\n(.*?)^```[ \t]*$")
	rowRE      = regexp.MustCompile(`^\s*\|(.*)\|\s*$`)
	separator  = regexp.MustCompile(`^[-: ]*$`)
	backticks  = regexp.MustCompile("^`([^`]*)`$")
	headingsRE = regexp.MustCompile(`(?m)^#{2,6}[ \t]+`)
)

// Section 返回 title 标题到下一个同级或更高级标题之间的正文；找不到标题返回空串。
func Section(text, title string) string {
	heading := regexp.MustCompile(`(?m)^(#{2,6})[ \t]+` + regexp.QuoteMeta(title) + `[ \t]*$`)
	start := heading.FindStringSubmatchIndex(text)
	if start == nil {
		return ""
	}
	level := len(text[start[2]:start[3]])
	rest := text[start[0]:]
	for _, next := range headingsRE.FindAllStringIndex(rest, -1)[1:] {
		if hashes := len(strings.TrimRight(rest[next[0]:next[1]], " \t")); hashes <= level {
			return rest[:next[0]]
		}
	}
	return rest
}

// Fenced 返回 section 中指定语言的全部代码块内容。
func Fenced(section, language string) []string {
	var blocks []string
	for _, match := range fenceRE.FindAllStringSubmatch(section, -1) {
		if match[1] == language {
			blocks = append(blocks, match[2])
		}
	}
	return blocks
}

// Table 是一张 Markdown 管道表格。
type Table struct {
	Header []string
	Rows   [][]string
}

// Tables 返回 section 中的全部表格，单元格已去除首尾空白与成对反引号。
func Tables(section string) []Table {
	var tables []Table
	open := -1
	for _, line := range strings.Split(strings.ReplaceAll(section, "\r\n", "\n"), "\n") {
		cells := cells(line)
		if cells == nil {
			open = -1
			continue
		}
		if separatorRow(cells) {
			continue
		}
		if open < 0 {
			tables = append(tables, Table{Header: cells})
			open = len(tables) - 1
			continue
		}
		tables[open].Rows = append(tables[open].Rows, cells)
	}
	return tables
}

// Find 返回表头与 header 完全一致的那张表格。
func Find(section string, header ...string) (Table, bool) {
	for _, table := range Tables(section) {
		if slices.Equal(table.Header, header) {
			return table, true
		}
	}
	return Table{}, false
}

// Column 返回指定表头列的全部单元格。
func Column(table Table, name string) []string {
	index := slices.Index(table.Header, name)
	if index < 0 {
		return nil
	}
	column := make([]string, 0, len(table.Rows))
	for _, row := range table.Rows {
		if index < len(row) {
			column = append(column, row[index])
		}
	}
	return column
}

func cells(line string) []string {
	match := rowRE.FindStringSubmatch(line)
	if match == nil {
		return nil
	}
	parts := strings.Split(match[1], "|")
	for index, part := range parts {
		parts[index] = Untick(part)
	}
	return parts
}

func separatorRow(cells []string) bool {
	for _, cell := range cells {
		if !separator.MatchString(cell) {
			return false
		}
	}
	return len(cells) > 0
}

// Untick 去除首尾空白；整体被一对反引号包裹时一并去掉反引号。
func Untick(cell string) string {
	cell = strings.TrimSpace(cell)
	if match := backticks.FindStringSubmatch(cell); match != nil {
		return match[1]
	}
	return cell
}
