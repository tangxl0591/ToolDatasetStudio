package generation

import (
	"strings"
	"testing"

	"tooldatasetstudio/internal/model"
)

func aiTestTools() []model.Tool {
	return []model.Tool{
		{ID: 1, Name: "set_wifi", Category: "Wi-Fi", Description: "开启或关闭 Wi-Fi",
			SchemaJSON: `{"type":"object","properties":{"enabled":{"type":"boolean","description":"是否开启"}},"required":["enabled"]}`},
		{ID: 2, Name: "connect_wifi", Category: "Wi-Fi", Description: "连接指定 Wi-Fi 网络",
			SchemaJSON: `{"type":"object","properties":{"ssid":{"type":"string","minLength":1,"maxLength":32},"passphrase":{"type":"string","minLength":8,"maxLength":63}},"required":["ssid"]}`},
		{ID: 3, Name: "reject_request", Category: "Control", Description: "拒绝不支持的请求",
			SchemaJSON: `{"type":"object","properties":{"reason":{"type":"string","enum":["unsupported_request"]},"message":{"type":"string"}},"required":["reason","message"]}`},
		{ID: 4, Name: "request_clarification", Category: "Control", Description: "信息不足时反问澄清",
			SchemaJSON: `{"type":"object","properties":{"reason":{"type":"string","enum":["ambiguous_request","missing_required_information"]},"message":{"type":"string"}},"required":["reason","message"]}`},
	}
}

func TestPlanAIItemsCoverageAndControl(t *testing.T) {
	tools := aiTestTools()
	items, notes := PlanAIItems(tools, tools, []string{"zh", "en"},
		[]string{"standard", "confusing", "clarification", "rejection"}, 40)
	if len(notes) != 0 {
		t.Fatalf("不应有说明：%v", notes)
	}
	if len(items) != 40 {
		t.Fatalf("规划 %d 条，期望 40", len(items))
	}
	counts := map[string]int{}
	for _, item := range items {
		counts[item.SampleType]++
		switch item.SampleType {
		case AITypeRejection:
			if item.Tool.Name != "reject_request" || item.Arguments["reason"] != "unsupported_request" {
				t.Errorf("拒绝项目标/参数不对：%s %v", item.Tool.Name, item.Arguments)
			}
		case AITypeClarification:
			if item.Tool.Name != "request_clarification" || item.IntentTool == nil {
				t.Errorf("澄清项目标/意图不对：%s", item.Tool.Name)
			}
			if item.Arguments["reason"] != "missing_required_information" &&
				item.Arguments["reason"] != "ambiguous_request" {
				t.Errorf("澄清 reason 不在 enum 中：%v", item.Arguments["reason"])
			}
		case AITypeConfusing:
			if item.ConfuseWith == nil {
				t.Errorf("易混淆项应有相近 Tool 配对（%s）", item.Tool.Name)
			}
		default:
			if item.Tool.Name == "reject_request" || item.Tool.Name == "request_clarification" {
				t.Errorf("普通类型不应以 control Tool 为目标：%s", item.Tool.Name)
			}
		}
	}
	for _, typ := range []string{"standard", "confusing", "clarification", "rejection"} {
		if counts[typ] == 0 {
			t.Errorf("类型 %s 没有规划到样本", typ)
		}
	}
}

func TestPlanAIItemsMissingControl(t *testing.T) {
	tools := aiTestTools()[:2] // 无 control Tool
	items, notes := PlanAIItems(tools, tools, []string{"zh"},
		[]string{"standard", "rejection", "clarification"}, 10)
	if len(items) != 10 {
		t.Fatalf("规划 %d 条，期望 10（仅 standard）", len(items))
	}
	if len(notes) != 2 {
		t.Fatalf("应有 2 条缺失说明，得到 %v", notes)
	}
	for _, item := range items {
		if item.SampleType != "standard" {
			t.Errorf("缺 control Tool 时不应规划 %s", item.SampleType)
		}
	}
}

func TestBuildAIPromptConstraints(t *testing.T) {
	tools := aiTestTools()
	items, _ := PlanAIItems(tools, tools, []string{"zh"},
		[]string{"standard", "rejection"}, 4)
	system, user := BuildAIPrompt(items)
	for _, want := range []string{"JSON 数组", "禁止出现参数名", "不要编造", "真实密码"} {
		if !strings.Contains(system, want) {
			t.Errorf("system prompt 应含 %q", want)
		}
	}
	if !strings.Contains(user, "\"id\"") || !strings.Contains(user, "目标功能说明") {
		t.Errorf("user prompt 应含编号与功能说明：%s", user)
	}
	// prompt 不应出现 Tool 英文名作为功能标识（避免 AI 把它写进说法）。
	if strings.Contains(user, "set_wifi") || strings.Contains(user, "connect_wifi") {
		t.Errorf("user prompt 不应包含 Tool 英文名：%s", user)
	}
}

func TestParseAIResults(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    int
		wantErr bool
	}{
		{"纯数组", `[{"id":1,"text":"打开Wi-Fi"},{"id":2,"text":"关掉无线","reply":""}]`, 2, false},
		{"代码块", "```json\n[{\"id\":1,\"text\":\"打开Wi-Fi\"}]\n```", 1, false},
		{"前后废话", `好的，结果如下：[{"id":3,"text":"连一下办公室网络"}] 希望有帮助`, 1, false},
		{"数组后跟英文说明含括号", `[{"id":1,"text":"打开Wi-Fi"}] Note: [done] C`, 1, false},
		{"数组后跟数字说明", `[{"id":1,"text":"打开Wi-Fi"}] 4 items generated ]`, 1, false},
		{"items包裹", `{"items":[{"id":1,"text":"打开Wi-Fi"}]}`, 1, false},
		{"空文本过滤", `[{"id":1,"text":""},{"id":2,"text":"有效"}]`, 1, false},
		{"非JSON", `我无法生成`, 0, true},
		{"空数组", `[]`, 0, true},
	}
	for _, c := range cases {
		got, err := ParseAIResults(c.content)
		if c.wantErr && err == nil {
			t.Errorf("%s：应报错，得到 %v", c.name, got)
		}
		if !c.wantErr && (err != nil || len(got) != c.want) {
			t.Errorf("%s：得到 %v, %v；期望 %d 条", c.name, got, err, c.want)
		}
	}
}

func TestPlanAIItemsSmallTargetCoversTypes(t *testing.T) {
	// 回归：目标数远小于桶总数时，不能被排在前面的类型占满。
	var tools []model.Tool
	for i := 1; i <= 30; i++ {
		tools = append(tools, model.Tool{
			ID: uint(i), Name: "tool_" + string(rune('a'+i%26)) + "_" + string(rune('0'+i/10)),
			Category: "Cat", Description: "示例功能",
			SchemaJSON: `{"type":"object","properties":{"component":{"type":"string"}},"required":["component"]}`,
		})
	}
	tools = append(tools, aiTestTools()[2], aiTestTools()[3])
	tools[len(tools)-2].ID = 101
	tools[len(tools)-1].ID = 102
	items, _ := PlanAIItems(tools, tools, []string{"zh", "en", "mixed"},
		[]string{"standard", "colloquial", "concise", "boundary", "confusing", "clarification", "rejection"}, 70)
	counts := map[string]int{}
	for _, item := range items {
		counts[item.SampleType]++
		if item.SampleType == AITypeBoundary && len(item.Arguments) == 0 {
			t.Errorf("boundary 项参数不应为空（纯字符串 Tool 须退回普通组合）")
		}
	}
	for _, typ := range []string{"standard", "colloquial", "concise", "boundary", "confusing", "clarification", "rejection"} {
		if counts[typ] < 5 {
			t.Errorf("类型 %s 仅规划 %d 条，轮转不均：%v", typ, counts[typ], counts)
		}
	}
}

func TestPlanAIItemsPerToolBalance(t *testing.T) {
	// 10 个普通 Tool + 2 个 control。
	var tools []model.Tool
	for i := 1; i <= 10; i++ {
		tools = append(tools, model.Tool{
			ID: uint(i), Name: "tool_" + string(rune('a'+i-1)),
			Category: "Cat", Description: "示例功能",
			SchemaJSON: `{"type":"object","properties":{"enabled":{"type":"boolean"}},"required":["enabled"]}`,
		})
	}
	tools = append(tools, aiTestTools()[2], aiTestTools()[3])
	tools[10].ID, tools[11].ID = 101, 102

	mainCounts := func(items []AIItem) (main, intent map[uint]int) {
		main, intent = map[uint]int{}, map[uint]int{}
		for _, item := range items {
			switch item.SampleType {
			case AITypeRejection:
			case AITypeClarification:
				intent[item.IntentTool.ID]++
			default:
				main[item.Tool.ID]++
			}
		}
		return main, intent
	}
	assertDeviation := func(label string, counts map[uint]int) {
		t.Helper()
		min, max := 1<<30, 0
		for i := 1; i <= 10; i++ {
			if counts[uint(i)] < min {
				min = counts[uint(i)]
			}
			if counts[uint(i)] > max {
				max = counts[uint(i)]
			}
		}
		if max-min > 1 {
			t.Errorf("%s 每 Tool 条数偏差 %d（%d~%d），应 ≤1：%v", label, max-min, min, max, counts)
		}
	}

	// 单语言单类型、每 Tool 10 条 → 每 Tool 恰 10 条。
	items, _ := PlanAIItems(tools, tools, []string{"zh"}, []string{"standard"}, 100)
	main, _ := mainCounts(items)
	for i := 1; i <= 10; i++ {
		if main[uint(i)] != 10 {
			t.Errorf("单语言单类型 Tool %d 应恰 10 条，得到 %d", i, main[uint(i)])
		}
	}

	// 多语言 4:4:2 × 七种类型、总 1000 条：语言分布准确，
	// 主调用与澄清意图的每 Tool 条数偏差均 ≤1。
	items, _ = PlanAIItemsWithWeights(tools, tools,
		[]string{"zh", "en", "mixed"}, map[string]int{"zh": 4, "en": 4, "mixed": 2},
		[]string{"standard", "colloquial", "concise", "boundary", "confusing", "clarification", "rejection"},
		1000)
	if len(items) != 1000 {
		t.Fatalf("规划 %d 条，期望 1000", len(items))
	}
	langCounts := map[string]int{}
	for _, item := range items {
		langCounts[item.Language]++
	}
	if langCounts["zh"] != 400 || langCounts["en"] != 400 || langCounts["mixed"] != 200 {
		t.Errorf("语言分布应为 400/400/200，得到 %v", langCounts)
	}
	main, intent := mainCounts(items)
	assertDeviation("主调用", main)
	assertDeviation("澄清意图", intent)
}
