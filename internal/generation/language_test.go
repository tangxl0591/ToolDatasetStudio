package generation

import (
	"strings"
	"testing"

	"tooldatasetstudio/internal/model"
)

func TestAllocateLanguageCounts(t *testing.T) {
	langs := []string{"zh", "en", "mixed"}
	got := AllocateLanguageCounts(langs, map[string]int{"zh": 4, "en": 4, "mixed": 2}, 100)
	if got["zh"] != 40 || got["en"] != 40 || got["mixed"] != 20 {
		t.Errorf("4:4:2 目标100 应为 40/40/20，得到 %v", got)
	}
	// 不传 weights 用默认 4:4:2。
	got = AllocateLanguageCounts(langs, nil, 100)
	if got["zh"] != 40 || got["en"] != 40 || got["mixed"] != 20 {
		t.Errorf("默认权重应为 40/40/20，得到 %v", got)
	}
	// 单语言全量。
	got = AllocateLanguageCounts([]string{"en"}, nil, 37)
	if got["en"] != 37 {
		t.Errorf("单语言应全量，得到 %v", got)
	}
	// 未勾选语言不参与：zh+mixed 默认 4:2。
	got = AllocateLanguageCounts([]string{"zh", "mixed"}, nil, 60)
	if got["zh"] != 40 || got["mixed"] != 20 {
		t.Errorf("zh:mixed 应为 40/20，得到 %v", got)
	}
	// 小目标：每种正权重语言至少 1 条。
	got = AllocateLanguageCounts(langs, nil, 3)
	if got["zh"] < 1 || got["en"] < 1 || got["mixed"] < 1 {
		t.Errorf("目标3 每种语言至少1条，得到 %v", got)
	}
	// 权重 0 不分。
	got = AllocateLanguageCounts(langs, map[string]int{"zh": 1, "en": 1, "mixed": 0}, 10)
	if got["mixed"] != 0 || got["zh"]+got["en"] != 10 {
		t.Errorf("mixed 权重0 应为0，得到 %v", got)
	}
	// 最大余数凑整：总数恒等于目标。
	for target := 1; target <= 50; target++ {
		got = AllocateLanguageCounts(langs, nil, target)
		if got["zh"]+got["en"]+got["mixed"] != target {
			t.Fatalf("目标%d 分配总数不对：%v", target, got)
		}
	}
}

func TestMatchesLanguage(t *testing.T) {
	cases := []struct {
		text string
		lang string
		args map[string]any
		want bool
	}{
		{"请打开 Wi-Fi", "zh", nil, true},
		{"把亮度调到80", "zh", nil, true},
		{"请打开 com.example.app 这个应用", "zh", map[string]any{"package_name": "com.example.app"}, true},
		{"帮我连一下 OfficeWiFi", "zh", map[string]any{"ssid": "OfficeWiFi"}, true},
		{"Please turn on Wi-Fi", "zh", nil, false},
		{"Set the brightness to 80", "zh", nil, false},
		{"Please turn on Wi-Fi", "en", nil, true},
		{"Connect to OfficeWiFi please", "en", map[string]any{"ssid": "OfficeWiFi"}, true},
		{"请打开 Wi-Fi", "en", nil, false},
		{"把 Wi-Fi 打开一下", "mixed", nil, true},
		{"帮我 open 一下设置 app", "mixed", nil, true},
		{"请打开无线网络", "mixed", nil, false},
		{"Please turn on Wi-Fi", "mixed", nil, false},
	}
	for _, c := range cases {
		if got := MatchesLanguage(c.text, c.lang, c.args); got != c.want {
			t.Errorf("MatchesLanguage(%q,%s)=%v，期望 %v", c.text, c.lang, got, c.want)
		}
	}
}

func TestPlanAIItemsLanguageRatioAndBatching(t *testing.T) {
	tools := []model.Tool{
		{ID: 1, Name: "set_wifi", Category: "Wi-Fi", Description: "开关 Wi-Fi",
			SchemaJSON: `{"type":"object","properties":{"enabled":{"type":"boolean"}},"required":["enabled"]}`},
		{ID: 2, Name: "set_brightness", Category: "Display", Description: "设置亮度",
			SchemaJSON: `{"type":"object","properties":{"level":{"type":"integer"}},"required":["level"]}`},
	}
	items, _ := PlanAIItemsWithWeights(tools, tools,
		[]string{"zh", "en", "mixed"}, map[string]int{"zh": 4, "en": 4, "mixed": 2},
		[]string{AITypeStandard, AITypeColloquial}, 100)
	counts := map[string]int{}
	for _, item := range items {
		counts[item.Language]++
	}
	if counts["zh"] != 40 || counts["en"] != 40 || counts["mixed"] != 20 {
		t.Errorf("AI 规划应为 40/40/20，得到 %v（共%d）", counts, len(items))
	}
	batches := GroupAIItemsByLanguage(items, 10)
	for i, batch := range batches {
		for _, item := range batch {
			if item.Language != batch[0].Language {
				t.Fatalf("第%d批语言混杂：%s 与 %s", i, batch[0].Language, item.Language)
			}
		}
		if len(batch) > 10 {
			t.Fatalf("第%d批超过10条：%d", i, len(batch))
		}
	}
	// 整批同语言时 system prompt 明确整批语言要求。
	system, _ := BuildAIPrompt(batches[0])
	if !strings.Contains(system, "本批全部用简体中文写") {
		t.Errorf("中文批 system 应强调整批中文，得到：%s", system)
	}
}

func TestTemplateLanguageRatio(t *testing.T) {
	tools := []model.Tool{
		{ID: 1, Name: "set_wifi", Category: "Wi-Fi", Description: "开关 Wi-Fi",
			SchemaJSON: `{"type":"object","properties":{"enabled":{"type":"boolean"}},"required":["enabled"]}`},
		{ID: 2, Name: "set_brightness", Category: "Display", Description: "设置亮度",
			SchemaJSON: `{"type":"object","properties":{"level":{"type":"integer","minimum":0,"maximum":100}},"required":["level"]}`},
		{ID: 3, Name: "set_volume", Category: "Sound", Description: "设置音量",
			SchemaJSON: `{"type":"object","properties":{"level":{"type":"integer","minimum":0,"maximum":15}},"required":["level"]}`},
	}
	result := Generate(Request{
		Tools: tools, Languages: []string{"zh", "en", "mixed"},
		LanguageWeights: map[string]int{"zh": 4, "en": 4, "mixed": 2},
		SampleTypes:     []string{"standard", "colloquial", "concise", "boundary"},
	})
	if len(result.Candidates) < 100 {
		t.Fatalf("候选池不足100：%d", len(result.Candidates))
	}
	counts := map[string]int{}
	for _, c := range result.Candidates[:100] {
		counts[c.Language]++
	}
	// 前缀占比接近 4:4:2（允许 ±2 偏差）。
	if counts["zh"] < 38 || counts["zh"] > 42 || counts["en"] < 38 || counts["en"] > 42 ||
		counts["mixed"] < 18 || counts["mixed"] > 22 {
		t.Errorf("模板前100条语言分布应接近 40/40/20，得到 %v", counts)
	}
}
