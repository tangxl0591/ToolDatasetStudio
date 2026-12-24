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
	SampleTypes     []string
	CustomTemplates []string
}

// Result 是生成结果：按工具/语言/类型均衡轮转排序的候选池。
type Result struct {
	Candidates     []Candidate
	Capacity       int
	TemplateErrors []string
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

	// 池内按规范化哈希去重（同一文本+同一调用只保留一条）。
	seen := map[string]bool{}
	unique := pool[:0]
	for _, c := range pool {
		h := validation.SampleHash(validation.NormalizeText(c.UserText), c.ToolName, c.Arguments, c.AssistantText)
		if seen[h] {
			continue
		}
		seen[h] = true
		unique = append(unique, c)
		if len(unique) >= maxPoolSize {
			break
		}
	}
	return Result{Candidates: unique, Capacity: len(unique), TemplateErrors: templateErrors}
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

// ---- Tool 参数解析与取值域 ----

type paramInfo struct {
	Name     string
	Schema   map[string]any
	Required bool
	Domain   []any // nil 表示可选参数的「省略」哨兵由 omit 标记区分
	HasOmit  bool
}

var omitSentinel = &struct{ omit bool }{true}

func parseParams(tool *model.Tool) []paramInfo {
	var schema map[string]any
	dec := json.NewDecoder(strings.NewReader(tool.SchemaJSON))
	dec.UseNumber()
	if err := dec.Decode(&schema); err != nil {
		return nil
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
		p := paramInfo{Name: name, Schema: sub, Required: required[name]}
		p.Domain = domainFor(p)
		if !p.Required {
			p.HasOmit = true
		}
		params = append(params, p)
	}
	return params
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
			item := paramInfo{Name: p.Name, Schema: itemSchema}
			if vals := domainFor(item); len(vals) > 0 {
				return []any{[]any{}, []any{vals[0]}}
			}
		}
		return []any{[]any{}}
	case "object":
		return []any{map[string]any{}}
	default:
		if examples, ok := schema["examples"].([]any); ok && len(examples) > 0 {
			return examples
		}
		return []any{"test"}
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
		return examples
	}
	name := strings.ToLower(p.Name)
	switch {
	case strings.Contains(name, "ssid") || strings.Contains(name, "wifi") || strings.Contains(name, "network"):
		return []any{"OfficeWiFi", "HomeWiFi", "Warehouse-5G"}
	case strings.Contains(name, "device") || strings.Contains(name, "serial") || strings.Contains(name, "id"):
		return []any{"PDA-001", "PDA-002"}
	case strings.Contains(name, "mode"):
		return []any{"auto", "manual"}
	case strings.Contains(name, "name"):
		return []any{"device-01", "scanner-01"}
	case strings.Contains(name, "path") || strings.Contains(name, "file"):
		return []any{"/data/export.json", "/sdcard/data.txt"}
	case strings.Contains(name, "url"):
		return []any{"https://example.com/api"}
	case strings.Contains(name, "code") || strings.Contains(name, "barcode"):
		return []any{"6901234567890", "ABC12345"}
	default:
		return []any{"test", "example"}
	}
}

// argumentCombos 系统化枚举参数组合（笛卡尔积，过大时等距抽样保持覆盖）。
func argumentCombos(params []paramInfo, boundaryOnly bool) []map[string]any {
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
	params := parseParams(tool)
	combos := argumentCombos(params, sampleType == "boundary")
	if len(combos) == 0 {
		return nil
	}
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
func clauseVariants(tool *model.Tool, params []paramInfo, args map[string]any, lang, sampleType string) []string {
	objZh, objEn := objectLabels(tool)
	if len(args) == 0 {
		return noArgClauses(tool, objZh, objEn, lang)
	}
	// 单布尔参数：开关类句式最自然。
	if len(params) == 1 && len(args) == 1 {
		p := params[0]
		if typ, _ := p.Schema["type"].(string); typ == "boolean" {
			on, _ := args[p.Name].(bool)
			return boolClauses(objZh, objEn, on, lang)
		}
	}
	// 一般情况：每个参数一条子句，组合成完整指令；变体来自子句措辞轮换。
	perParam := make([][]string, 0, len(args))
	names := make([]string, 0, len(args))
	for name := range args {
		names = append(names, name)
	}
	sort.Strings(names)
	paramByName := map[string]paramInfo{}
	for _, p := range params {
		paramByName[p.Name] = p
	}
	for _, name := range names {
		perParam = append(perParam, paramClauses(tool, paramByName[name], args[name], objZh, objEn, lang, sampleType))
	}
	maxVariants := 0
	for _, v := range perParam {
		if len(v) > maxVariants {
			maxVariants = len(v)
		}
	}
	joiner := "，"
	if lang == "en" {
		joiner = " and "
	}
	var out []string
	for vi := 0; vi < maxVariants; vi++ {
		parts := make([]string, len(perParam))
		for i, variants := range perParam {
			parts[i] = variants[vi%len(variants)]
		}
		out = append(out, strings.Join(parts, joiner))
	}
	return out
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

func noArgClauses(tool *model.Tool, objZh, objEn, lang string) []string {
	name := strings.ToLower(tool.Name)
	isQuery := strings.HasPrefix(name, "get_") || strings.HasPrefix(name, "check_") ||
		strings.HasPrefix(name, "query_") || strings.HasPrefix(name, "read_")
	switch lang {
	case "en":
		if isQuery {
			return []string{"check the " + objEn + " status", "show me the " + objEn + " status", "get the " + objEn + " status"}
		}
		return []string{"run " + objEn, "execute " + objEn}
	case "mixed":
		if isQuery {
			return []string{"查看 " + objEn + " 状态", "check 一下 " + objEn + " 状态", "get " + objEn + " 状态"}
		}
		return []string{"执行 " + objEn, "run 一下 " + objEn}
	default:
		if isQuery {
			return []string{"查看" + objZh + "状态", "查询" + objZh + "状态", "看看" + objZh + "现在什么状态"}
		}
		return []string{"执行" + objZh, "运行" + objZh}
	}
}

func paramClauses(tool *model.Tool, p paramInfo, value any, objZh, objEn, lang, sampleType string) []string {
	typ, _ := p.Schema["type"].(string)
	labelZh := paramLabelZh(p.Name)
	labelEn := strings.ReplaceAll(p.Name, "_", " ")
	display := displayValue(value)
	displayZh := enumLabelZh(value)

	if typ == "boolean" {
		on, _ := value.(bool)
		return boolClauses(objZh, objEn, on, lang)
	}
	if _, isEnum := p.Schema["enum"]; isEnum {
		switch lang {
		case "en":
			return []string{
				fmt.Sprintf("set the %s %s to %s", objEn, labelEn, display),
				fmt.Sprintf("switch the %s %s to %s", objEn, labelEn, display),
				fmt.Sprintf("change the %s %s to %s", objEn, labelEn, display),
			}
		case "mixed":
			return []string{
				fmt.Sprintf("把 %s 的 %s 切到 %s", objEn, labelEn, display),
				fmt.Sprintf("将 %s %s 设置为 %s", objEn, labelEn, display),
				fmt.Sprintf("switch %s %s to %s", objEn, labelEn, display),
			}
		default:
			target := objZh + labelZh
			if labelZh == "模式" || labelZh == "状态" {
				target = objZh + labelZh
			}
			return []string{
				fmt.Sprintf("把%s切换到%s", target, displayZh),
				fmt.Sprintf("将%s设置为%s", target, displayZh),
				fmt.Sprintf("把%s调成%s", target, displayZh),
			}
		}
	}
	if typ == "integer" || typ == "number" {
		unitZh, unitEn := unitFor(p)
		boundaryWordZh, boundaryWordEn := "", ""
		if sampleType == "boundary" {
			if maxV, ok := schemaNumber(p.Schema, "maximum"); ok && toFloat(value) == maxV {
				boundaryWordZh, boundaryWordEn = "最大值", "maximum"
			}
			if minV, ok := schemaNumber(p.Schema, "minimum"); ok && toFloat(value) == minV {
				boundaryWordZh, boundaryWordEn = "最小值", "minimum"
			}
		}
		targetZh := objZh
		if labelZh != "数值" && labelZh != "等级" && !strings.Contains(objZh, labelZh) {
			targetZh = objZh + labelZh
		}
		switch lang {
		case "en":
			out := []string{
				fmt.Sprintf("set the %s %s to %s%s", objEn, labelEn, display, unitEn),
				fmt.Sprintf("adjust the %s %s to %s%s", objEn, labelEn, display, unitEn),
				fmt.Sprintf("change the %s %s to %s%s", objEn, labelEn, display, unitEn),
			}
			if boundaryWordEn != "" {
				out = append(out, fmt.Sprintf("set the %s %s to the %s (%s%s)", objEn, labelEn, boundaryWordEn, display, unitEn))
			}
			return out
		case "mixed":
			out := []string{
				fmt.Sprintf("把 %s 的 %s 调到 %s%s", objEn, labelEn, display, unitEn),
				fmt.Sprintf("set %s %s to %s%s", objEn, labelEn, display, unitEn),
				fmt.Sprintf("将 %s %s 设置为 %s%s", objEn, labelEn, display, unitEn),
			}
			if boundaryWordZh != "" {
				out = append(out, fmt.Sprintf("把 %s 调到%s %s%s", objEn, boundaryWordZh, display, unitEn))
			}
			return out
		default:
			out := []string{
				fmt.Sprintf("把%s调到%s%s", targetZh, display, unitZh),
				fmt.Sprintf("将%s设置为%s%s", targetZh, display, unitZh),
				fmt.Sprintf("把%s调整为%s%s", targetZh, display, unitZh),
			}
			if boundaryWordZh != "" {
				out = append(out, fmt.Sprintf("把%s调到%s（%s%s）", targetZh, boundaryWordZh, display, unitZh))
			}
			return out
		}
	}
	// 字符串 / 数组 / 对象等
	lowerName := strings.ToLower(p.Name)
	if strings.Contains(lowerName, "ssid") || strings.Contains(lowerName, "network") {
		switch lang {
		case "en":
			return []string{
				fmt.Sprintf("connect to the Wi-Fi network named %s", display),
				fmt.Sprintf("join the Wi-Fi network %s", display),
			}
		case "mixed":
			return []string{
				fmt.Sprintf("连接到名为 %s 的 Wi-Fi 网络", display),
				fmt.Sprintf("connect 到 %s 这个 Wi-Fi", display),
			}
		default:
			return []string{
				fmt.Sprintf("连接到名为“%s”的无线网络", display),
				fmt.Sprintf("连接无线网络“%s”", display),
			}
		}
	}
	switch lang {
	case "en":
		return []string{
			fmt.Sprintf("set the %s %s to %s", objEn, labelEn, display),
			fmt.Sprintf("change the %s %s to %s", objEn, labelEn, display),
		}
	case "mixed":
		return []string{
			fmt.Sprintf("把 %s 的 %s 设置为 %s", objEn, labelEn, display),
			fmt.Sprintf("set %s %s to %s", objEn, labelEn, display),
		}
	default:
		return []string{
			fmt.Sprintf("把%s设置为“%s”", labelZh, display),
			fmt.Sprintf("将%s改成“%s”", labelZh, display),
		}
	}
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

var objectLabelMap = []struct{ key, zh, en string }{
	{"wifi", "Wi-Fi", "Wi-Fi"},
	{"wi_fi", "Wi-Fi", "Wi-Fi"},
	{"scanner", "扫描头", "scanner"},
	{"bluetooth", "蓝牙", "Bluetooth"},
	{"brightness", "屏幕亮度", "screen brightness"},
	{"volume", "音量", "volume"},
	{"flashlight", "手电筒", "flashlight"},
	{"torch", "手电筒", "flashlight"},
	{"gps", "GPS 定位", "GPS"},
	{"location", "定位", "location"},
	{"mobile_data", "移动数据", "mobile data"},
	{"airplane", "飞行模式", "airplane mode"},
	{"screen", "屏幕", "screen"},
	{"battery", "电池", "battery"},
	{"nfc", "NFC", "NFC"},
	{"hotspot", "热点", "hotspot"},
	{"camera", "摄像头", "camera"},
	{"microphone", "麦克风", "microphone"},
	{"speaker", "扬声器", "speaker"},
	{"vibration", "振动", "vibration"},
	{"do_not_disturb", "勿扰模式", "do not disturb mode"},
	{"rssi", "信号强度", "signal strength"},
}

var verbPrefixes = []string{
	"set_", "get_", "enable_", "disable_", "turn_on_", "turn_off_",
	"check_", "query_", "read_", "open_", "close_", "start_", "stop_",
	"switch_", "change_", "adjust_",
}

func objectLabels(tool *model.Tool) (string, string) {
	name := strings.ToLower(tool.Name)
	for _, item := range objectLabelMap {
		if strings.Contains(name, item.key) {
			return item.zh, item.en
		}
	}
	base := name
	for _, prefix := range verbPrefixes {
		if strings.HasPrefix(base, prefix) {
			base = strings.TrimPrefix(base, prefix)
			break
		}
	}
	base = strings.TrimSuffix(base, "_enabled")
	base = strings.TrimSuffix(base, "_state")
	readable := strings.ReplaceAll(base, "_", " ")
	if readable == "" {
		readable = strings.ReplaceAll(name, "_", " ")
	}
	zh := readable
	if tool.Category != "" && hasHan(tool.Category) {
		zh = tool.Category
	}
	return zh, readable
}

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
	params := parseParams(tool)
	combos := argumentCombos(params, false)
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
