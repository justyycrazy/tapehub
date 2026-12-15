package publiccontract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/justyycrazy/tapehub/gateway/internal/fileio"
)

// ContractChange 描述一处公共契约变化；Breaking 表示旧消费者可能无法接收新响应。
type ContractChange struct {
	File     string
	Path     string
	Detail   string
	Breaking bool
}

// ComparePublicContracts 比较两版 public_v1；响应 schema 做语义兼容性检查，其他 JSON 只列入审查清单。
func ComparePublicContracts(baseDir, currentDir string) ([]ContractChange, error) {
	baseSchemas, err := loadSchemaDocuments(filepath.Join(baseDir, "schemas"))
	if err != nil {
		return nil, err
	}
	currentSchemas, err := loadSchemaDocuments(filepath.Join(currentDir, "schemas"))
	if err != nil {
		return nil, err
	}
	changes := []ContractChange{}
	for _, name := range sortedKeys(baseSchemas, currentSchemas) {
		file := "schemas/" + name + ".json"
		base, inBase := baseSchemas[name]
		current, inCurrent := currentSchemas[name]
		switch {
		case !inCurrent:
			changes = append(changes, ContractChange{File: file, Detail: "删除响应 schema", Breaking: true})
		case !inBase:
			changes = append(changes, ContractChange{File: file, Detail: "新增响应 schema"})
		default:
			comparator := schemaComparator{base: base, current: current, stack: map[schemaVisit]bool{}}
			for _, change := range comparator.compare(base, current, "$") {
				change.File = file
				changes = append(changes, change)
			}
		}
	}
	baseFiles, err := contractJSONFiles(baseDir)
	if err != nil {
		return nil, err
	}
	currentFiles, err := contractJSONFiles(currentDir)
	if err != nil {
		return nil, err
	}
	for _, name := range sortedKeys(baseFiles, currentFiles) {
		base, inBase := baseFiles[name]
		current, inCurrent := currentFiles[name]
		if inBase && inCurrent && jsonValuesEqual(base, current) {
			continue
		}
		changes = append(changes, ContractChange{File: name, Detail: "契约文件变化，需人工审查"})
	}
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].File != changes[j].File {
			return changes[i].File < changes[j].File
		}
		if changes[i].Path != changes[j].Path {
			return changes[i].Path < changes[j].Path
		}
		return changes[i].Detail < changes[j].Detail
	})
	return changes, nil
}

func loadSchemaDocuments(dir string) (map[string]map[string]any, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	documents := map[string]map[string]any{}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		value, err := readContractJSON(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		document, ok := value.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s: schema 根节点必须是对象", entry.Name())
		}
		documents[strings.TrimSuffix(entry.Name(), ".json")] = document
	}
	return documents, nil
}

func contractJSONFiles(root string) (map[string]string, error) {
	files := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if strings.HasPrefix(relative, "schemas/") {
			return nil
		}
		files[relative] = path
		return nil
	})
	return files, err
}

func readContractJSON(path string) (any, error) {
	content, err := fileio.ReadFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return nil, fmt.Errorf("decode %s: multiple JSON values", path)
	}
	return value, nil
}

func jsonValuesEqual(left, right string) bool {
	leftValue, leftErr := readContractJSON(left)
	rightValue, rightErr := readContractJSON(right)
	if leftErr != nil || rightErr != nil {
		return false
	}
	return reflect.DeepEqual(leftValue, rightValue)
}

func sortedKeys[V any](left, right map[string]V) []string {
	set := map[string]bool{}
	for key := range left {
		set[key] = true
	}
	for key := range right {
		set[key] = true
	}
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

type schemaVisit struct {
	baseRef    string
	currentRef string
}

type schemaComparator struct {
	base    map[string]any
	current map[string]any
	stack   map[schemaVisit]bool
}

var supportedSchemaKeywords = map[string]bool{
	"$schema": true, "$defs": true, "$ref": true, "description": true,
	"type": true, "properties": true, "required": true, "additionalProperties": true,
	"items": true, "const": true, "enum": true, "oneOf": true,
	"minimum": true, "maximum": true, "minLength": true, "maxLength": true,
	"minItems": true, "maxItems": true, "format": true, "pattern": true,
}

func (c *schemaComparator) compare(base, current map[string]any, path string) []ContractChange {
	// 相等性短路必须在 $ref 解析之后：相同的 $ref 包装对象可能指向内容不同的定义，
	// 在解析前比较会漏掉真实分支差异。
	baseRef, baseNode, err := resolveSchemaReference(base, c.base)
	if err != nil {
		return []ContractChange{{Path: path, Detail: "基线 " + err.Error(), Breaking: true}}
	}
	currentRef, currentNode, err := resolveSchemaReference(current, c.current)
	if err != nil {
		return []ContractChange{{Path: path, Detail: "当前 " + err.Error(), Breaking: true}}
	}
	visit := schemaVisit{baseRef: baseRef, currentRef: currentRef}
	if (baseRef != "" || currentRef != "") && c.stack[visit] {
		return nil
	}
	if baseRef != "" || currentRef != "" {
		c.stack[visit] = true
		defer delete(c.stack, visit)
	}
	base, current = baseNode, currentNode
	if reflect.DeepEqual(base, current) {
		return nil
	}
	changes := []ContractChange{}
	for _, keyword := range sortedKeys(base, current) {
		if !supportedSchemaKeywords[keyword] && !reflect.DeepEqual(base[keyword], current[keyword]) {
			changes = append(changes, incompatible(path, "暂不支持判断关键字 %q 的变化", keyword))
		}
	}
	if base["$schema"] != nil && current["$schema"] != nil && !reflect.DeepEqual(base["$schema"], current["$schema"]) {
		changes = append(changes, incompatible(path, "JSON Schema dialect 变化"))
	}
	if base["oneOf"] != nil || current["oneOf"] != nil {
		return append(changes, c.compareOneOf(base, current, path)...)
	}
	changes = append(changes, compareTypes(base, current, path)...)
	changes = append(changes, compareAllowedValues(base, current, path)...)
	changes = append(changes, c.compareObjects(base, current, path)...)
	changes = append(changes, c.compareItems(base, current, path)...)
	for _, keyword := range []string{"minimum", "maximum", "minLength", "maxLength", "minItems", "maxItems"} {
		changes = append(changes, compareBounds(base, current, path, keyword)...)
	}
	for _, keyword := range []string{"format", "pattern"} {
		changes = append(changes, compareTextConstraint(base, current, path, keyword)...)
	}
	return changes
}

func resolveSchemaReference(node, root map[string]any) (string, map[string]any, error) {
	refs := []string{}
	seen := map[string]bool{}
	for {
		ref, _ := node["$ref"].(string)
		if ref == "" {
			return strings.Join(refs, "|"), node, nil
		}
		for keyword := range node {
			if keyword != "$ref" && keyword != "description" && keyword != "$defs" && keyword != "$schema" {
				return "", nil, fmt.Errorf("$ref 同时带 %q 约束，无法判断兼容性", keyword)
			}
		}
		if seen[ref] {
			return "", nil, fmt.Errorf("$ref 形成无进展循环 %q", ref)
		}
		seen[ref] = true
		name, ok := strings.CutPrefix(ref, "#/$defs/")
		if !ok || strings.Contains(name, "/") {
			return "", nil, fmt.Errorf("只支持本地 $defs 引用 %q", ref)
		}
		definitions, _ := root["$defs"].(map[string]any)
		target, _ := definitions[name].(map[string]any)
		if target == nil {
			return "", nil, fmt.Errorf("$ref 指向不存在的定义 %q", ref)
		}
		refs = append(refs, ref)
		node = target
	}
}

func (c *schemaComparator) compareOneOf(base, current map[string]any, path string) []ContractChange {
	// oneOf 与其他约束关键字的组合无法判定，只约束携带 oneOf 的一侧；对侧普通约束经分支比较判定。
	for _, node := range []map[string]any{base, current} {
		if node["oneOf"] == nil {
			continue
		}
		for keyword := range node {
			if !map[string]bool{"$schema": true, "$defs": true, "description": true, "oneOf": true}[keyword] {
				return []ContractChange{incompatible(path, "oneOf 与 %q 的组合暂不支持", keyword)}
			}
		}
	}
	baseBranches, baseOK := schemaBranches(base["oneOf"])
	currentBranches, currentOK := schemaBranches(current["oneOf"])
	if base["oneOf"] != nil && !baseOK || current["oneOf"] != nil && !currentOK {
		return []ContractChange{incompatible(path, "oneOf 必须是对象数组")}
	}
	switch {
	case base["oneOf"] == nil:
		// 新增 oneOf 约束属于收窄：每个新分支都必须仍被基线 schema 接受。
		if len(currentBranches) == 0 {
			return []ContractChange{incompatible(path, "oneOf 分支列表为空")}
		}
		if err := c.branchExclusivityError(currentBranches, c.current); err != nil {
			return []ContractChange{incompatible(path, "%v", err)}
		}
		changes := []ContractChange{}
		for index, branch := range currentBranches {
			changes = append(changes, c.compare(base, branch, fmt.Sprintf("%s/oneOf/%d", path, index))...)
		}
		return changes
	case current["oneOf"] == nil:
		// 移除 oneOf 约束通常属于放宽；基线分支可证明有限值并集时按响应集合精确比较，
		// 否则只有整个新 schema 仍落在某个基线分支内才可证明兼容。
		if len(baseBranches) == 0 {
			return []ContractChange{incompatible(path, "oneOf 分支列表为空")}
		}
		if err := c.branchExclusivityError(baseBranches, c.base); err != nil {
			return []ContractChange{incompatible(path, "%v", err)}
		}
		baseUnion, baseProvable := c.finiteBranchUnion(baseBranches, c.base)
		if baseProvable {
			if values, finite := finiteValues(current); finite {
				return unionChanges(finiteValueKeys(values), baseUnion, path)
			}
		}
		for _, branch := range baseBranches {
			changes := c.compare(branch, current, path)
			if !hasBreaking(changes) {
				// 新 schema 被某个基线分支完整接受；补记分支收窄明细，与有限并集路径的输出保持一致。
				return append(changes, ContractChange{Path: path, Detail: fmt.Sprintf("oneOf 可选分支由 %d 收窄为普通 schema", len(baseBranches))})
			}
		}
		return []ContractChange{incompatible(path, "移除 oneOf 约束后无法证明新响应属于原有分支")}
	default:
		if len(currentBranches) == 0 {
			return []ContractChange{incompatible(path, "oneOf 分支列表为空")}
		}
		// 并集比较以分支互斥为前提：不互斥时 oneOf 接受集合并非分支并集。
		// 两侧分支互斥都可证明时，"每个新分支被某个旧分支接受"或"有限值并集收窄"才能推出响应集合收窄。
		if err := c.branchExclusivityError(currentBranches, c.current); err != nil {
			return []ContractChange{incompatible(path, "%v", err)}
		}
		if err := c.branchExclusivityError(baseBranches, c.base); err != nil {
			return []ContractChange{incompatible(path, "%v", err)}
		}
		baseUnion, baseProvable := c.finiteBranchUnion(baseBranches, c.base)
		currentUnion, currentProvable := c.finiteBranchUnion(currentBranches, c.current)
		if baseProvable && currentProvable {
			return unionChanges(currentUnion, baseUnion, path)
		}
		changes := []ContractChange{}
		for index, branch := range currentBranches {
			changes = append(changes, c.matchCurrentBranch(branch, baseBranches, fmt.Sprintf("%s/oneOf/%d", path, index))...)
		}
		// 分支数收窄即响应集合收窄，输出兼容明细以与枚举收窄的 publicdiff 行为一致。
		if !hasBreaking(changes) && len(currentBranches) < len(baseBranches) {
			changes = append(changes, ContractChange{Path: path, Detail: fmt.Sprintf("oneOf 可选分支由 %d 收窄为 %d", len(baseBranches), len(currentBranches))})
		}
		return changes
	}
}

// finiteBranchUnion 计算基线分支的有限值并集（取值键到原值）；每个分支都必须只以
// const/enum（可带 type）限定取值，接受集合由 finiteValues 按 const/enum/type 交集求出。
// 无法证明时返回 false，由调用方回退到逐分支比较。
func (c *schemaComparator) finiteBranchUnion(branches []map[string]any, root map[string]any) (map[string]any, bool) {
	union := map[string]any{}
	for _, branch := range branches {
		_, node, err := resolveSchemaReference(branch, root)
		if err != nil {
			return nil, false
		}
		for keyword := range node {
			if !finiteBranchKeywords[keyword] {
				return nil, false
			}
		}
		values, finite := finiteValues(node)
		if !finite {
			return nil, false
		}
		for _, value := range values {
			union[jsonValueKey(value)] = value
		}
	}
	return union, true
}

// finiteBranchKeywords 是仍可证明有限值集合的分支关键字白名单。
var finiteBranchKeywords = map[string]bool{
	"$schema": true, "$defs": true, "description": true,
	"const": true, "enum": true, "type": true,
}

// unionChanges 用新响应值集合对照基线有限值并集：删除值生成兼容明细，超出并集的值判不兼容。
func unionChanges(currentValues map[string]any, baseUnion map[string]any, path string) []ContractChange {
	changes := []ContractChange{}
	removed := []string{}
	for key, value := range baseUnion {
		if _, present := currentValues[key]; !present {
			removed = append(removed, jsonValueDisplay(value))
		}
	}
	if len(removed) > 0 {
		slices.Sort(removed)
		changes = append(changes, ContractChange{Path: path, Detail: "删除允许值 " + strings.Join(removed, ", ")})
	}
	added := []string{}
	for key, value := range currentValues {
		if _, present := baseUnion[key]; !present {
			added = append(added, jsonValueDisplay(value))
		}
	}
	if len(added) > 0 {
		slices.Sort(added)
		changes = append(changes, incompatible(path, "新增允许值 %s", strings.Join(added, ", ")))
	}
	return changes
}

// finiteValueKeys 把 const/enum 取值列表转为取值键到原值的映射。
func finiteValueKeys(values []any) map[string]any {
	result := make(map[string]any, len(values))
	for _, value := range values {
		result[jsonValueKey(value)] = value
	}
	return result
}

// matchCurrentBranch 用基线分支逐个覆盖新分支：新分支被某个基线分支接受才算收窄。
func (c *schemaComparator) matchCurrentBranch(current map[string]any, baseBranches []map[string]any, path string) []ContractChange {
	for _, candidate := range baseBranches {
		changes := c.compare(candidate, current, path)
		if !hasBreaking(changes) {
			return changes
		}
	}
	return []ContractChange{incompatible(path, "新 oneOf 分支超出原有分支接受范围")}
}

// branchExclusivityError 解析分支 $ref 后校验判别字段互斥；$ref 分支是 public_v1 中 oneOf 的一级形态。
func (c *schemaComparator) branchExclusivityError(branches []map[string]any, root map[string]any) error {
	resolved := make([]map[string]any, 0, len(branches))
	for _, branch := range branches {
		_, node, err := resolveSchemaReference(branch, root)
		if err != nil {
			return err
		}
		resolved = append(resolved, node)
	}
	return distinctOneOfDiscriminators(resolved)
}

func schemaBranches(value any) ([]map[string]any, bool) {
	items, ok := value.([]any)
	if !ok {
		return nil, false
	}
	branches := make([]map[string]any, 0, len(items))
	for _, item := range items {
		branch, ok := item.(map[string]any)
		if !ok {
			return nil, false
		}
		branches = append(branches, branch)
	}
	return branches, true
}

func distinctOneOfDiscriminators(branches []map[string]any) error {
	discriminatorPath := ""
	seen := map[string]bool{}
	for _, branch := range branches {
		path, value, ok := oneOfDiscriminator(branch)
		if !ok {
			return fmt.Errorf("oneOf 分支必须有唯一的 const 判别字段，无法证明互斥")
		}
		if discriminatorPath == "" {
			discriminatorPath = path
		} else if path != discriminatorPath {
			return fmt.Errorf("oneOf 分支的判别字段路径不一致，无法证明互斥")
		}
		key := path + "=" + value
		if seen[key] {
			return fmt.Errorf("oneOf 分支的判别常量 %s 重复，无法证明互斥", value)
		}
		seen[key] = true
	}
	return nil
}

func oneOfDiscriminator(branch map[string]any) (string, string, bool) {
	if value, present := branch["const"]; present {
		return "/const", jsonValueKey(value), true
	}
	properties, _ := branch["properties"].(map[string]any)
	path, value := "", ""
	for name, property := range properties {
		field, _ := property.(map[string]any)
		constant, present := field["const"]
		if !present {
			continue
		}
		if path != "" {
			return "", "", false
		}
		path = "/properties/" + escapeJSONPointer(name) + "/const"
		value = jsonValueKey(constant)
	}
	return path, value, path != ""
}

func compareTypes(base, current map[string]any, path string) []ContractChange {
	baseTypes, basePresent, baseErr := schemaTypes(base)
	currentTypes, currentPresent, currentErr := schemaTypes(current)
	if baseErr != nil {
		return []ContractChange{incompatible(path+"/type", "基线 %s", baseErr.Error())}
	}
	if currentErr != nil {
		return []ContractChange{incompatible(path+"/type", "当前 %s", currentErr.Error())}
	}
	// current 接受集合被 const/enum/type 完全限定时，类型维度只需校验剩余接受值是否
	// 满足基线类型；否则类型扩展会被有限值集重新收窄而误判。
	if values, finite := finiteValues(current); finite {
		if !basePresent {
			return nil
		}
		changes := []ContractChange{}
		for _, value := range values {
			if !schemaTypeAllowed(baseTypes, jsonTypeOf(value)) {
				changes = append(changes, incompatible(path, "允许值 %s 不满足基线类型约束", jsonValueDisplay(value)))
			}
		}
		return changes
	}
	if !basePresent && !currentPresent {
		return nil
	}
	if basePresent && !currentPresent {
		return []ContractChange{incompatible(path+"/type", "移除类型约束后无法证明兼容")}
	}
	if !basePresent && currentPresent {
		return []ContractChange{{Path: path + "/type", Detail: "新增类型约束"}}
	}
	changes := []ContractChange{}
	removed := []string{}
	for oldType := range baseTypes {
		if !schemaTypeAllowed(currentTypes, oldType) {
			removed = append(removed, oldType)
		}
	}
	if len(removed) > 0 {
		slices.Sort(removed)
		changes = append(changes, ContractChange{Path: path + "/type", Detail: "不再接受类型 " + strings.Join(removed, ", ")})
	}
	added := []string{}
	for newType := range currentTypes {
		if !schemaTypeAllowed(baseTypes, newType) {
			added = append(added, newType)
		}
	}
	if len(added) > 0 {
		slices.Sort(added)
		changes = append(changes, incompatible(path+"/type", "新增允许类型 %s", strings.Join(added, ", ")))
	}
	return changes
}

// jsonTypeOf 返回 JSON 实例值在 JSON Schema 中的类型名；零小数部分的数值按 integer 处理，
// default 分支在 json.Decoder 产物中不可达，返回空串按不满足处理。
func jsonTypeOf(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case json.Number:
		if number, ok := schemaNumber(typed); ok && number.IsInt() {
			return "integer"
		}
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return ""
	}
}

// jsonSchemaTypeNames 是 JSON Schema 全部基本类型名；白名单之外的类型名属于未知结构。
var jsonSchemaTypeNames = map[string]bool{
	"null": true, "boolean": true, "object": true,
	"array": true, "number": true, "string": true, "integer": true,
}

func schemaTypes(node map[string]any) (map[string]bool, bool, error) {
	value, present := node["type"]
	if !present {
		return nil, false, nil
	}
	result := map[string]bool{}
	switch typed := value.(type) {
	case string:
		if !jsonSchemaTypeNames[typed] {
			return nil, true, fmt.Errorf("type 含未知类型名 %q", typed)
		}
		result[typed] = true
	case []any:
		if len(typed) == 0 {
			return nil, true, fmt.Errorf("type 数组不能为空")
		}
		for _, item := range typed {
			name, ok := item.(string)
			if !ok {
				return nil, true, fmt.Errorf("type 数组元素必须是字符串")
			}
			if !jsonSchemaTypeNames[name] {
				return nil, true, fmt.Errorf("type 含未知类型名 %q", name)
			}
			result[name] = true
		}
	default:
		return nil, true, fmt.Errorf("type 必须是字符串或字符串数组")
	}
	return result, true, nil
}

func schemaTypeAllowed(types map[string]bool, candidate string) bool {
	return types[candidate] || candidate == "integer" && types["number"]
}

func compareAllowedValues(base, current map[string]any, path string) []ContractChange {
	baseValues, baseFinite := finiteAllowedValues(base)
	currentValues, currentFinite := finiteAllowedValues(current)
	if !baseFinite && !currentFinite {
		return nil
	}
	if baseFinite && !currentFinite {
		return []ContractChange{incompatible(path, "移除 const/enum 取值约束")}
	}
	if !baseFinite && currentFinite {
		return []ContractChange{{Path: path, Detail: "新增 const/enum 取值约束"}}
	}
	changes := []ContractChange{}
	removed := []string{}
	for key, value := range baseValues {
		if _, present := currentValues[key]; !present {
			removed = append(removed, jsonValueDisplay(value))
		}
	}
	if len(removed) > 0 {
		slices.Sort(removed)
		changes = append(changes, ContractChange{Path: path, Detail: "删除允许值 " + strings.Join(removed, ", ")})
	}
	added := []string{}
	for key, value := range currentValues {
		if _, present := baseValues[key]; !present {
			added = append(added, jsonValueDisplay(value))
		}
	}
	if len(added) > 0 {
		slices.Sort(added)
		changes = append(changes, incompatible(path, "新增允许值 %s", strings.Join(added, ", ")))
	}
	return changes
}

// finiteValues 返回节点被 const/enum 完全限定并经自身 type 过滤后的接受集合；
// 不含 const/enum 时第二个返回值为 false。const 与 enum 并存时取交集，
// type 进一步排除不满足类型判定的取值，交集可以为空集；type 无法解析时
// 同样返回 false，由调用方按未知结构阻断。
func finiteValues(node map[string]any) ([]any, bool) {
	values, hasEnum := node["enum"].([]any)
	if value, hasConst := node["const"]; hasConst {
		if hasEnum {
			key := jsonValueKey(value)
			values = slices.DeleteFunc(slices.Clone(values), func(item any) bool {
				return jsonValueKey(item) != key
			})
		} else {
			values = []any{value}
		}
	} else if !hasEnum {
		return nil, false
	}
	// 仅未声明 type 时跳过类型过滤；显式 "type":null 属非法声明，必须进入 schemaTypes
	// 失败阻断，避免 oneOf 有限集合快捷路径绕过未知结构 fail-closed。
	if _, present := node["type"]; !present {
		return values, true
	}
	types, _, err := schemaTypes(node)
	if err != nil {
		return nil, false
	}
	accepted := make([]any, 0, len(values))
	for _, value := range values {
		if schemaTypeAllowed(types, jsonTypeOf(value)) {
			accepted = append(accepted, value)
		}
	}
	return accepted, true
}

// finiteAllowedValues 返回 const/enum 完全限定的取值键到原值的映射；不存在时第二个返回值为 false。
func finiteAllowedValues(node map[string]any) (map[string]any, bool) {
	values, finite := finiteValues(node)
	if !finite {
		return nil, false
	}
	return finiteValueKeys(values), true
}

// jsonValueDisplay 渲染用户可见的取值字面量；json.Number 保持原始字面量。
func jsonValueDisplay(value any) string {
	content, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%#v", value)
	}
	return string(content)
}

func jsonValueKey(value any) string {
	// 数值按数学值归一：1 与 1.0 是同一允许值；前缀避免与其他类型的字面编码冲突。
	if typed, ok := value.(json.Number); ok {
		if number, ok := schemaNumber(typed); ok {
			return "number:" + number.RatString()
		}
	}
	content, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%#v", value)
	}
	return string(content)
}

// schemaNumber 把 json.Number 解析为精确数学值，供类型判定、取值键和 bounds 比较共享；
// JSON 解码产物总是合法数字字面量，解析失败按未知数值处理。
func schemaNumber(value any) (*big.Rat, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return nil, false
	}
	rat, ok := new(big.Rat).SetString(number.String())
	if !ok {
		return nil, false
	}
	return rat, true
}

func (c *schemaComparator) compareObjects(base, current map[string]any, path string) []ContractChange {
	baseProperties, _ := base["properties"].(map[string]any)
	currentProperties, _ := current["properties"].(map[string]any)
	baseRequired := stringSet(base["required"])
	currentRequired := stringSet(current["required"])
	// 旧 schema 对未声明字段的态度决定新增字段能否出现：false 一律阻断，schema 时新字段必须满足该约束。
	baseAdditional := base["additionalProperties"]
	if baseAdditional == nil {
		baseAdditional = true
	}
	changes := []ContractChange{}
	for _, name := range sortedKeys(baseProperties, currentProperties) {
		baseProperty, inBase := baseProperties[name]
		currentProperty, inCurrent := currentProperties[name]
		propertyPath := path + "/properties/" + escapeJSONPointer(name)
		switch {
		case !inCurrent:
			changes = append(changes, incompatible(propertyPath, "删除响应字段 %q", name))
		case !inBase:
			changes = append(changes, c.compareNewProperty(baseAdditional, currentProperty, currentRequired[name], propertyPath, name)...)
		default:
			baseField, baseOK := baseProperty.(map[string]any)
			currentField, currentOK := currentProperty.(map[string]any)
			if !baseOK || !currentOK {
				changes = append(changes, incompatible(propertyPath, "字段 schema 必须是对象"))
				continue
			}
			if currentRequired[name] && !baseRequired[name] {
				changes = append(changes, ContractChange{Path: propertyPath, Detail: "可选响应字段变为必填"})
			}
			if baseRequired[name] && !currentRequired[name] {
				changes = append(changes, incompatible(propertyPath, "必填响应字段 %q 变为可选", name))
			}
			changes = append(changes, c.compare(baseField, currentField, propertyPath)...)
		}
	}
	// required 按响应方向判定：不再要求出现的字段可能从响应中消失；未在两侧 properties 声明的必填变化无法证明兼容，保持阻断。
	for _, name := range sortedKeys(baseRequired, currentRequired) {
		if baseRequired[name] == currentRequired[name] {
			continue
		}
		if baseProperties[name] != nil || currentProperties[name] != nil {
			continue
		}
		changes = append(changes, incompatible(path+"/required", "必填字段 %q 未在 properties 声明，无法判断兼容性", name))
	}
	changes = append(changes, c.compareAdditionalProperties(base, current, path)...)
	return changes
}

func (c *schemaComparator) compareNewProperty(baseAdditional, currentProperty any, required bool, propertyPath, name string) []ContractChange {
	switch additional := baseAdditional.(type) {
	case bool:
		if !additional {
			return []ContractChange{incompatible(propertyPath, "旧 schema 禁止未声明字段，新增响应字段 %q 不兼容", name)}
		}
		if required {
			return []ContractChange{{Path: propertyPath, Detail: "新增必填响应字段 " + strconv.Quote(name)}}
		}
		return []ContractChange{{Path: propertyPath, Detail: "新增可选响应字段 " + strconv.Quote(name)}}
	case map[string]any:
		currentField, ok := currentProperty.(map[string]any)
		if !ok {
			return []ContractChange{incompatible(propertyPath, "字段 schema 必须是对象")}
		}
		return c.compare(additional, currentField, propertyPath)
	default:
		return []ContractChange{incompatible(propertyPath, "additionalProperties 必须是布尔值或 schema")}
	}
}

func (c *schemaComparator) compareAdditionalProperties(base, current map[string]any, path string) []ContractChange {
	baseValue, basePresent := base["additionalProperties"]
	currentValue, currentPresent := current["additionalProperties"]
	if !basePresent && !currentPresent {
		return nil
	}
	if !basePresent {
		baseValue = true
	}
	if !currentPresent {
		currentValue = true
	}
	if reflect.DeepEqual(baseValue, currentValue) {
		return nil
	}
	propertyPath := path + "/additionalProperties"
	baseBool, baseIsBool := baseValue.(bool)
	currentBool, currentIsBool := currentValue.(bool)
	if baseIsBool && currentIsBool {
		if baseBool && !currentBool {
			return []ContractChange{{Path: propertyPath, Detail: "不再允许未声明字段"}}
		}
		return []ContractChange{incompatible(propertyPath, "新增未声明字段可能出现")}
	}
	if baseIsBool {
		if baseBool {
			return []ContractChange{{Path: propertyPath, Detail: "未声明字段收窄为受约束值"}}
		}
		return []ContractChange{incompatible(propertyPath, "旧 schema 禁止未声明字段，新 schema 允许受约束字段")}
	}
	if currentIsBool {
		if currentBool {
			return []ContractChange{incompatible(propertyPath, "移除未声明字段的取值约束")}
		}
		return []ContractChange{{Path: propertyPath, Detail: "不再允许带约束的未声明字段"}}
	}
	baseSchema, baseOK := baseValue.(map[string]any)
	currentSchema, currentOK := currentValue.(map[string]any)
	if !baseOK || !currentOK {
		return []ContractChange{incompatible(propertyPath, "additionalProperties 必须是布尔值或 schema")}
	}
	return c.compare(baseSchema, currentSchema, propertyPath)
}

func (c *schemaComparator) compareItems(base, current map[string]any, path string) []ContractChange {
	baseItems, basePresent := base["items"]
	currentItems, currentPresent := current["items"]
	if !basePresent && !currentPresent {
		return nil
	}
	if basePresent && !currentPresent {
		return []ContractChange{incompatible(path+"/items", "移除数组元素约束")}
	}
	if !basePresent && currentPresent {
		return []ContractChange{{Path: path + "/items", Detail: "新增数组元素约束"}}
	}
	baseSchema, baseOK := baseItems.(map[string]any)
	currentSchema, currentOK := currentItems.(map[string]any)
	if !baseOK || !currentOK {
		return []ContractChange{incompatible(path+"/items", "items 必须是单个 schema")}
	}
	return c.compare(baseSchema, currentSchema, path+"/items")
}

func compareBounds(base, current map[string]any, path, keyword string) []ContractChange {
	baseValue, basePresent := schemaNumber(base[keyword])
	currentValue, currentPresent := schemaNumber(current[keyword])
	if base[keyword] != nil && !basePresent || current[keyword] != nil && !currentPresent {
		return []ContractChange{incompatible(path+"/"+keyword, "%s 必须是数字", keyword)}
	}
	if !basePresent && !currentPresent {
		return nil
	}
	minimum := keyword == "minimum" || keyword == "minLength" || keyword == "minItems"
	if basePresent && !currentPresent {
		return widenedBoundChanges(base[keyword], nil, current, path, keyword, "移除 "+keyword+" 约束")
	}
	if !basePresent && currentPresent {
		return []ContractChange{{Path: path + "/" + keyword, Detail: "新增 " + keyword + " 约束"}}
	}
	comparison := currentValue.Cmp(baseValue)
	if comparison == 0 {
		return nil
	}
	narrower := comparison > 0
	if !minimum {
		narrower = !narrower
	}
	if narrower {
		return []ContractChange{{Path: path + "/" + keyword, Detail: fmt.Sprintf("%s 由 %s 收窄为 %s", keyword, baseValue.RatString(), currentValue.RatString())}}
	}
	// 放宽方向的 bound 变化必须由新 schema 的有限接受集合压回基线范围内才可判兼容。
	return widenedBoundChanges(base[keyword], current[keyword], current, path, keyword,
		fmt.Sprintf("%s 由 %s 放宽为 %s", keyword, baseValue.RatString(), currentValue.RatString()))
}

// widenedBoundChanges 处理基线 bound 被移除或放宽的变化：新 schema 的有限接受集合全部
// 落在基线范围内才能证明收窄，否则按不兼容阻断。currentBound 是新 schema 同维 bound
// （可为 nil），先用它排除新 schema 自身不允许的取值，避免把不会出现的取值误判为越界。
func widenedBoundChanges(baseBound, currentBound any, current map[string]any, path, keyword, change string) []ContractChange {
	values, finite := finiteValues(current)
	if !finite {
		return []ContractChange{incompatible(path+"/"+keyword, "%s，且无有限取值可证明兼容", change)}
	}
	for _, value := range values {
		if currentBound != nil && !valueSatisfiesBound(value, currentBound, keyword) {
			continue
		}
		if !valueSatisfiesBound(value, baseBound, keyword) {
			return []ContractChange{incompatible(path+"/"+keyword, "%s，允许值 %s 超出基线", change, jsonValueDisplay(value))}
		}
	}
	return []ContractChange{{Path: path + "/" + keyword, Detail: change + "（有限取值均满足基线）"}}
}

// valueSatisfiesBound 判断取值是否满足基线 bounds；约束关键字对不适用类型的取值不构成限制。
func valueSatisfiesBound(value, baseBound any, keyword string) bool {
	limit, ok := schemaNumber(baseBound)
	if !ok {
		return false
	}
	switch keyword {
	case "minimum", "maximum":
		number, ok := schemaNumber(value)
		if !ok {
			return true
		}
		if keyword == "minimum" {
			return number.Cmp(limit) >= 0
		}
		return number.Cmp(limit) <= 0
	case "minLength", "maxLength":
		text, ok := value.(string)
		if !ok {
			return true
		}
		length := new(big.Rat).SetInt64(int64(utf8.RuneCountInString(text)))
		if keyword == "minLength" {
			return length.Cmp(limit) >= 0
		}
		return length.Cmp(limit) <= 0
	case "minItems", "maxItems":
		items, ok := value.([]any)
		if !ok {
			return true
		}
		count := new(big.Rat).SetInt64(int64(len(items)))
		if keyword == "minItems" {
			return count.Cmp(limit) >= 0
		}
		return count.Cmp(limit) <= 0
	default:
		return false
	}
}

func compareTextConstraint(base, current map[string]any, path, keyword string) []ContractChange {
	baseValue, basePresent := base[keyword]
	currentValue, currentPresent := current[keyword]
	if !basePresent && !currentPresent || reflect.DeepEqual(baseValue, currentValue) {
		return nil
	}
	if basePresent && !currentPresent {
		return []ContractChange{incompatible(path+"/"+keyword, "移除 %s 约束", keyword)}
	}
	if !basePresent && currentPresent {
		return []ContractChange{{Path: path + "/" + keyword, Detail: "新增 " + keyword + " 约束"}}
	}
	return []ContractChange{incompatible(path+"/"+keyword, "%s 变化后无法证明兼容", keyword)}
}

func stringSet(value any) map[string]bool {
	items, _ := value.([]any)
	result := map[string]bool{}
	for _, item := range items {
		if text, ok := item.(string); ok {
			result[text] = true
		}
	}
	return result
}

func escapeJSONPointer(value string) string {
	return strings.ReplaceAll(strings.ReplaceAll(value, "~", "~0"), "/", "~1")
}

func incompatible(path, format string, arguments ...any) ContractChange {
	return ContractChange{Path: path, Detail: fmt.Sprintf(format, arguments...), Breaking: true}
}

func hasBreaking(changes []ContractChange) bool {
	return slices.ContainsFunc(changes, func(change ContractChange) bool { return change.Breaking })
}
