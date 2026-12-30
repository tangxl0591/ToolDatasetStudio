package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"tooldatasetstudio/internal/model"
)

func postBatchReviewAll(t *testing.T, r *gin.Engine, projectID uint, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost,
		fmt.Sprintf("/api/v1/projects/%d/samples/batch-review-all", projectID),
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

func countByStatus(t *testing.T, db *gorm.DB, projectID uint, status string) int64 {
	t.Helper()
	var n int64
	if err := db.Model(&model.Sample{}).
		Where("project_id = ? AND status = ?", projectID, status).Count(&n).Error; err != nil {
		t.Fatalf("统计状态 %s 失败: %v", status, err)
	}
	return n
}

// 筛选全量通过：超过一页（20 条）也一次处理完，
// 冲突与校验失败跳过并计数，筛选外样本不受影响。
func TestBatchReviewAllApprove(t *testing.T) {
	r, db, p1, p2 := setupBatchDeleteTest(t)
	for i := 0; i < 25; i++ {
		makeSample(t, db, p1, fmt.Sprintf("中文说法 %d", i))
	}
	// 校验失败 1 条（中文）。
	invalid := makeSample(t, db, p1, "校验失败的说法")
	if err := db.Model(&model.Sample{}).Where("id = ?", invalid).
		Updates(map[string]any{
			"status":          "draft",
			"validation_json": `{"valid":false,"errors":[{"path":"arguments.x","message":"缺失"}]}`,
		}).Error; err != nil {
		t.Fatalf("改校验失败样本失败: %v", err)
	}
	// 冲突 2 条：同规范化文本、不同哈希。
	c1 := makeSample(t, db, p1, "冲突说法")
	c2 := makeSample(t, db, p1, "冲突说法另一条")
	if err := db.Model(&model.Sample{}).Where("id IN ?", []uint{c1, c2}).
		Update("normalized_text", "冲突说法").Error; err != nil {
		t.Fatalf("改冲突样本失败: %v", err)
	}
	// 筛选外：英文 3 条 + 其他项目中文 2 条。
	for i := 0; i < 3; i++ {
		id := makeSample(t, db, p1, fmt.Sprintf("english %d", i))
		if err := db.Model(&model.Sample{}).Where("id = ?", id).
			Update("language", "en").Error; err != nil {
			t.Fatalf("改语言失败: %v", err)
		}
	}
	makeSample(t, db, p2, "其他项目一")
	makeSample(t, db, p2, "其他项目二")

	code, data := postBatchReviewAll(t, r, p1,
		`{"action":"approve","filters":{"language":"zh"}}`)
	if code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d: %v", code, data)
	}
	if data["total"] != float64(28) || data["success_count"] != float64(25) ||
		data["skipped_count"] != float64(3) || data["failed_count"] != float64(0) {
		t.Fatalf("计数不对: %v", data)
	}
	reasons, _ := data["skipped_reasons"].(map[string]any)
	if reasons["conflict"] != float64(2) || reasons["validation_failed"] != float64(1) {
		t.Fatalf("跳过原因不对: %v", data)
	}
	if n := countByStatus(t, db, p1, "approved"); n != 25 {
		t.Fatalf("已通过应 25 条，实际 %d", n)
	}
	if n := countByStatus(t, db, p1, "pending_review"); n != 5 { // 冲突 2 + 英文 3
		t.Fatalf("待审核应剩 5 条，实际 %d", n)
	}
	if n := countByStatus(t, db, p2, "pending_review"); n != 2 {
		t.Fatalf("其他项目不应受影响，待审核实际 %d", n)
	}
}

// 全部拒绝：只作用于筛选命中的样本，含冲突/校验失败也一并拒绝。
func TestBatchReviewAllReject(t *testing.T) {
	r, db, p1, _ := setupBatchDeleteTest(t)
	for i := 0; i < 30; i++ {
		makeSample(t, db, p1, fmt.Sprintf("待拒绝 %d", i))
	}
	keep := makeSample(t, db, p1, "保留的已通过样本")
	if err := db.Model(&model.Sample{}).Where("id = ?", keep).
		Update("status", "approved").Error; err != nil {
		t.Fatalf("改状态失败: %v", err)
	}

	code, data := postBatchReviewAll(t, r, p1,
		`{"action":"reject","filters":{"status":"pending_review"}}`)
	if code != http.StatusOK {
		t.Fatalf("期望 200，实际 %d: %v", code, data)
	}
	if data["total"] != float64(30) || data["success_count"] != float64(30) ||
		data["skipped_count"] != float64(0) {
		t.Fatalf("计数不对: %v", data)
	}
	if n := countByStatus(t, db, p1, "rejected"); n != 30 {
		t.Fatalf("已拒绝应 30 条，实际 %d", n)
	}
	if n := countByStatus(t, db, p1, "approved"); n != 1 {
		t.Fatalf("筛选外已通过样本不应受影响，实际 %d", n)
	}
}

// tool_id="none" 筛选与非法 action。
func TestBatchReviewAllToolNoneAndBadAction(t *testing.T) {
	r, db, p1, _ := setupBatchDeleteTest(t)
	makeSample(t, db, p1, "负样本一")
	makeSample(t, db, p1, "负样本二")
	tool := model.Tool{ProjectID: p1, Name: "set_wifi", SchemaJSON: "{}"}
	if err := db.Create(&tool).Error; err != nil {
		t.Fatalf("建 Tool 失败: %v", err)
	}
	withTool := makeSample(t, db, p1, "有 Tool 的样本")
	if err := db.Model(&model.Sample{}).Where("id = ?", withTool).
		Update("tool_id", tool.ID).Error; err != nil {
		t.Fatalf("绑 Tool 失败: %v", err)
	}

	code, data := postBatchReviewAll(t, r, p1,
		`{"action":"approve","filters":{"tool_id":"none"}}`)
	if code != http.StatusOK || data["total"] != float64(2) || data["success_count"] != float64(2) {
		t.Fatalf("tool_id=none 应命中 2 条: %d %v", code, data)
	}
	if n := countByStatus(t, db, p1, "pending_review"); n != 1 {
		t.Fatalf("有 Tool 的样本不应被处理，待审核实际 %d", n)
	}

	code, _ = postBatchReviewAll(t, r, p1, `{"action":"revalidate","filters":{}}`)
	if code != http.StatusBadRequest {
		t.Fatalf("非法 action 期望 400，实际 %d", code)
	}
	code, _ = postBatchReviewAll(t, r, p1, `{"action":"approve","filters":{"tool_id":"abc"}}`)
	if code != http.StatusBadRequest {
		t.Fatalf("非法 tool_id 期望 400，实际 %d", code)
	}
}
