// Package validation 做服务端输入校验：项目/Tool 字段、函数名规则、
// parameters JSON Schema 的有效性（meta 校验 + 语义检查）。
// 所有错误都带字段路径与中文可读原因，直接返回给前端展示。
package validation

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// FieldError 是一条带路径的校验错误。
type FieldError struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// 长度上限（按字符数计）。
const (
	MaxProjectNameLen = 100
	MaxDescriptionLen = 1000
	MaxToolNameLen    = 64
	MaxCategoryLen    = 50
	// MaxSchemaBytes 是 parameters JSON 的字节上限。
	MaxSchemaBytes = 64 * 1024
	// DefaultCategory 是未填写类别时的默认值。
	DefaultCategory = "未分类"
)

var toolNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidateProject 校验项目字段，返回清洗后的值与错误列表。
func ValidateProject(name, description string) (string, string, []FieldError) {
	name = strings.TrimSpace(name)
	description = strings.TrimSpace(description)
	var errs []FieldError
	if name == "" {
		errs = append(errs, FieldError{"name", "项目名称不能为空"})
	} else if utf8.RuneCountInString(name) > MaxProjectNameLen {
		errs = append(errs, FieldError{"name", fmt.Sprintf("项目名称不能超过 %d 个字符", MaxProjectNameLen)})
	}
	if utf8.RuneCountInString(description) > MaxDescriptionLen {
		errs = append(errs, FieldError{"description", fmt.Sprintf("项目说明不能超过 %d 个字符", MaxDescriptionLen)})
	}
	return name, description, errs
}

// ValidateToolFields 校验 Tool 的名称、类别、描述。
func ValidateToolFields(name, category, description string) (string, string, string, []FieldError) {
	name = strings.TrimSpace(name)
	category = strings.TrimSpace(category)
	description = strings.TrimSpace(description)
	var errs []FieldError

	switch {
	case name == "":
		errs = append(errs, FieldError{"name", "Tool 名称不能为空"})
	case utf8.RuneCountInString(name) > MaxToolNameLen:
		errs = append(errs, FieldError{"name", fmt.Sprintf("Tool 名称不能超过 %d 个字符", MaxToolNameLen)})
	case !toolNamePattern.MatchString(name):
		errs = append(errs, FieldError{"name", "Tool 名称必须是合法函数标识符：以字母或下划线开头，只包含字母、数字和下划线（例如 set_wifi）"})
	}
	if category == "" {
		category = DefaultCategory
	} else if utf8.RuneCountInString(category) > MaxCategoryLen {
		errs = append(errs, FieldError{"category", fmt.Sprintf("类别不能超过 %d 个字符", MaxCategoryLen)})
	}
	switch {
	case description == "":
		errs = append(errs, FieldError{"description", "Tool 描述不能为空（模型靠描述判断何时调用）"})
	case utf8.RuneCountInString(description) > MaxDescriptionLen:
		errs = append(errs, FieldError{"description", fmt.Sprintf("Tool 描述不能超过 %d 个字符", MaxDescriptionLen)})
	}
	return name, category, description, errs
}

// ValidateParameters 校验 parameters JSON Schema。
// 成功时返回规范化后的 JSON 文本（键序稳定、紧凑格式）；
// 失败时返回带路径的错误列表。
func ValidateParameters(raw json.RawMessage) (string, []FieldError) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", []FieldError{{"parameters", "parameters 不能为空，无参数的 Tool 请写 {\"type\":\"object\",\"properties\":{}}"}}
	}
	if len(raw) > MaxSchemaBytes {
		return "", []FieldError{{"parameters", fmt.Sprintf("parameters 过大，不能超过 %d KB", MaxSchemaBytes/1024)}}
	}

	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return "", []FieldError{{"parameters", "parameters 不是合法 JSON: " + err.Error()}}
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return "", []FieldError{{"parameters", "parameters 必须是 JSON 对象（JSON Schema）"}}
	}

	var errs []FieldError

	// Function Calling 的参数 Schema 顶层必须是 object。
	if t, present := obj["type"]; !present {
		errs = append(errs, FieldError{"parameters.type", "parameters 必须声明 \"type\": \"object\""})
	} else if t != "object" {
		errs = append(errs, FieldError{"parameters.type", fmt.Sprintf("parameters 的 type 必须是 \"object\"，当前是 %q", fmt.Sprint(t))})
	}

	// 语义检查：properties / required 的结构与对应关系。
	props, propsOK := checkProperties(obj, &errs)
	checkRequired(obj, props, propsOK, &errs)
	if ap, present := obj["additionalProperties"]; present {
		switch ap.(type) {
		case bool, map[string]any:
		default:
			errs = append(errs, FieldError{"parameters.additionalProperties", "additionalProperties 必须是布尔值或 Schema 对象"})
		}
	}

	// JSON Schema meta 校验：用编译器检查 Schema 本身是否合法
	// （类型名拼写、enum 结构、约束值类型等）。
	errs = append(errs, compileSchema(raw)...)

	if len(errs) > 0 {
		return "", errs
	}

	normalized, err := marshalStable(doc)
	if err != nil {
		return "", []FieldError{{"parameters", "parameters 序列化失败: " + err.Error()}}
	}
	return normalized, nil
}

func checkProperties(obj map[string]any, errs *[]FieldError) (map[string]any, bool) {
	rawProps, present := obj["properties"]
	if !present {
		return nil, true // 无 properties 合法（无参数或由 additionalProperties 约束）
	}
	props, ok := rawProps.(map[string]any)
	if !ok {
		*errs = append(*errs, FieldError{"parameters.properties", "properties 必须是对象，键为参数名、值为参数的 Schema"})
		return nil, false
	}
	names := make([]string, 0, len(props))
	for name := range props {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			*errs = append(*errs, FieldError{"parameters.properties", "参数名不能为空"})
			continue
		}
		switch props[name].(type) {
		case map[string]any, bool:
		default:
			*errs = append(*errs, FieldError{
				"parameters.properties." + name,
				"参数的 Schema 必须是对象，例如 {\"type\":\"boolean\",\"description\":\"...\"}",
			})
		}
	}
	return props, true
}

func checkRequired(obj map[string]any, props map[string]any, propsOK bool, errs *[]FieldError) {
	rawReq, present := obj["required"]
	if !present {
		return
	}
	reqList, ok := rawReq.([]any)
	if !ok {
		*errs = append(*errs, FieldError{"parameters.required", "required 必须是字符串数组，例如 [\"enabled\"]"})
		return
	}
	seen := map[string]bool{}
	for _, item := range reqList {
		name, ok := item.(string)
		if !ok {
			*errs = append(*errs, FieldError{"parameters.required", "required 中的每一项都必须是参数名字符串"})
			continue
		}
		if seen[name] {
			*errs = append(*errs, FieldError{"parameters.required", fmt.Sprintf("required 中重复出现参数 %q", name)})
		}
		seen[name] = true
		if propsOK {
			if _, defined := props[name]; !defined {
				*errs = append(*errs, FieldError{
					"parameters.required",
					fmt.Sprintf("required 中的参数 %q 未在 properties 中定义", name),
				})
			}
		}
	}
}

// compileSchema 用 santhosh-tekuri/jsonschema 编译 Schema，
// 编译期即按 JSON Schema 规范检查其结构合法性。
// 返回带字段路径的错误列表（空表示合法）。
func compileSchema(raw json.RawMessage) []FieldError {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return []FieldError{{"parameters", "JSON Schema 不合法: " + err.Error()}}
	}
	c := jsonschema.NewCompiler()
	const schemaURL = "https://tool-dataset-studio.local/tool-parameters.json"
	if err := c.AddResource(schemaURL, doc); err != nil {
		return []FieldError{{"parameters", "JSON Schema 不合法: " + err.Error()}}
	}
	if _, err := c.Compile(schemaURL); err != nil {
		return parseMetaErrors(err)
	}
	return nil
}

var metaErrorLine = regexp.MustCompile(`(?m)^\s*- at '([^']*)': (.+)$`)

// parseMetaErrors 把库的 meta 校验错误整理为带路径的简洁条目，
// 例如 parameters.properties.enabled.type: value must be one of ...
func parseMetaErrors(err error) []FieldError {
	matches := metaErrorLine.FindAllStringSubmatch(err.Error(), -1)
	var out []FieldError
	seen := map[string]bool{}
	for _, m := range matches {
		reason := strings.TrimSpace(m[2])
		// 跳过中间层的组合失败提示，只保留叶子原因。
		if strings.HasSuffix(reason, "failed") || strings.HasPrefix(reason, "doesn't validate") {
			continue
		}
		path := "parameters" + strings.ReplaceAll(m[1], "/", ".")
		key := path + "|" + reason
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, FieldError{path, "JSON Schema 不合法: " + reason})
	}
	if len(out) == 0 {
		return []FieldError{{"parameters", "JSON Schema 不合法: " + err.Error()}}
	}
	return out
}

// marshalStable 输出键序稳定的紧凑 JSON（encoding/json 对 map 按键排序）。
func marshalStable(doc any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return "", err
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}
