package generation

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"tooldatasetstudio/internal/model"
	"tooldatasetstudio/internal/validation"
)

// 目标数量小于「Tool × 语言 × 类型」桶数时，候选池前段也应先覆盖全部 Tool，
// 而不是把前一半 Tool 的各种语言/类型生成完才轮到后面的 Tool。
func TestGenerateCoversAllToolsFirst(t *testing.T) {
	const toolCount = 84
	tools := make([]model.Tool, toolCount)
	for i := range tools {
		tools[i] = model.Tool{
			ID:          uint(i + 1),
			Name:        fmt.Sprintf("tool_%02d", i+1),
			Description: "test tool",
			SchemaJSON:  `{"type":"object","properties":{"enabled":{"type":"boolean"}},"required":["enabled"]}`,
		}
	}
	res := Generate(Request{
		Tools:       tools,
		Languages:   []string{"zh", "en", "mixed"},
		SampleTypes: []string{"standard", "colloquial", "concise", "boundary"},
	})
	if len(res.Candidates) < 420 {
		t.Fatalf("候选池太小: %d", len(res.Candidates))
	}
	seen := map[string]bool{}
	for _, c := range res.Candidates[:420] {
		seen[c.ToolName] = true
	}
	if len(seen) != toolCount {
		t.Fatalf("前 420 条只覆盖 %d 个 Tool，期望 %d 个", len(seen), toolCount)
	}
}

// 字符串取值必须尊重 pattern/minLength/maxLength 约束，
// 否则 connect_wifi/grant_permission/install_apk 等 Tool 的候选会整批校验失败。
func TestStringDomainRespectsConstraints(t *testing.T) {
	cases := []struct {
		name    string
		schema  map[string]any
		pattern string
		minLen  int
		maxLen  int
	}{
		{"bssid", map[string]any{"type": "string", "pattern": `^[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){5}$`},
			`^[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){5}$`, 0, 0},
		{"package_name", map[string]any{"type": "string", "pattern": `^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`},
			`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`, 0, 0},
		{"permission", map[string]any{"type": "string", "pattern": `^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`},
			`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`, 0, 0},
		{"passphrase", map[string]any{"type": "string", "minLength": float64(8), "maxLength": float64(63)},
			"", 8, 63},
		{"apk_id", map[string]any{"type": "string", "pattern": `^[a-z][a-z0-9_.-]{0,63}$`},
			`^[a-z][a-z0-9_.-]{0,63}$`, 0, 0},
		{"apk_path", map[string]any{"type": "string", "pattern": `^/[^\r\n]*\.apk$`, "minLength": float64(5)},
			`^/[^\r\n]*\.apk$`, 5, 0},
		// 通用参数名 + minLength：候选太短时应合规补足。
		{"code", map[string]any{"type": "string", "minLength": float64(12)}, "", 12, 0},
		// maxLength：候选太长时应截断到合规。
		{"ssid", map[string]any{"type": "string", "minLength": float64(1), "maxLength": float64(6)}, "", 1, 6},
	}
	for _, tc := range cases {
		p := paramInfo{Name: tc.name, ToolName: "test_tool", Schema: tc.schema}
		domain := stringDomain(p)
		if len(domain) == 0 {
			t.Fatalf("%s: 取值域为空", tc.name)
		}
		var re *regexp.Regexp
		if tc.pattern != "" {
			re = regexp.MustCompile(tc.pattern)
		}
		for _, v := range domain {
			s, ok := v.(string)
			if !ok {
				t.Fatalf("%s: 非字符串取值 %v", tc.name, v)
			}
			if re != nil && !re.MatchString(s) {
				t.Errorf("%s: 取值 %q 不符合 pattern %s", tc.name, s, tc.pattern)
			}
			if tc.minLen > 0 && len([]rune(s)) < tc.minLen {
				t.Errorf("%s: 取值 %q 短于 minLength %d", tc.name, s, tc.minLen)
			}
			if tc.maxLen > 0 && len([]rune(s)) > tc.maxLen {
				t.Errorf("%s: 取值 %q 长于 maxLength %d", tc.name, s, tc.maxLen)
			}
		}
	}
}

const connectWifiSchema = `{"type":"object","properties":{
	"ssid":{"type":"string","minLength":1,"maxLength":32},
	"security":{"type":"string","enum":["open","owe","wpa2","wpa3"]},
	"passphrase":{"type":"string","minLength":8,"maxLength":63},
	"hidden":{"type":"boolean"},"metered":{"type":"boolean"},
	"bssid":{"type":"string","pattern":"^[0-9A-Fa-f]{2}(:[0-9A-Fa-f]{2}){5}$"},
	"mac_randomization":{"type":"string","enum":["auto","none","persistent","non_persistent"]}
},"required":["ssid","security"]}`

const grantPermissionSchema = `{"type":"object","properties":{
	"package_name":{"type":"string","pattern":"^[A-Za-z][A-Za-z0-9_]*(\\.[A-Za-z][A-Za-z0-9_]*)+$"},
	"permission":{"type":"string","pattern":"^[A-Za-z][A-Za-z0-9_]*(\\.[A-Za-z][A-Za-z0-9_]*)+$"}
},"required":["package_name","permission"]}`

const installApkSchema = `{"type":"object","properties":{
	"apk_id":{"type":"string","pattern":"^[a-z][a-z0-9_.-]{0,63}$"},
	"apk_path":{"type":"string","pattern":"^/[^\\r\\n]*\\.apk$","minLength":5,"maxLength":1024}
},"oneOf":[{"required":["apk_id"]},{"required":["apk_path"]}]}`

// 带约束的真实 Tool 候选应全部通过 Schema 校验。
func TestConstrainedToolsGenerateValidCandidates(t *testing.T) {
	tools := []model.Tool{
		{ID: 1, Name: "connect_wifi", SchemaJSON: connectWifiSchema},
		{ID: 2, Name: "grant_permission", SchemaJSON: grantPermissionSchema},
		{ID: 3, Name: "install_apk", SchemaJSON: installApkSchema},
	}
	res := Generate(Request{
		Tools: tools, Languages: []string{"zh", "en", "mixed"},
		SampleTypes: []string{"standard", "colloquial", "concise", "boundary"},
	})
	if len(res.Candidates) == 0 {
		t.Fatal("无候选")
	}
	schemaByName := map[string]string{
		"connect_wifi": connectWifiSchema, "grant_permission": grantPermissionSchema,
		"install_apk": installApkSchema,
	}
	seenTools := map[string]int{}
	for _, c := range res.Candidates {
		seenTools[c.ToolName]++
		if errs := validation.ValidateArguments(schemaByName[c.ToolName], c.Arguments); len(errs) > 0 {
			t.Errorf("%s 候选校验失败: %v args=%v text=%q", c.ToolName, errs, c.Arguments, c.UserText)
		}
	}
	for name := range schemaByName {
		if seenTools[name] == 0 {
			t.Errorf("%s 无候选生成", name)
		}
	}
}

// oneOf required 分支：只填一个分支、两分支都要覆盖、绝不同时填。
func TestOneOfBranches(t *testing.T) {
	tool := model.Tool{ID: 1, Name: "install_apk", SchemaJSON: installApkSchema}
	res := Generate(Request{
		Tools: []model.Tool{tool}, Languages: []string{"en"},
		SampleTypes: []string{"standard"},
	})
	branches := map[string]int{}
	for _, c := range res.Candidates {
		_, hasID := c.Arguments["apk_id"]
		_, hasPath := c.Arguments["apk_path"]
		if hasID == hasPath {
			t.Fatalf("oneOf 候选必须恰好填一个分支: %v", c.Arguments)
		}
		if hasID {
			branches["apk_id"]++
		} else {
			branches["apk_path"]++
		}
	}
	if branches["apk_id"] == 0 || branches["apk_path"] == 0 {
		t.Fatalf("oneOf 两分支未都覆盖: %v", branches)
	}
}

// 话术必须带区分动词/对象：enable/disable、list scan results/list saved networks
// 不能退化成同文本。
func TestPhrasingDistinguishesTools(t *testing.T) {
	tools := []model.Tool{
		{ID: 1, Name: "enable_app", SchemaJSON: `{"type":"object","properties":{"package_or_component":{"type":"string"}},"required":["package_or_component"]}`},
		{ID: 2, Name: "disable_app", SchemaJSON: `{"type":"object","properties":{"package_or_component":{"type":"string"}},"required":["package_or_component"]}`},
		{ID: 3, Name: "list_wifi_scan_results", SchemaJSON: `{"type":"object","properties":{}}`},
		{ID: 4, Name: "list_saved_wifi_networks", SchemaJSON: `{"type":"object","properties":{}}`},
	}
	res := Generate(Request{
		Tools: tools, Languages: []string{"zh", "en"},
		SampleTypes: []string{"standard"},
	})
	textsByTool := map[string][]string{}
	for _, c := range res.Candidates {
		textsByTool[c.ToolName] = append(textsByTool[c.ToolName], c.UserText)
	}
	containsAny := func(texts []string, subs ...string) bool {
		for _, text := range texts {
			for _, sub := range subs {
				if strings.Contains(text, sub) {
					return true
				}
			}
		}
		return false
	}
	if !containsAny(textsByTool["enable_app"], "enable", "启用") {
		t.Errorf("enable_app 话术缺启用动词: %v", textsByTool["enable_app"])
	}
	if !containsAny(textsByTool["disable_app"], "disable", "禁用") {
		t.Errorf("disable_app 话术缺禁用动词: %v", textsByTool["disable_app"])
	}
	if !containsAny(textsByTool["list_wifi_scan_results"], "scan results", "扫描结果") {
		t.Errorf("list_wifi_scan_results 话术缺扫描结果对象: %v", textsByTool["list_wifi_scan_results"])
	}
	if !containsAny(textsByTool["list_saved_wifi_networks"], "saved", "已保存") {
		t.Errorf("list_saved_wifi_networks 话术缺已保存对象: %v", textsByTool["list_saved_wifi_networks"])
	}
	// 批内同文本不得映射到不同 Tool。
	owner := map[string]string{}
	for _, c := range res.Candidates {
		norm := validation.NormalizeText(c.UserText)
		if prev, ok := owner[norm]; ok && prev != c.ToolName {
			t.Errorf("同文本 %q 同时映射到 %s 与 %s", c.UserText, prev, c.ToolName)
		}
		owner[norm] = c.ToolName
	}
}

// 冲突预检：与已有样本同文本不同调用、批内同文本不同调用的候选应被跳过。
func TestConflictPrecheck(t *testing.T) {
	schema := `{"type":"object","properties":{"enabled":{"type":"boolean"}},"required":["enabled"]}`
	// 两个同名 Tool（模拟话术无法区分）产生同文本不同 Tool 名之外的冲突：
	// 这里用不同参数值制造同文本不同调用——自定义模板不带参数占位符。
	tools := []model.Tool{
		{ID: 1, Name: "set_wifi", SchemaJSON: schema},
		{ID: 2, Name: "set_bluetooth", SchemaJSON: schema},
	}
	res := Generate(Request{
		Tools: tools, Languages: []string{"zh"}, SampleTypes: []string{"standard"},
		CustomTemplates: []string{"打开开关"},
	})
	owner := map[string]string{}
	for _, c := range res.Candidates {
		norm := validation.NormalizeText(c.UserText)
		sig := c.ToolName + fmt.Sprint(c.Arguments)
		if prev, ok := owner[norm]; ok && prev != sig {
			t.Errorf("冲突候选未被预检跳过: %q -> %s vs %s", c.UserText, prev, sig)
		}
		owner[norm] = sig
	}
	if res.SkippedConflicts == 0 {
		t.Error("自定义模板同文本冲突应计入 SkippedConflicts")
	}

	// 与已有样本冲突：已有文本哈希与候选不同，候选应被跳过。
	first := Generate(Request{
		Tools: tools[:1], Languages: []string{"en"}, SampleTypes: []string{"standard"},
	})
	if len(first.Candidates) == 0 {
		t.Fatal("无候选")
	}
	c0 := first.Candidates[0]
	norm := validation.NormalizeText(c0.UserText)
	existing := map[string]map[string]bool{norm: {"some-other-hash": true}}
	second := Generate(Request{
		Tools: tools[:1], Languages: []string{"en"}, SampleTypes: []string{"standard"},
		ExistingTextHashes: existing,
	})
	for _, c := range second.Candidates {
		if validation.NormalizeText(c.UserText) == norm {
			t.Errorf("与已有样本冲突的候选未跳过: %q", c.UserText)
		}
	}
	if second.SkippedConflicts == 0 {
		t.Error("与已有样本冲突应计入 SkippedConflicts")
	}
}

// 小批量生成时 oneOf 两分支都应出现（各语言/类型桶轮转组合偏移）。
func TestOneOfBranchesInSmallBatch(t *testing.T) {
	tool := model.Tool{ID: 1, Name: "install_apk", SchemaJSON: installApkSchema}
	res := Generate(Request{
		Tools: []model.Tool{tool}, Languages: []string{"zh", "en", "mixed"},
		SampleTypes: []string{"standard", "colloquial", "concise", "boundary"},
	})
	branches := map[string]bool{}
	for _, c := range res.Candidates[:12] {
		if _, ok := c.Arguments["apk_id"]; ok {
			branches["apk_id"] = true
		}
		if _, ok := c.Arguments["apk_path"]; ok {
			branches["apk_path"] = true
		}
	}
	if !branches["apk_id"] || !branches["apk_path"] {
		t.Fatalf("前 12 条未覆盖 oneOf 两分支: %v", branches)
	}
}

// 「按每个 Tool」模式下候选池前缀须均衡：语言 4:4:2 且每 Tool 条数偏差 ≤1。
func TestGeneratePrefixPerToolBalance(t *testing.T) {
	const toolCount = 10
	tools := make([]model.Tool, toolCount)
	for i := range tools {
		tools[i] = model.Tool{
			ID:          uint(i + 1),
			Name:        fmt.Sprintf("tool_%02d", i+1),
			Description: "test tool",
			SchemaJSON:  `{"type":"object","properties":{"enabled":{"type":"boolean"},"level":{"type":"integer","minimum":0,"maximum":100}},"required":["enabled"]}`,
		}
	}
	res := Generate(Request{
		Tools:           tools,
		Languages:       []string{"zh", "en", "mixed"},
		LanguageWeights: map[string]int{"zh": 4, "en": 4, "mixed": 2},
		SampleTypes:     []string{"standard", "colloquial", "concise", "boundary"},
	})
	if len(res.Candidates) < 100 {
		t.Fatalf("候选池太小: %d", len(res.Candidates))
	}
	langCounts := map[string]int{}
	toolCounts := map[string]int{}
	for _, c := range res.Candidates[:100] {
		langCounts[c.Language]++
		toolCounts[c.ToolName]++
	}
	if langCounts["zh"] != 40 || langCounts["en"] != 40 || langCounts["mixed"] != 20 {
		t.Errorf("前 100 条语言分布应为 40/40/20，得到 %v", langCounts)
	}
	min, max := 1<<30, 0
	for _, tool := range tools {
		if toolCounts[tool.Name] < min {
			min = toolCounts[tool.Name]
		}
		if toolCounts[tool.Name] > max {
			max = toolCounts[tool.Name]
		}
	}
	if max-min > 1 {
		t.Errorf("前 100 条每 Tool 条数偏差 %d（%d~%d），应 ≤1：%v", max-min, min, max, toolCounts)
	}
}
