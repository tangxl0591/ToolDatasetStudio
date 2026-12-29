package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"tooldatasetstudio/internal/ai"
	"tooldatasetstudio/internal/generation"
	"tooldatasetstudio/internal/model"
	"tooldatasetstudio/internal/validation"
)

// AI 生成：系统先定目标 Tool 与参数，AI 只写用户说法（见 generation.PlanAIItems）。
// 任务异步执行，前端轮询 GET /generation-tasks/:id 看进度；
// API 出错时已成功样本保留，任务标记 partial/failed。

const aiBatchSize = 10

type aiGenerationInput struct {
	ToolIDs         []uint         `json:"tool_ids"`
	Languages       []string       `json:"languages"`
	LanguageWeights map[string]int `json:"language_weights"`
	SampleTypes     []string       `json:"sample_types"`
	TargetCount     int            `json:"target_count"`
	// TargetPerTool > 0 时按每 Tool 条数换算总目标，优先于 TargetCount。
	TargetPerTool int `json:"target_per_tool"`
}

func (s *Server) createAIGenerationTask(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	var in aiGenerationInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	task, errMsg := s.startAIGeneration(projectID, in)
	if errMsg != "" {
		fail(c, http.StatusBadRequest, CodeBadRequest, errMsg, nil)
		return
	}
	ok(c, http.StatusCreated, toGenerationTaskDTO(task))
}

// retryGenerationTask 按原配置重新发起 AI 生成任务（失败重试）。
func (s *Server) retryGenerationTask(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	var task model.GenerationTask
	err := s.db.First(&task, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		failNotFound(c, "生成任务")
		return
	}
	if err != nil {
		failInternal(c, err)
		return
	}
	var config struct {
		Source          string         `json:"source"`
		ToolIDs         []uint         `json:"tool_ids"`
		Languages       []string       `json:"languages"`
		LanguageWeights map[string]int `json:"language_weights"`
		SampleTypes     []string       `json:"sample_types"`
		TargetCount     int            `json:"target_count"`
		TargetPerTool   int            `json:"target_per_tool"`
	}
	if err := json.Unmarshal([]byte(task.ConfigJSON), &config); err != nil || config.Source != "ai" {
		fail(c, http.StatusBadRequest, CodeBadRequest, "只有 AI 生成任务支持重试，模板任务请在数据生成页重新发起", nil)
		return
	}
	newTask, errMsg := s.startAIGeneration(task.ProjectID, aiGenerationInput{
		ToolIDs: config.ToolIDs, Languages: config.Languages,
		LanguageWeights: config.LanguageWeights,
		SampleTypes:     config.SampleTypes, TargetCount: config.TargetCount,
		TargetPerTool: config.TargetPerTool,
	})
	if errMsg != "" {
		fail(c, http.StatusBadRequest, CodeBadRequest, errMsg, nil)
		return
	}
	ok(c, http.StatusCreated, toGenerationTaskDTO(newTask))
}

// startAIGeneration 校验输入、建任务并启动后台执行。errMsg 非空表示输入不合法。
func (s *Server) startAIGeneration(projectID uint, in aiGenerationInput) (*model.GenerationTask, string) {
	languages := in.Languages
	if len(languages) == 0 {
		languages = []string{"zh"}
	}
	languages, languageWeights, err := generation.ResolveLanguageWeights(languages, in.LanguageWeights)
	if err != nil {
		return nil, err.Error()
	}
	sampleTypes := in.SampleTypes
	if len(sampleTypes) == 0 {
		sampleTypes = []string{generation.AITypeStandard}
	}
	for _, t := range sampleTypes {
		if !generation.AITypes[t] {
			return nil, "AI 生成不支持样本类型 " + t + "（支持 standard/colloquial/concise/boundary/confusing/clarification/rejection）"
		}
	}
	settings, err := s.loadAISettings()
	if err != nil {
		return nil, "读取 AI 设置失败，请稍后重试"
	}
	if !settings.Configured() {
		return nil, "尚未配置 AI 服务：请先到「设置」页填写 Base URL 与模型名（DeepSeek 或 cc-switch 本地代理），并测试连接"
	}

	var allTools []model.Tool
	if err := s.db.Where("project_id = ?", projectID).Order("id ASC").Find(&allTools).Error; err != nil {
		return nil, "读取项目 Tool 失败，请稍后重试"
	}
	byID := map[uint]*model.Tool{}
	byName := map[string]*model.Tool{}
	for i := range allTools {
		byID[allTools[i].ID] = &allTools[i]
		byName[allTools[i].Name] = &allTools[i]
	}
	var selected []model.Tool
	seenToolID := map[uint]bool{}
	for _, id := range in.ToolIDs {
		tool, ok := byID[id]
		if !ok {
			return nil, "所选 Tool 中有不存在或不属于该项目的条目"
		}
		if seenToolID[id] {
			continue
		}
		seenToolID[id] = true
		selected = append(selected, *tool)
	}
	needsNormal := false
	for _, t := range sampleTypes {
		switch t {
		case generation.AITypeRejection:
			if byName[generation.RejectToolName] == nil {
				return nil, "项目中没有 reject_request Tool，无法生成不支持请求（拒绝）样本，请先导入或新建该 Tool，或取消该类型"
			}
		case generation.AITypeClarification:
			if byName[generation.ClarificationToolName] == nil {
				return nil, "项目中没有 request_clarification Tool，无法生成缺参数（澄清）样本，请先导入或新建该 Tool，或取消该类型"
			}
			needsNormal = true
		default:
			needsNormal = true
		}
	}
	normalCount := 0
	for _, tool := range selected {
		if tool.Name != generation.RejectToolName && tool.Name != generation.ClarificationToolName {
			normalCount++
		}
	}
	if needsNormal && normalCount == 0 {
		return nil, "请至少选择一个普通 Tool（仅生成不支持请求/拒绝样本时可不选）"
	}
	target, errMsg := resolveGenerationTarget(s.maxGenerationTarget, in.TargetCount, in.TargetPerTool, len(selected))
	if errMsg != "" {
		return nil, errMsg
	}

	config := map[string]any{
		"source": "ai", "tool_ids": in.ToolIDs, "languages": languages,
		"language_weights": languageWeights,
		"sample_types":     sampleTypes, "target_count": target,
		"target_per_tool": in.TargetPerTool,
		"provider":        settings.Provider, "model": settings.Model,
	}
	configJSON, _ := validation.MarshalJSONValue(config)
	now := time.Now()
	task := model.GenerationTask{
		ProjectID: projectID, Status: "running", ConfigJSON: configJSON,
		RequestedCount: target, StartedAt: &now,
	}
	if err := s.db.Create(&task).Error; err != nil {
		return nil, "创建生成任务失败，请稍后重试"
	}

	go s.runAIGeneration(task.ID, projectID, selected, allTools, languages, languageWeights, sampleTypes, target, settings)
	return &task, ""
}

func (s *Server) runAIGeneration(taskID, projectID uint, selected, allTools []model.Tool,
	languages []string, languageWeights map[string]int, sampleTypes []string, target int, settings ai.Settings) {

	// 多规划约 10% 候选补偿重复/失败，成功达到目标后不再发起新批次。
	planTarget := target + max(5, target/10)
	items, notes := generation.PlanAIItemsWithWeights(selected, allTools, languages, languageWeights, sampleTypes, planTarget)
	// 每种语言的成功配额按权重分配，超额候选不入库，保证最终比例。
	languageQuotas := generation.AllocateLanguageCounts(languages, languageWeights, target)

	// 已有样本哈希与文本映射，用于去重与冲突预检。
	existing := map[string]bool{}
	existingTextHashes := map[string]map[string]bool{}
	var existingSamples []model.Sample
	_ = s.db.Model(&model.Sample{}).Where("project_id = ?", projectID).
		Select("normalized_text", "normalized_hash").Find(&existingSamples)
	for _, sample := range existingSamples {
		existing[sample.NormalizedHash] = true
		if existingTextHashes[sample.NormalizedText] == nil {
			existingTextHashes[sample.NormalizedText] = map[string]bool{}
		}
		existingTextHashes[sample.NormalizedText][sample.NormalizedHash] = true
	}

	var mu sync.Mutex
	success, failed, skipped := 0, 0, 0
	successByLanguage := map[string]int{}
	languageRejected := 0
	var summaryLines []string
	addNote := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		if len(summaryLines) < 20 {
			summaryLines = append(summaryLines, line)
		}
	}
	for _, note := range notes {
		addNote(note)
	}
	// updateProgress 落库进度；batchSuccess >= 0 时同时记录最近一批动态，
	// 供前端显示「最近一批完成于…/耗时…/成功 N 条」。
	updateProgress := func(batchStarted time.Time, batchSuccess int) {
		mu.Lock()
		suc, fai, ski := success, failed, skipped
		summary := strings.Join(summaryLines, "\n")
		mu.Unlock()
		updates := map[string]any{
			"success_count": suc, "failed_count": fai, "skipped_count": ski,
			"error_summary": summary,
		}
		if batchSuccess >= 0 {
			now := time.Now()
			updates["last_batch_at"] = &now
			updates["last_batch_duration_ms"] = now.Sub(batchStarted).Milliseconds()
			updates["last_batch_success"] = batchSuccess
		}
		s.db.Model(&model.GenerationTask{}).Where("id = ?", taskID).Updates(updates)
	}
	reachedTarget := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return success >= target
	}

	// insertResult 把一条 AI 说法组装成样本并落库，返回是否计入成功。
	insertResult := func(item generation.AIItem, result generation.AIResult) bool {
		// 生成后语言校验：明显不符（如英文冒充中文）丢弃计失败，不入库。
		if !generation.MatchesLanguage(result.Text, item.Language, item.Arguments) {
			mu.Lock()
			failed++
			languageRejected++
			if languageRejected <= 3 && len(summaryLines) < 20 {
				summaryLines = append(summaryLines, fmt.Sprintf(
					"语言不符丢弃（应为%s）：%q", generation.LanguageLabel(item.Language),
					truncateRunes(result.Text, 60)))
			}
			mu.Unlock()
			return false
		}
		args := make(map[string]any, len(item.Arguments))
		for k, v := range item.Arguments {
			args[k] = v
		}
		if item.SampleType == generation.AITypeRejection || item.SampleType == generation.AITypeClarification {
			message := strings.TrimSpace(result.Reply)
			if message == "" {
				message = generation.DefaultControlMessage(item.SampleType, item.Language)
			}
			if runes := []rune(message); len(runes) > 300 {
				message = string(runes[:300])
			}
			args["message"] = message
		}
		sample, validationResult := prepareSample(projectID, sampleFields{
			Tool: item.Tool, ToolName: item.Tool.Name, UserText: result.Text,
			Arguments: args, Language: item.Language,
			SampleType: item.SampleType, Source: "ai",
		}, &taskID)

		mu.Lock()
		defer mu.Unlock()
		if success >= target || successByLanguage[item.Language] >= languageQuotas[item.Language] {
			return false
		}
		if existing[sample.NormalizedHash] {
			skipped++
			return false
		}
		if hashes, ok := existingTextHashes[sample.NormalizedText]; ok && !hashes[sample.NormalizedHash] {
			skipped++
			if len(summaryLines) < 20 {
				summaryLines = append(summaryLines, fmt.Sprintf(
					"冲突预检跳过（%s）：%q 与已有样本同文本不同目标调用，未入库",
					item.Tool.Name, truncateRunes(result.Text, 60)))
			}
			return false
		}
		if !validationResult.Valid {
			failed++
			if len(summaryLines) < 20 {
				msgs := make([]string, len(validationResult.Errors))
				for i, e := range validationResult.Errors {
					msgs[i] = e.Path + ": " + e.Message
				}
				summaryLines = append(summaryLines, fmt.Sprintf(
					"候选（%s）%q 校验失败：%s", item.Tool.Name,
					truncateRunes(result.Text, 60), strings.Join(msgs, "；")))
			}
			return false
		}
		if err := s.db.Create(sample).Error; err != nil {
			failed++
			if len(summaryLines) < 20 {
				summaryLines = append(summaryLines, "保存样本失败: "+err.Error())
			}
			return false
		}
		existing[sample.NormalizedHash] = true
		if existingTextHashes[sample.NormalizedText] == nil {
			existingTextHashes[sample.NormalizedText] = map[string]bool{}
		}
		existingTextHashes[sample.NormalizedText][sample.NormalizedHash] = true
		success++
		successByLanguage[item.Language]++
		return true
	}

	client := ai.NewClient(settings)
	batches := generation.GroupAIItemsByLanguage(items, aiBatchSize)
	sem := make(chan struct{}, settings.Concurrency)
	var wg sync.WaitGroup
	for _, batch := range batches {
		if reachedTarget() {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(batch []generation.AIItem) {
			defer wg.Done()
			defer func() { <-sem }()
			if reachedTarget() {
				return
			}
			batchStarted := time.Now()
			results, err := s.callAIBatch(client, settings, batch)
			if err != nil {
				mu.Lock()
				failed += len(batch)
				mu.Unlock()
				addNote(fmt.Sprintf("一批 %d 条生成失败：%s", len(batch), err.Error()))
				log.Printf("[AI生成] 任务 #%d 一批失败（%d 条，耗时 %s）：%s",
					taskID, len(batch), time.Since(batchStarted).Round(time.Second), err.Error())
				updateProgress(batchStarted, 0)
				return
			}
			batchSuccess := 0
			for _, item := range batch {
				if result, ok := results[item.ID]; ok {
					if insertResult(item, result) {
						batchSuccess++
					}
				} else {
					mu.Lock()
					failed++
					mu.Unlock()
					addNote(fmt.Sprintf("AI 未返回编号 %d（%s）的说法，计为失败", item.ID, item.Tool.Name))
				}
			}
			mu.Lock()
			sucNow := success
			mu.Unlock()
			log.Printf("[AI生成] 任务 #%d 一批完成：耗时 %s，本批成功 %d/%d，累计成功 %d/%d",
				taskID, time.Since(batchStarted).Round(time.Second), batchSuccess, len(batch), sucNow, target)
			updateProgress(batchStarted, batchSuccess)
		}(batch)
	}
	wg.Wait()

	_ = s.db.Transaction(func(tx *gorm.DB) error {
		return refreshSampleFlags(tx, projectID)
	})

	mu.Lock()
	suc, fai, ski := success, failed, skipped
	langRej := languageRejected
	lines := append([]string(nil), summaryLines...)
	mu.Unlock()
	if langRej > 0 {
		lines = append(lines, fmt.Sprintf("语言校验共丢弃 %d 条说法（与目标语言明显不符，已计入失败）", langRej))
	}
	status := "completed"
	switch {
	case suc >= target:
		status = "completed"
	case suc > 0:
		status = "partial"
		lines = append([]string{fmt.Sprintf(
			"目标 %d 条，实际成功 %d 条（失败 %d 条，跳过重复/冲突 %d 条）。已成功样本已保留，可点「重试」按原配置再生成一批",
			target, suc, fai, ski)}, lines...)
	default:
		status = "failed"
		lines = append([]string{"AI 生成全部失败，未生成样本。请检查设置页的 Base URL、模型名与 Key（本地代理确认已启动），测试连接成功后再重试"}, lines...)
	}
	finished := time.Now()
	s.db.Model(&model.GenerationTask{}).Where("id = ?", taskID).Updates(map[string]any{
		"status": status, "success_count": suc, "failed_count": fai,
		"skipped_count": ski, "error_summary": strings.Join(lines, "\n"),
		"finished_at": &finished,
	})
}

// callAIBatch 调用 AI 生成一批说法；返回解析失败或缺编号时降级重试一次。
func (s *Server) callAIBatch(client *ai.Client, settings ai.Settings, batch []generation.AIItem) (map[int]generation.AIResult, error) {
	results, err := s.callAIBatchOnce(client, settings, batch, false)
	if err == nil && len(results) >= len(batch) {
		return results, nil
	}
	if err != nil {
		// 传输/鉴权类错误重试无意义，直接返回；格式错误降级重试。
		var aiErr *ai.Error
		if errors.As(err, &aiErr) && aiErr.Kind != ai.KindFormat {
			return nil, err
		}
		retry, retryErr := s.callAIBatchOnce(client, settings, batch, true)
		if retryErr != nil {
			return nil, retryErr
		}
		return retry, nil
	}
	// 部分编号缺失：只重试缺失项并合并。
	var missing []generation.AIItem
	for _, item := range batch {
		if _, ok := results[item.ID]; !ok {
			missing = append(missing, item)
		}
	}
	retry, retryErr := s.callAIBatchOnce(client, settings, missing, true)
	if retryErr == nil {
		for id, r := range retry {
			results[id] = r
		}
	}
	return results, nil
}

func (s *Server) callAIBatchOnce(client *ai.Client, settings ai.Settings, batch []generation.AIItem, strict bool) (map[int]generation.AIResult, error) {
	system, user := generation.BuildAIPrompt(batch)
	if strict {
		user += "\n\n注意：上一次返回无法解析。这次必须只返回 JSON 数组本身，不要代码块、不要解释文字。"
	}
	ctx, cancel := context.WithTimeout(context.Background(),
		time.Duration(settings.TimeoutSeconds)*time.Second)
	defer cancel()
	content, err := client.Chat(ctx, []ai.Message{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	}, 0.9, 4096)
	if err != nil {
		return nil, err
	}
	return generation.ParseAIResults(content)
}

func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}
