package api

import (
	"encoding/json"
	"fmt"
	"strings"

	"tooldatasetstudio/internal/model"
)

// 导出格式：openai 为标准 JSON Schema 小写类型；
// functiongemma 为 Google FunctionGemma 风格大写类型
// （STRING/BOOLEAN/INTEGER/OBJECT/ARRAY）。两种格式结构一致，
// 仅参数 Schema 中 type 值的大小写不同。
const (
	FormatOpenAI        = "openai"
	FormatFunctionGemma = "functiongemma"
)

// parseExportFormat 解析并校验 format 参数，空值按默认值处理。
func parseExportFormat(raw, def string) (string, error) {
	f := strings.ToLower(strings.TrimSpace(raw))
	if f == "" {
		f = def
	}
	if f != FormatOpenAI && f != FormatFunctionGemma {
		return "", fmt.Errorf("format 不合法：%q（支持 openai / functiongemma）", raw)
	}
	return f, nil
}

var schemaTypeNames = map[string]bool{
	"object": true, "array": true, "string": true, "number": true,
	"integer": true, "boolean": true, "null": true,
}

// convertSchemaTypeCase 递归转换 JSON Schema 中 type 值的大小写。
// 只处理键名为 type 且值是已知类型名（或类型名数组）的情况，
// 不误伤同名参数定义、enum 值与 default 值。
func convertSchemaTypeCase(node any, upper bool) any {
	switch v := node.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, val := range v {
			if k == "type" {
				out[k] = convertTypeValue(val, upper)
			} else {
				out[k] = convertSchemaTypeCase(val, upper)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = convertSchemaTypeCase(item, upper)
		}
		return out
	default:
		return node
	}
}

func convertTypeValue(val any, upper bool) any {
	switch t := val.(type) {
	case string:
		if schemaTypeNames[strings.ToLower(t)] {
			if upper {
				return strings.ToUpper(t)
			}
			return strings.ToLower(t)
		}
		return t
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = convertTypeValue(item, upper)
		}
		return out
	default:
		return convertSchemaTypeCase(val, upper)
	}
}

// parametersForFormat 把库内保存的 parameters Schema（小写类型）
// 转成指定导出格式的 JSON。
func parametersForFormat(schemaJSON, format string) (json.RawMessage, error) {
	var schema any
	dec := json.NewDecoder(strings.NewReader(schemaJSON))
	dec.UseNumber()
	if err := dec.Decode(&schema); err != nil {
		return nil, fmt.Errorf("Tool parameters 不是合法 JSON: %w", err)
	}
	converted := convertSchemaTypeCase(schema, format == FormatFunctionGemma)
	raw, err := json.Marshal(converted)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

// toolDefinition 构造单个 Tool 的导出定义（OpenAI function 风格外壳）。
// includeCategory 为 true 时附带平台的 category 字段（Tools 导出回环用）；
// 数据集导出不带，保持与训练管线示例一致的干净结构。
func toolDefinition(tool *model.Tool, format string, includeCategory bool) (openAITool, error) {
	params, err := parametersForFormat(tool.SchemaJSON, format)
	if err != nil {
		return openAITool{}, err
	}
	var t openAITool
	t.Type = "function"
	if includeCategory {
		t.Category = tool.Category
	}
	t.Function.Name = tool.Name
	t.Function.Description = tool.Description
	t.Function.Parameters = params
	return t, nil
}
