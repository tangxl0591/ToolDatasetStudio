package api

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"tooldatasetstudio/internal/ai"
	"tooldatasetstudio/internal/generation"
	"tooldatasetstudio/internal/model"
)

// 模型能力测试：用内置示例 Tool 构造固定探针（中文/英文/中英混合各一批、
// 每批 10 条，覆盖标准/口语/澄清/拒绝），串行调用当前 AI 配置，
// 复用正式生成的 prompt、解析与语言校验，测单批耗时、JSON 遵从与语言遵从。
// 探针样本不入库。同步等待返回：3 批串行，慢模型约 1–3 分钟，
// 前端 fetch 无默认超时，不会中途断开。

type capabilityBatchResult struct {
	Language      string  `json:"language"`
	LanguageLabel string  `json:"language_label"`
	DurationMs    int64   `json:"duration_ms"`
	RequestOK     bool    `json:"request_ok"`
	ParseOK       bool    `json:"parse_ok"`
	Expected      int     `json:"expected"`
	Returned      int     `json:"returned"`
	LanguagePass  int     `json:"language_pass"`
	LanguageRate  float64 `json:"language_rate"`
	Error         string  `json:"error,omitempty"`
}

type capabilityExample struct {
	Language   string `json:"language"`
	SampleType string `json:"sample_type"`
	Text       string `json:"text"`
}

type capabilityReport struct {
	Model                  string                  `json:"model"`
	Batches                []capabilityBatchResult `json:"batches"`
	AvgBatchMs             int64                   `json:"avg_batch_ms"`
	MaxBatchMs             int64                   `json:"max_batch_ms"`
	ParseSuccessRate       float64                 `json:"parse_success_rate"`
	LanguageRate           float64                 `json:"language_rate"`
	Examples               []capabilityExample     `json:"examples"`
	Verdict                string                  `json:"verdict"` // 够用 / 勉强 / 不建议
	RecommendedConcurrency int                     `json:"recommended_concurrency"`
	ConcurrencyLabel       string                  `json:"concurrency_label"`
	RecommendedTimeoutSec  int                     `json:"recommended_timeout_seconds"`
	Notes                  []string                `json:"notes"`
}

// probeTools 是探针用的内置示例 Tool，不依赖用户项目数据。
func probeTools() (wifi, brightness, connect, volume, reject, clarify *model.Tool) {
	mk := func(id uint, name, category, desc, schema string) *model.Tool {
		return &model.Tool{ID: id, Name: name, Category: category, Description: desc, SchemaJSON: schema}
	}
	wifi = mk(1, "set_wifi", "Wi-Fi", "开关 Wi-Fi",
		`{"type":"object","properties":{"enabled":{"type":"boolean","description":"true 开启，false 关闭"}},"required":["enabled"]}`)
	brightness = mk(2, "set_brightness", "Display", "设置屏幕亮度",
		`{"type":"object","properties":{"percent":{"type":"integer","minimum":1,"maximum":100,"description":"亮度百分比 1-100"}},"required":["percent"]}`)
	connect = mk(3, "connect_wifi", "Wi-Fi", "连接指定 Wi-Fi 网络",
		`{"type":"object","properties":{"ssid":{"type":"string","description":"Wi-Fi 名称"}},"required":["ssid"]}`)
	volume = mk(4, "set_volume", "Sound", "设置音量",
		`{"type":"object","properties":{"level":{"type":"integer","minimum":0,"maximum":100,"description":"音量 0-100"}},"required":["level"]}`)
	reject = mk(5, generation.RejectToolName, "Control", "Reject an unsupported request.",
		`{"type":"object","properties":{"reason":{"type":"string","enum":["unsupported_request"]},"message":{"type":"string"}},"required":["reason","message"]}`)
	clarify = mk(6, generation.ClarificationToolName, "Control", "Ask the user for missing information.",
		`{"type":"object","properties":{"reason":{"type":"string","enum":["ambiguous_request","missing_required_information"]},"message":{"type":"string"}},"required":["reason","message"]}`)
	return
}

// probeItems 构造一种语言的一批探针（10 条：标准 3、口语 3、澄清 2、拒绝 2）。
func probeItems(language string) []generation.AIItem {
	wifi, brightness, connect, volume, reject, clarify := probeTools()
	item := func(id int, tool *model.Tool, args map[string]any, sampleType string) generation.AIItem {
		return generation.AIItem{
			ID: id, Tool: tool, Arguments: args,
			Language: language, SampleType: sampleType,
			Scene: "在仓库盘点时",
		}
	}
	items := []generation.AIItem{
		item(1, wifi, map[string]any{"enabled": true}, generation.AITypeStandard),
		item(2, brightness, map[string]any{"percent": 70}, generation.AITypeStandard),
		item(3, volume, map[string]any{"level": 40}, generation.AITypeStandard),
		item(4, wifi, map[string]any{"enabled": false}, generation.AITypeColloquial),
		item(5, connect, map[string]any{"ssid": "OfficeWiFi"}, generation.AITypeColloquial),
		item(6, brightness, map[string]any{"percent": 30}, generation.AITypeColloquial),
		item(7, clarify, map[string]any{"reason": "missing_required_information", "message": ""}, generation.AITypeClarification),
		item(8, clarify, map[string]any{"reason": "missing_required_information", "message": ""}, generation.AITypeClarification),
		item(9, reject, map[string]any{"reason": "unsupported_request", "message": ""}, generation.AITypeRejection),
		item(10, reject, map[string]any{"reason": "unsupported_request", "message": ""}, generation.AITypeRejection),
	}
	items[6].IntentTool = connect
	items[7].IntentTool = brightness
	return items
}

// capabilityVerdict 按解析率、语言遵从率与最慢批耗时给出结论与建议参数。
func capabilityVerdict(avgMs, maxMs int64, parseRate, languageRate float64, anyRequestOK bool) (verdict string, concurrency int, concurrencyLabel string, timeoutSec int, notes []string) {
	// 并发建议按平均批耗时。
	switch {
	case avgMs < 15000:
		concurrency, concurrencyLabel = 4, "3–5"
	case avgMs <= 40000:
		concurrency, concurrencyLabel = 2, "2"
	default:
		concurrency, concurrencyLabel = 1, "1"
	}
	// 超时建议：最慢批耗时×2，向上取整到 30/60/120/180 档。
	needSec := float64(maxMs) / 1000 * 2
	timeoutSec = 180
	for _, tier := range []int{30, 60, 120, 180} {
		if needSec <= float64(tier) {
			timeoutSec = tier
			break
		}
	}
	switch {
	case !anyRequestOK || parseRate < 2.0/3.0 || languageRate < 0.7 || maxMs > 120000:
		verdict = "不建议"
	case parseRate < 1 || languageRate < 0.9 || maxMs > 40000:
		verdict = "勉强"
	default:
		verdict = "够用"
	}
	if !anyRequestOK {
		notes = append(notes, "三批请求全部失败，先检查 Base URL、模型名与代理是否在运行，再测能力。")
	}
	if parseRate < 1 {
		notes = append(notes, fmt.Sprintf("JSON 解析成功率 %.0f%%：正式生成时坏批会整批失败重跑，失败率会偏高。", parseRate*100))
	}
	if languageRate < 0.9 {
		notes = append(notes, fmt.Sprintf("语言遵从率 %.0f%%：不符的说法会被语言校验丢弃，生成总量需多备一些补齐。", languageRate*100))
	}
	if maxMs > 40000 {
		notes = append(notes, "单批偏慢：并发降到建议值、超时调到建议值；写说法不需要深度推理，换普通对话模型通常快很多。")
	}
	if verdict == "够用" {
		notes = append(notes, "速度、JSON 与语言遵从都过关，可按建议并发/超时直接批量生成。")
	}
	return
}

// runCapabilityProbe 串行跑三批探针并汇总报告。chat 可注入便于测试。
func runCapabilityProbe(ctx context.Context, settings ai.Settings,
	chat func(ctx context.Context, system, user string) (string, error)) capabilityReport {
	report := capabilityReport{Model: settings.Model}
	var totalMs, maxMs int64
	parseOKBatches, langPass, langTotal := 0, 0, 0
	anyRequestOK := false
	for _, language := range []string{"zh", "en", "mixed"} {
		items := probeItems(language)
		system, user := generation.BuildAIPrompt(items)
		batch := capabilityBatchResult{
			Language: language, LanguageLabel: generation.LanguageLabel(language),
			Expected: len(items),
		}
		started := time.Now()
		content, err := chat(ctx, system, user)
		batch.DurationMs = time.Since(started).Milliseconds()
		totalMs += batch.DurationMs
		if batch.DurationMs > maxMs {
			maxMs = batch.DurationMs
		}
		if err != nil {
			batch.Error = err.Error()
			report.Batches = append(report.Batches, batch)
			langTotal += len(items)
			continue
		}
		batch.RequestOK = true
		anyRequestOK = true
		results, parseErr := generation.ParseAIResults(content)
		if parseErr != nil {
			batch.Error = parseErr.Error()
			report.Batches = append(report.Batches, batch)
			langTotal += len(items)
			continue
		}
		batch.ParseOK = true
		parseOKBatches++
		for _, item := range items {
			langTotal++
			result, ok := results[item.ID]
			if !ok {
				continue
			}
			batch.Returned++
			if generation.MatchesLanguage(result.Text, item.Language, item.Arguments) {
				batch.LanguagePass++
				langPass++
			}
			if len(report.Examples) < 5 &&
				(item.SampleType == generation.AITypeStandard || item.SampleType == generation.AITypeColloquial) {
				report.Examples = append(report.Examples, capabilityExample{
					Language: item.Language, SampleType: item.SampleType, Text: result.Text,
				})
			}
		}
		batch.LanguageRate = roundRate(batch.LanguagePass, batch.Expected)
		report.Batches = append(report.Batches, batch)
	}
	report.AvgBatchMs = totalMs / 3
	report.MaxBatchMs = maxMs
	report.ParseSuccessRate = roundRate(parseOKBatches, 3)
	report.LanguageRate = roundRate(langPass, langTotal)
	report.Verdict, report.RecommendedConcurrency, report.ConcurrencyLabel,
		report.RecommendedTimeoutSec, report.Notes = capabilityVerdict(
		report.AvgBatchMs, report.MaxBatchMs, report.ParseSuccessRate, report.LanguageRate, anyRequestOK)
	return report
}

func roundRate(pass, total int) float64 {
	if total == 0 {
		return 0
	}
	return math.Round(float64(pass)/float64(total)*1000) / 1000
}

// capabilityTestAISettings 用表单当前值（Key 留空则用已保存的）跑模型能力探针。
func (s *Server) capabilityTestAISettings(c *gin.Context) {
	var in aiSettingsInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	saved, err := s.loadAISettings()
	if err != nil {
		failInternal(c, err)
		return
	}
	if in.BaseURL == "" {
		in.BaseURL = saved.BaseURL
	}
	if in.Model == "" {
		in.Model = saved.Model
	}
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = saved.TimeoutSeconds
	}
	if in.Concurrency == 0 {
		in.Concurrency = saved.Concurrency
	}
	settings := mergeAISettingsInput(saved, in)
	if settings.BaseURL == "" || settings.Model == "" {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请先填写 Base URL 与模型名，再测模型能力", nil)
		return
	}
	// 探针单批超时：至少 60 秒测出真实耗时（设置更小也先测准再建议），
	// 封顶 180 秒控制总时长；三批串行最坏约 9 分钟，正常 1–3 分钟。
	probeTimeout := settings.TimeoutSeconds
	if probeTimeout < 60 {
		probeTimeout = 60
	}
	if probeTimeout > 180 {
		probeTimeout = 180
	}
	probeSettings := settings
	probeSettings.TimeoutSeconds = probeTimeout
	client := ai.NewClient(probeSettings)
	report := runCapabilityProbe(c.Request.Context(), settings,
		func(ctx context.Context, system, user string) (string, error) {
			batchCtx, cancel := context.WithTimeout(ctx, time.Duration(probeTimeout)*time.Second)
			defer cancel()
			return client.Chat(batchCtx, []ai.Message{
				{Role: "system", Content: system},
				{Role: "user", Content: user},
			}, 0.9, 4096)
		})
	ok(c, http.StatusOK, report)
}
