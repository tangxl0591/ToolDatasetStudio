package api

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"tooldatasetstudio/internal/model"
	"tooldatasetstudio/internal/validation"
)

// 数据集导出（提前版）：把审核通过的样本按比例划分，导出为
// tools.json + train/validation/test.jsonl + metadata.json 的 zip 包。
// 格式可选 openai（参数类型小写）/ functiongemma（大写），结构一致。

const developerPrompt = "You are a model that can do function calling with the following functions"

// control 工具名：负样本/澄清在 Tang 的管线里以普通 Tool Call 形式出现。
const (
	controlRejectTool        = "reject_request"
	controlClarificationTool = "request_clarification"
)

// excludedCounts 是被排除样本的分类计数。
type excludedCounts struct {
	NotApproved               int `json:"not_approved"`
	Conflict                  int `json:"conflict"`
	ValidationFailed          int `json:"validation_failed"`
	NegativeWithoutRejectTool int `json:"negative_without_reject_tool"`
}

func (e excludedCounts) total() int {
	return e.NotApproved + e.Conflict + e.ValidationFailed + e.NegativeWithoutRejectTool
}

// exportCandidate 是一条可导出的样本（负样本已解析为 reject_request 调用）。
type exportCandidate struct {
	sample     model.Sample
	targetTool *model.Tool
	arguments  map[string]any
	negative   bool
}

// exportData 是一次导出/预览所需的全部数据。
type exportData struct {
	tools       []model.Tool
	toolByName  map[string]*model.Tool
	candidates  []exportCandidate
	excluded    excludedCounts
	totalSample int
}

// collectExportData 加载项目 Tools 与全部样本，分类出可导出样本与排除原因。
// 可导出条件：status=approved、无冲突、存储校验通过，且按当前 Tool Schema
// 重新校验 arguments 仍通过（Tool 定义在审核后可能被改过）。
// 文本型负样本转换为 reject_request 调用；项目无此 Tool 时排除并计数。
func (s *Server) collectExportData(projectID uint) (*exportData, error) {
	var tools []model.Tool
	if err := s.db.Where("project_id = ?", projectID).
		Order("category ASC, name ASC").Find(&tools).Error; err != nil {
		return nil, err
	}
	toolByID := make(map[uint]*model.Tool, len(tools))
	toolByName := make(map[string]*model.Tool, len(tools))
	for i := range tools {
		toolByID[tools[i].ID] = &tools[i]
		toolByName[tools[i].Name] = &tools[i]
	}

	var samples []model.Sample
	if err := s.db.Where("project_id = ?", projectID).
		Order("id ASC").Find(&samples).Error; err != nil {
		return nil, err
	}

	data := &exportData{tools: tools, toolByName: toolByName, totalSample: len(samples)}
	rejectTool := toolByName[controlRejectTool]

	for i := range samples {
		sample := samples[i]
		if sample.Status != "approved" {
			data.excluded.NotApproved++
			continue
		}
		if sample.IsConflict {
			data.excluded.Conflict++
			continue
		}
		var stored validation.SampleValidation
		if err := json.Unmarshal([]byte(sample.ValidationJSON), &stored); err != nil || !stored.Valid {
			data.excluded.ValidationFailed++
			continue
		}

		negative := sample.SampleType == "negative" || sample.ToolID == nil
		if negative {
			if rejectTool == nil {
				data.excluded.NegativeWithoutRejectTool++
				continue
			}
			message := strings.TrimSpace(validation.AssistantTextFromMessages(sample.MessagesJSON))
			if message == "" {
				data.excluded.ValidationFailed++
				continue
			}
			args := map[string]any{
				"reason":  "unsupported_request",
				"message": message,
			}
			if errs := validation.ValidateArguments(rejectTool.SchemaJSON, args); len(errs) > 0 {
				data.excluded.ValidationFailed++
				continue
			}
			data.candidates = append(data.candidates, exportCandidate{
				sample: sample, targetTool: rejectTool, arguments: args, negative: true,
			})
			continue
		}

		tool := toolByID[*sample.ToolID]
		if tool == nil {
			data.excluded.ValidationFailed++
			continue
		}
		args, decodeErrs := validation.DecodeJSONObject(json.RawMessage(sample.ArgumentsJSON))
		if len(decodeErrs) > 0 {
			data.excluded.ValidationFailed++
			continue
		}
		if errs := validation.ValidateArguments(tool.SchemaJSON, args); len(errs) > 0 {
			data.excluded.ValidationFailed++
			continue
		}
		data.candidates = append(data.candidates, exportCandidate{
			sample: sample, targetTool: tool, arguments: args,
		})
	}
	return data, nil
}

// distributions 统计可导出样本的 Tool 与语言分布（负样本计入 reject_request）。
func (d *exportData) distributions() (toolDist, langDist map[string]int) {
	toolDist = map[string]int{}
	langDist = map[string]int{}
	for _, cand := range d.candidates {
		toolDist[cand.targetTool.Name]++
		langDist[cand.sample.Language]++
	}
	return toolDist, langDist
}

// previewExport 导出前预览：可导出数、排除分类、Tool/语言分布。
func (s *Server) previewExport(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	format, err := parseExportFormat(c.Query("format"), FormatFunctionGemma)
	if err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	data, err := s.collectExportData(projectID)
	if err != nil {
		failInternal(c, err)
		return
	}
	toolDist, langDist := data.distributions()
	ok(c, http.StatusOK, gin.H{
		"format":                format,
		"total_samples":         data.totalSample,
		"exportable_count":      len(data.candidates),
		"excluded_count":        data.excluded.total(),
		"excluded":              data.excluded,
		"tool_distribution":     toolDist,
		"language_distribution": langDist,
		"has_reject_tool":       data.toolByName[controlRejectTool] != nil,
	})
}

// ---- 划分 ----

type splitRatios struct {
	Train      float64 `json:"train"`
	Validation float64 `json:"validation"`
	Test       float64 `json:"test"`
}

func (r splitRatios) validate() error {
	if r.Train < 0 || r.Validation < 0 || r.Test < 0 {
		return errors.New("划分比例不能为负数")
	}
	if r.Train+r.Validation+r.Test <= 0 {
		return errors.New("划分比例之和必须大于 0")
	}
	return nil
}

func (r splitRatios) normalized() (train, validation, test float64) {
	sum := r.Train + r.Validation + r.Test
	return r.Train / sum, r.Validation / sum, r.Test / sum
}

var splitNames = []string{"train", "validation", "test"}

// splitCandidates 按规范化 user 文本分组后划分，避免同文本跨集合泄漏。
// 固定种子 + 分组键排序后洗牌，保证相同数据与种子划分可复现。
// 比例大于 0 的 split 在分组数足够时保证非空；样本太少时在 warnings 说明。
func splitCandidates(candidates []exportCandidate, ratios splitRatios, seed int64) (map[string][]exportCandidate, []string) {
	groups := map[string][]exportCandidate{}
	keys := []string{}
	for _, cand := range candidates {
		key := cand.sample.NormalizedText
		if key == "" {
			key = validation.NormalizeText(cand.sample.UserText)
		}
		if _, seen := groups[key]; !seen {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], cand)
	}
	sort.Strings(keys)
	rng := rand.New(rand.NewSource(seed))
	rng.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })

	trainR, valR, testR := ratios.normalized()
	ratioOf := map[string]float64{"train": trainR, "validation": valR, "test": testR}
	total := float64(len(candidates))
	target := map[string]float64{}
	current := map[string]int{}
	result := map[string][]exportCandidate{"train": {}, "validation": {}, "test": {}}
	for _, name := range splitNames {
		target[name] = ratioOf[name] * total
	}

	assign := func(split, key string) {
		result[split] = append(result[split], groups[key]...)
		current[split] += len(groups[key])
	}

	// 先给比例大于 0 的 split 各留一组（小集合优先），避免小样本时某个 split 为空。
	queue := append([]string(nil), keys...)
	for _, split := range []string{"validation", "test", "train"} {
		if ratioOf[split] <= 0 || len(queue) == 0 {
			continue
		}
		// 分组数少于待保证的 split 数时不强行预留，交给贪心与 warnings 说明。
		remaining := 0
		for _, name := range splitNames {
			if ratioOf[name] > 0 && current[name] == 0 {
				remaining++
			}
		}
		if len(queue) < remaining {
			break
		}
		assign(split, queue[0])
		queue = queue[1:]
	}
	// 其余分组贪心分配给缺口最大的 split。
	for _, key := range queue {
		best := "train"
		bestDeficit := math.Inf(-1)
		for _, split := range splitNames {
			if ratioOf[split] <= 0 {
				continue
			}
			deficit := target[split] - float64(current[split])
			if deficit > bestDeficit {
				bestDeficit = deficit
				best = split
			}
		}
		assign(best, key)
	}

	warnings := []string{}
	for _, split := range splitNames {
		sort.Slice(result[split], func(i, j int) bool {
			return result[split][i].sample.ID < result[split][j].sample.ID
		})
		if ratioOf[split] > 0 && len(result[split]) == 0 {
			warnings = append(warnings, fmt.Sprintf(
				"%s 比例大于 0 但样本太少（共 %d 条、%d 组），该集合为空", split, len(candidates), len(keys)))
		}
	}
	return result, warnings
}

// ---- 样本行构造 ----

// sampleTools 返回一条样本 tools 数组应包含的 Tool 定义。
// scope=all 为项目全部 Tool；relevant 为目标 Tool + 项目内 control 工具。
func sampleTools(cand exportCandidate, scope string, allDefs []openAITool,
	defByID map[uint]openAITool, controlDefs []openAITool) []openAITool {
	if scope == "all" {
		return allDefs
	}
	seen := map[string]bool{}
	defs := []openAITool{}
	add := func(def openAITool) {
		if !seen[def.Function.Name] {
			seen[def.Function.Name] = true
			defs = append(defs, def)
		}
	}
	add(defByID[cand.targetTool.ID])
	for _, def := range controlDefs {
		add(def)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Function.Name < defs[j].Function.Name })
	return defs
}

// buildSampleLine 构造一行 JSONL 样本。arguments 序列化为 JSON 字符串，
// 两种格式一致；区别只在 tools 定义中参数类型的大小写。
func buildSampleLine(cand exportCandidate, split string, seq int, tools []openAITool) (map[string]any, error) {
	argsJSON, err := validation.MarshalJSONValue(cand.arguments)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"metadata": split,
		"tools":    tools,
		"messages": []any{
			map[string]any{"role": "developer", "content": developerPrompt},
			map[string]any{"role": "user", "content": cand.sample.UserText},
			map[string]any{
				"role":    "assistant",
				"content": "",
				"tool_calls": []any{
					map[string]any{
						"id":   fmt.Sprintf("call_%06d", seq),
						"type": "function",
						"function": map[string]any{
							"name":      cand.targetTool.Name,
							"arguments": argsJSON,
						},
					},
				},
			},
		},
	}, nil
}

// ---- API ----

type exportInput struct {
	Format    string       `json:"format"`
	Ratios    *splitRatios `json:"ratios"`
	Seed      *int64       `json:"seed"`
	ToolScope string       `json:"tool_scope"`
}

type exportDTO struct {
	ID          uint            `json:"id"`
	ProjectID   uint            `json:"project_id"`
	Version     string          `json:"version"`
	Format      string          `json:"format"`
	SplitConfig json.RawMessage `json:"split_config"`
	Manifest    json.RawMessage `json:"manifest"`
	OutputPath  string          `json:"output_path"`
	CreatedAt   time.Time       `json:"created_at"`
}

func toExportDTO(rec *model.Export) exportDTO {
	return exportDTO{
		ID: rec.ID, ProjectID: rec.ProjectID, Version: rec.Version,
		Format: rec.Format, SplitConfig: json.RawMessage(rec.SplitConfigJSON),
		Manifest: json.RawMessage(rec.ManifestJSON), OutputPath: rec.OutputPath,
		CreatedAt: rec.CreatedAt,
	}
}

// createExport 创建数据集导出：划分、打包 zip 落盘、记录入库。
func (s *Server) createExport(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	project, found := s.findProject(c, projectID)
	if !found {
		return
	}
	var in exportInput
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&in); err != nil {
			fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
			return
		}
	}
	format, err := parseExportFormat(in.Format, FormatFunctionGemma)
	if err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}
	ratios := splitRatios{Train: 80, Validation: 10, Test: 10}
	if in.Ratios != nil {
		ratios = *in.Ratios
	}
	if err := ratios.validate(); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}
	seed := int64(42)
	if in.Seed != nil {
		seed = *in.Seed
	}
	toolScope := strings.ToLower(strings.TrimSpace(in.ToolScope))
	if toolScope == "" {
		toolScope = "relevant"
	}
	if toolScope != "all" && toolScope != "relevant" {
		fail(c, http.StatusBadRequest, CodeBadRequest,
			fmt.Sprintf("tool_scope 不合法：%q（支持 all / relevant）", in.ToolScope), nil)
		return
	}

	data, err := s.collectExportData(projectID)
	if err != nil {
		failInternal(c, err)
		return
	}
	if len(data.candidates) == 0 {
		fail(c, http.StatusBadRequest, CodeBadRequest, fmt.Sprintf(
			"没有可导出的样本：共 %d 条，未审核 %d、冲突 %d、校验失败 %d、负样本缺 reject_request %d。请先生成样本并审核通过",
			data.totalSample, data.excluded.NotApproved, data.excluded.Conflict,
			data.excluded.ValidationFailed, data.excluded.NegativeWithoutRejectTool), nil)
		return
	}

	// 预构造全部 Tool 定义（数据集内不带 category，保持训练格式干净）。
	allDefs := make([]openAITool, 0, len(data.tools))
	defByID := make(map[uint]openAITool, len(data.tools))
	for i := range data.tools {
		def, err := toolDefinition(&data.tools[i], format, false)
		if err != nil {
			failInternal(c, err)
			return
		}
		allDefs = append(allDefs, def)
		defByID[data.tools[i].ID] = def
	}
	controlDefs := []openAITool{}
	for _, name := range []string{controlRejectTool, controlClarificationTool} {
		if tool := data.toolByName[name]; tool != nil {
			controlDefs = append(controlDefs, defByID[tool.ID])
		}
	}

	splits, warnings := splitCandidates(data.candidates, ratios, seed)
	counts := map[string]int{}
	for _, name := range splitNames {
		counts[name] = len(splits[name])
	}
	toolDist, langDist := data.distributions()
	now := time.Now()

	// 先入库拿到导出 ID（文件名与数据版本都带 ID），打包失败则回滚记录。
	splitConfig := map[string]any{
		"format": format, "ratios": ratios, "seed": seed, "tool_scope": toolScope,
	}
	splitConfigJSON, _ := json.Marshal(splitConfig)
	record := model.Export{
		ProjectID: projectID, Version: now.Format("20060102-150405"),
		Format: format, SplitConfigJSON: string(splitConfigJSON),
		ManifestJSON: "{}", OutputPath: "",
	}
	if err := s.db.Create(&record).Error; err != nil {
		failInternal(c, err)
		return
	}
	record.Version = fmt.Sprintf("%s-e%d", record.Version, record.ID)
	fileName := fmt.Sprintf("dataset-p%d-e%d-%s.zip", projectID, record.ID, format)

	zipBytes, manifest, err := buildExportZip(exportZipParams{
		project: project, format: format, toolScope: toolScope, ratios: ratios,
		seed: seed, splits: splits, counts: counts, data: data,
		allDefs: allDefs, defByID: defByID, controlDefs: controlDefs,
		toolDist: toolDist, langDist: langDist, warnings: warnings,
		version: record.Version, generatedAt: now,
	})
	if err != nil {
		_ = s.db.Delete(&model.Export{}, record.ID).Error
		failInternal(c, err)
		return
	}
	if err := os.MkdirAll(s.exportsDir, 0o755); err != nil {
		_ = s.db.Delete(&model.Export{}, record.ID).Error
		failInternal(c, err)
		return
	}
	outputPath := filepath.Join(s.exportsDir, fileName)
	if err := os.WriteFile(outputPath, zipBytes, 0o644); err != nil {
		_ = s.db.Delete(&model.Export{}, record.ID).Error
		failInternal(c, err)
		return
	}
	manifestJSON, _ := json.Marshal(manifest)
	record.ManifestJSON = string(manifestJSON)
	record.OutputPath = fileName
	if err := s.db.Save(&record).Error; err != nil {
		_ = os.Remove(outputPath)
		_ = s.db.Delete(&model.Export{}, record.ID).Error
		failInternal(c, err)
		return
	}
	ok(c, http.StatusCreated, toExportDTO(&record))
}

type exportZipParams struct {
	project     *model.Project
	format      string
	toolScope   string
	ratios      splitRatios
	seed        int64
	splits      map[string][]exportCandidate
	counts      map[string]int
	data        *exportData
	allDefs     []openAITool
	defByID     map[uint]openAITool
	controlDefs []openAITool
	toolDist    map[string]int
	langDist    map[string]int
	warnings    []string
	version     string
	generatedAt time.Time
}

// buildExportZip 组装导出包并返回 zip 字节与 manifest。
func buildExportZip(p exportZipParams) ([]byte, map[string]any, error) {
	files := []struct {
		name    string
		content []byte
	}{}

	toolsJSON, err := json.MarshalIndent(p.allDefs, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	files = append(files, struct {
		name    string
		content []byte
	}{"tools.json", append(toolsJSON, '\n')})

	for _, split := range splitNames {
		var buf bytes.Buffer
		for i, cand := range p.splits[split] {
			tools := sampleTools(cand, p.toolScope, p.allDefs, p.defByID, p.controlDefs)
			line, err := buildSampleLine(cand, split, i+1, tools)
			if err != nil {
				return nil, nil, err
			}
			raw, err := json.Marshal(line)
			if err != nil {
				return nil, nil, err
			}
			buf.Write(raw)
			buf.WriteByte('\n')
		}
		files = append(files, struct {
			name    string
			content []byte
		}{split + ".jsonl", buf.Bytes()})
	}

	trainR, valR, testR := p.ratios.normalized()
	fileList := make([]map[string]any, 0, len(files)+1)
	for _, f := range files {
		fileList = append(fileList, map[string]any{"name": f.name, "size": len(f.content)})
	}
	fileList = append(fileList, map[string]any{"name": "metadata.json"})

	metadata := map[string]any{
		"project":               map[string]any{"id": p.project.ID, "name": p.project.Name},
		"format":                p.format,
		"tool_scope":            p.toolScope,
		"ratios":                p.ratios,
		"ratios_normalized":     map[string]float64{"train": trainR, "validation": valR, "test": testR},
		"seed":                  p.seed,
		"counts":                p.counts,
		"total_exported":        len(p.data.candidates),
		"total_samples":         p.data.totalSample,
		"excluded_count":        p.data.excluded.total(),
		"excluded":              p.data.excluded,
		"tool_distribution":     p.toolDist,
		"language_distribution": p.langDist,
		"warnings":              p.warnings,
		"generated_at":          p.generatedAt.Format(time.RFC3339),
		"data_version":          p.version,
		"files":                 fileList,
	}
	metadataJSON, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	files = append(files, struct {
		name    string
		content []byte
	}{"metadata.json", append(metadataJSON, '\n')})

	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	for _, f := range files {
		header := &zip.FileHeader{Name: f.name, Method: zip.Deflate}
		header.SetModTime(p.generatedAt)
		w, err := zw.CreateHeader(header)
		if err != nil {
			return nil, nil, err
		}
		if _, err := w.Write(f.content); err != nil {
			return nil, nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, nil, err
	}

	manifest := map[string]any{
		"files":                 fileList,
		"counts":                p.counts,
		"total_exported":        len(p.data.candidates),
		"excluded_count":        p.data.excluded.total(),
		"excluded":              p.data.excluded,
		"tool_distribution":     p.toolDist,
		"language_distribution": p.langDist,
		"warnings":              p.warnings,
	}
	return zipBuf.Bytes(), manifest, nil
}

// listExports 项目导出历史（分页，最新在前）。
func (s *Server) listExports(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	p := parsePagination(c)
	q := s.db.Model(&model.Export{}).Where("project_id = ?", projectID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		failInternal(c, err)
		return
	}
	var records []model.Export
	if err := q.Order("id DESC").Offset(p.offset()).Limit(p.PageSize).Find(&records).Error; err != nil {
		failInternal(c, err)
		return
	}
	items := make([]exportDTO, 0, len(records))
	for i := range records {
		items = append(items, toExportDTO(&records[i]))
	}
	ok(c, http.StatusOK, listData{Items: items, Total: total, Page: p.Page, PageSize: p.PageSize})
}

func (s *Server) findExport(c *gin.Context, id uint) (*model.Export, bool) {
	var record model.Export
	err := s.db.First(&record, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		failNotFound(c, "导出记录")
		return nil, false
	}
	if err != nil {
		failInternal(c, err)
		return nil, false
	}
	return &record, true
}

// getExport 导出记录详情。
func (s *Server) getExport(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	record, found := s.findExport(c, id)
	if !found {
		return
	}
	ok(c, http.StatusOK, toExportDTO(record))
}

// downloadExport 下载导出包 zip。
func (s *Server) downloadExport(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	record, found := s.findExport(c, id)
	if !found {
		return
	}
	// OutputPath 只存文件名，取 Base 防路径穿越。
	fileName := filepath.Base(record.OutputPath)
	fullPath := filepath.Join(s.exportsDir, fileName)
	if _, err := os.Stat(fullPath); err != nil {
		fail(c, http.StatusNotFound, CodeNotFound, "导出包文件不存在（可能已被手动删除）", nil)
		return
	}
	c.FileAttachment(fullPath, fileName)
}
