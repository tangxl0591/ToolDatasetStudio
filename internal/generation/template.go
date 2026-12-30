// Package generation 提供无需 API Key 的模板样本生成。
// 策略：先系统化枚举目标 Tool 与参数取值组合，再套用句式生成用户表达，
// 因此调用标签（Tool + 参数）由系统掌握，不依赖模型猜测。
package generation

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"tooldatasetstudio/internal/model"
	"tooldatasetstudio/internal/validation"
)

// Candidate 是一条待落库的生成候选样本。
type Candidate struct {
	ToolID        *uint
	ToolName      string
	UserText      string
	Arguments     map[string]any
	AssistantText string
	Language      string
	SampleType    string
}

// Request 是模板生成请求。
type Request struct {
	Tools           []model.Tool
	Languages       []string
	LanguageWeights map[string]int
	SampleTypes     []string
	CustomTemplates []string
	// ExistingTextHashes 是库中已有样本的「规范化用户文本 → 样本哈希集合」，
	// 用于冲突预检：同文本映射到不同目标调用的候选直接跳过、不入库。
	ExistingTextHashes map[string]map[string]bool
}

// Result 是生成结果：按工具/语言/类型均衡轮转排序的候选池。
type Result struct {
	Candidates     []Candidate
	Capacity       int
	TemplateErrors []string
	// SkippedConflicts 是冲突预检跳过的候选数（同文本不同目标调用，
	// 含与已有样本冲突与批内冲突），这些候选不进入候选池。
	SkippedConflicts int
}

const maxPoolSize = 30000

// Generate 生成候选池。候选已按规范化哈希去重；
// 调用方再与库中已有样本去重并截取目标数量。
func Generate(req Request) Result {
	buckets := map[string][]Candidate{}
	var bucketKeys []string
	add := func(key string, c Candidate) {
		if _, ok := buckets[key]; !ok {
			bucketKeys = append(bucketKeys, key)
		}
		buckets[key] = append(buckets[key], c)
	}

	var templateErrors []string
	seenTemplateErr := map[string]bool{}

	for _, sampleType := range req.SampleTypes {
		if sampleType == "negative" {
			for _, lang := range req.Languages {
				for _, c := range negativeCandidates(lang) {
					add("negative|"+lang, c)
				}
			}
			continue
		}
		for i := range req.Tools {
			tool := &req.Tools[i]
			for _, lang := range req.Languages {
				cands := toolCandidates(tool, lang, sampleType)
				// 桶键以类型|语言在前、补零 Tool ID 在后：排序后轮转的第一圈
				// 先覆盖全部 Tool，再换语言/类型。目标数量小于桶数时（如 84 个
				// Tool × 3 语言 × 4 类型、只生成 420 条）也不会只生成前一半 Tool。
				key := fmt.Sprintf("%s|%s|tool%06d", sampleType, lang, tool.ID)
				for _, c := range cands {
					add(key, c)
				}
			}
		}
	}

	// 自定义模板：与内置模板一起参与轮转，语言按模板文本自动判断。
	if len(req.CustomTemplates) > 0 {
		customType := "standard"
		for _, t := range req.SampleTypes {
			if t != "negative" {
				customType = t
				break
			}
		}
		for i := range req.Tools {
			tool := &req.Tools[i]
			cands, errs := customCandidates(tool, req.CustomTemplates, customType)
			for _, e := range errs {
				if !seenTemplateErr[e] {
					seenTemplateErr[e] = true
					templateErrors = append(templateErrors, e)
				}
			}
			for _, c := range cands {
				add(fmt.Sprintf("custom|%s|tool%06d", c.Language, tool.ID), c)
			}
		}
	}

	sort.Strings(bucketKeys)
	pool := roundRobin(buckets, bucketKeys)

	// 池内去重 + 冲突预检：同一规范化文本只能映射到一个目标调用。
	// 与已有样本或批内先行候选同文本不同调用的候选直接跳过（计入
	// SkippedConflicts），不入库让用户在审核页处理；话术已尽量带区分
	// 动词/对象，仍冲突的通常是自定义模板过泛或 Tool 本身同名近义。
	seen := map[string]bool{}
	seenTextHash := map[string]string{}
	skippedConflicts := 0
	unique := pool[:0]
	for _, c := range pool {
		normText := validation.NormalizeText(c.UserText)
		h := validation.SampleHash(normText, c.ToolName, c.Arguments, c.AssistantText)
		if seen[h] {
			continue
		}
		if existing, ok := req.ExistingTextHashes[normText]; ok && !existing[h] {
			skippedConflicts++
			continue
		}
		if prevHash, ok := seenTextHash[normText]; ok && prevHash != h {
			skippedConflicts++
			continue
		}
		seen[h] = true
		seenTextHash[normText] = h
		unique = append(unique, c)
		if len(unique) >= maxPoolSize {
			break
		}
	}
	unique = orderCandidatesBalanced(unique, req.Languages, req.LanguageWeights)
	return Result{
		Candidates: unique, Capacity: len(unique),
		TemplateErrors: templateErrors, SkippedConflicts: skippedConflicts,
	}
}

func roundRobin(buckets map[string][]Candidate, keys []string) []Candidate {
	var out []Candidate
	for i := 0; ; i++ {
		added := false
		for _, k := range keys {
			if i < len(buckets[k]) {
				out = append(out, buckets[k][i])
				added = true
			}
		}
		if !added {
			return out
		}
	}
}

// orderCandidatesBalanced 重排候选池，使任意前缀同时接近三重均衡：
// 语言按权重比例（默认中文:英文:中英混合=4:4:2）、每 Tool 条数均衡、
// 类型尽量轮转。调用方截取目标数量（尤其「按每个 Tool」模式）即得
// 均衡分布；某语言/Tool 候选耗尽后由其余候选补齐。
// 负样本不绑 Tool，按独立一类参与轮转，占比与此前一致（约每轮一条）。
func orderCandidatesBalanced(candidates []Candidate, languages []string, weights map[string]int) []Candidate {
	if len(candidates) == 0 {
		return candidates
	}
	_, resolved, err := ResolveLanguageWeights(languages, weights)
	if err != nil {
		resolved = map[string]int{}
	}
	weightOf := func(lang string) int {
		if w, ok := resolved[lang]; ok {
			return w
		}
		// 自定义模板自动判定的语言未在选择内时按默认权重参与。
		if w, ok := DefaultLanguageWeights[lang]; ok {
			return w
		}
		return 1
	}

	// 按 语言|类型|Tool 分桶，桶内保持原顺序。
	type bucket struct {
		lang, sampleType, toolName string
		queue                      []Candidate
		cursor                     int
		picked                     int
		lastSeq                    int
	}
	bucketsByLang := map[string][]*bucket{}
	bucketByKey := map[string]*bucket{}
	var present []string
	for _, c := range candidates {
		key := c.Language + "|" + c.SampleType + "|" + c.ToolName
		b, ok := bucketByKey[key]
		if !ok {
			b = &bucket{lang: c.Language, sampleType: c.SampleType, toolName: c.ToolName}
			bucketByKey[key] = b
			if _, seen := bucketsByLang[c.Language]; !seen {
				present = append(present, c.Language)
			}
			bucketsByLang[c.Language] = append(bucketsByLang[c.Language], b)
		}
		b.queue = append(b.queue, c)
	}
	// 固定语言顺序保证可复现：zh/en/mixed 在前，其余按出现顺序。
	sort.SliceStable(present, func(i, j int) bool {
		oi, oj := 3, 3
		for idx, lang := range languageOrder {
			if present[i] == lang {
				oi = idx
			}
			if present[j] == lang {
				oj = idx
			}
		}
		return oi < oj
	})
	for _, lang := range present {
		bs := bucketsByLang[lang]
		sort.SliceStable(bs, func(i, j int) bool {
			if bs[i].toolName != bs[j].toolName {
				return bs[i].toolName < bs[j].toolName
			}
			return bs[i].sampleType < bs[j].sampleType
		})
	}
	totalWeight := 0
	remainingByLang := map[string]int{}
	for _, lang := range present {
		totalWeight += weightOf(lang)
		for _, b := range bucketsByLang[lang] {
			remainingByLang[lang] += len(b.queue)
		}
	}

	toolCount := map[string]int{}     // 全局每 Tool 已选数（负样本 toolName 为空，独立计数）
	typeLangCount := map[string]int{} // 语言|类型 已选数
	emittedByLang := map[string]int{}
	out := make([]Candidate, 0, len(candidates))
	seq := 0
	for len(out) < len(candidates) {
		// 先按语言权重挑语言（赤字最大者优先，任意前缀占比接近比例）。
		bestLang := ""
		bestDeficit := math.Inf(-1)
		for _, lang := range present {
			if remainingByLang[lang] == 0 || weightOf(lang) == 0 || totalWeight == 0 {
				continue
			}
			deficit := float64(weightOf(lang))/float64(totalWeight)*float64(len(out)+1) - float64(emittedByLang[lang])
			if deficit > bestDeficit {
				bestDeficit = deficit
				bestLang = lang
			}
		}
		if bestLang == "" {
			// 剩余候选语言权重全为 0：按原语言顺序排到最后。
			for _, lang := range present {
				if remainingByLang[lang] > 0 {
					bestLang = lang
					break
				}
			}
		}
		// 语言内挑桶：每 Tool 条数最少优先，其次该类型在该语言下最少，
		// 再其次本桶已选最少、最久未选。
		var best *bucket
		for _, b := range bucketsByLang[bestLang] {
			if b.cursor >= len(b.queue) {
				continue
			}
			if best == nil {
				best = b
				continue
			}
			switch {
			case toolCount[b.toolName] != toolCount[best.toolName]:
				if toolCount[b.toolName] < toolCount[best.toolName] {
					best = b
				}
			case typeLangCount[b.lang+"|"+b.sampleType] != typeLangCount[best.lang+"|"+best.sampleType]:
				if typeLangCount[b.lang+"|"+b.sampleType] < typeLangCount[best.lang+"|"+best.sampleType] {
					best = b
				}
			case b.picked != best.picked:
				if b.picked < best.picked {
					best = b
				}
			case b.lastSeq < best.lastSeq:
				best = b
			}
		}
		if best == nil {
			break // 不应发生：语言仍有剩余却无可用桶
		}
		seq++
		out = append(out, best.queue[best.cursor])
		best.cursor++
		best.picked++
		best.lastSeq = seq
		toolCount[best.toolName]++
		typeLangCount[best.lang+"|"+best.sampleType]++
		emittedByLang[bestLang]++
		remainingByLang[bestLang]--
	}
	return out
}

// ---- Tool 参数解析与取值域 ----

type paramInfo struct {
	Name     string
	ToolName string // 所属 Tool 名，用于按场景选假值（如 press_key 的 key）
	Schema   map[string]any
	Required bool
	Domain   []any // nil 表示可选参数的「省略」哨兵由 omit 标记区分
	HasOmit  bool
}

var omitSentinel = &struct{ omit bool }{true}

// branchGroup 是顶层 oneOf/anyOf 中「required 分支」型约束：
// 每个分支只声明 required 参数（如 install_apk 的 apk_id / apk_path 二选一）。
// 生成时只填被选分支的 required 参数，不填其他分支的专有参数，
// 避免两个分支同时满足导致 oneOf 校验失败。
type branchGroup struct {
	branches [][]string
}

// parseToolSchema 解析 Tool 的参数定义与 oneOf/anyOf required 分支组。
func parseToolSchema(tool *model.Tool) ([]paramInfo, []branchGroup) {
	var schema map[string]any
	dec := json.NewDecoder(strings.NewReader(tool.SchemaJSON))
	dec.UseNumber()
	if err := dec.Decode(&schema); err != nil {
		return nil, nil
	}
	props, _ := schema["properties"].(map[string]any)
	required := map[string]bool{}
	if reqList, ok := schema["required"].([]any); ok {
		for _, r := range reqList {
			if name, ok := r.(string); ok {
				required[name] = true
			}
		}
	}
	names := make([]string, 0, len(props))
	for name := range props {
		names = append(names, name)
	}
	sort.Strings(names)
	params := make([]paramInfo, 0, len(names))
	for _, name := range names {
		sub, _ := props[name].(map[string]any)
		if sub == nil {
			sub = map[string]any{}
		}
		p := paramInfo{Name: name, ToolName: tool.Name, Schema: sub, Required: required[name]}
		p.Domain = domainFor(p)
		if !p.Required {
			p.HasOmit = true
		}
		params = append(params, p)
	}
	return params, parseBranchGroups(schema, props, required)
}

// parseBranchGroups 提取可处理的 oneOf/anyOf 分支组。
// 只处理分支仅含 required（及 type/title/description）的简单形态；
// 分支带其他约束（如 properties、not）时整组放弃，保持原有生成行为，
// 校验失败如实报告，不硬凑。
func parseBranchGroups(schema, props map[string]any, topRequired map[string]bool) []branchGroup {
	var groups []branchGroup
	for _, key := range []string{"oneOf", "anyOf"} {
		rawList, ok := schema[key].([]any)
		if !ok || len(rawList) == 0 {
			continue
		}
		group := branchGroup{}
		usable := true
		for _, raw := range rawList {
			branch, ok := raw.(map[string]any)
			if !ok {
				usable = false
				break
			}
			for k := range branch {
				if k != "required" && k != "type" && k != "title" && k != "description" {
					usable = false
					break
				}
			}
			if !usable {
				break
			}
			reqList, ok := branch["required"].([]any)
			if !ok || len(reqList) == 0 {
				usable = false
				break
			}
			var names []string
			fillable := true
			for _, r := range reqList {
				name, ok := r.(string)
				if !ok {
					fillable = false
					break
				}
				if _, exists := props[name]; !exists && !topRequired[name] {
					// 分支要求未定义的参数，模板生成无从填值，该分支不可选。
					fillable = false
					break
				}
				names = append(names, name)
			}
			if fillable {
				group.branches = append(group.branches, names)
			}
		}
		if usable && len(group.branches) > 0 {
			groups = append(groups, group)
		}
	}
	return groups
}

func schemaNumber(schema map[string]any, key string) (float64, bool) {
	v, ok := schema[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	}
	return 0, false
}

func domainFor(p paramInfo) []any {
	schema := p.Schema
	if enumVals, ok := schema["enum"].([]any); ok && len(enumVals) > 0 {
		return append([]any(nil), enumVals...)
	}
	if def, ok := schema["default"]; ok {
		// 有默认值时仍补充同类型常见值，保证表达多样性。
		// 字符串默认值先按 pattern/长度约束修正，避免默认值本身不合规。
		if s, isStr := def.(string); isStr {
			if fixed := constrainStrings(p, []string{s}); len(fixed) > 0 {
				def = fixed[0]
			}
		}
		rest := domainByType(p)
		out := []any{def}
		for _, v := range rest {
			if fmt.Sprint(v) != fmt.Sprint(def) {
				out = append(out, v)
			}
		}
		return out
	}
	return domainByType(p)
}

func domainByType(p paramInfo) []any {
	schema := p.Schema
	typ, _ := schema["type"].(string)
	switch typ {
	case "boolean":
		return []any{true, false}
	case "integer", "number":
		return numericDomain(p, typ == "integer")
	case "string":
		return stringDomain(p)
	case "array":
		itemSchema, _ := schema["items"].(map[string]any)
		if itemSchema != nil {
			item := paramInfo{Name: p.Name, ToolName: p.ToolName, Schema: itemSchema}
			if vals := domainFor(item); len(vals) > 0 {
				out := []any{[]any{}, []any{vals[0]}}
				if len(vals) > 1 {
					out = append(out, []any{vals[0], vals[1]})
				}
				return out
			}
		}
		return []any{[]any{}}
	case "object":
		// 自由键值对象（如 content_update.values）不能全是空对象，
		// 否则模型学到的是永远输出 {}。给出几组语义合理的键值对轮换。
		if props, ok := schema["properties"].(map[string]any); ok && len(props) > 0 {
			obj := map[string]any{}
			for name, raw := range props {
				if sub, ok := raw.(map[string]any); ok {
					if vals := domainFor(paramInfo{Name: name, ToolName: p.ToolName, Schema: sub}); len(vals) > 0 {
						obj[name] = vals[0]
					}
				}
			}
			if len(obj) > 0 {
				return []any{obj}
			}
		}
		return []any{
			map[string]any{"status": json.Number("1")},
			map[string]any{"name": "warehouse_item", "quantity": json.Number("10")},
			map[string]any{"enabled": true},
			map[string]any{"remark": "checked", "count": json.Number("3")},
		}
	default:
		if examples, ok := schema["examples"].([]any); ok && len(examples) > 0 {
			return examples
		}
		// 无 type 时按字符串假值池取值并尊重 pattern/长度约束。
		return constrainStrings(p, stringPool(p))
	}
}

func numericDomain(p paramInfo, integer bool) []any {
	minV, hasMin := schemaNumber(p.Schema, "minimum")
	maxV, hasMax := schemaNumber(p.Schema, "maximum")
	if exMin, ok := schemaNumber(p.Schema, "exclusiveMinimum"); ok {
		minV, hasMin = exMin+stepOf(integer), true
	}
	if exMax, ok := schemaNumber(p.Schema, "exclusiveMaximum"); ok {
		maxV, hasMax = exMax-stepOf(integer), true
	}
	name := strings.ToLower(p.Name)
	var candidates []float64
	switch {
	case hasMin && hasMax:
		mid := (minV + maxV) / 2
		candidates = []float64{minV, maxV, mid, minV + stepOf(integer), maxV - stepOf(integer),
			minV + (maxV-minV)*0.25, minV + (maxV-minV)*0.75}
	case hasMin:
		candidates = []float64{minV, minV + 1, minV + 5, minV + 10, minV + 50}
	case hasMax:
		candidates = []float64{maxV, maxV - 1, maxV / 2, 0}
	case strings.Contains(name, "percent") || strings.Contains(name, "brightness") ||
		strings.Contains(name, "volume") || strings.Contains(name, "level"):
		candidates = []float64{0, 25, 50, 75, 100}
	case strings.Contains(name, "timeout") || strings.Contains(name, "second") ||
		strings.Contains(name, "duration") || strings.Contains(name, "delay"):
		candidates = []float64{1, 5, 10, 30, 60}
	case strings.Contains(name, "count") || strings.Contains(name, "times"):
		candidates = []float64{1, 2, 3, 5, 10}
	default:
		candidates = []float64{0, 1, 5, 10, 100}
	}
	seen := map[string]bool{}
	var out []any
	for _, v := range candidates {
		if hasMin && v < minV {
			continue
		}
		if hasMax && v > maxV {
			continue
		}
		if integer {
			iv := int64(math.Round(v))
			key := strconv.FormatInt(iv, 10)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, json.Number(key))
		} else {
			rv := math.Round(v*100) / 100
			key := strconv.FormatFloat(rv, 'f', -1, 64)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, json.Number(key))
		}
	}
	if len(out) == 0 {
		out = []any{json.Number("0")}
	}
	return out
}

func stepOf(integer bool) float64 {
	if integer {
		return 1
	}
	return 0.1
}

func stringDomain(p paramInfo) []any {
	if examples, ok := p.Schema["examples"].([]any); ok && len(examples) > 0 {
		// examples 也要过 pattern/长度约束；全部不合规时退回假值池。
		var strs []string
		allStr := true
		for _, e := range examples {
			s, ok := e.(string)
			if !ok {
				allStr = false
				break
			}
			strs = append(strs, s)
		}
		if allStr {
			if fixed := constrainStrings(p, strs); len(fixed) > 0 {
				return fixed
			}
		} else {
			return examples
		}
	}
	return constrainStrings(p, stringPool(p))
}

// nameTokens 把参数名拆成小写词元，避免子串误判（如 hidden 含 id、description 含 ip）。
func nameTokens(name string) map[string]bool {
	tokens := map[string]bool{}
	for _, tok := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		tokens[tok] = true
	}
	return tokens
}

// stringPool 按参数名（及所属 Tool）给出语义合理的假值池。
// 全部为虚构值：包名用 example 域、密码为占位假密码、MAC/路径均为示例。
func stringPool(p paramInfo) []string {
	name := strings.ToLower(p.Name)
	tok := nameTokens(p.Name)
	tool := strings.ToLower(p.ToolName)
	switch {
	case tok["bssid"] || (tok["mac"] && !strings.Contains(name, "random")):
		return []string{"AA:BB:CC:DD:EE:FF", "02:1A:2B:3C:4D:5E", "5C:3C:27:8A:19:F0", "8C:3B:AD:12:34:56", "F4:92:BF:0A:1B:2C", "00:1E:58:9A:BC:DE", "3C:7A:9F:44:55:66", "D8:07:B6:77:88:99"}
	case tok["passphrase"] || tok["password"] || tok["passwd"] || tok["secret"]:
		return []string{"password123", "WifiPass2024", "warehouse888", "Pda@2024wifi", "StoreNet#2025", "scanner@123", "OfficePass88", "wh2026pass"}
	case tok["pin"]:
		return []string{"123456", "888888", "202401"}
	case tok["permission"]:
		return []string{"android.permission.CAMERA", "android.permission.ACCESS_FINE_LOCATION",
			"android.permission.WRITE_EXTERNAL_STORAGE", "android.permission.BLUETOOTH_CONNECT",
			"android.permission.RECORD_AUDIO", "android.permission.READ_EXTERNAL_STORAGE",
			"android.permission.ACCESS_COARSE_LOCATION", "android.permission.POST_NOTIFICATIONS"}
	case name == "package_or_component":
		return []string{"com.example.app", "com.newland.pda", "org.example.scanner", "com.example.warehouse",
			"com.example.app/com.example.app.MainActivity", "com.newland.pda/com.newland.pda.HomeActivity",
			"org.example.scanner/org.example.scanner.ScanService", "com.example.inventory"}
	case tok["package"]:
		return []string{"com.example.app", "com.newland.pda", "org.example.scanner", "com.example.warehouse", "com.example.inventory", "com.example.logistics", "org.example.pos", "com.example.stock"}
	case tok["component"]:
		return []string{"com.example.app/com.example.app.MainActivity",
			"com.newland.pda/com.newland.pda.HomeActivity",
			"org.example.scanner/org.example.scanner.ScanService",
			"com.example.warehouse/com.example.warehouse.SyncService",
			"com.example.inventory/com.example.inventory.MainActivity",
			"org.example.pos/org.example.pos.PayActivity"}
	case tok["apk"] && tok["path"]:
		return []string{"/sdcard/Download/app.apk", "/sdcard/Download/pda-update.apk",
			"/data/local/tmp/update.apk", "/sdcard/Download/scanner_v3.apk",
			"/sdcard/Download/warehouse-2.1.apk", "/data/local/tmp/patch_2026.apk"}
	case tok["apk"]:
		return []string{"app_update_01", "pda_scanner_v2", "warehouse_app", "inventory_v3", "pos_client", "logistics_tool", "stock_checker", "delivery_app"}
	case tok["path"] || tok["file"] || tok["dir"] || tok["directory"] || tok["folder"]:
		switch {
		case strings.Contains(tool, "screenshot"):
			return []string{"/sdcard/Pictures/screenshot.png", "/sdcard/Download/screen.png", "/sdcard/Pictures/capture_01.png", "/sdcard/Download/shot_2026.png"}
		case strings.Contains(tool, "record"):
			return []string{"/sdcard/Movies/screen_record.mp4", "/sdcard/Download/record.mp4", "/sdcard/Movies/record_01.mp4", "/sdcard/Download/capture.mp4"}
		default:
			return []string{"/sdcard/Download/export.json", "/sdcard/Download/data.txt",
				"/data/local/tmp/file.bin", "/sdcard/Download/report.csv",
				"/sdcard/Documents/inventory.xlsx", "/data/local/tmp/backup.zip"}
		}
	case tok["uri"]:
		return []string{"content://com.example.provider/items",
			"content://settings/system", "content://com.newland.pda/records",
			"content://com.example.warehouse/stock", "content://settings/global",
			"content://org.example.scanner/history"}
	case tok["url"]:
		return []string{"https://example.com/api", "https://example.com/download/update.json", "https://example.org/sync", "https://example.net/config.json"}
	case tok["ip"]:
		return []string{"192.168.1.100", "10.0.0.8", "172.16.0.20", "192.168.0.50", "10.10.1.25", "172.20.0.9"}
	case tok["ssid"] || (tok["network"] && tok["name"]) || tok["wifi"]:
		return []string{"OfficeWiFi", "HomeWiFi", "Warehouse-5G", "StoreNet", "PDA-Net", "LogisticsWiFi", "Factory-2.4G", "GuestWiFi", "仓库网络", "门店WiFi"}
	case tok["user"] && tok["name"], name == "username":
		return []string{"operator01", "picker02", "warehouse_user", "cashier03", "manager01", "inspector02", "driver05", "clerk01"}
	case tok["key"]:
		switch {
		case strings.Contains(tool, "media"):
			return []string{"play_pause", "next", "previous", "stop"}
		case strings.Contains(tool, "raw_setting") || strings.Contains(tool, "setting"):
			return []string{"screen_brightness", "wifi_on", "bluetooth_on", "stay_on_while_plugged_in", "screen_off_timeout", "auto_time", "volume_ring", "airplane_mode_on"}
		default: // press_key 等按键类
			return []string{"HOME", "BACK", "RECENT", "VOLUME_UP", "VOLUME_DOWN", "POWER"}
		}
	case tok["property"]:
		return []string{"persist.sys.timezone", "ro.product.model", "persist.vendor.scanner.mode", "persist.sys.locale", "ro.build.version.release", "persist.vendor.wifi.mode"}
	case tok["operation"]:
		return []string{"android:camera", "android:record_audio", "android:fine_location", "android:coarse_location", "android:write_external_storage", "android:bluetooth_connect"}
	case tok["message"]:
		switch {
		case strings.Contains(tool, "clarification"):
			return []string{"请补充缺失的信息，例如目标应用或参数值。", "该请求存在歧义，请确认具体要执行的操作。"}
		case strings.Contains(tool, "reject"):
			return []string{"抱歉，该请求不受支持。", "抱歉，当前设备无法执行该操作。"}
		default:
			return []string{"操作已完成。", "请确认后重试。"}
		}
	case tok["where"]:
		return []string{"_id = 1", "name LIKE ?", "status = 0", "quantity > 10", "updated_at > 0", "category = ?"}
	case tok["projection"]:
		return []string{"name,size", "_id,name", "name,modified_date", "_id,name,quantity", "name,category", "_id,status"}
	case tok["device"] || tok["serial"]:
		return []string{"PDA-001", "PDA-002", "PDA-108", "TERM-205", "DEV-3301"}
	case tok["id"]:
		// 字符串型 ID 多为小写标识（apk_id/intent_id/service_id 等），
		// 不能用 PDA-001 这类大写带连字符的值，会违反小写 pattern。
		switch {
		case strings.Contains(name, "intent"):
			return []string{"intent_open_settings", "intent_scan_barcode", "intent_sync_data", "intent_print_label", "intent_check_stock", "intent_upload_log"}
		case strings.Contains(name, "service"):
			return []string{"service_sync", "service_scanner", "service_upload", "service_print", "service_backup", "service_monitor"}
		default:
			return []string{"item_001", "record_2024_01", "task_alpha", "order_8821", "batch_2026", "task_beta"}
		}
	case tok["mode"]:
		return []string{"auto", "manual"}
	case tok["name"]:
		return []string{"device-01", "scanner-01", "pda-warehouse-3", "terminal-08", "store-device-2"}
	case tok["code"] || tok["barcode"]:
		return []string{"6901234567890", "ABC12345", "6912345678901", "SKU-2026-001", "QR998877"}
	case tok["value"]:
		return []string{"1", "0", "auto"}
	case tok["text"] || tok["content"] || tok["input"]:
		// input_text.text 这类自由文本不能只有 test/example，
		// 否则模型会把 test 当固定输出而不是抄用户说的内容。
		return []string{"你好", "仓库盘点", "hello world", "订单已确认", "请扫描条码",
			"stock check", "A区3号货架", "delivery note", "已签收", "scan complete"}
	case tok["keyword"] || tok["query"] || tok["search"]:
		return []string{"scanner", "warehouse", "inventory", "pos", "logistics", "stock", "delivery", "printer"}
	case tok["host"] || tok["hostname"]:
		return []string{"proxy.example.com", "192.168.1.10", "10.0.0.5", "gateway.example.org", "172.16.0.1", "proxy.warehouse.local"}
	case tok["tag"]:
		return []string{"WifiService", "ActivityManager", "ScannerService", "SystemServer", "BluetoothAdapter", "PowerManager"}
	default:
		return []string{"test", "example", "sample_value", "demo_item"}
	}
}

// patternPool 按 pattern 特征推导合规假值池，作为参数名启发式失效时的兜底。
// 只识别简单形态；识别不了返回 nil，保持原候选并由校验如实报告失败。
func patternPool(pattern string) []string {
	switch {
	case strings.Contains(pattern, "[0-9A-Fa-f]") && strings.Contains(pattern, ":"):
		return []string{"AA:BB:CC:DD:EE:FF", "02:1A:2B:3C:4D:5E"}
	case strings.HasPrefix(pattern, "^/"):
		// 形如 ^/[^\r\n]*\.apk$：提取扩展名拼示例路径。
		if m := regexp.MustCompile(`\\\.([A-Za-z0-9]+)\$`).FindStringSubmatch(pattern); m != nil {
			return []string{"/sdcard/Download/file." + m[1]}
		}
		return []string{"/sdcard/Download/file"}
	case strings.Contains(pattern, `\.`) && strings.Contains(pattern, "[A-Za-z]"):
		// 点分标识（包名/权限名类）。
		return []string{"com.example.app", "android.permission.CAMERA", "org.example.tool"}
	case strings.HasPrefix(pattern, "^[a-z]"):
		return []string{"item_001", "app_update_01", "task_alpha"}
	case strings.Contains(pattern, "@"):
		return []string{"user@example.com", "operator@example.org"}
	case strings.HasPrefix(pattern, "^[0-9]"):
		return []string{"123456", "20240101"}
	default:
		return nil
	}
}

// formatPool 按 JSON Schema format 给出合规假值；未知 format 返回 nil。
func formatPool(format string) []string {
	switch format {
	case "email":
		return []string{"user@example.com", "operator@example.org"}
	case "ipv4":
		return []string{"192.168.1.100", "10.0.0.8"}
	case "ipv6":
		return []string{"2001:db8::1", "fe80::1"}
	case "uri", "uri-reference", "iri":
		return []string{"content://com.example.provider/items", "https://example.com/api"}
	case "hostname":
		return []string{"pda-01.example.com", "warehouse.local"}
	case "date-time":
		return []string{"2026-12-24T10:00:00Z"}
	case "date":
		return []string{"2026-12-24"}
	case "time":
		return []string{"10:00:00"}
	case "uuid":
		return []string{"123e4567-e89b-12d3-a456-426614174000"}
	default:
		return nil
	}
}

// constrainStrings 把候选字符串修正到满足 Schema 的 pattern/minLength/maxLength/format：
// 太短时尝试合规补足、太长时尝试截断，每种变体都实际校验后才保留。
// 候选全部无法合规时依次尝试 format 池、pattern 特征池；
// 仍无合规值则原样返回候选（校验失败如实报告，不硬凑）。
func constrainStrings(p paramInfo, candidates []string) []any {
	if out := filterCompliant(p, candidates); len(out) > 0 {
		return out
	}
	if format, ok := p.Schema["format"].(string); ok {
		if out := filterCompliant(p, formatPool(format)); len(out) > 0 {
			return out
		}
	}
	if pattern, ok := p.Schema["pattern"].(string); ok {
		if out := filterCompliant(p, patternPool(pattern)); len(out) > 0 {
			return out
		}
	}
	out := make([]any, len(candidates))
	for i, c := range candidates {
		out[i] = c
	}
	return out
}

// filterCompliant 返回候选及其长度修正变体中满足全部字符串约束的值（去重、限量）。
func filterCompliant(p paramInfo, candidates []string) []any {
	var pattern *regexp.Regexp
	if raw, ok := p.Schema["pattern"].(string); ok && raw != "" {
		// pattern 编译失败说明 Schema 本身有问题，交给校验环节报告，这里不拦截。
		pattern, _ = regexp.Compile(raw)
	}
	minLen, hasMin := schemaNumber(p.Schema, "minLength")
	maxLen, hasMax := schemaNumber(p.Schema, "maxLength")
	format, _ := p.Schema["format"].(string)

	compliant := func(s string) bool {
		n := float64(len([]rune(s)))
		if hasMin && n < minLen {
			return false
		}
		if hasMax && n > maxLen {
			return false
		}
		if pattern != nil && !pattern.MatchString(s) {
			return false
		}
		return formatOK(format, s)
	}

	seen := map[string]bool{}
	var out []any
	add := func(s string) {
		if s == "" || seen[s] || !compliant(s) {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, c := range candidates {
		add(c)
		n := len([]rune(c))
		if hasMin && float64(n) < minLen {
			need := int(minLen) - n
			// 多种补足方式逐一试：纯数字/字母后缀对多数 pattern 友好，
			// 分隔符后缀适合标识类；哪种合规用哪种。
			add(c + strings.Repeat("0", need))
			add(c + strings.Repeat("a", need))
			add(c + strings.Repeat("1", need))
			if need >= 2 {
				add(c + "-" + strings.Repeat("1", need-1))
				add(c + "_" + strings.Repeat("1", need-1))
			}
			add(c + strings.Repeat("12345678", need/8+1)[:need])
		}
		if hasMax && float64(n) > maxLen && maxLen >= 1 {
			truncated := string([]rune(c)[:int(maxLen)])
			add(truncated)
			add(strings.TrimRight(truncated, ".-_/:"))
		}
		if len(out) >= 6 {
			break
		}
	}
	if len(out) > 6 {
		out = out[:6]
	}
	return out
}

// formatOK 做常见 format 的粗校验；未知 format 不拦截（校验环节以 jsonschema 为准）。
func formatOK(format, s string) bool {
	switch format {
	case "email":
		return strings.Contains(s, "@") && strings.Contains(s, ".")
	case "ipv4":
		parts := strings.Split(s, ".")
		if len(parts) != 4 {
			return false
		}
		for _, part := range parts {
			if part == "" || len(part) > 3 {
				return false
			}
			for _, r := range part {
				if !unicode.IsDigit(r) {
					return false
				}
			}
		}
		return true
	case "uri", "uri-reference", "iri":
		return strings.Contains(s, "://") || strings.HasPrefix(s, "/")
	default:
		return true
	}
}

// argumentCombos 系统化枚举参数组合（笛卡尔积，过大时等距抽样保持覆盖）。
// 存在 oneOf/anyOf required 分支组时，按分支轮换生成：每种分支选择只填
// 被选分支的 required 参数、排除其他分支专有参数，分支间交错排列以便
// 前段候选就覆盖两种分支。组合按实际参数个数升序排列：只含必填参数的
// 组合在前（话术更自然），可选参数越多的越靠后。
func argumentCombos(params []paramInfo, groups []branchGroup, boundaryOnly bool) []map[string]any {
	if len(groups) == 0 {
		combos := cartesianCombos(params, boundaryOnly)
		sortCombosByArgCount(combos)
		return combos
	}
	// 分支专有参数：出现在某分支 required 中、但不是顶层必填。
	branchParams := map[string]bool{}
	for _, g := range groups {
		for _, branch := range g.branches {
			for _, name := range branch {
				branchParams[name] = true
			}
		}
	}
	for _, p := range params {
		if p.Required {
			delete(branchParams, p.Name)
		}
	}
	// 分支选择笛卡尔积（组数通常为 1；过多时截断）。
	choices := [][]int{{}}
	for _, g := range groups {
		var next [][]int
		for _, prefix := range choices {
			for bi := range g.branches {
				next = append(next, append(append([]int(nil), prefix...), bi))
			}
		}
		choices = next
		if len(choices) > 16 {
			choices = choices[:16]
			break
		}
	}
	perChoice := make([][]map[string]any, len(choices))
	for ci, choice := range choices {
		included := map[string]bool{}
		for gi, bi := range choice {
			if gi >= len(groups) {
				break
			}
			for _, name := range groups[gi].branches[bi] {
				included[name] = true
			}
		}
		var effective []paramInfo
		for _, p := range params {
			if branchParams[p.Name] && !included[p.Name] {
				continue // 其他分支专有参数不填，避免 oneOf 双分支同时满足
			}
			if included[p.Name] {
				p.Required = true
				p.HasOmit = false
			}
			effective = append(effective, p)
		}
		perChoice[ci] = cartesianCombos(effective, boundaryOnly)
	}
	// 分支间交错 + 去重，保证前段候选覆盖各分支。
	const maxCombos = 1024
	seen := map[string]bool{}
	var combos []map[string]any
	for i := 0; len(combos) < maxCombos; i++ {
		added := false
		for _, list := range perChoice {
			if i >= len(list) {
				continue
			}
			added = true
			key := comboKey(list[i])
			if seen[key] {
				continue
			}
			seen[key] = true
			combos = append(combos, list[i])
			if len(combos) >= maxCombos {
				break
			}
		}
		if !added {
			break
		}
	}
	sortCombosByArgCount(combos)
	return combos
}

func comboKey(args map[string]any) string {
	raw, err := json.Marshal(args)
	if err != nil {
		return fmt.Sprint(args)
	}
	return string(raw)
}

func sortCombosByArgCount(combos []map[string]any) {
	sort.SliceStable(combos, func(i, j int) bool {
		return len(combos[i]) < len(combos[j])
	})
}

// rotateCombos 按语言/类型对组合做确定性轮转偏移：各桶不再都从第一个
// 组合开始，oneOf 两分支与可选参数组合能在小批量生成时就被覆盖到。
// 偏移窗口限于「最少参数个数 +1」以内的前 16 个组合，避免一上来就是
// 塞满可选参数的长话术。
func rotateCombos(combos []map[string]any, lang, sampleType string) []map[string]any {
	if len(combos) <= 1 {
		return combos
	}
	minCount := len(combos[0])
	window := 0
	for window < len(combos) && window < 16 && len(combos[window]) <= minCount+1 {
		window++
	}
	if window <= 1 {
		return combos
	}
	hash := 0
	for _, r := range lang + "|" + sampleType {
		hash = hash*31 + int(r)
	}
	offset := ((hash % window) + window) % window
	if offset == 0 {
		return combos
	}
	out := make([]map[string]any, 0, len(combos))
	out = append(out, combos[offset:]...)
	out = append(out, combos[:offset]...)
	return out
}

// cartesianCombos 对单个参数集做笛卡尔积枚举（过大时等距抽样保持覆盖）。
func cartesianCombos(params []paramInfo, boundaryOnly bool) []map[string]any {
	if len(params) == 0 {
		return []map[string]any{{}}
	}
	domains := make([][]any, len(params))
	total := 1.0
	for i, p := range params {
		vals := append([]any(nil), p.Domain...)
		if p.HasOmit {
			vals = append(vals, omitSentinel)
		}
		domains[i] = vals
		total *= float64(len(vals))
	}
	const maxCombos = 1024
	count := int(total)
	if count > maxCombos {
		count = maxCombos
	}
	var combos []map[string]any
	for i := 0; i < count; i++ {
		idx := i
		if total > maxCombos {
			idx = int(float64(i) * total / maxCombos)
		}
		args := map[string]any{}
		rem := idx
		for j := len(params) - 1; j >= 0; j-- {
			vals := domains[j]
			v := vals[rem%len(vals)]
			rem /= len(vals)
			if v != omitSentinel {
				args[params[j].Name] = v
			}
		}
		if boundaryOnly && !isBoundaryCombo(params, args) {
			continue
		}
		combos = append(combos, args)
	}
	return combos
}

// isBoundaryCombo 判断组合是否包含边界取值（数值 min/max、枚举首尾）。
func isBoundaryCombo(params []paramInfo, args map[string]any) bool {
	for _, p := range params {
		v, present := args[p.Name]
		if !present {
			continue
		}
		typ, _ := p.Schema["type"].(string)
		if typ == "integer" || typ == "number" {
			f := toFloat(v)
			if minV, ok := schemaNumber(p.Schema, "minimum"); ok && f == minV {
				return true
			}
			if maxV, ok := schemaNumber(p.Schema, "maximum"); ok && f == maxV {
				return true
			}
			// 无显式范围时，取值域首尾视为边界。
			if len(p.Domain) > 0 && (fmt.Sprint(v) == fmt.Sprint(p.Domain[0]) ||
				fmt.Sprint(v) == fmt.Sprint(p.Domain[len(p.Domain)-1])) {
				return true
			}
		}
		if enumVals, ok := p.Schema["enum"].([]any); ok && len(enumVals) > 0 {
			if fmt.Sprint(v) == fmt.Sprint(enumVals[0]) || fmt.Sprint(v) == fmt.Sprint(enumVals[len(enumVals)-1]) {
				return true
			}
		}
	}
	return false
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case json.Number:
		f, _ := n.Float64()
		return f
	case float64:
		return n
	case int64:
		return float64(n)
	case int:
		return float64(n)
	}
	return 0
}

// ---- 句式生成 ----

func toolCandidates(tool *model.Tool, lang, sampleType string) []Candidate {
	params, groups := parseToolSchema(tool)
	combos := argumentCombos(params, groups, sampleType == "boundary")
	if len(combos) == 0 {
		return nil
	}
	combos = rotateCombos(combos, lang, sampleType)
	type scored struct {
		c     Candidate
		score int
		order int
	}
	var all []scored
	order := 0
	for ci, args := range combos {
		phrases := phrasesFor(tool, params, args, lang, sampleType)
		for vi, text := range phrases {
			toolID := tool.ID
			all = append(all, scored{
				c: Candidate{
					ToolID: &toolID, ToolName: tool.Name, UserText: text,
					Arguments: args, Language: lang, SampleType: sampleType,
				},
				score: ci + vi*2, order: order,
			})
			order++
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].score != all[j].score {
			return all[i].score < all[j].score
		}
		return all[i].order < all[j].order
	})
	out := make([]Candidate, len(all))
	for i, s := range all {
		out[i] = s.c
	}
	return out
}

func phrasesFor(tool *model.Tool, params []paramInfo, args map[string]any, lang, sampleType string) []string {
	clauses := clauseVariants(tool, params, args, lang, sampleType)
	if len(clauses) == 0 {
		return nil
	}
	var out []string
	for _, clause := range clauses {
		out = append(out, wrapClause(clause, lang, sampleType)...)
	}
	return out
}

// clauseVariants 生成动词短语变体（不带礼貌包装）。
// 话术必须带能区分 Tool 的动作词与对象（如 enable/disable、
// list Wi-Fi scan results / list saved Wi-Fi networks），
// 否则同文本会映射到不同目标调用，形成无法审核通过的冲突样本。
func clauseVariants(tool *model.Tool, params []paramInfo, args map[string]any, lang, sampleType string) []string {
	action := parseToolAction(tool)
	if len(args) == 0 {
		return noArgClauses(action, lang)
	}
	// 单布尔参数：开关类句式最自然，对象用完整对象短语区分
	//（如 set_wifi 与 set_wifi_scan_always_available 对象不同）。
	if len(params) == 1 && len(args) == 1 {
		p := params[0]
		if typ, _ := p.Schema["type"].(string); typ == "boolean" {
			on, _ := args[p.Name].(bool)
			return boolClauses(action.objectZh, action.objectEn, on, lang)
		}
	}
	paramByName := map[string]paramInfo{}
	for _, p := range params {
		paramByName[p.Name] = p
	}
	names := make([]string, 0, len(args))
	for name := range args {
		names = append(names, name)
	}
	sort.Strings(names)

	// SSID 类工具保留自然的连接/添加句式，动词区分 connect 与 add。
	if ssidVal, ok := args["ssid"]; ok && (action.verbEn == "connect" || action.verbEn == "add") {
		rest := make([]string, 0, len(names))
		for _, name := range names {
			if name != "ssid" {
				rest = append(rest, name)
			}
		}
		return ssidClauses(action, displayValue(ssidVal),
			paramDetails(paramByName, args, rest, sampleType), lang)
	}

	details := paramDetails(paramByName, args, names, sampleType)
	switch lang {
	case "en":
		return []string{
			action.phraseEn() + " with " + strings.Join(details.en, ", "),
			action.phraseEn() + ": " + strings.Join(details.en, ", "),
		}
	case "mixed":
		return []string{
			action.phraseEn() + "，" + strings.Join(details.zh, "，"),
			action.verbZh + " " + action.objectEn + "，" + strings.Join(details.en, ", "),
		}
	default: // zh
		out := []string{action.phraseZh() + "，" + strings.Join(details.zh, "，")}
		if action.objectZh != "" && action.verbZh != "" {
			out = append(out, "把"+action.objectZh+action.verbZh+"，"+strings.Join(details.zh, "，"))
		}
		return out
	}
}

type paramDetailSet struct{ en, zh []string }

// paramDetails 把参数取值渲染成中英文明细片段（如 "package name com.example.app" /
// "应用包名为“com.example.app”"）。
func paramDetails(paramByName map[string]paramInfo, args map[string]any, names []string, sampleType string) paramDetailSet {
	var out paramDetailSet
	for _, name := range names {
		p := paramByName[name]
		value := args[name]
		labelEn := strings.ReplaceAll(p.Name, "_", " ")
		labelZh := paramLabelZh(p.Name)
		typ, _ := p.Schema["type"].(string)
		switch {
		case typ == "boolean":
			on, _ := value.(bool)
			en, zh := "off", "关闭"
			if on {
				en, zh = "on", "开启"
			}
			out.en = append(out.en, labelEn+" "+en)
			out.zh = append(out.zh, labelZh+"为"+zh)
		case typ == "integer" || typ == "number":
			unitZh, unitEn := unitFor(p)
			detailEn := labelEn + " " + displayValue(value) + unitEn
			detailZh := labelZh + "为" + displayValue(value) + unitZh
			if sampleType == "boundary" {
				if maxV, ok := schemaNumber(p.Schema, "maximum"); ok && toFloat(value) == maxV {
					detailEn += " (maximum)"
					detailZh += "（最大值）"
				}
				if minV, ok := schemaNumber(p.Schema, "minimum"); ok && toFloat(value) == minV {
					detailEn += " (minimum)"
					detailZh += "（最小值）"
				}
			}
			out.en = append(out.en, detailEn)
			out.zh = append(out.zh, detailZh)
		default:
			if _, isEnum := p.Schema["enum"]; isEnum {
				out.en = append(out.en, labelEn+" "+displayValue(value))
				out.zh = append(out.zh, labelZh+"为"+enumLabelZh(value))
			} else {
				out.en = append(out.en, labelEn+" "+displayValue(value))
				out.zh = append(out.zh, labelZh+"为“"+displayValue(value)+"”")
			}
		}
	}
	return out
}

func ssidClauses(action toolAction, ssid string, rest paramDetailSet, lang string) []string {
	suffixEn, suffixZh := "", ""
	if len(rest.en) > 0 {
		suffixEn = " with " + strings.Join(rest.en, ", ")
		suffixZh = "，" + strings.Join(rest.zh, "，")
	}
	switch lang {
	case "en":
		if action.verbEn == "add" {
			return []string{
				"add the Wi-Fi network named " + ssid + suffixEn,
				"save the Wi-Fi network " + ssid + suffixEn,
			}
		}
		return []string{
			"connect to the Wi-Fi network named " + ssid + suffixEn,
			"join the Wi-Fi network " + ssid + suffixEn,
		}
	case "mixed":
		if action.verbEn == "add" {
			return []string{
				"添加名为 " + ssid + " 的 Wi-Fi 网络" + suffixZh,
				"add Wi-Fi network " + ssid + suffixEn,
			}
		}
		return []string{
			"连接到名为 " + ssid + " 的 Wi-Fi 网络" + suffixZh,
			"connect 到 " + ssid + " 这个 Wi-Fi" + suffixZh,
		}
	default:
		if action.verbEn == "add" {
			return []string{
				"添加名为“" + ssid + "”的无线网络" + suffixZh,
				"新增无线网络“" + ssid + "”" + suffixZh,
			}
		}
		return []string{
			"连接到名为“" + ssid + "”的无线网络" + suffixZh,
			"连接无线网络“" + ssid + "”" + suffixZh,
		}
	}
}

func boolClauses(objZh, objEn string, on bool, lang string) []string {
	switch lang {
	case "en":
		if on {
			return []string{"turn on " + objEn, "enable " + objEn, "switch " + objEn + " on", "power on " + objEn}
		}
		return []string{"turn off " + objEn, "disable " + objEn, "switch " + objEn + " off", "power off " + objEn}
	case "mixed":
		if on {
			return []string{"turn on " + objEn, "把 " + objEn + " 打开", "enable " + objEn, "打开 " + objEn}
		}
		return []string{"turn off " + objEn, "把 " + objEn + " 关闭", "disable " + objEn, "关闭 " + objEn}
	default: // zh
		if on {
			return []string{"打开" + objZh, "开启" + objZh, "把" + objZh + "打开", "将" + objZh + "设置为开启状态"}
		}
		return []string{"关闭" + objZh, "关掉" + objZh, "把" + objZh + "关闭", "将" + objZh + "设置为关闭状态"}
	}
}

// noArgClauses 无参数 Tool 的话术：动词+完整对象（如 list Wi-Fi scan results /
// 列出Wi-Fi扫描结果），不再退化成 run Wi-Fi 这类无法区分目标的说法。
func noArgClauses(action toolAction, lang string) []string {
	switch lang {
	case "en":
		out := []string{action.phraseEn()}
		if action.objectEn != "" && action.verbEn != "" {
			out = append(out, action.verbEn+" the "+action.objectEn)
		}
		return out
	case "mixed":
		return []string{
			action.phraseEn(),
			action.verbZh + " " + action.objectEn,
		}
	default:
		out := []string{action.phraseZh()}
		if action.objectZh != "" && action.verbZh != "" {
			out = append(out, "把"+action.objectZh+action.verbZh+"一下")
		}
		return out
	}
}

// ---- Tool 动作解析（动词 + 对象） ----

type toolAction struct {
	verbEn, verbZh     string
	objectEn, objectZh string
}

func (a toolAction) phraseEn() string {
	if a.objectEn == "" {
		return a.verbEn
	}
	if a.verbEn == "" {
		return a.objectEn
	}
	return a.verbEn + " " + a.objectEn
}

func (a toolAction) phraseZh() string {
	if a.objectZh == "" {
		return a.verbZh
	}
	return a.verbZh + a.objectZh
}

// toolVerbs 是 Tool 名动词前缀表（多词动词在前，匹配时取最长）。
var toolVerbs = []struct{ prefix, en, zh string }{
	{"force_stop", "force stop", "强制停止"},
	{"power_off", "power off", "关闭"},
	{"turn_on", "turn on", "打开"},
	{"turn_off", "turn off", "关闭"},
	{"set", "set", "设置"},
	{"get", "get", "查看"},
	{"list", "list", "列出"},
	{"enable", "enable", "启用"},
	{"disable", "disable", "禁用"},
	{"allow", "allow", "允许"},
	{"disallow", "disallow", "禁止"},
	{"open", "open", "打开"},
	{"close", "close", "关闭"},
	{"start", "start", "启动"},
	{"stop", "stop", "停止"},
	{"clear", "clear", "清除"},
	{"kill", "kill", "结束"},
	{"install", "install", "安装"},
	{"uninstall", "uninstall", "卸载"},
	{"grant", "grant", "授予"},
	{"revoke", "revoke", "撤销"},
	{"connect", "connect", "连接"},
	{"forget", "forget", "忘记"},
	{"add", "add", "添加"},
	{"remove", "remove", "删除"},
	{"create", "create", "创建"},
	{"switch", "switch", "切换"},
	{"lock", "lock", "锁定"},
	{"unlock", "unlock", "解锁"},
	{"record", "record", "录制"},
	{"take", "take", "拍摄"},
	{"adjust", "adjust", "调整"},
	{"dispatch", "dispatch", "发送"},
	{"broadcast", "broadcast", "广播"},
	{"delete", "delete", "删除"},
	{"write", "write", "写入"},
	{"read", "read", "读取"},
	{"reset", "reset", "重置"},
	{"expand", "expand", "展开"},
	{"collapse", "collapse", "收起"},
	{"hang", "hang", "挂起"},
	{"reboot", "reboot", "重启"},
	{"restart", "restart", "重启"},
	{"press", "press", "按下"},
	{"check", "check", "检查"},
	{"query", "query", "查询"},
	{"update", "update", "更新"},
	{"show", "show", "显示"},
	{"hide", "hide", "隐藏"},
	{"block", "block", "屏蔽"},
	{"unblock", "unblock", "解除屏蔽"},
	{"run", "run", "运行"},
	{"execute", "execute", "执行"},
	{"fetch", "fetch", "获取"},
	{"send", "send", "发送"},
	{"change", "change", "更改"},
}

// objectWordZh 是对象词元的中文译法；未收录的词元保留英文，
// 保证话术仍带区分信息而不是被抹掉。
var objectWordZh = map[string]string{
	"wifi": "Wi-Fi", "wi": "Wi-Fi", "fi": "", "scanner": "扫描头",
	"bluetooth": "蓝牙", "brightness": "亮度", "volume": "音量",
	"flashlight": "手电筒", "torch": "手电筒", "gps": "GPS",
	"location": "定位", "mobile": "移动", "data": "数据",
	"airplane": "飞行", "mode": "模式", "screen": "屏幕",
	"battery": "电池", "nfc": "NFC", "hotspot": "热点",
	"camera": "摄像头", "microphone": "麦克风", "speaker": "扬声器",
	"vibration": "振动", "rssi": "信号强度", "app": "应用",
	"apps": "应用", "package": "应用包", "component": "组件",
	"permission": "权限", "permissions": "权限", "notification": "通知",
	"listener": "监听", "assistant": "助手", "statusbar": "状态栏",
	"flags": "标志", "flag": "标志", "scan": "扫描", "results": "结果",
	"result": "结果", "saved": "已保存", "networks": "网络",
	"network": "网络", "status": "状态", "device": "设备",
	"system": "系统", "server": "服务器", "user": "用户",
	"users": "用户", "current": "当前", "background": "后台",
	"networking": "联网", "uid": "UID", "standby": "待机",
	"bucket": "分组", "inactive": "不活跃", "ops": "操作权限",
	"op": "操作权限", "property": "属性", "raw": "原始",
	"setting": "设置", "settings": "设置", "intent": "Intent",
	"service": "服务", "activity": "Activity", "key": "按键",
	"media": "媒体", "bubbles": "气泡", "dnd": "勿扰",
	"adaptive": "自适应", "power": "电源", "saver": "节省",
	"low": "低电量", "stay": "保持", "awake": "唤醒",
	"while": "", "charging": "充电时", "always": "常开",
	"available": "", "rotation": "旋转", "timeout": "超时",
	"screenshot": "截图", "content": "内容", "apk": "APK",
	"quick": "快捷", "tiles": "磁贴", "tile": "磁贴",
	"expand": "展开", "collapse": "收起", "lock": "锁定",
	"record": "录制", "stream": "音频流", "level": "等级",
	"percent": "百分比", "seconds": "秒数", "second": "秒",
	"duration": "时长", "name": "名称", "id": "ID",
	"enabled": "", "state": "状态", "type": "类型",
	"auto": "自动", "rotate": "旋转", "display": "显示",
	"density": "密度", "size": "尺寸", "density_override": "密度覆盖",
	"overrides": "覆盖", "override": "覆盖", "density_overrides": "密度覆盖",
}

var objectWordEn = map[string]string{
	"wifi": "Wi-Fi", "uid": "UID", "apk": "APK", "dnd": "DND",
	"id": "ID", "gps": "GPS", "nfc": "NFC", "usb": "USB",
	"ip": "IP", "mac": "MAC", "ssid": "SSID",
}

// parseToolAction 从 Tool 名提取动词与对象短语。
// 例：enable_app → enable/启用 + app/应用；
// list_wifi_scan_results → list/列出 + Wi-Fi scan results/Wi-Fi扫描结果；
// content_query → query/查询 + content/内容（后缀动词）。
func parseToolAction(tool *model.Tool) toolAction {
	name := strings.ToLower(tool.Name)
	tokens := strings.FieldsFunc(name, func(r rune) bool { return r == '_' || r == '-' })
	if len(tokens) == 0 {
		return toolAction{objectEn: tool.Name, objectZh: tool.Name}
	}
	verbEn, verbZh := "", ""
	objectTokens := tokens
	matched := false
	for _, v := range toolVerbs {
		parts := strings.Split(v.prefix, "_")
		if len(tokens) > len(parts) && equalTokens(tokens[:len(parts)], parts) {
			verbEn, verbZh = v.en, v.zh
			objectTokens = tokens[len(parts):]
			matched = true
			break
		}
	}
	if !matched && len(tokens) >= 2 {
		// 后缀动词形态：content_query / content_update。
		last := tokens[len(tokens)-1]
		for _, v := range toolVerbs {
			if v.prefix == last && (last == "query" || last == "update") {
				verbEn, verbZh = v.en, v.zh
				objectTokens = tokens[:len(tokens)-1]
				matched = true
				break
			}
		}
	}
	// 去掉尾部 enabled/state 噪声词（set_scanner_enabled → scanner）。
	for len(objectTokens) > 1 {
		last := objectTokens[len(objectTokens)-1]
		if last == "enabled" || last == "state" {
			objectTokens = objectTokens[:len(objectTokens)-1]
			continue
		}
		break
	}
	enWords := make([]string, 0, len(objectTokens))
	var zhBuilder strings.Builder
	for _, tok := range objectTokens {
		if mapped, ok := objectWordEn[tok]; ok {
			enWords = append(enWords, mapped)
		} else {
			enWords = append(enWords, tok)
		}
		if mapped, ok := objectWordZh[tok]; ok {
			zhBuilder.WriteString(mapped)
		} else {
			zhBuilder.WriteString(tok)
		}
	}
	action := toolAction{
		verbEn: verbEn, verbZh: verbZh,
		objectEn: strings.Join(enWords, " "),
		objectZh: zhBuilder.String(),
	}
	if action.objectZh == "" {
		action.objectZh = action.objectEn
	}
	if !matched {
		// 无可识别动词时整名即动作短语，保证仍可区分。
		action.verbEn, action.verbZh = "", ""
	}
	return action
}

func equalTokens(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// wrapClause 按样本类型给动词短语加礼貌/口语包装。
func wrapClause(clause, lang, sampleType string) []string {
	switch sampleType {
	case "concise":
		if lang == "en" {
			return []string{capitalize(clause)}
		}
		return []string{clause}
	case "colloquial":
		switch lang {
		case "en":
			return []string{
				"Could you " + clause + "?",
				"Please help me " + clause + ".",
				capitalize(clause) + ", please.",
			}
		case "mixed":
			return []string{
				"麻烦 " + clause + " 一下。",
				"帮我 " + clause + " 吧。",
				"我想 " + clause + "，可以吗？",
			}
		default:
			return []string{
				"帮我" + clause + "吧。",
				"麻烦" + clause + "一下。",
				"我想" + clause + "，可以吗？",
			}
		}
	default: // standard / boundary
		switch lang {
		case "en":
			return []string{
				"Please " + clause + ".",
				capitalize(clause) + ".",
			}
		case "mixed":
			return []string{
				"请 " + clause + "。",
				"帮我 " + clause + " please。",
			}
		default:
			return []string{
				"请" + clause + "。",
				"请帮我" + clause + "。",
			}
		}
	}
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

// ---- 名称与标签推断 ----

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

var paramLabelMap = map[string]string{
	"enabled": "状态", "enable": "状态", "on": "状态", "state": "状态",
	"mode": "模式", "level": "等级", "value": "数值",
	"brightness": "亮度", "volume": "音量", "timeout": "超时时间",
	"duration": "时长", "delay": "延迟", "ssid": "网络名称",
	"name": "名称", "count": "数量", "percent": "百分比",
	"percentage": "百分比", "speed": "速度", "temperature": "温度",
	"channel": "频道", "type": "类型", "format": "格式",
	"package_name": "应用包名", "package_or_component": "应用包名或组件",
	"component": "组件", "permission": "权限", "passphrase": "密码",
	"bssid": "BSSID", "security": "安全类型", "hidden": "是否隐藏",
	"metered": "是否计量", "mac_randomization": "MAC随机化",
	"apk_id": "APK标识", "apk_path": "APK路径", "target_path": "目标路径",
	"duration_seconds": "时长（秒）", "user_name": "用户名",
	"user_id": "用户ID", "user_type": "用户类型", "key": "键名",
	"property": "属性名", "namespace": "命名空间", "operation": "操作",
	"stream": "音频流", "direction": "方向", "seconds": "秒数",
	"rotation": "旋转方向", "bucket": "待机分组", "preference": "偏好值",
	"inactive": "是否不活跃", "uid": "UID", "network_id": "网络ID",
	"intent_id": "Intent标识", "service_id": "服务标识", "uri": "URI",
	"projection": "投影列", "where": "查询条件", "values": "更新值",
	"flags": "标志", "reason": "原因", "message": "消息",
}

func paramLabelZh(name string) string {
	if label, ok := paramLabelMap[strings.ToLower(name)]; ok {
		return label
	}
	return name
}

var enumLabelMap = map[string]string{
	"auto": "自动", "manual": "手动", "low": "低", "medium": "中",
	"high": "高", "on": "开启", "off": "关闭", "enabled": "开启",
	"disabled": "关闭", "normal": "正常", "silent": "静音",
	"vibrate": "振动", "ring": "响铃", "fast": "快速", "slow": "慢速",
	"continuous": "连续", "single": "单次", "front": "前置", "back": "后置",
	"left": "左", "right": "右", "up": "上", "down": "下",
}

func enumLabelZh(value any) string {
	s := displayValue(value)
	if label, ok := enumLabelMap[strings.ToLower(s)]; ok {
		return label + "（" + s + "）"
	}
	return s
}

func unitFor(p paramInfo) (string, string) {
	name := strings.ToLower(p.Name)
	switch {
	case strings.Contains(name, "percent") || strings.Contains(name, "brightness") || strings.Contains(name, "volume"):
		if _, hasMax := schemaNumber(p.Schema, "maximum"); hasMax {
			return "%", "%"
		}
		return "", ""
	case strings.Contains(name, "second") || strings.Contains(name, "timeout"):
		return " 秒", " seconds"
	case strings.Contains(name, "minute"):
		return " 分钟", " minutes"
	case strings.Contains(name, "temperature"):
		return " 度", " degrees"
	default:
		return "", ""
	}
}

func displayValue(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case bool:
		if val {
			return "true"
		}
		return "false"
	case json.Number:
		return val.String()
	default:
		raw, err := json.Marshal(val)
		if err != nil {
			return fmt.Sprint(val)
		}
		return string(raw)
	}
}

// ---- 自定义模板 ----

var placeholderPattern = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func customCandidates(tool *model.Tool, templates []string, sampleType string) ([]Candidate, []string) {
	params, groups := parseToolSchema(tool)
	combos := argumentCombos(params, groups, false)
	paramNames := map[string]bool{}
	for _, p := range params {
		paramNames[p.Name] = true
	}
	var out []Candidate
	var errs []string
	for _, tpl := range templates {
		tpl = strings.TrimSpace(tpl)
		if tpl == "" {
			continue
		}
		placeholders := placeholderPattern.FindAllStringSubmatch(tpl, -1)
		unknown := ""
		for _, ph := range placeholders {
			name := ph[1]
			if name == "tool_name" || name == "tool_description" || name == "category" {
				continue
			}
			if !paramNames[name] {
				unknown = name
				break
			}
		}
		if unknown != "" {
			errs = append(errs, fmt.Sprintf("自定义模板 %q 引用了 Tool %s 不存在的参数 {%s}，已跳过", tpl, tool.Name, unknown))
			continue
		}
		lang := detectLanguage(tpl)
		for _, args := range combos {
			// 模板引用的参数在该组合中被省略时跳过，避免生成残缺文本。
			skip := false
			text := placeholderPattern.ReplaceAllStringFunc(tpl, func(match string) string {
				name := placeholderPattern.FindStringSubmatch(match)[1]
				switch name {
				case "tool_name":
					return tool.Name
				case "tool_description":
					return tool.Description
				case "category":
					return tool.Category
				}
				v, ok := args[name]
				if !ok {
					skip = true
					return match
				}
				if b, isBool := v.(bool); isBool {
					if hasHan(tpl) {
						if b {
							return "开启"
						}
						return "关闭"
					}
					if b {
						return "on"
					}
					return "off"
				}
				return displayValue(v)
			})
			if skip {
				continue
			}
			toolID := tool.ID
			out = append(out, Candidate{
				ToolID: &toolID, ToolName: tool.Name, UserText: text,
				Arguments: args, Language: lang, SampleType: sampleType,
			})
		}
	}
	return out, errs
}

func detectLanguage(s string) string {
	han := hasHan(s)
	latin := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			latin = true
			break
		}
	}
	switch {
	case han && latin:
		// 去掉占位符后仍有英文单词才算混合。
		stripped := placeholderPattern.ReplaceAllString(s, "")
		for _, r := range stripped {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				return "mixed"
			}
		}
		return "zh"
	case han:
		return "zh"
	default:
		return "en"
	}
}

// ---- 负样本 ----

func negativeCandidates(lang string) []Candidate {
	var pairs [][2]string
	switch lang {
	case "en":
		pairs = [][2]string{
			{"What's the weather like tomorrow?", "Sorry, I can't check the weather. I can only control device functions."},
			{"Tell me a joke.", "Sorry, I can't tell jokes. I can only control device functions."},
			{"Write a poem about the moon.", "Sorry, I can't write poems. I can only control device functions."},
			{"What is the capital of France?", "Sorry, I can't answer general knowledge questions."},
			{"Book a flight to Beijing for me.", "Sorry, I can't book flights."},
			{"Play some music.", "Sorry, I can't play music on this device."},
			{"Send a message to my friend.", "Sorry, I can't send messages."},
			{"How do I cook rice?", "Sorry, I can't help with cooking instructions."},
			{"Translate this sentence into Japanese.", "Sorry, I can't translate text."},
			{"What's 123 multiplied by 456?", "Sorry, I can't do calculations."},
			{"Open the camera and take a photo.", "Sorry, taking photos is not supported."},
			{"Call my manager.", "Sorry, I can't make phone calls."},
			{"Set an alarm for 7 AM.", "Sorry, alarms are not supported."},
			{"Search the internet for news.", "Sorry, I can't browse the internet."},
			{"Order lunch for me.", "Sorry, I can't order food."},
			{"Who won the game last night?", "Sorry, I can't check sports results."},
			{"Remind me to drink water later.", "Sorry, reminders are not supported."},
			{"What time is it in London?", "Sorry, I can't check world clocks."},
			{"Help me write an email.", "Sorry, I can't write emails."},
			{"Show me my photos.", "Sorry, I can't display photos."},
		}
	case "mixed":
		pairs = [][2]string{
			{"帮我查一下明天的 weather。", "抱歉，我无法查询天气，只能控制设备功能。"},
			{"tell me 一个笑话。", "抱歉，我无法讲笑话，只能控制设备功能。"},
			{"帮我 book 一张去北京的机票。", "抱歉，我无法预订机票。"},
			{"play 一首歌给我听。", "抱歉，这台设备不支持播放音乐。"},
			{"帮我 send 一条消息给同事。", "抱歉，我无法发送消息。"},
			{"translate 这句话成日语。", "抱歉，我无法翻译文本。"},
			{"帮我 set 一个早上七点的闹钟。", "抱歉，不支持闹钟功能。"},
			{"search 一下今天的新闻。", "抱歉，我无法浏览互联网。"},
			{"帮我 order 一份午餐。", "抱歉，我无法订餐。"},
			{"remind 我一小时后喝水。", "抱歉，不支持提醒功能。"},
			{"帮我 write 一封邮件。", "抱歉，我无法撰写邮件。"},
			{"show me 我的照片。", "抱歉，我无法显示照片。"},
			{"call 我的经理。", "抱歉，我无法拨打电话。"},
			{"帮我 calculate 123 乘以 456。", "抱歉，我无法进行计算。"},
			{"open camera 拍张照片。", "抱歉，不支持拍照功能。"},
		}
	default: // zh
		pairs = [][2]string{
			{"明天天气怎么样？", "抱歉，我无法查询天气，只能控制设备功能。"},
			{"给我讲个笑话。", "抱歉，我无法讲笑话，只能控制设备功能。"},
			{"写一首关于月亮的诗。", "抱歉，我无法写诗，只能控制设备功能。"},
			{"法国的首都是哪里？", "抱歉，我无法回答常识问题。"},
			{"帮我订一张去北京的机票。", "抱歉，我无法预订机票。"},
			{"播放一首音乐。", "抱歉，这台设备不支持播放音乐。"},
			{"帮我给朋友发一条消息。", "抱歉，我无法发送消息。"},
			{"米饭应该怎么煮？", "抱歉，我无法提供烹饪指导。"},
			{"把这句话翻译成日语。", "抱歉，我无法翻译文本。"},
			{"123 乘以 456 等于多少？", "抱歉，我无法进行计算。"},
			{"打开摄像头拍张照片。", "抱歉，不支持拍照功能。"},
			{"给我的经理打电话。", "抱歉，我无法拨打电话。"},
			{"帮我定一个早上七点的闹钟。", "抱歉，不支持闹钟功能。"},
			{"上网搜一下今天的新闻。", "抱歉，我无法浏览互联网。"},
			{"帮我订一份午餐。", "抱歉，我无法订餐。"},
			{"昨晚的比赛谁赢了？", "抱歉，我无法查询比赛结果。"},
			{"一小时后提醒我喝水。", "抱歉，不支持提醒功能。"},
			{"伦敦现在几点？", "抱歉，我无法查询世界时钟。"},
			{"帮我写一封邮件。", "抱歉，我无法撰写邮件。"},
			{"把我的照片打开看看。", "抱歉，我无法显示照片。"},
		}
	}
	out := make([]Candidate, 0, len(pairs))
	for _, pair := range pairs {
		out = append(out, Candidate{
			UserText: pair[0], Arguments: map[string]any{},
			AssistantText: pair[1], Language: lang, SampleType: "negative",
		})
	}
	return out
}

// PlanArgumentCombos 返回某 Tool 的参数取值组合（复用模板引擎的
// pattern/minLength/oneOf 合规取值逻辑），供 AI 生成先定参数、
// 再让 AI 只写用户说法。boundary 为 true 时取边界值组合。
func PlanArgumentCombos(tool *model.Tool, boundary bool) []map[string]any {
	params, groups := parseToolSchema(tool)
	combos := argumentCombos(params, groups, boundary)
	if len(combos) == 0 && boundary {
		// 纯字符串参数的 Tool 没有数值/枚举边界组合，退回普通组合，
		// 避免空参数导致必填缺失（模板路径靠其他类型覆盖，AI 规划不能缺）。
		combos = argumentCombos(params, groups, false)
	}
	if len(combos) == 0 {
		return []map[string]any{{}}
	}
	return combos
}

// ParamDescriptions 返回参数名 → 描述（Schema 中 description 字段），
// 供 AI 生成 prompt 说明参数含义。
func ParamDescriptions(tool *model.Tool) map[string]string {
	params, _ := parseToolSchema(tool)
	out := map[string]string{}
	for _, p := range params {
		if desc, ok := p.Schema["description"].(string); ok && desc != "" {
			out[p.Name] = desc
		}
	}
	return out
}

// ParamEnumValues 返回某参数的 enum 取值（字符串形式），无 enum 时返回 nil。
func ParamEnumValues(tool *model.Tool, paramName string) []string {
	params, _ := parseToolSchema(tool)
	for _, p := range params {
		if p.Name != paramName {
			continue
		}
		raw, ok := p.Schema["enum"].([]any)
		if !ok {
			return nil
		}
		var out []string
		for _, v := range raw {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// RequiredParamNames 返回 Tool 的必填参数名。
func RequiredParamNames(tool *model.Tool) []string {
	params, _ := parseToolSchema(tool)
	var out []string
	for _, p := range params {
		if p.Required {
			out = append(out, p.Name)
		}
	}
	return out
}
