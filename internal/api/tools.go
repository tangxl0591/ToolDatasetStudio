package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"tooldatasetstudio/internal/model"
	"tooldatasetstudio/internal/validation"
)

// toolInput 是创建/更新 Tool 的请求体。
type toolInput struct {
	Name        string          `json:"name"`
	Category    string          `json:"category"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// validateToolInput 校验并清洗输入，返回可落库的字段。
func validateToolInput(in toolInput) (name, category, description, schemaJSON string, errs []validation.FieldError) {
	name, category, description, errs = validation.ValidateToolFields(in.Name, in.Category, in.Description)
	schema, schemaErrs := validation.ValidateParameters(in.Parameters)
	errs = append(errs, schemaErrs...)
	return name, category, description, schema, errs
}

func (s *Server) listTools(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	p := parsePagination(c)
	q := s.db.Model(&model.Tool{}).Where("project_id = ?", projectID)
	if cat := strings.TrimSpace(c.Query("category")); cat != "" {
		q = q.Where("category = ?", cat)
	}
	if kw := strings.TrimSpace(c.Query("q")); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("name LIKE ? OR description LIKE ?", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		failInternal(c, err)
		return
	}
	var tools []model.Tool
	if err := q.Order("category ASC, name ASC").Offset(p.offset()).Limit(p.PageSize).Find(&tools).Error; err != nil {
		failInternal(c, err)
		return
	}
	counts, err := s.toolSampleCounts(tools)
	if err != nil {
		failInternal(c, err)
		return
	}
	items := make([]toolDTO, 0, len(tools))
	for i := range tools {
		items = append(items, toToolDTO(&tools[i], counts[tools[i].ID]))
	}
	ok(c, http.StatusOK, listData{Items: items, Total: total, Page: p.Page, PageSize: p.PageSize})
}

func (s *Server) createTool(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	var in toolInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	name, category, description, schemaJSON, errs := validateToolInput(in)
	if len(errs) > 0 {
		failValidation(c, errs)
		return
	}
	if dup, err := s.toolNameExists(projectID, name, 0); err != nil {
		failInternal(c, err)
		return
	} else if dup {
		fail(c, http.StatusConflict, CodeConflict,
			fmt.Sprintf("项目内已存在同名 Tool：%s", name),
			[]validation.FieldError{{Path: "name", Message: "同一项目内 Tool 名称必须唯一"}})
		return
	}
	tool := model.Tool{
		ProjectID: projectID, Name: name, Category: category,
		Description: description, SchemaJSON: schemaJSON,
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		return tx.Create(&tool).Error
	}); err != nil {
		if isUniqueViolation(err) {
			fail(c, http.StatusConflict, CodeConflict, fmt.Sprintf("项目内已存在同名 Tool：%s", name), nil)
			return
		}
		failInternal(c, err)
		return
	}
	ok(c, http.StatusCreated, toToolDTO(&tool, 0))
}

func (s *Server) getTool(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	tool, found := s.findTool(c, id)
	if !found {
		return
	}
	var sampleCount int64
	_ = s.db.Model(&model.Sample{}).Where("tool_id = ?", id).Count(&sampleCount).Error
	ok(c, http.StatusOK, toToolDTO(tool, sampleCount))
}

func (s *Server) updateTool(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	tool, found := s.findTool(c, id)
	if !found {
		return
	}
	var in toolInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	name, category, description, schemaJSON, errs := validateToolInput(in)
	if len(errs) > 0 {
		failValidation(c, errs)
		return
	}
	if dup, err := s.toolNameExists(tool.ProjectID, name, tool.ID); err != nil {
		failInternal(c, err)
		return
	} else if dup {
		fail(c, http.StatusConflict, CodeConflict,
			fmt.Sprintf("项目内已存在同名 Tool：%s", name),
			[]validation.FieldError{{Path: "name", Message: "同一项目内 Tool 名称必须唯一"}})
		return
	}
	tool.Name = name
	tool.Category = category
	tool.Description = description
	tool.SchemaJSON = schemaJSON
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		return tx.Save(tool).Error
	}); err != nil {
		if isUniqueViolation(err) {
			fail(c, http.StatusConflict, CodeConflict, fmt.Sprintf("项目内已存在同名 Tool：%s", name), nil)
			return
		}
		failInternal(c, err)
		return
	}
	var sampleCount int64
	_ = s.db.Model(&model.Sample{}).Where("tool_id = ?", id).Count(&sampleCount).Error
	ok(c, http.StatusOK, toToolDTO(tool, sampleCount))
}

func (s *Server) deleteTool(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	tool, found := s.findTool(c, id)
	if !found {
		return
	}
	var sampleCount int64
	if err := s.db.Model(&model.Sample{}).Where("tool_id = ?", id).Count(&sampleCount).Error; err != nil {
		failInternal(c, err)
		return
	}
	force := c.Query("force") == "1" || c.Query("force") == "true"
	if sampleCount > 0 && !force {
		fail(c, http.StatusConflict, CodeConflict,
			fmt.Sprintf("Tool「%s」有关联样本 %d 条，删除将同时删除这些样本", tool.Name, sampleCount),
			[]validation.FieldError{{Path: "sample_count", Message: fmt.Sprintf("%d", sampleCount)}})
		return
	}
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if sampleCount > 0 {
			if err := tx.Where("tool_id = ?", id).Delete(&model.Sample{}).Error; err != nil {
				return err
			}
		}
		if err := tx.Delete(&model.Tool{}, id).Error; err != nil {
			return err
		}
		return refreshSampleFlags(tx, tool.ProjectID)
	})
	if err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusOK, gin.H{"id": id, "deleted": true, "deleted_sample_count": sampleCount})
}

func (s *Server) toolSampleCounts(tools []model.Tool) (map[uint]int64, error) {
	counts := map[uint]int64{}
	if len(tools) == 0 {
		return counts, nil
	}
	ids := make([]uint, len(tools))
	for i := range tools {
		ids[i] = tools[i].ID
	}
	type row struct {
		ToolID uint
		Count  int64
	}
	var rows []row
	err := s.db.Model(&model.Sample{}).
		Select("tool_id, COUNT(*) AS count").
		Where("tool_id IN ?", ids).
		Group("tool_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		counts[r.ToolID] = r.Count
	}
	return counts, nil
}

func (s *Server) findTool(c *gin.Context, id uint) (*model.Tool, bool) {
	var tool model.Tool
	err := s.db.First(&tool, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		failNotFound(c, "Tool")
		return nil, false
	}
	if err != nil {
		failInternal(c, err)
		return nil, false
	}
	return &tool, true
}

func (s *Server) toolNameExists(projectID uint, name string, excludeID uint) (bool, error) {
	q := s.db.Model(&model.Tool{}).Where("project_id = ? AND name = ?", projectID, name)
	if excludeID != 0 {
		q = q.Where("id <> ?", excludeID)
	}
	var count int64
	err := q.Count(&count).Error
	return count > 0, err
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "unique")
}

// ---- 导入 / 导出（OpenAI Function Calling 风格） ----

// openAITool 是 OpenAI Function Calling 风格的 Tool 定义。
type openAITool struct {
	Type     string `json:"type"`
	Category string `json:"category,omitempty"` // 非 OpenAI 标准字段，导入时可选、导出时附带以便回环
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

type importItemResult struct {
	Index   int    `json:"index"`
	Name    string `json:"name,omitempty"`
	Success bool   `json:"success"`
	Error   string `json:"error,omitempty"`
}

// importTools 批量导入 Tools JSON 数组，逐条校验并报告明细。
// 支持两种条目形态：OpenAI 风格 {"type":"function","function":{...}}
// 与扁平风格 {"name":...,"description":...,"parameters":...,"category":...}。
// 重名条目视为失败（不覆盖已有 Tool）。
func (s *Server) importTools(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "读取请求体失败", nil)
		return
	}
	items, err := parseImportBody(body)
	if err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}
	if len(items) == 0 {
		fail(c, http.StatusBadRequest, CodeBadRequest, "导入内容为空：需要至少一个 Tool 定义", nil)
		return
	}
	if len(items) > 500 {
		fail(c, http.StatusBadRequest, CodeBadRequest, "单次导入不能超过 500 个 Tool", nil)
		return
	}

	// 已有名称集合（含本批次内已成功导入的），用于重名判定。
	existing := map[string]bool{}
	var names []string
	if err := s.db.Model(&model.Tool{}).Where("project_id = ?", projectID).
		Pluck("name", &names).Error; err != nil {
		failInternal(c, err)
		return
	}
	for _, n := range names {
		existing[n] = true
	}

	results := make([]importItemResult, len(items))
	type importCandidate struct {
		index int
		tool  model.Tool
	}
	candidates := make([]importCandidate, 0, len(items))

	// 先逐条完成解析、校验和重名判定。失败条目只记录明细，不进入写库集合，
	// 因此不会影响同批次其他合法条目；重名仍不覆盖已有 Tool。
	for i, raw := range items {
		res := importItemResult{Index: i}
		in, parseErr := parseImportItem(raw)
		if parseErr != "" {
			res.Error = parseErr
			results[i] = res
			continue
		}
		res.Name = strings.TrimSpace(in.Name)
		name, category, description, schemaJSON, errs := validateToolInput(in)
		if len(errs) > 0 {
			msgs := make([]string, len(errs))
			for j, e := range errs {
				msgs[j] = e.Path + ": " + e.Message
			}
			res.Error = strings.Join(msgs, "；")
			results[i] = res
			continue
		}
		res.Name = name
		if existing[name] {
			res.Error = fmt.Sprintf("项目内已存在同名 Tool：%s（导入不覆盖已有定义）", name)
			results[i] = res
			continue
		}
		existing[name] = true
		results[i] = res
		candidates = append(candidates, importCandidate{
			index: i,
			tool: model.Tool{
				ProjectID: projectID, Name: name, Category: category,
				Description: description, SchemaJSON: schemaJSON,
			},
		})
	}

	// 合法条目在一个事务内批量写入。慢磁盘上只提交一次，避免逐条 Create
	// 反复 fsync；单条意外写库失败时回滚到该条的保存点，其余条目继续。
	if len(candidates) > 0 {
		err := s.db.Transaction(func(tx *gorm.DB) error {
			for _, candidate := range candidates {
				savePoint := fmt.Sprintf("import_tool_%d", candidate.index)
				if err := tx.SavePoint(savePoint).Error; err != nil {
					results[candidate.index].Error = "保存失败: " + err.Error()
					continue
				}
				tool := candidate.tool
				if err := tx.Create(&tool).Error; err != nil {
					_ = tx.RollbackTo(savePoint).Error
					results[candidate.index].Error = "保存失败: " + err.Error()
					continue
				}
				results[candidate.index].Success = true
			}
			return nil
		})
		if err != nil {
			// 事务整体提交失败时，暂记成功的条目实际上没有落库，逐条改报失败。
			for _, candidate := range candidates {
				if results[candidate.index].Success {
					results[candidate.index].Success = false
					results[candidate.index].Error = "保存失败: " + err.Error()
				}
			}
		}
	}

	successCount := 0
	for _, res := range results {
		if res.Success {
			successCount++
		}
	}

	ok(c, http.StatusOK, gin.H{
		"total":         len(items),
		"success_count": successCount,
		"failed_count":  len(items) - successCount,
		"results":       results,
	})
}

// parseImportBody 接受 JSON 数组，或 {"tools": [...]} 包裹形式。
func parseImportBody(body []byte) ([]json.RawMessage, error) {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return nil, errors.New("请求体为空：请提供 Tools JSON 数组")
	}
	if strings.HasPrefix(trimmed, "[") {
		var items []json.RawMessage
		if err := json.Unmarshal(body, &items); err != nil {
			return nil, errors.New("导入内容不是合法的 JSON 数组: " + err.Error())
		}
		return items, nil
	}
	var wrapper struct {
		Tools []json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(body, &wrapper); err != nil || wrapper.Tools == nil {
		return nil, errors.New("导入格式不正确：应为 Tools JSON 数组（OpenAI Function Calling 风格），或 {\"tools\": [...]}")
	}
	return wrapper.Tools, nil
}

// parseImportItem 解析单个条目，返回错误字符串（空表示成功）。
func parseImportItem(raw json.RawMessage) (toolInput, string) {
	var probe struct {
		Type     string          `json:"type"`
		Category string          `json:"category"`
		Function json.RawMessage `json:"function"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return toolInput{}, "条目不是合法 JSON 对象"
	}
	if len(probe.Function) > 0 {
		if probe.Type != "" && probe.Type != "function" {
			return toolInput{}, fmt.Sprintf("type 必须是 \"function\"，当前是 %q", probe.Type)
		}
		var fn struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		}
		if err := json.Unmarshal(probe.Function, &fn); err != nil {
			return toolInput{}, "function 字段结构不正确"
		}
		return toolInput{
			Name: fn.Name, Category: probe.Category,
			Description: fn.Description, Parameters: fn.Parameters,
		}, ""
	}
	// 扁平风格
	var flat toolInput
	if err := json.Unmarshal(raw, &flat); err != nil {
		return toolInput{}, "条目结构不正确：缺少 function 字段，也不是扁平的 {name, description, parameters}"
	}
	return flat, ""
}

// exportTools 导出项目全部 Tools 为 JSON 数组。
// format=openai（默认，参数类型小写）| functiongemma（参数类型大写，
// 可直接喂 FunctionGemma 训练管线）。默认走统一响应信封；
// 加 ?download=1 时直接下载文件，文件名带格式标识。
func (s *Server) exportTools(c *gin.Context) {
	projectID, valid := parseID(c, "id")
	if !valid {
		return
	}
	format, err := parseExportFormat(c.Query("format"), FormatOpenAI)
	if err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
		return
	}
	if _, found := s.findProject(c, projectID); !found {
		return
	}
	var tools []model.Tool
	if err := s.db.Where("project_id = ?", projectID).
		Order("category ASC, name ASC").Find(&tools).Error; err != nil {
		failInternal(c, err)
		return
	}
	out := make([]openAITool, 0, len(tools))
	for i := range tools {
		t, err := toolDefinition(&tools[i], format, true)
		if err != nil {
			failInternal(c, err)
			return
		}
		out = append(out, t)
	}
	if c.Query("download") == "1" {
		body, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			failInternal(c, err)
			return
		}
		c.Header("Content-Disposition",
			fmt.Sprintf(`attachment; filename="tools-%s.json"`, format))
		c.Data(http.StatusOK, "application/json; charset=utf-8", append(body, '\n'))
		return
	}
	ok(c, http.StatusOK, out)
}
