package generation

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

// DefaultLanguageWeights 是未传 language_weights 时的默认比例：
// 中文:英文:中英混合 = 4:4:2。
var DefaultLanguageWeights = map[string]int{"zh": 4, "en": 4, "mixed": 2}

var languageOrder = []string{"zh", "en", "mixed"}

// ResolveLanguageWeights 校验并补全语言权重。
// languages 去重并保持传入顺序；weights 中未选语言忽略，
// 已选语言未给出权重时用默认值（单语言即全量）。
func ResolveLanguageWeights(languages []string, weights map[string]int) ([]string, map[string]int, error) {
	seen := map[string]bool{}
	var langs []string
	for _, lang := range languages {
		if _, ok := DefaultLanguageWeights[lang]; !ok {
			return nil, nil, fmt.Errorf("language 必须是 zh、en 或 mixed: %s", lang)
		}
		if !seen[lang] {
			seen[lang] = true
			langs = append(langs, lang)
		}
	}
	for lang, w := range weights {
		if _, ok := DefaultLanguageWeights[lang]; !ok {
			return nil, nil, fmt.Errorf("language_weights 包含未知语言: %s", lang)
		}
		if w < 0 || w > 100 {
			return nil, nil, fmt.Errorf("language_weights[%s] 必须在 0 到 100 之间", lang)
		}
	}
	resolved := map[string]int{}
	total := 0
	for _, lang := range langs {
		w, ok := weights[lang]
		if !ok {
			w = DefaultLanguageWeights[lang]
		}
		resolved[lang] = w
		total += w
	}
	if len(langs) > 0 && total == 0 {
		return nil, nil, fmt.Errorf("已选语言的比例不能全为 0")
	}
	return langs, resolved, nil
}

// AllocateLanguageCounts 按权重把 target 分配到各语言（最大余数法凑整）。
// 权重为 0 的语言分 0；target 不小于正权重语言数时，每种正权重语言至少 1 条。
func AllocateLanguageCounts(languages []string, weights map[string]int, target int) map[string]int {
	counts := map[string]int{}
	if target <= 0 {
		for _, lang := range languages {
			counts[lang] = 0
		}
		return counts
	}
	_, resolved, err := ResolveLanguageWeights(languages, weights)
	if err != nil {
		return counts
	}
	totalWeight := 0
	var positive []string
	for _, lang := range languages {
		if resolved[lang] > 0 {
			positive = append(positive, lang)
			totalWeight += resolved[lang]
		}
		counts[lang] = 0
	}
	if totalWeight == 0 {
		return counts
	}
	type remainder struct {
		lang string
		frac float64
	}
	var rems []remainder
	assigned := 0
	for _, lang := range positive {
		exact := float64(target) * float64(resolved[lang]) / float64(totalWeight)
		base := int(math.Floor(exact))
		counts[lang] = base
		assigned += base
		rems = append(rems, remainder{lang, exact - float64(base)})
	}
	// 余数大者优先补 1；并列时按 zh/en/mixed 固定顺序，保证可复现。
	orderIndex := map[string]int{"zh": 0, "en": 1, "mixed": 2}
	sort.SliceStable(rems, func(i, j int) bool {
		if rems[i].frac != rems[j].frac {
			return rems[i].frac > rems[j].frac
		}
		return orderIndex[rems[i].lang] < orderIndex[rems[j].lang]
	})
	for i := 0; assigned < target && i < len(rems); i++ {
		counts[rems[i].lang]++
		assigned++
	}
	// 小目标保底：每种正权重语言至少 1 条，从当前最多者匀出。
	if target >= len(positive) {
		for _, lang := range positive {
			if counts[lang] > 0 {
				continue
			}
			donor := ""
			for _, cand := range positive {
				if counts[cand] > 1 && (donor == "" || counts[cand] > counts[donor]) {
					donor = cand
				}
			}
			if donor == "" {
				break
			}
			counts[donor]--
			counts[lang] = 1
		}
	}
	return counts
}

// ---- 生成后语言判定 ----

// techTerms 是中文说法里正常出现、不应把样本判成英文的技术词。
var techTerms = []string{
	"wi-fi", "wifi", "wlan", "app", "apk", "nfc", "gps", "usb", "ssid",
	"dns", "vpn", "ip", "bluetooth", "android", "pda", "sim", "led",
}

func countHanLatin(s string) (han, latin int) {
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r):
			han++
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z'):
			latin++
		}
	}
	return han, latin
}

// stripArgumentValues 去掉说法中出现的字符串参数值（如包名、SSID、路径），
// 判定语言时不把参数值本身的英文/中文算进说法语言。
func stripArgumentValues(text string, args map[string]any) string {
	out := text
	for _, v := range args {
		if s, ok := v.(string); ok && len([]rune(strings.TrimSpace(s))) >= 2 {
			out = strings.ReplaceAll(out, s, " ")
			// 参数值大小写被 AI 改动时也尽量剔除。
			lowerOut, lowerVal := strings.ToLower(out), strings.ToLower(s)
			for {
				idx := strings.Index(lowerOut, lowerVal)
				if idx < 0 {
					break
				}
				out = out[:idx] + " " + out[idx+len(s):]
				lowerOut = strings.ToLower(out)
			}
		}
	}
	return out
}

// MatchesLanguage 宽松判定说法是否符合目标语言，明显不符才返回 false：
//   - zh：须有汉字；剔除参数值与技术词后，汉字占比过低且汉字很少才判不符
//     （英文句子冒充中文通常零汉字，直接不符；带包名/SSID 的中文句不误杀）
//   - en：剔除参数值后基本无汉字
//   - mixed：汉字与英文并存（参数值/技术词的英文也算，表面即中英混合）
func MatchesLanguage(text, language string, args map[string]any) bool {
	switch language {
	case "en":
		han, latin := countHanLatin(stripArgumentValues(text, args))
		return han == 0 && latin >= 2
	case "mixed":
		han, latin := countHanLatin(text)
		return han >= 1 && latin >= 2
	default: // zh
		stripped := stripArgumentValues(text, args)
		lower := strings.ToLower(stripped)
		for _, term := range techTerms {
			lower = strings.ReplaceAll(lower, term, " ")
		}
		han, latin := countHanLatin(lower)
		if han == 0 {
			return false
		}
		if han >= 4 {
			return true
		}
		return float64(han)/float64(han+latin) >= 0.2
	}
}

// LanguageLabel 是语言代码的中文名，用于任务摘要。
func LanguageLabel(lang string) string {
	switch lang {
	case "en":
		return "英文"
	case "mixed":
		return "中英混合"
	default:
		return "中文"
	}
}

// GroupAIItemsByLanguage 把计划项按语言分组再切批：一批只含一种语言，
// 避免一批内语言混杂导致模型不遵守语言要求。组内保持原顺序，
// 语言组顺序按 zh/en/mixed（计划中出现的其他语言追加在后）。
func GroupAIItemsByLanguage(items []AIItem, size int) [][]AIItem {
	if size <= 0 {
		size = 10
	}
	byLang := map[string][]AIItem{}
	var extra []string
	for _, item := range items {
		if _, ok := byLang[item.Language]; !ok {
			known := false
			for _, lang := range languageOrder {
				if lang == item.Language {
					known = true
				}
			}
			if !known {
				extra = append(extra, item.Language)
			}
		}
		byLang[item.Language] = append(byLang[item.Language], item)
	}
	var batches [][]AIItem
	for _, lang := range append(append([]string(nil), languageOrder...), extra...) {
		group := byLang[lang]
		for i := 0; i < len(group); i += size {
			end := i + size
			if end > len(group) {
				end = len(group)
			}
			batches = append(batches, group[i:end])
		}
	}
	return batches
}
