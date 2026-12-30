package api

import (
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"tooldatasetstudio/web"
)

// maxBodyBytes 是 API 请求体上限（导入 Tools JSON 需要较大空间）。
const maxBodyBytes = 5 << 20 // 5 MB

// NewRouter 组装 Gin 路由：/api/v1 接口 + 前端静态页面（SPA fallback）。
// exportsDir 是数据集导出包的落盘目录，maxGenerationTarget 是单次
// 生成总目标上限（config.yaml 的 generation.max_target，<=0 用默认值）。
func NewRouter(db *gorm.DB, exportsDir string, maxGenerationTarget int) *gin.Engine {
	s := NewServer(db, exportsDir, maxGenerationTarget)
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	apiGroup := r.Group("/api/v1")
	apiGroup.Use(limitBody(maxBodyBytes))
	{
		apiGroup.GET("/stats/overview", s.statsOverview)
		apiGroup.GET("/generation-limits", s.generationLimits)

		apiGroup.GET("/projects", s.listProjects)
		apiGroup.POST("/projects", s.createProject)
		apiGroup.GET("/projects/:id", s.getProject)
		apiGroup.PUT("/projects/:id", s.updateProject)
		apiGroup.DELETE("/projects/:id", s.deleteProject)

		apiGroup.GET("/projects/:id/tools", s.listTools)
		apiGroup.POST("/projects/:id/tools", s.createTool)
		apiGroup.POST("/projects/:id/tools/import", s.importTools)
		apiGroup.GET("/projects/:id/tools/export", s.exportTools)

		apiGroup.GET("/tools/:id", s.getTool)
		apiGroup.PUT("/tools/:id", s.updateTool)
		apiGroup.DELETE("/tools/:id", s.deleteTool)

		apiGroup.POST("/projects/:id/generation-tasks", s.createGenerationTask)
		apiGroup.POST("/projects/:id/ai-generation-tasks", s.createAIGenerationTask)
		apiGroup.GET("/projects/:id/generation-tasks/latest", s.latestGenerationTask)
		apiGroup.GET("/generation-tasks/:id", s.getGenerationTask)
		apiGroup.POST("/generation-tasks/:id/retry", s.retryGenerationTask)
		apiGroup.POST("/projects/:id/generation-tasks/:taskId/cancel", s.cancelGenerationTask)

		apiGroup.GET("/settings/ai", s.getAISettings)
		apiGroup.PUT("/settings/ai", s.updateAISettings)
		apiGroup.POST("/settings/ai/test", s.testAISettings)
		apiGroup.POST("/settings/ai/capability-test", s.capabilityTestAISettings)

		apiGroup.GET("/projects/:id/samples", s.listSamples)
		apiGroup.POST("/projects/:id/samples", s.createSample)
		apiGroup.POST("/projects/:id/samples/batch-review", s.batchReview)
		apiGroup.POST("/projects/:id/samples/batch-review-all", s.batchReviewAll)
		apiGroup.POST("/projects/:id/samples/batch-delete", s.batchDeleteSamples)
		apiGroup.PUT("/samples/:id", s.updateSample)
		apiGroup.DELETE("/samples/:id", s.deleteSample)
		apiGroup.POST("/samples/:id/validate", s.validateSample)

		apiGroup.GET("/projects/:id/exports/preview", s.previewExport)
		apiGroup.POST("/projects/:id/exports", s.createExport)
		apiGroup.GET("/projects/:id/exports", s.listExports)
		apiGroup.GET("/exports/:id", s.getExport)
		apiGroup.GET("/exports/:id/download", s.downloadExport)
	}

	r.NoRoute(spaHandler)
	return r
}

func limitBody(max int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, max)
		}
		c.Next()
	}
}

// spaHandler 提供嵌入的前端静态文件；未知路径回退到 index.html，
// 保证 SPA 子路由刷新不 404。/api/ 下的未知路径返回 JSON 404。
func spaHandler(c *gin.Context) {
	reqPath := c.Request.URL.Path
	if strings.HasPrefix(reqPath, "/api/") {
		fail(c, http.StatusNotFound, CodeNotFound, "接口不存在: "+reqPath, nil)
		return
	}
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		fail(c, http.StatusNotFound, CodeNotFound, "路径不存在: "+reqPath, nil)
		return
	}

	dist, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		failInternal(c, err)
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+reqPath), "/")
	if clean != "" && clean != "." {
		if data, err := fs.ReadFile(dist, clean); err == nil {
			contentType := mime.TypeByExtension(path.Ext(clean))
			if contentType == "" {
				contentType = http.DetectContentType(data)
			}
			// 带哈希的构建产物可长缓存；其余文件不缓存。
			if strings.HasPrefix(clean, "assets/") {
				c.Header("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				c.Header("Cache-Control", "no-cache")
			}
			c.Data(http.StatusOK, contentType, data)
			return
		}
	}
	index, err := fs.ReadFile(dist, "index.html")
	if err != nil {
		failInternal(c, err)
		return
	}
	c.Header("Cache-Control", "no-cache")
	c.Data(http.StatusOK, "text/html; charset=utf-8", index)
}
