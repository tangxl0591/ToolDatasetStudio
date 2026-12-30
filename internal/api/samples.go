package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"tooldatasetstudio/internal/generation"
	"tooldatasetstudio/internal/model"
	"tooldatasetstudio/internal/validation"
)

// ---- DTO ----

type sampleDTO struct {
	ID               uint                        `json:"id"`
	ProjectID        uint                        `json:"project_id"`
	ToolID           *uint                       `json:"tool_id"`
	ToolName         string                      `json:"tool_name"`
	UserText         string                      `json:"user_text"`
	Arguments        json.RawMessage             `json:"arguments"`
	AssistantText    string                      `json:"assistant_text"`
	Messages         json.RawMessage             `json:"messages"`
	Language         string                      `json:"language"`
	SampleType       string                      `json:"sample_type"`
	Source           string                      `json:"source"`
	Status           string                      `json:"status"`
	Validation       validation.SampleValidation `json:"validation"`
	NormalizedHash   string                      `json:"normalized_hash"`
	IsConflict       bool                        `json:"is_conflict"`
	IsNearDuplicate  bool                        `json:"is_near_duplicate"`
	GenerationTaskID *uint                       `json:"generation_task_id"`
	CreatedAt        time.Time                   `json:"created_at"`
	UpdatedAt        time.Time                   `json:"updated_at"`
}

func toSampleDTO(sample *model.Sample, toolName string) sampleDTO {
	var result validation.SampleValidation
	_ = json.Unmarshal([]byte(sample.ValidationJSON), &result)
	if result.Errors == nil {
		result.Errors = []validation.FieldError{}
	}
	if toolName == "" {
		toolName = validation.ToolNameFromMessages(sample.MessagesJSON)
	}
	return sampleDTO{
		ID: sample.ID, ProjectID: sample.ProjectID, ToolID: sample.ToolID,
		ToolName: toolName, UserText: sample.UserText,
		Arguments:     json.RawMessage(sample.ArgumentsJSON),
		AssistantText: validation.AssistantTextFromMessages(sample.MessagesJSON),
		Messages:      json.RawMessage(sample.MessagesJSON),
		Language:      sample.Language, SampleType: sample.SampleType,
		Source: sample.Source, Status: sample.Status, Validation: result,
		NormalizedHash: sample.NormalizedHash, IsConflict: sample.IsConflict,
		IsNearDuplicate:  sample.IsNearDuplicate,
		GenerationTaskID: sample.GenerationTaskID,
		CreatedAt:        sample.CreatedAt, UpdatedAt: sample.UpdatedAt,
	}
}

type recentSampleDTO struct {
	UserText  string    `json:"user_text"`
	ToolName  string    `json:"tool_name"`
	CreatedAt time.Time `json:"created_at"`
}

type generationTaskDTO struct {
	ID                  uint              `json:"id"`
	ProjectID           uint              `json:"project_id"`
	Status              string            `json:"status"`
	Config              json.RawMessage   `json:"config"`
	RequestedCount      int               `json:"requested_count"`
	SuccessCount        int               `json:"success_count"`
	FailedCount         int               `json:"failed_count"`
	SkippedCount        int               `json:"skipped_count"`
	ErrorSummary        string            `json:"error_summary"`
	LastBatchAt         *time.Time        `json:"last_batch_at"`
	LastBatchDurationMs int64             `json:"last_batch_duration_ms"`
	LastBatchSuccess    int               `json:"last_batch_success"`
	RecentSamples       []recentSampleDTO `json:"recent_samples"`
	StartedAt           *time.Time        `json:"started_at"`
	FinishedAt          *time.Time        `json:"finished_at"`
	CreatedAt           time.Time         `json:"created_at"`
	UpdatedAt           time.Time         `json:"updated_at"`
}

func toGenerationTaskDTO(task *model.GenerationTask) generationTaskDTO {
	return generationTaskDTO{
		ID: task.ID, ProjectID: task.ProjectID, Status: task.Status,
		Config:         json.RawMessage(task.ConfigJSON),
		RequestedCount: task.RequestedCount, SuccessCount: task.SuccessCount,
		FailedCount: task.FailedCount, SkippedCount: task.SkippedCount,
		ErrorSummary:        task.ErrorSummary,
		LastBatchAt:         task.LastBatchAt,
		LastBatchDurationMs: task.LastBatchDurationMs,
		LastBatchSuccess:    task.LastBatchSuccess,
		RecentSamples:       []recentSampleDTO{},
		StartedAt:           task.StartedAt,
		FinishedAt:          task.FinishedAt, CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt,
	}
}

// taskDTOWithRecent 在任务 DTO 上附最近生成的 5 条说法预览，
// 让用户在生成页直接看到 AI 是否在回复、质量如何。
func (s *Server) taskDTOWithRecent(task *model.GenerationTask) generationTaskDTO {
	dto := toGenerationTaskDTO(task)
	var samples []model.Sample
	_ = s.db.Where("generation_task_id = ?", task.ID).
		Order("id DESC").Limit(5).Find(&samples).Error
	toolNames := map[uint]string{}
	for _, sample := range samples {
		name := ""
		if sample.ToolID != nil {
			if cached, ok := toolNames[*sample.ToolID]; ok {
				name = cached
			} else {
				var tool model.Tool
				if err := s.db.Select("name").First(&tool, *sample.ToolID).Error; err == nil {
					name = tool.Name
				}
				toolNames[*sample.ToolID] = name
			}
		}
		if name == "" {
			name = validation.ToolNameFromMessages(sample.MessagesJSON)
		}
		dto.RecentSamples = append(dto.RecentSamples, recentSampleDTO{
			UserText: sample.UserText, ToolName: name, CreatedAt: sample.CreatedAt,
		})
	}
	return dto
}

// ---- 样本准备与校验 ----

var validLanguages = map[string]bool{"zh": true, "en": true, "mixed": true}
var validSampleTypes = map[string]bool{
	"standard": true, "colloquial": true, "concise": true, "boundary": true,
	"confusing": true, "invalid": true, "negative": true,
	"clarification": true, "rejection": true,
}
var validSampleStatuses = map[string]bool{
	"draft": true, "validated": true, "pending_review": true,
	"approved": true, "rejected": true,
}

type sampleFields struct {
	Tool          *model.Tool
	ToolName      string
	UserText      string
	Arguments     map[string]any
	AssistantText string
	Language      string
	SampleType    string
	Source        string
}

// prepareSample 校验样本并填充中间格式、哈希、校验结果与初始状态。
// 校验失败的样本仍可落库（status=draft），以便用户在界面修正；
// 但校验失败或冲突样本不能被 approve。
func prepareSample(projectID uint, fields sampleFields, taskID *uint) (*model.Sample, validation.SampleValidation) {
	userText := strings.TrimSpace(fields.UserText)
	assistantText := strings.TrimSpace(fields.AssistantText)
	language := fields.Language
	if language == "" {
		language = "zh"
	}
	sampleType := fields.SampleType
	if sampleType == "" {
		sampleType = "standard"
	}
	args := fields.Arguments
	if args == nil {
		args = map[string]any{}
	}
	negative := sampleType == "negative"
	toolName := fields.ToolName
	var toolID *uint
	if fields.Tool != nil {
		toolName = fields.Tool.Name
		id := fields.Tool.ID
		toolID = &id
	}
	if negative {
		toolID = nil
		toolName = ""
		args = map[string]any{}
	}

	var errs []validation.FieldError
	if !validLanguages[language] {
		errs = append(errs, validation.FieldError{Path: "language", Message: "language 必须是 zh、en 或 mixed"})
	}
	if !validSampleTypes[sampleType] {
		errs = append(errs, validation.FieldError{Path: "sample_type", Message: "sample_type 不合法"})
	}
	errs = append(errs, validation.ValidateSampleText(userText, assistantText, negative)...)
	if !negative {
		if fields.Tool == nil {
			name := toolName
			if name == "" {
				name = "（未指定）"
			}
			errs = append(errs, validation.FieldError{
				Path:    "tool_id",
				Message: fmt.Sprintf("目标 Tool %s 不存在于该项目中", name),
			})
		} else {
			errs = append(errs, validation.ValidateArguments(fields.Tool.SchemaJSON, args)...)
		}
	}

	result := validation.NewSampleValidation(errs)
	argsJSON, _ := validation.MarshalJSONValue(args)
	validationJSON, _ := validation.MarshalJSONValue(result)
	normalizedText := validation.NormalizeText(userText)
	status := "pending_review"
	if !result.Valid {
		status = "draft"
	}
	sample := &model.Sample{
		ProjectID: projectID, ToolID: toolID, UserText: userText,
		ArgumentsJSON: argsJSON,
		MessagesJSON:  validation.BuildMessagesJSON(userText, toolName, args, assistantText, negative),
		Language:      language, SampleType: sampleType, Source: fields.Source,
		Status: status, ValidationJSON: validationJSON,
		NormalizedText:   normalizedText,
		NormalizedHash:   validation.SampleHash(normalizedText, toolName, args, assistantText),
		GenerationTaskID: taskID,
	}
	return sample, result
}

// revalidateSample 对已落库样本重新运行校验并更新中间格式。
// 返回校验结果；状态迁移由调用方决定。
func (s *Server) revalidateSample(tx *gorm.DB, sample *model.Sample) (validation.SampleValidation, error) {
	var tool *model.Tool
	toolName := validation.ToolNameFromMessages(sample.MessagesJSON)
	if sample.ToolID != nil {
		var found model.Tool
		err := tx.First(&found, *sample.ToolID).Error
		if err == nil {
			tool = &found
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return validation.SampleValidation{}, err
		}
	}
	args, decodeErrs := validation.DecodeJSONObject(json.RawMessage(sample.ArgumentsJSON))
	fields := sampleFields{
		Tool: tool, ToolName: toolName, UserText: sample.UserText,
		Arguments:     args,
		AssistantText: validation.AssistantTextFromMessages(sample.MessagesJSON),
		Language:      sample.Language, SampleType: sample.SampleType, Source: sample.Source,
	}
	prepared, result := prepareSample(sample.ProjectID, fields, sample.GenerationTaskID)
	if len(decodeErrs) > 0 {
		result.Errors = append(decodeErrs, result.Errors...)
		result.Valid = false
	}
	sample.ToolID = prepared.ToolID
	sample.UserText = prepared.UserText
	sample.ArgumentsJSON = prepared.ArgumentsJSON
	sample.MessagesJSON = prepared.MessagesJSON
	sample.NormalizedText = prepared.NormalizedText
	sample.NormalizedHash = prepared.NormalizedHash
	validationJSON, _ := validation.MarshalJSONValue(result)
	sample.ValidationJSON = validationJSON
	return result, nil
}

// refreshSampleFlags 重算项目内冲突/近似重复标记并同步 validation_json。
// 冲突：同一规范化文本映射到不同目标调用，或完全重复（同哈希多条）。
// 近似重复：强规范化（去标点/空格/大小写）相同但哈希不同。
func refreshSampleFlags(tx *gorm.DB, projectID uint) error {
	var samples []model.Sample
	if err := tx.Where("project_id = ?", projectID).
		Select("id", "user_text", "normalized_text", "normalized_hash", "status", "validation_json", "is_conflict", "is_near_duplicate").
		Find(&samples).Error; err != nil {
		return err
	}
	byNormalized := map[string][]int{}
	byHash := map[string][]int{}
	byNearKey := map[string][]int{}
	for i := range samples {
		byNormalized[samples[i].NormalizedText] = append(byNormalized[samples[i].NormalizedText], i)
		byHash[samples[i].NormalizedHash] = append(byHash[samples[i].NormalizedHash], i)
		key := validation.NearDuplicateKey(samples[i].UserText)
		byNearKey[key] = append(byNearKey[key], i)
	}
	conflict := make([]bool, len(samples))
	near := make([]bool, len(samples))
	for _, idxs := range byNormalized {
		hashes := map[string]bool{}
		for _, i := range idxs {
			hashes[samples[i].NormalizedHash] = true
		}
		if len(idxs) > 1 && len(hashes) > 1 {
			for _, i := range idxs {
				conflict[i] = true
			}
		}
	}
	for _, idxs := range byHash {
		if len(idxs) > 1 {
			for _, i := range idxs {
				conflict[i] = true
			}
		}
	}
	for _, idxs := range byNearKey {
		if len(idxs) < 2 {
			continue
		}
		hashes := map[string]bool{}
		normalizedTexts := map[string]bool{}
		for _, i := range idxs {
			hashes[samples[i].NormalizedHash] = true
			normalizedTexts[samples[i].NormalizedText] = true
		}
		if len(hashes) > 1 && len(normalizedTexts) > 1 {
			for _, i := range idxs {
				near[i] = true
			}
		}
	}
	for i := range samples {
		sample := &samples[i]
		status := sample.Status
		if conflict[i] && status == "approved" {
			status = "pending_review"
		}
		var result validation.SampleValidation
		_ = json.Unmarshal([]byte(sample.ValidationJSON), &result)
		if result.Errors == nil {
			result.Errors = []validation.FieldError{}
		}
		result.Conflict = conflict[i]
		result.NearDuplicate = near[i]
		result.Warnings = nil
		if conflict[i] {
			result.Warnings = append(result.Warnings, "与同文本样本的目标调用冲突，解除冲突前不能审核通过")
		}
		if near[i] {
			result.Warnings = append(result.Warnings, "与已有样本近似重复（仅大小写/标点/空格差异），请人工确认是否保留")
		}
		validationJSON, _ := validation.MarshalJSONValue(result)
		if sample.IsConflict == conflict[i] && sample.IsNearDuplicate == near[i] &&
			sample.Status == status && sample.ValidationJSON == validationJSON {
			continue
		}
		if err := tx.Exec(
			"UPDATE samples SET is_conflict = ?, is_near_duplicate = ?, status = ?, validation_json = ? WHERE id = ?",
			conflict[i], near[i], status, validationJSON, sample.ID,
		).Error; err != nil {
			return err
		}
		sample.IsConflict = conflict[i]
		sample.IsNearDuplicate = near[i]
		sample.Status = status
		sample.ValidationJSON = validationJSON
	}
	return nil
}

func (s *Server) sampleToolNames(samples []model.Sample) (map[uint]string, error) {
	names := map[uint]string{}
	idsSet := map[uint]bool{}
	for i := range samples {
		if samples[i].ToolID != nil {
			idsSet[*samples[i].ToolID] = true
		}
	}
	if len(idsSet) == 0 {
		return names, nil
	}
	ids := make([]uint, 0, len(idsSet))
	for id := range idsSet {
		ids = append(ids, id)
	}
	var tools []model.Tool
	if err := s.db.Select("id", "name").Where("id IN ?", ids).Find(&tools).Error; err != nil {
		return nil, err
	}
	for _, tool := range tools {
		names[tool.ID] = tool.Name
	}
	return names, nil
}

func (s *Server) loadSampleDTO(sample *model.Sample) (sampleDTO, error) {
	toolName := ""
	if sample.ToolID != nil {
		var tool model.Tool
		if err := s.db.Select("id", "name").First(&tool, *sample.ToolID).Error; err == nil {
			toolName = tool.Name
		}
	}
	return toSampleDTO(sample, toolName), nil
}

func (s *Server) findSample(c *gin.Context, id uint) (*model.Sample, bool) {
	var sample model.Sample
	err := s.db.First(&sample, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		failNotFound(c, "样本")
		return nil, false
	}
	if err != nil {
		failInternal(c, err)
		return nil, false
	}
	return &sample, true
}

// ---- 手动新建 / 编辑 / 删除 ----

type sampleInput struct {
	ToolID        *uint           `json:"tool_id"`
	ToolName      string          `json:"tool_name"`
	UserText      string          `json:"user_text"`
	Arguments     json.RawMessage `json:"arguments"`
	AssistantText string          `json:"assistant_text"`
	Language      string          `json:"language"`
	SampleType    string          `json:"sample_type"`
}

// resolveSampleFields 把请求输入解析为可校验的样本字段。
// Tool 不存在时不直接报错，而是生成一条校验失败的样本供用户修正。
func (s *Server) resolveSampleFields(projectID uint, in sampleInput) (sampleFields, []validation.FieldError, error) {
	args, decodeErrs := validation.DecodeJSONObject(in.Arguments)
	fields := sampleFields{
		ToolName: strings.TrimSpace(in.ToolName), UserText: in.UserText,
		Arguments: args, AssistantText: in.AssistantText,
		Language: in.Language, SampleType: in.SampleType, Source: "manual",
	}
	if fields.SampleType == "negative" {
		return fields, decodeErrs, nil
	}
	var tool model.Tool
	var err error
	switch {
	case in.ToolID != nil && *in.ToolID != 0:
		err = s.db.Where("id = ? AND project_id = ?", *in.ToolID, projectID).First(&tool).Error
	case fields.ToolName != "":
		err = s.db.Where("project_id = ? AND name = ?", projectID, fields.ToolName).First(&tool).Error
	default:
		return fields, decodeErrs, nil
	}
	if err == nil {
		fields.Tool = &tool
		fields.ToolName = tool.Name
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return fields, decodeErrs, err
	}
	return fields, decodeErrs, nil
}

func (s *Server) createSample(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	var in sampleInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	fields, decodeErrs, err := s.resolveSampleFields(projectID, in)
	if err != nil {
		failInternal(c, err)
		return
	}
	sample, result := prepareSample(projectID, fields, nil)
	if len(decodeErrs) > 0 {
		result.Errors = append(decodeErrs, result.Errors...)
		result.Valid = false
		sample.Status = "draft"
		validationJSON, _ := validation.MarshalJSONValue(result)
		sample.ValidationJSON = validationJSON
	}
	// 完全重复（同规范化文本 + 同目标调用）直接跳过并报告。
	var dupCount int64
	if err := s.db.Model(&model.Sample{}).
		Where("project_id = ? AND normalized_hash = ?", projectID, sample.NormalizedHash).
		Count(&dupCount).Error; err != nil {
		failInternal(c, err)
		return
	}
	if dupCount > 0 {
		fail(c, http.StatusConflict, CodeConflict, "已存在完全相同的样本（同文本 + 同目标调用），已跳过",
			[]validation.FieldError{{Path: "user_text", Message: "完全重复样本不会重复保存"}})
		return
	}
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(sample).Error; err != nil {
			return err
		}
		return refreshSampleFlags(tx, projectID)
	})
	if err != nil {
		failInternal(c, err)
		return
	}
	if err := s.db.First(sample, sample.ID).Error; err != nil {
		failInternal(c, err)
		return
	}
	dto, err := s.loadSampleDTO(sample)
	if err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusCreated, dto)
}

func (s *Server) updateSample(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	sample, found := s.findSample(c, id)
	if !found {
		return
	}
	var in sampleInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	fields, decodeErrs, err := s.resolveSampleFields(sample.ProjectID, in)
	if err != nil {
		failInternal(c, err)
		return
	}
	fields.Source = sample.Source
	prepared, result := prepareSample(sample.ProjectID, fields, sample.GenerationTaskID)
	if len(decodeErrs) > 0 {
		result.Errors = append(decodeErrs, result.Errors...)
		result.Valid = false
		prepared.Status = "draft"
		validationJSON, _ := validation.MarshalJSONValue(result)
		prepared.ValidationJSON = validationJSON
	}
	var dupCount int64
	if err := s.db.Model(&model.Sample{}).
		Where("project_id = ? AND normalized_hash = ? AND id <> ?", sample.ProjectID, prepared.NormalizedHash, sample.ID).
		Count(&dupCount).Error; err != nil {
		failInternal(c, err)
		return
	}
	if dupCount > 0 {
		fail(c, http.StatusConflict, CodeConflict, "修改后与已有样本完全相同（同文本 + 同目标调用），未保存",
			[]validation.FieldError{{Path: "user_text", Message: "完全重复样本不会重复保存"}})
		return
	}
	// 编辑后重新校验；校验通过回到待审核（已通过的样本改动后需重新审核）。
	sample.ToolID = prepared.ToolID
	sample.UserText = prepared.UserText
	sample.ArgumentsJSON = prepared.ArgumentsJSON
	sample.MessagesJSON = prepared.MessagesJSON
	sample.Language = prepared.Language
	sample.SampleType = prepared.SampleType
	sample.Status = prepared.Status
	sample.ValidationJSON = prepared.ValidationJSON
	sample.NormalizedText = prepared.NormalizedText
	sample.NormalizedHash = prepared.NormalizedHash
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(sample).Error; err != nil {
			return err
		}
		return refreshSampleFlags(tx, sample.ProjectID)
	})
	if err != nil {
		failInternal(c, err)
		return
	}
	if err := s.db.First(sample, sample.ID).Error; err != nil {
		failInternal(c, err)
		return
	}
	dto, err := s.loadSampleDTO(sample)
	if err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusOK, dto)
}

func (s *Server) deleteSample(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	sample, found := s.findSample(c, id)
	if !found {
		return
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&model.Sample{}, id).Error; err != nil {
			return err
		}
		return refreshSampleFlags(tx, sample.ProjectID)
	})
	if err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusOK, gin.H{"id": id, "deleted": true})
}

// ---- 列表 ----

// sampleFilters 是样本列表与「全部通过/全部拒绝」共用的筛选条件，
// 两处必须同口径：用户在页面上看到多少条，全部操作就作用于多少条。
type sampleFilters struct {
	toolID     *uint
	toolNone   bool
	status     string
	language   string
	source     string
	sampleType string
	keyword    string
	conflict   bool
}

// sampleFilterInput 是前端传来的筛选 JSON，字段与列表查询参数一致；
// tool_id 可为数字（Tool ID）或字符串 "none"（负样本、无 Tool）。
type sampleFilterInput struct {
	ToolID     json.RawMessage `json:"tool_id"`
	Status     string          `json:"status"`
	Language   string          `json:"language"`
	Source     string          `json:"source"`
	SampleType string          `json:"sample_type"`
	Keyword    string          `json:"keyword"`
	Conflict   bool            `json:"conflict"`
}

func (in sampleFilterInput) parse() (sampleFilters, error) {
	f := sampleFilters{
		status:     strings.TrimSpace(in.Status),
		language:   strings.TrimSpace(in.Language),
		source:     strings.TrimSpace(in.Source),
		sampleType: strings.TrimSpace(in.SampleType),
		keyword:    strings.TrimSpace(in.Keyword),
		conflict:   in.Conflict,
	}
	raw := strings.TrimSpace(string(in.ToolID))
	switch raw {
	case "", "null", `""`:
		// 不限 Tool
	case `"none"`:
		f.toolNone = true
	default:
		var id uint
		if err := json.Unmarshal(in.ToolID, &id); err == nil && id > 0 {
			f.toolID = &id
			return f, nil
		}
		var text string
		if err := json.Unmarshal(in.ToolID, &text); err == nil {
			if parsed, err := strconv.ParseUint(strings.TrimSpace(text), 10, 64); err == nil && parsed > 0 {
				id := uint(parsed)
				f.toolID = &id
				return f, nil
			}
		}
		return f, fmt.Errorf("tool_id 不合法")
	}
	return f, nil
}

// applySampleFilters 把筛选条件拼到样本查询上（需已 JOIN tools 以支持 keyword 搜 Tool 名）。
func applySampleFilters(q *gorm.DB, projectID uint, f sampleFilters) *gorm.DB {
	q = q.Where("samples.project_id = ?", projectID)
	switch {
	case f.toolNone:
		q = q.Where("samples.tool_id IS NULL")
	case f.toolID != nil:
		q = q.Where("samples.tool_id = ?", *f.toolID)
	}
	for column, v := range map[string]string{
		"samples.status": f.status, "samples.language": f.language,
		"samples.source": f.source, "samples.sample_type": f.sampleType,
	} {
		if v != "" {
			q = q.Where(column+" = ?", v)
		}
	}
	if f.conflict {
		q = q.Where("samples.is_conflict = ?", true)
	}
	if f.keyword != "" {
		like := "%" + f.keyword + "%"
		q = q.Where("samples.user_text LIKE ? OR tools.name LIKE ?", like, like)
	}
	return q
}

func (s *Server) listSamples(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	p := parsePagination(c)
	toolRaw := strings.TrimSpace(c.Query("tool_id"))
	var toolJSON json.RawMessage
	if toolRaw != "" {
		toolJSON, _ = json.Marshal(toolRaw)
		// 纯数字按 ID 数字传，与前端筛选 JSON 的数字形式保持一致。
		if _, err := strconv.ParseUint(toolRaw, 10, 64); err == nil {
			toolJSON = json.RawMessage(toolRaw)
		}
	}
	filters, err := sampleFilterInput{
		ToolID:     toolJSON,
		Status:     c.Query("status"),
		Language:   c.Query("language"),
		Source:     c.Query("source"),
		SampleType: c.Query("sample_type"),
		Keyword:    c.Query("keyword"),
		Conflict:   c.Query("conflict") == "1",
	}.parse()
	if err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}
	q := applySampleFilters(
		s.db.Model(&model.Sample{}).Joins("LEFT JOIN tools ON tools.id = samples.tool_id"),
		projectID, filters,
	)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		failInternal(c, err)
		return
	}
	var samples []model.Sample
	if err := q.Select("samples.*").Order("samples.id DESC").
		Offset(p.offset()).Limit(p.PageSize).Find(&samples).Error; err != nil {
		failInternal(c, err)
		return
	}
	names, err := s.sampleToolNames(samples)
	if err != nil {
		failInternal(c, err)
		return
	}
	items := make([]sampleDTO, 0, len(samples))
	for i := range samples {
		toolName := ""
		if samples[i].ToolID != nil {
			toolName = names[*samples[i].ToolID]
		}
		items = append(items, toSampleDTO(&samples[i], toolName))
	}
	ok(c, http.StatusOK, listData{Items: items, Total: total, Page: p.Page, PageSize: p.PageSize})
}

// ---- 校验与批量审核 ----

func (s *Server) validateSample(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	sample, found := s.findSample(c, id)
	if !found {
		return
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		result, err := s.revalidateSample(tx, sample)
		if err != nil {
			return err
		}
		switch {
		case !result.Valid:
			sample.Status = "draft"
		case sample.Status == "approved":
			// 保持已通过
		default:
			sample.Status = "pending_review"
		}
		if err := tx.Save(sample).Error; err != nil {
			return err
		}
		return refreshSampleFlags(tx, sample.ProjectID)
	})
	if err != nil {
		failInternal(c, err)
		return
	}
	if err := s.db.First(sample, sample.ID).Error; err != nil {
		failInternal(c, err)
		return
	}
	dto, err := s.loadSampleDTO(sample)
	if err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusOK, dto)
}

type batchReviewInput struct {
	IDs    []uint `json:"ids"`
	Action string `json:"action"` // approve / reject / revalidate
}

type batchReviewResult struct {
	ID      uint   `json:"id"`
	Success bool   `json:"success"`
	Status  string `json:"status,omitempty"`
	Error   string `json:"error,omitempty"`
}

func (s *Server) batchReview(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	var in batchReviewInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	if in.Action != "approve" && in.Action != "reject" && in.Action != "revalidate" {
		fail(c, http.StatusBadRequest, CodeBadRequest, "action 必须是 approve、reject 或 revalidate", nil)
		return
	}
	if len(in.IDs) == 0 {
		fail(c, http.StatusBadRequest, CodeBadRequest, "ids 不能为空", nil)
		return
	}
	if len(in.IDs) > 500 {
		fail(c, http.StatusBadRequest, CodeBadRequest, "单次批量审核不能超过 500 条", nil)
		return
	}
	// 审核前先刷新冲突标记，保证判定基于最新数据。
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		return refreshSampleFlags(tx, projectID)
	}); err != nil {
		failInternal(c, err)
		return
	}

	results := make([]batchReviewResult, 0, len(in.IDs))
	successCount := 0
	for _, id := range in.IDs {
		res := batchReviewResult{ID: id}
		var sample model.Sample
		err := s.db.Where("id = ? AND project_id = ?", id, projectID).First(&sample).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			res.Error = "样本不存在或不属于该项目"
			results = append(results, res)
			continue
		}
		if err != nil {
			res.Error = "读取样本失败"
			results = append(results, res)
			continue
		}
		switch in.Action {
		case "approve":
			var result validation.SampleValidation
			_ = json.Unmarshal([]byte(sample.ValidationJSON), &result)
			switch {
			case sample.IsConflict:
				res.Error = "样本存在目标调用冲突，解除冲突前不能通过"
			case !result.Valid:
				msgs := make([]string, len(result.Errors))
				for i, e := range result.Errors {
					msgs[i] = e.Path + ": " + e.Message
				}
				res.Error = "校验未通过：" + strings.Join(msgs, "；")
			default:
				sample.Status = "approved"
				if err := s.db.Save(&sample).Error; err != nil {
					res.Error = "保存失败"
				} else {
					res.Success = true
				}
			}
		case "reject":
			sample.Status = "rejected"
			if err := s.db.Save(&sample).Error; err != nil {
				res.Error = "保存失败"
			} else {
				res.Success = true
			}
		case "revalidate":
			err := s.db.Transaction(func(tx *gorm.DB) error {
				result, err := s.revalidateSample(tx, &sample)
				if err != nil {
					return err
				}
				switch {
				case !result.Valid:
					sample.Status = "draft"
				case sample.Status == "approved":
				default:
					sample.Status = "pending_review"
				}
				return tx.Save(&sample).Error
			})
			if err != nil {
				res.Error = "重新校验失败"
			} else {
				res.Success = true
			}
		}
		res.Status = sample.Status
		if res.Success {
			successCount++
		}
		results = append(results, res)
	}
	if in.Action == "revalidate" {
		_ = s.db.Transaction(func(tx *gorm.DB) error {
			return refreshSampleFlags(tx, projectID)
		})
	}
	ok(c, http.StatusOK, gin.H{
		"action": in.Action, "total": len(in.IDs),
		"success_count": successCount, "failed_count": len(in.IDs) - successCount,
		"results": results,
	})
}

// maxBatchReviewAll 是单次「全部通过/全部拒绝」的筛选命中上限，
// 超过时要求用户先缩小筛选，避免一次误操作波及过多样本。
const maxBatchReviewAll = 20000

type batchReviewAllInput struct {
	Action  string            `json:"action"` // approve / reject
	Filters sampleFilterInput `json:"filters"`
}

// batchReviewAll 对当前筛选命中的全部样本（不限分页）批量通过或拒绝。
// 通过规则与勾选批量通过一致：冲突或校验失败的样本跳过并计数报告；
// 拒绝则全部置为 rejected。筛选口径与样本列表完全一致。
func (s *Server) batchReviewAll(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	var in batchReviewAllInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	if in.Action != "approve" && in.Action != "reject" {
		fail(c, http.StatusBadRequest, CodeBadRequest, "action 必须是 approve 或 reject", nil)
		return
	}
	filters, err := in.Filters.parse()
	if err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}
	// 与勾选批量审核一样，先刷新冲突标记，保证判定基于最新数据。
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		return refreshSampleFlags(tx, projectID)
	}); err != nil {
		failInternal(c, err)
		return
	}

	// 只取判定所需的轻量字段；几千条一次查完，不逐条查询。
	var rows []struct {
		ID             uint
		IsConflict     bool
		ValidationJSON string
	}
	q := applySampleFilters(
		s.db.Model(&model.Sample{}).Joins("LEFT JOIN tools ON tools.id = samples.tool_id"),
		projectID, filters,
	)
	if err := q.Select("samples.id", "samples.is_conflict", "samples.validation_json").
		Order("samples.id ASC").Limit(maxBatchReviewAll + 1).Find(&rows).Error; err != nil {
		failInternal(c, err)
		return
	}
	if len(rows) > maxBatchReviewAll {
		fail(c, http.StatusBadRequest, CodeBadRequest,
			fmt.Sprintf("当前筛选命中超过单次上限 %d 条，请先缩小筛选范围", maxBatchReviewAll), nil)
		return
	}

	targetStatus := "approved"
	if in.Action == "reject" {
		targetStatus = "rejected"
	}
	eligible := make([]uint, 0, len(rows))
	skippedConflict, skippedInvalid := 0, 0
	for _, row := range rows {
		if in.Action == "approve" {
			var result validation.SampleValidation
			_ = json.Unmarshal([]byte(row.ValidationJSON), &result)
			if row.IsConflict || !result.Valid {
				if row.IsConflict {
					skippedConflict++
				}
				if !result.Valid {
					skippedInvalid++
				}
				continue
			}
		}
		eligible = append(eligible, row.ID)
	}

	// 分批 UPDATE 并放在一个事务里，几千条也是一次提交。
	if len(eligible) > 0 {
		err := s.db.Transaction(func(tx *gorm.DB) error {
			const chunk = 500
			for start := 0; start < len(eligible); start += chunk {
				end := start + chunk
				if end > len(eligible) {
					end = len(eligible)
				}
				if err := tx.Model(&model.Sample{}).
					Where("id IN ? AND project_id = ?", eligible[start:end], projectID).
					Update("status", targetStatus).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			failInternal(c, err)
			return
		}
	}

	skipped := len(rows) - len(eligible)
	ok(c, http.StatusOK, gin.H{
		"action": in.Action, "total": len(rows),
		"success_count": len(eligible), "skipped_count": skipped, "failed_count": 0,
		"skipped_reasons": gin.H{
			"conflict":          skippedConflict,
			"validation_failed": skippedInvalid,
		},
	})
}

type batchDeleteInput struct {
	IDs []uint `json:"ids"`
}

type batchDeleteResult struct {
	ID      uint   `json:"id"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// batchDeleteSamples 批量删除项目内样本，逐条返回结果；
// 不属于该项目的 id 不删除并报失败，与批量审核的返回结构一致。
func (s *Server) batchDeleteSamples(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	var in batchDeleteInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	if len(in.IDs) == 0 {
		fail(c, http.StatusBadRequest, CodeBadRequest, "ids 不能为空", nil)
		return
	}
	if len(in.IDs) > 500 {
		fail(c, http.StatusBadRequest, CodeBadRequest, "单次批量删除不能超过 500 条", nil)
		return
	}
	// 去重并保持顺序，避免同一 id 第二次被报不存在。
	seen := make(map[uint]bool, len(in.IDs))
	ids := make([]uint, 0, len(in.IDs))
	for _, id := range in.IDs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}

	results := make([]batchDeleteResult, 0, len(ids))
	deletable := make([]uint, 0, len(ids))
	for _, id := range ids {
		res := batchDeleteResult{ID: id}
		var count int64
		err := s.db.Model(&model.Sample{}).
			Where("id = ? AND project_id = ?", id, projectID).Count(&count).Error
		switch {
		case err != nil:
			res.Error = "读取样本失败"
		case count == 0:
			res.Error = "样本不存在或不属于该项目"
		default:
			res.Success = true
			deletable = append(deletable, id)
		}
		results = append(results, res)
	}
	if len(deletable) > 0 {
		err := s.db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Where("id IN ? AND project_id = ?", deletable, projectID).
				Delete(&model.Sample{}).Error; err != nil {
				return err
			}
			return refreshSampleFlags(tx, projectID)
		})
		if err != nil {
			failInternal(c, err)
			return
		}
	}
	successCount := len(deletable)
	ok(c, http.StatusOK, gin.H{
		"total": len(ids), "success_count": successCount,
		"failed_count": len(ids) - successCount, "results": results,
	})
}

// ---- 模板生成任务 ----

type generationInput struct {
	ToolIDs         []uint         `json:"tool_ids"`
	Language        string         `json:"language"`
	Languages       []string       `json:"languages"`
	LanguageWeights map[string]int `json:"language_weights"`
	SampleType      string         `json:"sample_type"`
	SampleTypes     []string       `json:"sample_types"`
	TargetCount     int            `json:"target_count"`
	// TargetPerTool > 0 时按每 Tool 条数换算总目标，优先于 TargetCount/Count。
	TargetPerTool   int      `json:"target_per_tool"`
	Count           int      `json:"count"`
	CustomTemplates []string `json:"custom_templates"`
	CustomTemplate  string   `json:"custom_template"` // 多行文本形式
}

var templateSampleTypes = map[string]bool{
	"standard": true, "colloquial": true, "concise": true,
	"boundary": true, "negative": true,
}

func (s *Server) createGenerationTask(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	var in generationInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	languages := in.Languages
	if len(languages) == 0 && in.Language != "" {
		languages = []string{in.Language}
	}
	if len(languages) == 0 {
		languages = []string{"zh"}
	}
	languages, languageWeights, err := generation.ResolveLanguageWeights(languages, in.LanguageWeights)
	if err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}
	sampleTypes := in.SampleTypes
	if len(sampleTypes) == 0 && in.SampleType != "" {
		sampleTypes = []string{in.SampleType}
	}
	if len(sampleTypes) == 0 {
		sampleTypes = []string{"standard"}
	}
	needsTools := false
	for _, t := range sampleTypes {
		if !templateSampleTypes[t] {
			fail(c, http.StatusBadRequest, CodeBadRequest,
				"模板生成暂不支持样本类型 "+t+"（支持 standard/colloquial/concise/boundary/negative）", nil)
			return
		}
		if t != "negative" {
			needsTools = true
		}
	}
	customTemplates := append([]string(nil), in.CustomTemplates...)
	if strings.TrimSpace(in.CustomTemplate) != "" {
		for _, line := range strings.Split(in.CustomTemplate, "\n") {
			if strings.TrimSpace(line) != "" {
				customTemplates = append(customTemplates, strings.TrimSpace(line))
			}
		}
	}
	if len(customTemplates) > 100 {
		fail(c, http.StatusBadRequest, CodeBadRequest, "自定义模板不能超过 100 条", nil)
		return
	}

	var tools []model.Tool
	if len(in.ToolIDs) > 0 {
		if err := s.db.Where("project_id = ? AND id IN ?", projectID, in.ToolIDs).
			Order("id ASC").Find(&tools).Error; err != nil {
			failInternal(c, err)
			return
		}
		if len(tools) != len(in.ToolIDs) {
			fail(c, http.StatusBadRequest, CodeBadRequest, "所选 Tool 中有不存在或不属于该项目的条目", nil)
			return
		}
	}
	if needsTools && len(tools) == 0 {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请至少选择一个 Tool（仅生成负样本时可不选）", nil)
		return
	}
	targetCount := in.TargetCount
	if targetCount == 0 {
		targetCount = in.Count
	}
	target, errMsg := resolveGenerationTarget(s.maxGenerationTarget, targetCount, in.TargetPerTool, len(tools))
	if errMsg != "" {
		fail(c, http.StatusBadRequest, CodeBadRequest, errMsg, nil)
		return
	}

	config := map[string]any{
		"source": "template", "tool_ids": in.ToolIDs,
		"languages": languages, "language_weights": languageWeights,
		"sample_types": sampleTypes,
		"target_count": target, "target_per_tool": in.TargetPerTool,
		"custom_templates": customTemplates,
	}
	configJSON, _ := validation.MarshalJSONValue(config)
	now := time.Now()
	task := model.GenerationTask{
		ProjectID: projectID, Status: "running", ConfigJSON: configJSON,
		RequestedCount: target, StartedAt: &now,
	}
	if err := s.db.Create(&task).Error; err != nil {
		failInternal(c, err)
		return
	}

	// 已有样本哈希集合，用于去重计数；同时构建「规范化文本 → 哈希集合」
	// 供生成引擎做冲突预检（同文本不同目标调用的候选不入库）。
	existing := map[string]bool{}
	existingTextHashes := map[string]map[string]bool{}
	var existingSamples []model.Sample
	if err := s.db.Model(&model.Sample{}).Where("project_id = ?", projectID).
		Select("normalized_text", "normalized_hash").Find(&existingSamples).Error; err != nil {
		failInternal(c, err)
		return
	}
	for _, s := range existingSamples {
		existing[s.NormalizedHash] = true
		if existingTextHashes[s.NormalizedText] == nil {
			existingTextHashes[s.NormalizedText] = map[string]bool{}
		}
		existingTextHashes[s.NormalizedText][s.NormalizedHash] = true
	}
	toolByID := map[uint]*model.Tool{}
	for i := range tools {
		toolByID[tools[i].ID] = &tools[i]
	}

	result := generation.Generate(generation.Request{
		Tools: tools, Languages: languages, LanguageWeights: languageWeights,
		SampleTypes:     sampleTypes,
		CustomTemplates: customTemplates, ExistingTextHashes: existingTextHashes,
	})

	success, skipped, failed := 0, 0, 0
	var failureNotes []string
	for _, candidate := range result.Candidates {
		if success >= target {
			break
		}
		var tool *model.Tool
		if candidate.ToolID != nil {
			tool = toolByID[*candidate.ToolID]
		}
		sample, validationResult := prepareSample(projectID, sampleFields{
			Tool: tool, ToolName: candidate.ToolName, UserText: candidate.UserText,
			Arguments: candidate.Arguments, AssistantText: candidate.AssistantText,
			Language: candidate.Language, SampleType: candidate.SampleType, Source: "template",
		}, &task.ID)
		if existing[sample.NormalizedHash] {
			skipped++
			continue
		}
		if !validationResult.Valid {
			failed++
			if len(failureNotes) < 5 {
				msgs := make([]string, len(validationResult.Errors))
				for i, e := range validationResult.Errors {
					msgs[i] = e.Path + ": " + e.Message
				}
				// 候选文本截断展示，避免失败摘要变成一堵文字墙。
				text := candidate.UserText
				if runes := []rune(text); len(runes) > 60 {
					text = string(runes[:60]) + "…"
				}
				toolLabel := candidate.ToolName
				if toolLabel == "" {
					toolLabel = "负样本"
				}
				failureNotes = append(failureNotes,
					fmt.Sprintf("候选（%s）%q 校验失败：%s", toolLabel, text, strings.Join(msgs, "；")))
			}
			continue
		}
		if err := s.db.Create(sample).Error; err != nil {
			failed++
			if len(failureNotes) < 5 {
				failureNotes = append(failureNotes, "保存样本失败: "+err.Error())
			}
			continue
		}
		existing[sample.NormalizedHash] = true
		success++
	}

	// 刷新冲突/近似重复标记（生成样本可能与已有样本同文本不同调用）。
	_ = s.db.Transaction(func(tx *gorm.DB) error {
		return refreshSampleFlags(tx, projectID)
	})

	var summaryParts []string
	if success < target {
		summaryParts = append(summaryParts, fmt.Sprintf(
			"模板与参数组合容量不足：候选池共 %d 条唯一候选，目标 %d 条，实际生成 %d 条（跳过重复 %d 条，失败 %d 条）。可增加 Tool、语言、样本类型或自定义模板后重试",
			result.Capacity, target, success, skipped, failed))
	}
	if result.SkippedConflicts > 0 {
		summaryParts = append(summaryParts, fmt.Sprintf(
			"冲突预检跳过 %d 条候选（同一文本对应不同目标调用，未入库；多为自定义模板过泛或 Tool 话术难以区分）",
			result.SkippedConflicts))
	}
	summaryParts = append(summaryParts, result.TemplateErrors...)
	summaryParts = append(summaryParts, failureNotes...)

	finished := time.Now()
	task.SuccessCount = success
	task.FailedCount = failed
	// 跳过数含重复跳过与冲突预检跳过，明细见 error_summary。
	task.SkippedCount = skipped + result.SkippedConflicts
	// 每条说明一行，前端折叠展示，避免一堵文字墙。
	task.ErrorSummary = strings.Join(summaryParts, "\n")
	task.FinishedAt = &finished
	switch {
	case success >= target:
		task.Status = "completed"
	case success > 0:
		task.Status = "partial"
	default:
		task.Status = "failed"
	}
	// 把容量等结果信息并入 config，便于前端展示。
	config["capacity"] = result.Capacity
	config["template_errors"] = result.TemplateErrors
	configJSON, _ = validation.MarshalJSONValue(config)
	task.ConfigJSON = configJSON
	if err := s.db.Save(&task).Error; err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusCreated, toGenerationTaskDTO(&task))
}

func (s *Server) getGenerationTask(c *gin.Context) {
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
	ok(c, http.StatusOK, s.taskDTOWithRecent(&task))
}

// latestGenerationTask 返回项目最近一个生成任务（无任务时 data 为 null）。
// 前端进入生成页时用它恢复显示：切走页面/关浏览器后回来，
// 正在跑的任务继续轮询，已结束的也能看到结果。
func (s *Server) latestGenerationTask(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	var task model.GenerationTask
	err := s.db.Where("project_id = ?", projectID).Order("id DESC").First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		ok(c, http.StatusOK, nil)
		return
	}
	if err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusOK, s.taskDTOWithRecent(&task))
}
