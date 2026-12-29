package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"tooldatasetstudio/internal/config"
	"tooldatasetstudio/internal/model"
	"tooldatasetstudio/internal/validation"
)

// Server 持有 API 处理器依赖。
type Server struct {
	db         *gorm.DB
	exportsDir string
	// maxGenerationTarget 是单次生成总目标上限（config.yaml 的
	// generation.max_target，<=0 时回退默认 20000）。
	maxGenerationTarget int
	// taskCancels 是运行中 AI 生成任务的取消注册表（taskID → cancel），
	// 供「停止生成」接口取消后台 goroutine；任务结束时清理。
	taskCancelsMu sync.Mutex
	taskCancels   map[uint]context.CancelFunc
}

// NewServer 创建 API Server。exportsDir 是数据集导出包的落盘目录，
// maxGenerationTarget 是单次生成总目标上限（<=0 用默认值）。
func NewServer(db *gorm.DB, exportsDir string, maxGenerationTarget int) *Server {
	if maxGenerationTarget <= 0 {
		maxGenerationTarget = config.DefaultGenerationMaxTarget
	}
	return &Server{db: db, exportsDir: exportsDir, maxGenerationTarget: maxGenerationTarget,
		taskCancels: map[uint]context.CancelFunc{}}
}

// generationLimits 返回生成页需要的上限配置（前端不再写死）。
func (s *Server) generationLimits(c *gin.Context) {
	ok(c, http.StatusOK, gin.H{"max_target": s.maxGenerationTarget})
}

// ---- DTO ----

type projectDTO struct {
	ID           uint      `json:"id"`
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	ToolCount    int64     `json:"tool_count"`
	SampleCount  int64     `json:"sample_count"`
	PendingCount int64     `json:"pending_review_count"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type toolDTO struct {
	ID          uint            `json:"id"`
	ProjectID   uint            `json:"project_id"`
	Name        string          `json:"name"`
	Category    string          `json:"category"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	SampleCount int64           `json:"sample_count"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

func toToolDTO(t *model.Tool, sampleCount int64) toolDTO {
	return toolDTO{
		ID:          t.ID,
		ProjectID:   t.ProjectID,
		Name:        t.Name,
		Category:    t.Category,
		Description: t.Description,
		Parameters:  json.RawMessage(t.SchemaJSON),
		SampleCount: sampleCount,
		CreatedAt:   t.CreatedAt,
		UpdatedAt:   t.UpdatedAt,
	}
}

// ---- 项目 ----

type projectInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (s *Server) listProjects(c *gin.Context) {
	p := parsePagination(c)
	q := s.db.Model(&model.Project{})
	if kw := strings.TrimSpace(c.Query("q")); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("name LIKE ? OR description LIKE ?", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		failInternal(c, err)
		return
	}
	var projects []model.Project
	if err := q.Order("updated_at DESC").Offset(p.offset()).Limit(p.PageSize).Find(&projects).Error; err != nil {
		failInternal(c, err)
		return
	}
	counts, err := s.toolCounts(projects)
	if err != nil {
		failInternal(c, err)
		return
	}
	sampleCounts, pendingCounts, err := s.projectSampleCounts(projects)
	if err != nil {
		failInternal(c, err)
		return
	}
	items := make([]projectDTO, 0, len(projects))
	for i := range projects {
		items = append(items, projectToDTO(&projects[i], counts[projects[i].ID], sampleCounts[projects[i].ID], pendingCounts[projects[i].ID]))
	}
	ok(c, http.StatusOK, listData{Items: items, Total: total, Page: p.Page, PageSize: p.PageSize})
}

func (s *Server) toolCounts(projects []model.Project) (map[uint]int64, error) {
	counts := map[uint]int64{}
	if len(projects) == 0 {
		return counts, nil
	}
	ids := make([]uint, len(projects))
	for i := range projects {
		ids[i] = projects[i].ID
	}
	type row struct {
		ProjectID uint
		Count     int64
	}
	var rows []row
	err := s.db.Model(&model.Tool{}).
		Select("project_id, COUNT(*) AS count").
		Where("project_id IN ?", ids).
		Group("project_id").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		counts[r.ProjectID] = r.Count
	}
	return counts, nil
}

func (s *Server) projectSampleCounts(projects []model.Project) (map[uint]int64, map[uint]int64, error) {
	sampleCounts := map[uint]int64{}
	pendingCounts := map[uint]int64{}
	if len(projects) == 0 {
		return sampleCounts, pendingCounts, nil
	}
	ids := make([]uint, len(projects))
	for i := range projects {
		ids[i] = projects[i].ID
	}
	type row struct {
		ProjectID uint
		Status    string
		Count     int64
	}
	var rows []row
	err := s.db.Model(&model.Sample{}).
		Select("project_id, status, COUNT(*) AS count").
		Where("project_id IN ?", ids).
		Group("project_id, status").Scan(&rows).Error
	if err != nil {
		return nil, nil, err
	}
	for _, r := range rows {
		sampleCounts[r.ProjectID] += r.Count
		if r.Status == "pending_review" {
			pendingCounts[r.ProjectID] += r.Count
		}
	}
	return sampleCounts, pendingCounts, nil
}

func projectToDTO(p *model.Project, toolCount, sampleCount, pendingCount int64) projectDTO {
	return projectDTO{
		ID: p.ID, Name: p.Name, Description: p.Description,
		ToolCount: toolCount, SampleCount: sampleCount, PendingCount: pendingCount,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

// projectCounts 返回单个项目的 Tool 数、样本数与待审核数。
func (s *Server) projectCounts(projectID uint) (int64, int64, int64, error) {
	var toolCount, sampleCount, pendingCount int64
	if err := s.db.Model(&model.Tool{}).Where("project_id = ?", projectID).Count(&toolCount).Error; err != nil {
		return 0, 0, 0, err
	}
	if err := s.db.Model(&model.Sample{}).Where("project_id = ?", projectID).Count(&sampleCount).Error; err != nil {
		return 0, 0, 0, err
	}
	if err := s.db.Model(&model.Sample{}).Where("project_id = ? AND status = ?", projectID, "pending_review").Count(&pendingCount).Error; err != nil {
		return 0, 0, 0, err
	}
	return toolCount, sampleCount, pendingCount, nil
}

func (s *Server) createProject(c *gin.Context) {
	var in projectInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	name, desc, errs := validation.ValidateProject(in.Name, in.Description)
	if len(errs) > 0 {
		failValidation(c, errs)
		return
	}
	project := model.Project{Name: name, Description: desc}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		return tx.Create(&project).Error
	}); err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusCreated, projectToDTO(&project, 0, 0, 0))
}

func (s *Server) getProject(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	project, found := s.findProject(c, id)
	if !found {
		return
	}
	toolCount, sampleCount, pendingCount, err := s.projectCounts(id)
	if err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusOK, projectToDTO(project, toolCount, sampleCount, pendingCount))
}

func (s *Server) updateProject(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	project, found := s.findProject(c, id)
	if !found {
		return
	}
	var in projectInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	name, desc, errs := validation.ValidateProject(in.Name, in.Description)
	if len(errs) > 0 {
		failValidation(c, errs)
		return
	}
	project.Name = name
	project.Description = desc
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		return tx.Save(project).Error
	}); err != nil {
		failInternal(c, err)
		return
	}
	toolCount, sampleCount, pendingCount, _ := s.projectCounts(id)
	ok(c, http.StatusOK, projectToDTO(project, toolCount, sampleCount, pendingCount))
}

func (s *Server) deleteProject(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, id); !found {
		return
	}
	// 先收集导出包文件名，事务成功后尽力删除磁盘文件。
	var exportFiles []string
	_ = s.db.Model(&model.Export{}).Where("project_id = ?", id).
		Pluck("output_path", &exportFiles).Error
	// 事务内显式级联删除（外键 ON DELETE CASCADE 为双保险）。
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("project_id = ?", id).Delete(&model.Sample{}).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", id).Delete(&model.GenerationTask{}).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", id).Delete(&model.Export{}).Error; err != nil {
			return err
		}
		if err := tx.Where("project_id = ?", id).Delete(&model.Tool{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Project{}, id).Error
	})
	if err != nil {
		failInternal(c, err)
		return
	}
	for _, name := range exportFiles {
		_ = os.Remove(filepath.Join(s.exportsDir, filepath.Base(name)))
	}
	ok(c, http.StatusOK, gin.H{"id": id, "deleted": true})
}

func (s *Server) findProject(c *gin.Context, id uint) (*model.Project, bool) {
	var project model.Project
	err := s.db.First(&project, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		failNotFound(c, "项目")
		return nil, false
	}
	if err != nil {
		failInternal(c, err)
		return nil, false
	}
	return &project, true
}

// ---- 统计 ----

func (s *Server) statsOverview(c *gin.Context) {
	var projectCount, toolCount, sampleCount int64
	if err := s.db.Model(&model.Project{}).Count(&projectCount).Error; err != nil {
		failInternal(c, err)
		return
	}
	if err := s.db.Model(&model.Tool{}).Count(&toolCount).Error; err != nil {
		failInternal(c, err)
		return
	}
	if err := s.db.Model(&model.Sample{}).Count(&sampleCount).Error; err != nil {
		failInternal(c, err)
		return
	}
	statusCounts := map[string]int64{
		"draft": 0, "validated": 0, "pending_review": 0, "approved": 0, "rejected": 0,
	}
	type row struct {
		Status string
		Count  int64
	}
	var rows []row
	if err := s.db.Model(&model.Sample{}).
		Select("status, COUNT(*) AS count").Group("status").Scan(&rows).Error; err != nil {
		failInternal(c, err)
		return
	}
	for _, r := range rows {
		statusCounts[r.Status] = r.Count
	}
	var validationFailed int64
	// validation_json 为本系统生成的稳定 JSON，可用 json_extract 统计校验失败数。
	if err := s.db.Model(&model.Sample{}).
		Where("json_extract(validation_json, '$.valid') = 0").
		Count(&validationFailed).Error; err != nil {
		validationFailed = statusCounts["draft"]
	}
	var conflictCount int64
	_ = s.db.Model(&model.Sample{}).Where("is_conflict = ?", true).Count(&conflictCount).Error
	ok(c, http.StatusOK, gin.H{
		"project_count":           projectCount,
		"tool_count":              toolCount,
		"sample_count":            sampleCount,
		"sample_status_counts":    statusCounts,
		"pending_review_count":    statusCounts["pending_review"],
		"approved_count":          statusCounts["approved"],
		"rejected_count":          statusCounts["rejected"],
		"validation_failed_count": validationFailed,
		"conflict_count":          conflictCount,
	})
}
