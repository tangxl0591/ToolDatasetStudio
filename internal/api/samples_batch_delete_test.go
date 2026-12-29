package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"tooldatasetstudio/internal/model"
)

func setupBatchDeleteTest(t *testing.T) (*gin.Engine, *gorm.DB, uint, uint) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(
		sqlite.Open(filepath.Join(t.TempDir(), "test.db")),
		&gorm.Config{Logger: logger.Discard},
	)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&model.Project{}, &model.Tool{}, &model.Sample{}); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	p1 := model.Project{Name: "项目一"}
	p2 := model.Project{Name: "项目二"}
	if err := db.Create(&p1).Error; err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	if err := db.Create(&p2).Error; err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	return NewRouter(db, t.TempDir(), 0), db, p1.ID, p2.ID
}

func makeSample(t *testing.T, db *gorm.DB, projectID uint, text string) uint {
	t.Helper()
	s := model.Sample{
		ProjectID: projectID, UserText: text,
		ArgumentsJSON: "{}", MessagesJSON: "[]",
		Language: "zh", SampleType: "standard", Source: "manual",
		Status: "pending_review", ValidationJSON: `{"valid":true,"errors":[]}`,
		NormalizedText: text, NormalizedHash: text,
	}
	if err := db.Create(&s).Error; err != nil {
		t.Fatalf("建样本失败: %v", err)
	}
	return s.ID
}

func postBatchDelete(t *testing.T, r *gin.Engine, projectID uint, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/projects/%d/samples/batch-delete", projectID),
		strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var payload struct {
		Data  map[string]any `json:"data"`
		Error *apiError      `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是合法 JSON: %v (%s)", err, rec.Body.String())
	}
	if payload.Error != nil {
		return rec.Code, map[string]any{"_error": payload.Error.Message}
	}
	return rec.Code, payload.Data
}

func countSamples(t *testing.T, db *gorm.DB, projectID uint) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&model.Sample{}).Where("project_id = ?", projectID).Count(&n).Error; err != nil {
		t.Fatalf("统计样本失败: %v", err)
	}
	return n
}

// 正常批量删：只删选中的，未选中的保留。
func TestBatchDeleteSamples(t *testing.T) {
	r, db, p1, _ := setupBatchDeleteTest(t)
	id1 := makeSample(t, db, p1, "打开 Wi-Fi")
	id2 := makeSample(t, db, p1, "关闭 Wi-Fi")
	makeSample(t, db, p1, "读取亮度")

	code, data := postBatchDelete(t, r, p1, fmt.Sprintf(`{"ids":[%d,%d]}`, id1, id2))
	if code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d: %v", code, data)
	}
	if data["success_count"] != float64(2) || data["failed_count"] != float64(0) {
		t.Fatalf("计数不对: %v", data)
	}
	if n := countSamples(t, db, p1); n != 1 {
		t.Fatalf("删除后应剩 1 条，实际 %d", n)
	}
}

// 跨项目 id 不误删：逐条报失败，其他项目的样本保留。
func TestBatchDeleteSamplesCrossProject(t *testing.T) {
	r, db, p1, p2 := setupBatchDeleteTest(t)
	own := makeSample(t, db, p1, "打开 Wi-Fi")
	other := makeSample(t, db, p2, "关闭 Wi-Fi")

	code, data := postBatchDelete(t, r, p1, fmt.Sprintf(`{"ids":[%d,%d,99999]}`, own, other))
	if code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d: %v", code, data)
	}
	if data["success_count"] != float64(1) || data["failed_count"] != float64(2) {
		t.Fatalf("计数不对: %v", data)
	}
	if n := countSamples(t, db, p1); n != 0 {
		t.Fatalf("本项目样本应删完，实际剩 %d", n)
	}
	if n := countSamples(t, db, p2); n != 1 {
		t.Fatalf("其他项目样本不应被删，实际剩 %d", n)
	}
}

// 空 ids 报错。
func TestBatchDeleteSamplesEmptyIDs(t *testing.T) {
	r, _, p1, _ := setupBatchDeleteTest(t)
	for _, body := range []string{`{"ids":[]}`, `{}`} {
		code, data := postBatchDelete(t, r, p1, body)
		if code != http.StatusBadRequest {
			t.Fatalf("body=%s 期望 400，实际 %d: %v", body, code, data)
		}
	}
}
