package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// 交接格式条目（带 kind / training_observation / runtime_status、
// 参数类型大写、无 category）应能直接导入，无需手工转换。
func TestParseImportItemHandoffFormat(t *testing.T) {
	raw := json.RawMessage(`{
		"name": "get_display_size",
		"kind": "android_action",
		"description": "读取显示尺寸",
		"parameters": {"type": "OBJECT", "properties": {}, "required": []},
		"training_observation": {"tool_definition_appearances": 33, "gold_output_calls": 5},
		"runtime_status": {"enabled": false, "dispatcher_implemented": false}
	}`)
	in, errStr := parseImportItem(raw)
	if errStr != "" {
		t.Fatalf("parseImportItem 报错: %s", errStr)
	}
	if in.Category != "Display" {
		t.Errorf("category 应推导为 Display，实际 %q", in.Category)
	}
	name, category, _, schema, errs := validateToolInput(in)
	if len(errs) > 0 {
		t.Fatalf("校验应通过，实际错误: %v", errs)
	}
	if name != "get_display_size" || category != "Display" {
		t.Errorf("落库字段不对: name=%q category=%q", name, category)
	}
	if !strings.Contains(schema, `"type":"object"`) {
		t.Errorf("Schema 类型应转小写，实际 %s", schema)
	}
}

// 嵌套参数的大写类型（STRING/BOOLEAN/INTEGER）与 oneOf 里的类型都要转，
// enum 值不能被误改。
func TestNormalizeSchemaTypesNested(t *testing.T) {
	raw := json.RawMessage(`{
		"name": "set_wifi",
		"description": "开关 Wi-Fi",
		"parameters": {
			"type": "OBJECT",
			"properties": {
				"enabled": {"type": "BOOLEAN"},
				"mode": {"type": "STRING", "enum": ["AUTO", "STRING"]},
				"level": {"type": ["INTEGER", "NULL"]}
			},
			"required": ["enabled"],
			"oneOf": [{"type": "OBJECT", "required": ["enabled"]}]
		}
	}`)
	in, errStr := parseImportItem(raw)
	if errStr != "" {
		t.Fatalf("parseImportItem 报错: %s", errStr)
	}
	if in.Category != "Wi-Fi" {
		t.Errorf("category 应推导为 Wi-Fi，实际 %q", in.Category)
	}
	_, _, _, schema, errs := validateToolInput(in)
	if len(errs) > 0 {
		t.Fatalf("校验应通过，实际错误: %v", errs)
	}
	for _, want := range []string{`"type":"boolean"`, `"type":"string"`, `"AUTO"`, `"STRING"`} {
		if !strings.Contains(schema, want) {
			t.Errorf("Schema 应包含 %s，实际 %s", want, schema)
		}
	}
	if strings.Contains(schema, `"type":"BOOLEAN"`) || strings.Contains(schema, `"type":"OBJECT"`) {
		t.Errorf("Schema 不应残留大写类型，实际 %s", schema)
	}
}

// 已有 category 时不覆盖；推导不出时留空走默认「未分类」。
func TestDeriveCategoryKeepsExisting(t *testing.T) {
	raw := json.RawMessage(`{"name":"set_wifi","category":"自定义","description":"x","parameters":{"type":"object","properties":{}}}`)
	in, errStr := parseImportItem(raw)
	if errStr != "" {
		t.Fatalf("parseImportItem 报错: %s", errStr)
	}
	if in.Category != "自定义" {
		t.Errorf("已有 category 不应被覆盖，实际 %q", in.Category)
	}
	if got := deriveCategory("some_unknown_tool"); got != "" {
		t.Errorf("未知名称应推导为空，实际 %q", got)
	}
}

// 分类推导与现有 84 个 Tool 的分类命名对齐（抽查各类别代表）。
func TestDeriveCategoryMatchesExistingSet(t *testing.T) {
	cases := map[string]string{
		"connect_wifi": "Wi-Fi", "set_bluetooth": "Bluetooth", "set_nfc": "NFC",
		"get_brightness": "Display", "set_screen_timeout": "Display",
		"take_screenshot": "Screen", "lock_screen": "Screen",
		"adjust_volume": "Sound", "expand_notifications": "Notification",
		"set_dnd": "Notification", "get_battery_status": "Battery & Power",
		"reboot_device": "Battery & Power", "set_airplane_mode": "Network",
		"set_package_networking": "Network", "set_location": "Location",
		"switch_user": "User", "install_apk": "App", "grant_permission": "App",
		"force_stop_app": "App", "expand_quick_settings": "System",
		"reject_request": "Control", "request_clarification": "Control",
	}
	for name, want := range cases {
		if got := deriveCategory(name); got != want {
			t.Errorf("deriveCategory(%q) = %q，期望 %q", name, got, want)
		}
	}
}

// 单个 Tool 对象（非数组）也能导入。
func TestParseImportBodySingleObject(t *testing.T) {
	items, err := parseImportBody([]byte(`{"name":"get_display_size","description":"读取显示尺寸","parameters":{"type":"OBJECT","properties":{}}}`))
	if err != nil {
		t.Fatalf("单对象导入应成功，实际错误: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("应解析出 1 条，实际 %d 条", len(items))
	}
	if _, err := parseImportBody([]byte(`{"foo":1}`)); err == nil {
		t.Error("无 name/function 的对象应报错")
	}
}
