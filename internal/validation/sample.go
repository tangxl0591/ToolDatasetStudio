package validation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	MaxUserTextLen      = 2000
	MaxAssistantTextLen = 2000
	MaxArgumentsBytes   = 64 * 1024
)

// SampleValidation 是写入 samples.validation_json 的结构。
type SampleValidation struct {
	Valid         bool         `json:"valid"`
	Errors        []FieldError `json:"errors"`
	Warnings      []string     `json:"warnings,omitempty"`
	Conflict      bool         `json:"conflict"`
	NearDuplicate bool         `json:"near_duplicate"`
	CheckedAt     time.Time    `json:"checked_at"`
}

// NewSampleValidation 创建带当前检查时间的校验结果。
func NewSampleValidation(errs []FieldError) SampleValidation {
	if errs == nil {
		errs = []FieldError{}
	}
	return SampleValidation{Valid: len(errs) == 0, Errors: errs, CheckedAt: time.Now()}
}

// MarshalJSONValue 输出键序稳定的紧凑 JSON。
func MarshalJSONValue(v any) (string, error) { return marshalStable(v) }

// DecodeJSONObject 把 JSON 对象解码为 map，并保留数字的原始精度（json.Number）。
func DecodeJSONObject(raw json.RawMessage) (map[string]any, []FieldError) {
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	if len(raw) > MaxArgumentsBytes {
		return nil, []FieldError{{"arguments", fmt.Sprintf("arguments 过大，不能超过 %d KB", MaxArgumentsBytes/1024)}}
	}
	var doc any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, []FieldError{{"arguments", "arguments 不是合法 JSON: " + err.Error()}}
	}
	obj, ok := doc.(map[string]any)
	if !ok {
		return nil, []FieldError{{"arguments", "arguments 必须是 JSON 对象，例如 {\"enabled\":true}"}}
	}
	return obj, nil
}

// ValidateArguments 用 Tool 的 parameters JSON Schema 校验一组参数。
// 返回带 arguments.xxx 路径的中文可读错误；空表示通过。
func ValidateArguments(schemaJSON string, args map[string]any) []FieldError {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(schemaJSON))
	if err != nil {
		return []FieldError{{"tool.parameters", "Tool 的 parameters Schema 无法解析: " + err.Error()}}
	}
	c := jsonschema.NewCompiler()
	const schemaURL = "https://tool-dataset-studio.local/tool-parameters.json"
	if err := c.AddResource(schemaURL, doc); err != nil {
		return []FieldError{{"tool.parameters", "Tool 的 parameters Schema 不合法: " + err.Error()}}
	}
	sch, err := c.Compile(schemaURL)
	if err != nil {
		return []FieldError{{"tool.parameters", "Tool 的 parameters Schema 不合法: " + err.Error()}}
	}
	if err := sch.Validate(args); err != nil {
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			if out := flattenValidationErrors(ve); len(out) > 0 {
				return out
			}
		}
		return []FieldError{{"arguments", "参数不符合 Tool Schema: " + err.Error()}}
	}
	return nil
}

func flattenValidationErrors(ve *jsonschema.ValidationError) []FieldError {
	var leaves []*jsonschema.ValidationError
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			leaves = append(leaves, e)
			return
		}
		for _, cause := range e.Causes {
			walk(cause)
		}
	}
	walk(ve)

	var out []FieldError
	seen := map[string]bool{}
	for _, leaf := range leaves {
		path := "arguments"
		if len(leaf.InstanceLocation) > 0 {
			path += "." + strings.Join(leaf.InstanceLocation, ".")
		}
		msg := translateSchemaError(leaf)
		key := path + "|" + msg
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, FieldError{path, msg})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Message < out[j].Message
	})
	return out
}

var (
	reMissingProps   = regexp.MustCompile(`missing properties: '([^']+)'`)
	reAdditionalProp = regexp.MustCompile(`additionalProperties '([^']+)' not allowed`)
	reWantGot        = regexp.MustCompile(`want ([^,]+), but got (.+)`)
	reEnum           = regexp.MustCompile(`value must be one of (.+)`)
	reMinimum        = regexp.MustCompile(`must be >= (.+) but found (.+)`)
	reMaximum        = regexp.MustCompile(`must be <= (.+) but found (.+)`)
	reExclusiveMin   = regexp.MustCompile(`must be > (.+) but found (.+)`)
	reExclusiveMax   = regexp.MustCompile(`must be < (.+) but found (.+)`)
	reMinLength      = regexp.MustCompile(`length must be >= (\d+), but got (\d+)`)
	reMaxLength      = regexp.MustCompile(`length must be <= (\d+), but got (\d+)`)
	rePattern        = regexp.MustCompile(`does not match pattern`)
)

func translateSchemaError(ve *jsonschema.ValidationError) string {
	raw := ve.Error()
	// Error() 形如 "jsonschema validation failed with ...\n- at '/x': reason"，
	// 取最后一段原因文本。
	reason := raw
	if idx := strings.LastIndex(raw, ": "); idx >= 0 {
		reason = strings.TrimSpace(raw[idx+2:])
	}
	switch {
	case reMissingProps.MatchString(reason):
		m := reMissingProps.FindStringSubmatch(reason)
		return fmt.Sprintf("缺少必填参数 %q", m[1])
	case reAdditionalProp.MatchString(reason):
		m := reAdditionalProp.FindStringSubmatch(reason)
		return fmt.Sprintf("参数 %q 未在 Tool Schema 中定义，不允许传入", m[1])
	case reEnum.MatchString(reason):
		m := reEnum.FindStringSubmatch(reason)
		return "参数值不在允许的枚举范围内，允许值：" + m[1]
	case reMinimum.MatchString(reason):
		m := reMinimum.FindStringSubmatch(reason)
		return fmt.Sprintf("参数值 %s 小于最小值 %s", m[2], m[1])
	case reMaximum.MatchString(reason):
		m := reMaximum.FindStringSubmatch(reason)
		return fmt.Sprintf("参数值 %s 大于最大值 %s", m[2], m[1])
	case reExclusiveMin.MatchString(reason):
		m := reExclusiveMin.FindStringSubmatch(reason)
		return fmt.Sprintf("参数值 %s 必须大于 %s", m[2], m[1])
	case reExclusiveMax.MatchString(reason):
		m := reExclusiveMax.FindStringSubmatch(reason)
		return fmt.Sprintf("参数值 %s 必须小于 %s", m[2], m[1])
	case reMinLength.MatchString(reason):
		m := reMinLength.FindStringSubmatch(reason)
		return fmt.Sprintf("字符串长度至少为 %s，当前为 %s", m[1], m[2])
	case reMaxLength.MatchString(reason):
		m := reMaxLength.FindStringSubmatch(reason)
		return fmt.Sprintf("字符串长度不能超过 %s，当前为 %s", m[1], m[2])
	case rePattern.MatchString(reason):
		return "参数值不符合 Schema 中 pattern 约束"
	case reWantGot.MatchString(reason):
		m := reWantGot.FindStringSubmatch(reason)
		return fmt.Sprintf("参数类型不正确：需要 %s，实际为 %s", m[1], m[2])
	default:
		return "参数不符合 Tool Schema: " + reason
	}
}

// ValidateSampleText 校验 user / assistant 文本长度。
func ValidateSampleText(userText, assistantText string, negative bool) []FieldError {
	var errs []FieldError
	if strings.TrimSpace(userText) == "" {
		errs = append(errs, FieldError{"user_text", "用户输入不能为空"})
	} else if utf8.RuneCountInString(userText) > MaxUserTextLen {
		errs = append(errs, FieldError{"user_text", fmt.Sprintf("用户输入不能超过 %d 个字符", MaxUserTextLen)})
	}
	if negative {
		if strings.TrimSpace(assistantText) == "" {
			errs = append(errs, FieldError{"assistant_text", "负样本必须填写 assistant 文本回复"})
		} else if utf8.RuneCountInString(assistantText) > MaxAssistantTextLen {
			errs = append(errs, FieldError{"assistant_text", fmt.Sprintf("assistant 回复不能超过 %d 个字符", MaxAssistantTextLen)})
		}
	}
	return errs
}

// NormalizeText 做轻度规范化：全角转半角、统一标点、转小写、
// 合并连续空白、去掉首尾空白与句末标点。用于冲突判定与去重哈希。
func NormalizeText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '！' && r <= '～': // 全角 ASCII 转半角
			r = r - '！' + '!'
		case r == '　':
			r = ' '
		case r == '、' || r == '，':
			r = ','
		case r == '。':
			r = '.'
		case r == '？':
			r = '?'
		case r == '：':
			r = ':'
		case r == '；':
			r = ';'
		case r == '“' || r == '”':
			r = '"'
		case r == '‘' || r == '’':
			r = '\''
		}
		b.WriteRune(unicode.ToLower(r))
	}
	normalized := strings.Join(strings.Fields(b.String()), " ")
	normalized = strings.TrimRight(normalized, ".!?。！？ ")
	return normalized
}

// NearDuplicateKey 做强规范化：去掉所有空白与标点，用于近似重复提示。
func NearDuplicateKey(s string) string {
	normalized := NormalizeText(s)
	var b strings.Builder
	for _, r := range normalized {
		if unicode.IsSpace(r) || unicode.IsPunct(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// SampleHash 计算去重哈希：规范化文本 + 目标调用（Tool 名 + 参数）或负样本回复。
func SampleHash(normalizedText, toolName string, args map[string]any, assistantText string) string {
	argsJSON, _ := marshalStable(args)
	payload := normalizedText + "\x00" + toolName + "\x00" + argsJSON + "\x00" + NormalizeText(assistantText)
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:])
}

// BuildMessagesJSON 构造样本内部中间格式消息。
// 普通样本：developer + user + assistant(tool_calls，arguments 为 JSON 对象)。
// 负样本：developer + user + assistant(文本回复，无 tool_calls)。
func BuildMessagesJSON(userText, toolName string, args map[string]any, assistantText string, negative bool) string {
	developer := map[string]any{
		"role":    "developer",
		"content": "You are a model that can do function calling with the following functions",
	}
	user := map[string]any{"role": "user", "content": userText}
	var assistant map[string]any
	if negative {
		assistant = map[string]any{"role": "assistant", "content": assistantText}
	} else {
		assistant = map[string]any{
			"role":    "assistant",
			"content": "",
			"tool_calls": []any{
				map[string]any{
					"id":   "call_000001",
					"type": "function",
					"function": map[string]any{
						"name":      toolName,
						"arguments": args,
					},
				},
			},
		}
	}
	out, _ := marshalStable([]any{developer, user, assistant})
	return out
}

// AssistantTextFromMessages 从 messages_json 提取 assistant 文本回复（负样本用）。
func AssistantTextFromMessages(messagesJSON string) string {
	var messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(messagesJSON), &messages); err != nil {
		return ""
	}
	for _, m := range messages {
		if m.Role == "assistant" {
			return m.Content
		}
	}
	return ""
}

// ToolNameFromMessages 从 messages_json 提取目标 Tool 名（未知 Tool 样本展示用）。
func ToolNameFromMessages(messagesJSON string) string {
	var messages []struct {
		Role      string `json:"role"`
		ToolCalls []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tool_calls"`
	}
	if err := json.Unmarshal([]byte(messagesJSON), &messages); err != nil {
		return ""
	}
	for _, m := range messages {
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			return m.ToolCalls[0].Function.Name
		}
	}
	return ""
}
