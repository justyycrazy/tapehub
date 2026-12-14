package publiccontract

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"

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
	if reflect.DeepEqual(base, current) {
		return nil
	}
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
	for _, node := range []map[string]any{base, current} {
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
	if current["oneOf"] != nil {
		if err := distinctOneOfDiscriminators(currentBranches); err != nil {
			return []ContractChange{incompatible(path, "%v", err)}
		}
	}
	if base["oneOf"] == nil {
		return c.matchOldBranch(base, currentBranches, path)
	}
	if current["oneOf"] == nil {
		changes := []ContractChange{}
		for index, branch := range baseBranches {
			changes = append(changes, c.compare(branch, current, fmt.Sprintf("%s/oneOf/%d", path, index))...)
		}
		return changes
	}
	changes := []ContractChange{}
	for index, branch := range baseBranches {
		changes = append(changes, c.matchOldBranch(branch, currentBranches, fmt.Sprintf("%s/oneOf/%d", path, index))...)
	}
	if len(currentBranches) > len(baseBranches) {
		changes = append(changes, ContractChange{Path: path, Detail: "新增 oneOf 可选分支"})
	}
	return changes
}

func (c *schemaComparator) matchOldBranch(base map[string]any, currentBranches []map[string]any, path string) []ContractChange {
	if len(currentBranches) == 0 {
		return []ContractChange{incompatible(path, "新 schema 不再接受原有分支")}
	}
	for _, candidate := range currentBranches {
		changes := c.compare(base, candidate, path)
		if !hasBreaking(changes) {
			return changes
		}
	}
	return []ContractChange{incompatible(path, "新 oneOf 中没有接受原有值的分支")}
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
	if baseErr != nil || currentErr != nil {
		return []ContractChange{incompatible(path, "type 必须是字符串或字符串数组")}
	}
	if !basePresent && !currentPresent {
		return nil
	}
	if basePresent && !currentPresent {
		return []ContractChange{{Path: path + "/type", Detail: "移除类型约束"}}
	}
	if !basePresent && currentPresent {
		return []ContractChange{incompatible(path+"/type", "新增类型约束")}
	}
	changes := []ContractChange{}
	for oldType := range baseTypes {
		if !schemaTypeAllowed(currentTypes, oldType) {
			changes = append(changes, incompatible(path+"/type", "不再接受类型 %q", oldType))
		}
	}
	added := []string{}
	for newType := range currentTypes {
		if !schemaTypeAllowed(baseTypes, newType) {
			added = append(added, newType)
		}
	}
	if len(added) > 0 {
		slices.Sort(added)
		changes = append(changes, ContractChange{Path: path + "/type", Detail: "新增允许类型 " + strings.Join(added, ", ")})
	}
	return changes
}

func schemaTypes(node map[string]any) (map[string]bool, bool, error) {
	value, present := node["type"]
	if !present {
		return nil, false, nil
	}
	result := map[string]bool{}
	switch typed := value.(type) {
	case string:
		result[typed] = true
	case []any:
		for _, item := range typed {
			name, ok := item.(string)
			if !ok {
				return nil, true, fmt.Errorf("invalid type")
			}
			result[name] = true
		}
	default:
		return nil, true, fmt.Errorf("invalid type")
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
		return []ContractChange{{Path: path, Detail: "移除 const/enum 取值约束"}}
	}
	if !baseFinite && currentFinite {
		return []ContractChange{incompatible(path, "新增 const/enum 取值约束")}
	}
	changes := []ContractChange{}
	for value := range baseValues {
		if !currentValues[value] {
			changes = append(changes, incompatible(path, "删除允许值 %s", value))
		}
	}
	added := []string{}
	for value := range currentValues {
		if !baseValues[value] {
			added = append(added, value)
		}
	}
	if len(added) > 0 {
		slices.Sort(added)
		changes = append(changes, ContractChange{Path: path, Detail: "新增允许值 " + strings.Join(added, ", ")})
	}
	return changes
}

func finiteAllowedValues(node map[string]any) (map[string]bool, bool) {
	if value, present := node["const"]; present {
		return map[string]bool{jsonValueKey(value): true}, true
	}
	values, present := node["enum"].([]any)
	if !present {
		return nil, false
	}
	result := map[string]bool{}
	for _, value := range values {
		result[jsonValueKey(value)] = true
	}
	return result, true
}

func jsonValueKey(value any) string {
	content, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%#v", value)
	}
	return string(content)
}

func (c *schemaComparator) compareObjects(base, current map[string]any, path string) []ContractChange {
	baseProperties, _ := base["properties"].(map[string]any)
	currentProperties, _ := current["properties"].(map[string]any)
	baseRequired := stringSet(base["required"])
	currentRequired := stringSet(current["required"])
	changes := []ContractChange{}
	for _, name := range sortedKeys(baseProperties, currentProperties) {
		baseProperty, inBase := baseProperties[name]
		currentProperty, inCurrent := currentProperties[name]
		propertyPath := path + "/properties/" + escapeJSONPointer(name)
		switch {
		case !inCurrent:
			changes = append(changes, incompatible(propertyPath, "删除响应字段 %q", name))
		case !inBase:
			if currentRequired[name] {
				changes = append(changes, incompatible(propertyPath, "新增必填响应字段 %q", name))
			} else {
				changes = append(changes, ContractChange{Path: propertyPath, Detail: "新增可选响应字段 " + strconv.Quote(name)})
			}
		default:
			baseField, baseOK := baseProperty.(map[string]any)
			currentField, currentOK := currentProperty.(map[string]any)
			if !baseOK || !currentOK {
				changes = append(changes, incompatible(propertyPath, "字段 schema 必须是对象"))
				continue
			}
			if currentRequired[name] && !baseRequired[name] {
				changes = append(changes, incompatible(propertyPath, "可选响应字段变为必填"))
			}
			if baseRequired[name] && !currentRequired[name] {
				changes = append(changes, ContractChange{Path: propertyPath, Detail: "必填响应字段变为可选"})
			}
			changes = append(changes, c.compare(baseField, currentField, propertyPath)...)
		}
	}
	changes = append(changes, c.compareAdditionalProperties(base, current, path)...)
	return changes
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
			return []ContractChange{incompatible(propertyPath, "不再允许未声明字段")}
		}
		return []ContractChange{{Path: propertyPath, Detail: "允许更多未声明字段"}}
	}
	if baseIsBool {
		if baseBool {
			return []ContractChange{incompatible(propertyPath, "未声明字段由任意值收窄为受约束值")}
		}
		return []ContractChange{{Path: propertyPath, Detail: "允许带约束的未声明字段"}}
	}
	if currentIsBool {
		if currentBool {
			return []ContractChange{{Path: propertyPath, Detail: "移除未声明字段的取值约束"}}
		}
		return []ContractChange{incompatible(propertyPath, "不再允许未声明字段")}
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
		return []ContractChange{{Path: path + "/items", Detail: "移除数组元素约束"}}
	}
	if !basePresent && currentPresent {
		return []ContractChange{incompatible(path+"/items", "新增数组元素约束")}
	}
	baseSchema, baseOK := baseItems.(map[string]any)
	currentSchema, currentOK := currentItems.(map[string]any)
	if !baseOK || !currentOK {
		return []ContractChange{incompatible(path+"/items", "items 必须是单个 schema")}
	}
	return c.compare(baseSchema, currentSchema, path+"/items")
}

func compareBounds(base, current map[string]any, path, keyword string) []ContractChange {
	baseValue, basePresent := numericValue(base[keyword])
	currentValue, currentPresent := numericValue(current[keyword])
	if base[keyword] != nil && !basePresent || current[keyword] != nil && !currentPresent {
		return []ContractChange{incompatible(path+"/"+keyword, "%s 必须是数字", keyword)}
	}
	if !basePresent && !currentPresent {
		return nil
	}
	minimum := keyword == "minimum" || keyword == "minLength" || keyword == "minItems"
	if basePresent && !currentPresent {
		return []ContractChange{{Path: path + "/" + keyword, Detail: "移除 " + keyword + " 约束"}}
	}
	if !basePresent && currentPresent {
		return []ContractChange{incompatible(path+"/"+keyword, "新增 %s 约束", keyword)}
	}
	narrower := currentValue > baseValue
	wider := currentValue < baseValue
	if !minimum {
		narrower, wider = wider, narrower
	}
	if narrower {
		return []ContractChange{incompatible(path+"/"+keyword, "%s 由 %v 收窄为 %v", keyword, baseValue, currentValue)}
	}
	if wider {
		return []ContractChange{{Path: path + "/" + keyword, Detail: fmt.Sprintf("%s 由 %v 放宽为 %v", keyword, baseValue, currentValue)}}
	}
	return nil
}

func numericValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		number, err := typed.Float64()
		return number, err == nil
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	default:
		return 0, false
	}
}

func compareTextConstraint(base, current map[string]any, path, keyword string) []ContractChange {
	baseValue, basePresent := base[keyword]
	currentValue, currentPresent := current[keyword]
	if !basePresent && !currentPresent || reflect.DeepEqual(baseValue, currentValue) {
		return nil
	}
	if basePresent && !currentPresent {
		return []ContractChange{{Path: path + "/" + keyword, Detail: "移除 " + keyword + " 约束"}}
	}
	if !basePresent && currentPresent {
		return []ContractChange{incompatible(path+"/"+keyword, "新增 %s 约束", keyword)}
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
