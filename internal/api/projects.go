package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"tooldatasetstudio/internal/model"
	"tooldatasetstudio/internal/validation"
)

// Server 持有 API 处理器依赖。
type Server struct {
	db *gorm.DB
}

// NewServer 创建 API Server。
func NewServer(db *gorm.DB) *Server { return &Server{db: db} }

// ---- DTO ----

type projectDTO struct {
	ID          uint      `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	ToolCount   int64     `json:"tool_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type toolDTO struct {
	ID          uint            `json:"id"`
	ProjectID   uint            `json:"project_id"`
	Name        string          `json:"name"`
	Category    string          `json:"category"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	SampleCount int64           `json:"sample_count"` // 第一期恒为 0，第二期起为真实样本数
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

func toToolDTO(t *model.Tool) toolDTO {
	return toolDTO{
		ID:          t.ID,
		ProjectID:   t.ProjectID,
		Name:        t.Name,
		Category:    t.Category,
		Description: t.Description,
		Parameters:  json.RawMessage(t.SchemaJSON),
		SampleCount: 0,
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
	items := make([]projectDTO, 0, len(projects))
	for i := range projects {
		items = append(items, projectToDTO(&projects[i], counts[projects[i].ID]))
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

func projectToDTO(p *model.Project, toolCount int64) projectDTO {
	return projectDTO{
		ID: p.ID, Name: p.Name, Description: p.Description,
		ToolCount: toolCount, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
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
	ok(c, http.StatusCreated, projectToDTO(&project, 0))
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
	var count int64
	if err := s.db.Model(&model.Tool{}).Where("project_id = ?", id).Count(&count).Error; err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusOK, projectToDTO(project, count))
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
	var count int64
	s.db.Model(&model.Tool{}).Where("project_id = ?", id).Count(&count) //nolint:errcheck
	ok(c, http.StatusOK, projectToDTO(project, count))
}

func (s *Server) deleteProject(c *gin.Context) {
	id, valid := parseID(c, "id")
	if !valid {
		return
	}
	if _, found := s.findProject(c, id); !found {
		return
	}
	// 事务内显式级联删除（外键 ON DELETE CASCADE 为双保险）。
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("project_id = ?", id).Delete(&model.Tool{}).Error; err != nil {
			return err
		}
		return tx.Delete(&model.Project{}, id).Error
	})
	if err != nil {
		failInternal(c, err)
		return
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
	var projectCount, toolCount int64
	if err := s.db.Model(&model.Project{}).Count(&projectCount).Error; err != nil {
		failInternal(c, err)
		return
	}
	if err := s.db.Model(&model.Tool{}).Count(&toolCount).Error; err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusOK, gin.H{
		"project_count": projectCount,
		"tool_count":    toolCount,
	})
}
