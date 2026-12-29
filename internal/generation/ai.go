package generation

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"tooldatasetstudio/internal/model"
)

// AI 生成策略：系统先定目标 Tool 与参数值（复用模板引擎的合规取值），
// AI 只生成用户说法。标签由系统掌握，AI 不得自创 Tool/参数。

// AI 样本类型。rejection/clarification 的目标是 control Tool 调用。
const (
	AITypeStandard      = "standard"
	AITypeColloquial    = "colloquial"
	AITypeConcise       = "concise"
	AITypeBoundary      = "boundary"
	AITypeConfusing     = "confusing"
	AITypeClarification = "clarification"
	AITypeRejection     = "rejection"
)

// AITypes 是 AI 生成支持的样本类型集合。
var AITypes = map[string]bool{
	AITypeStandard: true, AITypeColloquial: true, AITypeConcise: true,
	AITypeBoundary: true, AITypeConfusing: true,
	AITypeClarification: true, AITypeRejection: true,
}

// ControlToolNames 是拒绝/澄清 control 工具名。
const (
	RejectToolName        = "reject_request"
	ClarificationToolName = "request_clarification"
)

// AIItem 是一条待 AI 写说法的生成计划项。
type AIItem struct {
	ID         int
	Tool       *model.Tool // 目标 Tool（拒绝/澄清时为 control Tool）
	Arguments  map[string]any
	Language   string
	SampleType string
	// ConfuseWith 是易混淆类型下与目标相近的 Tool（说法须带区分信息）。
	ConfuseWith *model.Tool
	// IntentTool 是澄清类型下用户真正想用的 Tool（说法信息不全/歧义）。
	IntentTool *model.Tool
	// Scene 是场景提示，帮助 AI 写出多样说法、减少重复。
	Scene string
	// Variation 是同一 Tool/参数的第几种说法序号。
	Variation int
}

var aiScenes = []string{
	"在仓库盘点时", "在办公室工位上", "出差途中", "设备刚开机时",
	"交接班时", "巡检现场", "网络不稳定时", "赶时间处理工单时",
	"新员工第一次使用设备", "夜班值守时", "客户现场演示时", "设备充电时",
}

// PlanAIItems 按默认语言比例（中文:英文:中英混合=4:4:2 中对应权重）规划。
func PlanAIItems(selected, all []model.Tool, languages, sampleTypes []string, target int) ([]AIItem, []string) {
	return PlanAIItemsWithWeights(selected, all, languages, nil, sampleTypes, target)
}

// PlanAIItemsWithWeights 按语言权重分配 target（最大余数法），
// 每种语言内部再按类型×Tool 轮转，保证语言比例准确、类型/Tool 覆盖均衡。
// selected 是用户选中的 Tool；all 是项目全部 Tool（找 control Tool 与易混淆配对）。
// 返回计划项与说明（如 control Tool 缺失、选中项被排除的原因）。
func PlanAIItemsWithWeights(selected, all []model.Tool, languages []string, weights map[string]int, sampleTypes []string, target int) ([]AIItem, []string) {
	var notes []string
	byName := map[string]*model.Tool{}
	for i := range all {
		byName[all[i].Name] = &all[i]
	}
	rejectTool := byName[RejectToolName]
	clarifyTool := byName[ClarificationToolName]

	var normalTools []*model.Tool
	for i := range selected {
		if selected[i].Name == RejectToolName || selected[i].Name == ClarificationToolName {
			continue
		}
		normalTools = append(normalTools, &selected[i])
	}

	// 构建桶：key 排序后轮转，第一圈先覆盖全部 Tool/类型组合。
	type bucket struct {
		sampleType string
		language   string
		tool       *model.Tool // 普通/易混淆/边界的目标；拒绝为 nil
	}
	buckets := map[string]*bucket{}
	var keys []string
	addBucket := func(sampleType, lang string, tool *model.Tool) {
		toolID := uint(0)
		if tool != nil {
			toolID = tool.ID
		}
		key := fmt.Sprintf("%s|%s|tool%06d", sampleType, lang, toolID)
		if _, ok := buckets[key]; !ok {
			buckets[key] = &bucket{sampleType: sampleType, language: lang, tool: tool}
			keys = append(keys, key)
		}
	}
	for _, t := range sampleTypes {
		switch t {
		case AITypeRejection:
			if rejectTool == nil {
				notes = append(notes, "项目中没有 reject_request Tool，已跳过不支持请求（拒绝）类型")
				continue
			}
			for _, lang := range languages {
				addBucket(t, lang, nil)
			}
		case AITypeClarification:
			if clarifyTool == nil {
				notes = append(notes, "项目中没有 request_clarification Tool，已跳过缺参数（澄清）类型")
				continue
			}
			if len(normalTools) == 0 {
				notes = append(notes, "缺参数（澄清）类型需要至少选择一个普通 Tool 作为意图来源，已跳过")
				continue
			}
			for _, lang := range languages {
				for _, tool := range normalTools {
					addBucket(t, lang, tool)
				}
			}
		default:
			for _, lang := range languages {
				for _, tool := range normalTools {
					addBucket(t, lang, tool)
				}
			}
		}
	}
	if len(keys) == 0 || target <= 0 {
		return nil, notes
	}
	sort.Strings(keys)

	comboCache := map[string][]map[string]any{}
	combosFor := func(tool *model.Tool, boundary bool) []map[string]any {
		key := fmt.Sprintf("%d|%v", tool.ID, boundary)
		if combos, ok := comboCache[key]; ok {
			return combos
		}
		combos := PlanArgumentCombos(tool, boundary)
		comboCache[key] = combos
		return combos
	}
	comboCursor := map[string]int{}
	nextArgs := func(tool *model.Tool, boundary bool) map[string]any {
		combos := combosFor(tool, boundary)
		key := fmt.Sprintf("%d|%v", tool.ID, boundary)
		idx := comboCursor[key]
		comboCursor[key]++
		// 组合轮换并跳步，避免相邻样本参数过于相近。
		args := combos[(idx*7+idx/3)%len(combos)]
		out := make(map[string]any, len(args))
		for k, v := range args {
			out[k] = v
		}
		return out
	}

	// 按语言配额规划：每种语言分到多少条由权重决定（4:4:2），
	// 语言内部按类型轮转取桶，先保证每种类型都轮到，再覆盖更多 Tool。
	// 若直接按桶键排序取前 N 条，排在前面的类型（如 boundary）会占满，
	// 目标数小于桶总数时其他类型一条都生成不到。
	keysByTypeLang := map[string][]string{}
	for _, key := range keys {
		b := buckets[key]
		k := b.sampleType + "|" + b.language
		keysByTypeLang[k] = append(keysByTypeLang[k], key)
	}
	quotas := AllocateLanguageCounts(languages, weights, target)

	items := make([]AIItem, 0, target)
	perBucketCount := map[string]int{}
	// Tool 均衡分配：主调用（普通/易混淆/边界等）与澄清意图分别计数，
	// 每条都挑当前条数最少的 Tool（同数时挑该类型×语言下最少的、
	// 最久未被选中的），保证任意前缀下每 Tool 条数偏差 ≤1。
	// 若按桶键顺序轮转，多语言×多类型时排在前面的 Tool 会被反复选中、
	// 后面的 Tool 可能一条都分不到。
	mainToolCount := map[uint]int{}
	intentToolCount := map[uint]int{}
	typeLangToolCount := map[string]int{}
	lastMainSeq := map[uint]int{}
	lastIntentSeq := map[uint]int{}
	seq := 0
	pickTool := func(sampleType, lang string, counts, lastSeq map[uint]int) *model.Tool {
		var best *model.Tool
		for _, tool := range normalTools {
			if best == nil {
				best = tool
				continue
			}
			key := sampleType + "|" + lang + "|" + fmt.Sprint(tool.ID)
			bestKey := sampleType + "|" + lang + "|" + fmt.Sprint(best.ID)
			switch {
			case counts[tool.ID] != counts[best.ID]:
				if counts[tool.ID] < counts[best.ID] {
					best = tool
				}
			case typeLangToolCount[key] != typeLangToolCount[bestKey]:
				if typeLangToolCount[key] < typeLangToolCount[bestKey] {
					best = tool
				}
			case lastSeq[tool.ID] < lastSeq[best.ID]:
				best = tool
			}
		}
		return best
	}
	for _, lang := range languages {
		var typeOrder []string
		for _, t := range sampleTypes {
			if len(keysByTypeLang[t+"|"+lang]) > 0 {
				typeOrder = append(typeOrder, t)
			}
		}
		if len(typeOrder) == 0 {
			continue
		}
		for n := 0; n < quotas[lang]; {
			progressed := false
			for _, sampleType := range typeOrder {
				if n >= quotas[lang] {
					break
				}
				// 拒绝不绑 Tool；澄清按意图 Tool 均衡；其余按主调用 Tool 均衡。
				var boundTool *model.Tool
				seq++
				switch sampleType {
				case AITypeRejection:
				case AITypeClarification:
					boundTool = pickTool(sampleType, lang, intentToolCount, lastIntentSeq)
					intentToolCount[boundTool.ID]++
					lastIntentSeq[boundTool.ID] = seq
				default:
					boundTool = pickTool(sampleType, lang, mainToolCount, lastMainSeq)
					mainToolCount[boundTool.ID]++
					lastMainSeq[boundTool.ID] = seq
				}
				toolID := uint(0)
				if boundTool != nil {
					toolID = boundTool.ID
					typeLangToolCount[sampleType+"|"+lang+"|"+fmt.Sprint(toolID)]++
				}
				key := fmt.Sprintf("%s|%s|tool%06d", sampleType, lang, toolID)
				b := buckets[key]
				count := perBucketCount[key]
				perBucketCount[key]++
				item := AIItem{
					ID:         len(items) + 1,
					Language:   b.language,
					SampleType: b.sampleType,
					Scene:      aiScenes[(len(items)*5+3)%len(aiScenes)],
					Variation:  count,
				}
				switch b.sampleType {
				case AITypeRejection:
					item.Tool = rejectTool
					item.Arguments = map[string]any{
						"reason":  pickEnumValue(rejectTool, "reason", "unsupported"),
						"message": "", // 由 AI reply 或系统兜底填充
					}
				case AITypeClarification:
					item.Tool = clarifyTool
					item.IntentTool = b.tool
					reason := "missing"
					if len(RequiredParamNames(b.tool)) == 0 {
						reason = "ambiguous"
					}
					item.Arguments = map[string]any{
						"reason":  pickEnumValue(clarifyTool, "reason", reason),
						"message": "",
					}
				default:
					item.Tool = b.tool
					item.Arguments = nextArgs(b.tool, b.sampleType == AITypeBoundary)
					if b.sampleType == AITypeConfusing {
						item.ConfuseWith = similarTool(b.tool, all)
					}
				}
				items = append(items, item)
				n++
				progressed = true
			}
			if !progressed {
				break
			}
		}
	}
	return items, notes
}

// pickEnumValue 从参数 enum 中挑含关键词的值；无 enum 时用关键词对应的
// 常规值兜底（unsupported_request 等），校验环节会如实报告不合规。
func pickEnumValue(tool *model.Tool, param, keyword string) string {
	values := ParamEnumValues(tool, param)
	for _, v := range values {
		if strings.Contains(v, keyword) {
			return v
		}
	}
	if len(values) > 0 {
		return values[0]
	}
	switch keyword {
	case "unsupported":
		return "unsupported_request"
	case "missing":
		return "missing_required_information"
	case "ambiguous":
		return "ambiguous_request"
	}
	return keyword
}

// similarTool 找与目标最易混淆的 Tool：同类别、名称 token 重叠多者优先。
func similarTool(target *model.Tool, all []model.Tool) *model.Tool {
	targetTokens := nameTokens(target.Name)
	var best *model.Tool
	bestScore := 0
	for i := range all {
		cand := &all[i]
		if cand.ID == target.ID || cand.Name == RejectToolName || cand.Name == ClarificationToolName {
			continue
		}
		score := 0
		if cand.Category == target.Category && target.Category != "" {
			score += 2
		}
		for tok := range nameTokens(cand.Name) {
			if targetTokens[tok] {
				score++
			}
		}
		if score > bestScore {
			bestScore = score
			best = cand
		}
	}
	if bestScore == 0 {
		return nil
	}
	return best
}

// ---- Prompt 组装 ----

var aiStyleInstructions = map[string]string{
	AITypeStandard:      "标准、清晰的指令说法",
	AITypeColloquial:    "口语化说法，可带语气词和省略，像真人随口说的",
	AITypeConcise:       "极简短的命令式说法，尽量短",
	AITypeBoundary:      "标准说法，但要把给定的边界参数值准确说出来",
	AITypeConfusing:     "说法要明确指向目标功能，并带上能与相近功能区分的信息，不要含糊",
	AITypeClarification: "说法故意信息不全或有歧义：省略关键参数或指代不明，让助手无法直接执行、需要反问澄清；不要把缺失的信息说出来",
	AITypeRejection:     "写一句与设备功能无关、助手不支持的请求（如订票、天气、闲聊、写诗、购物、查新闻等，轮换主题）",
}

var aiLanguageInstructions = map[string]string{
	"zh":    "用简体中文写",
	"en":    "用英文写（Write in English）",
	"mixed": "用中英混合写（中文为主，夹杂英文技术词，如 Wi-Fi、app、package 名）",
}

// BuildAIPrompt 组装一批生成项的 system/user 消息。
// 每项带编号，AI 须按编号返回 JSON 数组。
func BuildAIPrompt(items []AIItem) (system string, user string) {
	// 一批只含一种语言时在 system 里强调整批语言，模型更守规矩。
	batchLanguage := ""
	if len(items) > 0 {
		batchLanguage = items[0].Language
		for _, item := range items[1:] {
			if item.Language != batchLanguage {
				batchLanguage = ""
				break
			}
		}
	}
	languageRule := ""
	switch batchLanguage {
	case "zh":
		languageRule = "7. 本批全部用简体中文写，禁止整句英文（Wi-Fi、包名、SSID 等参数值与技术词除外）。"
	case "en":
		languageRule = "7. 本批全部用英文写（Write every text in English），禁止中文（参数值本身除外）。"
	case "mixed":
		languageRule = "7. 本批全部用中英混合写：中文为主，每条都要夹杂英文技术词（如 Wi-Fi、app、package 名）。"
	}
	systemLines := []string{
		"你是训练数据生成助手，为一个手持设备（PDA）语音/文本助手生成用户说法样本。",
		"系统已经决定每条样本的目标功能与参数值，你只负责写用户会说的话，不要改变功能与参数。",
		"严格要求：",
		"1. 只返回一个 JSON 数组，不要任何解释、不要 markdown 代码块。数组元素形如 {\"id\":1,\"text\":\"用户说法\",\"reply\":\"\"}。",
		"2. id 必须与输入编号一一对应，每条都要有，顺序不限。",
		"3. text 中禁止出现参数名、功能英文名等标识符（参数值本身如 Wi-Fi 名称、包名、路径可以出现）；布尔/枚举参数用自然语言表达（如开启/关闭）。",
		"4. 给定的参数值要自然地体现在说法里，不要编造额外参数，不要使用真实密码/密钥（给定值都是虚构的，照用即可）。",
		"5. 每条说法尽量彼此不同，避免重复句式；参考给出的场景提示变换语境，但不要把场景词生硬塞进句子。",
		"6. reply 仅在条目要求时填写（助手回复一句话），否则填空字符串。",
	}
	if languageRule != "" {
		systemLines = append(systemLines, languageRule)
	}
	system = strings.Join(systemLines, "\n")

	type promptItem struct {
		ID          int               `json:"id"`
		Language    string            `json:"语言要求"`
		Style       string            `json:"说法风格"`
		Scene       string            `json:"场景提示"`
		Function    string            `json:"目标功能说明,omitempty"`
		Params      map[string]any    `json:"参数值,omitempty"`
		ParamNotes  map[string]string `json:"参数含义,omitempty"`
		ConfuseWith string            `json:"易混淆的相近功能,omitempty"`
		Intent      string            `json:"用户意图功能,omitempty"`
		NeedReply   bool              `json:"需要填写reply,omitempty"`
	}
	promptItems := make([]promptItem, 0, len(items))
	for _, item := range items {
		pi := promptItem{
			ID:       item.ID,
			Language: aiLanguageInstructions[item.Language],
			Style:    aiStyleInstructions[item.SampleType],
			Scene:    item.Scene,
		}
		switch item.SampleType {
		case AITypeRejection:
			pi.NeedReply = true
			pi.Function = "助手不支持此类请求，需要礼貌拒绝；reply 写一句简短的拒绝回复，说明该功能不支持"
		case AITypeClarification:
			pi.NeedReply = true
			if item.IntentTool != nil {
				pi.Intent = describeTool(item.IntentTool)
			}
			pi.Function = "信息不足，需要反问澄清；reply 写一句向用户追问缺失信息的回复"
		default:
			pi.Function = describeTool(item.Tool)
			if len(item.Arguments) > 0 {
				pi.Params = item.Arguments
				if notes := ParamDescriptions(item.Tool); len(notes) > 0 {
					pi.ParamNotes = notes
				}
			}
			if item.ConfuseWith != nil {
				pi.ConfuseWith = describeTool(item.ConfuseWith)
			}
		}
		promptItems = append(promptItems, pi)
	}
	payload, _ := json.MarshalIndent(promptItems, "", "  ")
	user = "请为以下每条生成用户说法，返回 JSON 数组：\n" + string(payload)
	return system, user
}

func describeTool(tool *model.Tool) string {
	if tool == nil {
		return ""
	}
	desc := strings.TrimSpace(tool.Description)
	if desc == "" {
		desc = tool.Name
	}
	if tool.Category != "" {
		return fmt.Sprintf("【%s】%s", tool.Category, desc)
	}
	return desc
}

// ---- 返回解析 ----

// AIResult 是 AI 返回的一条说法。
type AIResult struct {
	ID    int    `json:"id"`
	Text  string `json:"text"`
	Reply string `json:"reply"`
}

// ParseAIResults 解析 AI 返回文本为 id → 结果映射。
// 容忍 markdown 代码块、数组外多余文字、{"items":[...]} 包裹形式。
func ParseAIResults(content string) (map[int]AIResult, error) {
	s := strings.TrimSpace(content)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	s = strings.TrimSpace(s)

	var list []AIResult
	// 用 Decoder 只读第一个 JSON 值，容忍数组后跟解释文字/多余括号
	// （此前用 LastIndex("]") 切片，尾部文字含 ] 时会把垃圾一起切进来）。
	decodeFirst := func(start int, v any) error {
		if start < 0 {
			return fmt.Errorf("not found")
		}
		return json.NewDecoder(strings.NewReader(s[start:])).Decode(v)
	}
	arrayErr := decodeFirst(strings.Index(s, "["), &list)
	if arrayErr != nil {
		var wrapped struct {
			Items   []AIResult `json:"items"`
			Results []AIResult `json:"results"`
		}
		if err := decodeFirst(strings.Index(s, "{"), &wrapped); err != nil {
			if strings.Contains(s, "[") {
				return nil, fmt.Errorf("AI 返回的 JSON 数组解析失败：%v", arrayErr)
			}
			return nil, fmt.Errorf("AI 返回内容中找不到 JSON 数组")
		}
		list = append(wrapped.Items, wrapped.Results...)
	}
	out := map[int]AIResult{}
	for _, r := range list {
		r.Text = strings.TrimSpace(r.Text)
		r.Reply = strings.TrimSpace(r.Reply)
		if r.ID > 0 && r.Text != "" {
			out[r.ID] = r
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("AI 返回的 JSON 中没有有效的说法条目")
	}
	return out, nil
}

// DefaultControlMessage 是拒绝/澄清样本 message 的系统兜底文案。
func DefaultControlMessage(sampleType, language string) string {
	if sampleType == AITypeRejection {
		if language == "en" {
			return "Sorry, that request is not supported on this device."
		}
		return "抱歉，该请求不在本设备支持的功能范围内。"
	}
	if language == "en" {
		return "Could you provide more details so I can help?"
	}
	return "请补充一下具体信息，我再帮您处理。"
}
