package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"tooldatasetstudio/internal/model"
)

func TestResolveGenerationTarget(t *testing.T) {
	cases := []struct {
		name                    string
		targetCount, perTool, n int
		want                    int
		wantErr                 bool
	}{
		{"按总数", 100, 0, 135, 100, false},
		{"按每Tool换算", 0, 10, 135, 1350, false},
		{"两者同传以每Tool为准", 100, 10, 12, 120, false},
		{"每Tool但未选Tool", 0, 10, 0, 0, true},
		{"换算超上限", 0, 200, 135, 0, true},
		{"总数为零", 0, 0, 10, 0, true},
		{"总数超上限", 20001, 0, 10, 0, true},
		{"总数恰达上限", 20000, 0, 10, 20000, false},
		{"每Tool为负", 100, -1, 10, 0, true},
	}
	for _, c := range cases {
		got, errMsg := resolveGenerationTarget(20000, c.targetCount, c.perTool, c.n)
		if c.wantErr && errMsg == "" {
			t.Errorf("%s：应报错，得到 %d", c.name, got)
		}
		if !c.wantErr && (errMsg != "" || got != c.want) {
			t.Errorf("%s：得到 %d/%q，期望 %d", c.name, got, errMsg, c.want)
		}
	}
}

func setupTargetPerToolTest(t *testing.T) (*gin.Engine, *gorm.DB, uint, []uint) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(
		sqlite.Open(filepath.Join(t.TempDir(), "test.db")),
		&gorm.Config{Logger: logger.Discard},
	)
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&model.Project{}, &model.Tool{}, &model.Sample{},
		&model.GenerationTask{}, &model.Setting{}); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	project := model.Project{Name: "每Tool目标测试"}
	if err := db.Create(&project).Error; err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	var toolIDs []uint
	for _, name := range []string{"set_wifi", "set_brightness"} {
		tool := model.Tool{
			ProjectID: project.ID, Name: name, Category: "System",
			Description: "开关示例功能",
			SchemaJSON:  `{"type":"object","properties":{"enabled":{"type":"boolean"}},"required":["enabled"]}`,
		}
		if err := db.Create(&tool).Error; err != nil {
			t.Fatalf("建 Tool 失败: %v", err)
		}
		toolIDs = append(toolIDs, tool.ID)
	}
	return NewRouter(db, t.TempDir(), 0), db, project.ID, toolIDs
}

func postJSON(t *testing.T, r *gin.Engine, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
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

func TestTemplateGenerationTargetPerTool(t *testing.T) {
	r, db, projectID, toolIDs := setupTargetPerToolTest(t)
	code, data := postJSON(t, r,
		fmt.Sprintf("/api/v1/projects/%d/generation-tasks", projectID),
		fmt.Sprintf(`{"tool_ids":[%d,%d],"languages":["zh"],"sample_types":["standard"],"target_per_tool":5}`,
			toolIDs[0], toolIDs[1]))
	if code != http.StatusCreated {
		t.Fatalf("模板生成应 201，得到 %d %v", code, data)
	}
	if data["requested_count"] != float64(10) {
		t.Errorf("requested_count 应为每Tool5×2=10，得到 %v", data["requested_count"])
	}
	var task model.GenerationTask
	if err := db.First(&task, uint(data["id"].(float64))).Error; err != nil {
		t.Fatalf("读任务失败: %v", err)
	}
	var config map[string]any
	_ = json.Unmarshal([]byte(task.ConfigJSON), &config)
	if config["target_per_tool"] != float64(5) || config["target_count"] != float64(10) {
		t.Errorf("config 应保存 target_per_tool=5/target_count=10，得到 %v", config)
	}
	// 每 Tool 样本数均衡（偏差 ≤1）。
	var samples []model.Sample
	db.Where("project_id = ?", projectID).Find(&samples)
	perTool := map[uint]int{}
	for _, s := range samples {
		if s.ToolID != nil {
			perTool[*s.ToolID]++
		}
	}
	diff := perTool[toolIDs[0]] - perTool[toolIDs[1]]
	if diff < -1 || diff > 1 {
		t.Errorf("模板每 Tool 样本数偏差过大：%v", perTool)
	}
}

func TestAIGenerationTargetPerToolConfigAndRetry(t *testing.T) {
	r, db, projectID, toolIDs := setupTargetPerToolTest(t)

	var callSeq atomic.Int64
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seq := callSeq.Add(1)
		var items []map[string]any
		for i := 1; i <= 10; i++ {
			items = append(items, map[string]any{
				"id":   i,
				"text": fmt.Sprintf("请把这个功能开关一下，第%d批第%d种说法", seq, i),
			})
		}
		content, _ := json.Marshal(items)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"content": string(content)}},
			},
		})
	}))
	defer mock.Close()

	settings, _ := json.Marshal(map[string]any{
		"provider": "mock", "base_url": mock.URL + "/v1", "model": "mock-model",
		"timeout_seconds": 10, "concurrency": 1,
	})
	if err := db.Create(&model.Setting{Key: aiSettingsKey, Value: string(settings)}).Error; err != nil {
		t.Fatalf("写 AI 设置失败: %v", err)
	}

	code, data := postJSON(t, r,
		fmt.Sprintf("/api/v1/projects/%d/ai-generation-tasks", projectID),
		fmt.Sprintf(`{"tool_ids":[%d,%d],"languages":["zh"],"sample_types":["standard"],"target_per_tool":5}`,
			toolIDs[0], toolIDs[1]))
	if code != http.StatusCreated {
		t.Fatalf("AI 生成应 201，得到 %d %v", code, data)
	}
	if data["requested_count"] != float64(10) {
		t.Errorf("requested_count 应为每Tool5×2=10，得到 %v", data["requested_count"])
	}
	taskID := uint(data["id"].(float64))

	waitTask := func(id uint) model.GenerationTask {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			var task model.GenerationTask
			if err := db.First(&task, id).Error; err == nil && task.Status != "running" {
				return task
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("任务 %d 超时未完成", id)
		return model.GenerationTask{}
	}
	task := waitTask(taskID)
	var config map[string]any
	_ = json.Unmarshal([]byte(task.ConfigJSON), &config)
	if config["target_per_tool"] != float64(5) || config["target_count"] != float64(10) {
		t.Errorf("config 应保存 target_per_tool=5/target_count=10，得到 %v", config)
	}

	// 重试按原模式换算，总目标仍为 10。
	code, data = postJSON(t, r, fmt.Sprintf("/api/v1/generation-tasks/%d/retry", taskID), `{}`)
	if code != http.StatusCreated {
		t.Fatalf("重试应 201，得到 %d %v", code, data)
	}
	if data["requested_count"] != float64(10) {
		t.Errorf("重试 requested_count 应仍为 10，得到 %v", data["requested_count"])
	}
	retryTask := waitTask(uint(data["id"].(float64)))
	_ = json.Unmarshal([]byte(retryTask.ConfigJSON), &config)
	if config["target_per_tool"] != float64(5) {
		t.Errorf("重试 config 应保留 target_per_tool=5，得到 %v", config)
	}
}

func TestResolveGenerationTargetCustomMax(t *testing.T) {
	if got, errMsg := resolveGenerationTarget(100, 100, 0, 10); errMsg != "" || got != 100 {
		t.Errorf("上限100时目标100应通过，得到 %d/%q", got, errMsg)
	}
	_, errMsg := resolveGenerationTarget(100, 101, 0, 10)
	if !strings.Contains(errMsg, "100") {
		t.Errorf("上限100时目标101应报错且文案含100，得到 %q", errMsg)
	}
	_, errMsg = resolveGenerationTarget(100, 0, 60, 2)
	if !strings.Contains(errMsg, "单次上限 100") {
		t.Errorf("按每Tool换算超上限文案应含配置值，得到 %q", errMsg)
	}
}

func TestGenerationLimitsEndpoint(t *testing.T) {
	r, _, _, _ := setupTargetPerToolTest(t) // NewRouter 上限传 0 → 默认
	req := httptest.NewRequest(http.MethodGet, "/api/v1/generation-limits", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"max_target":20000`) {
		t.Errorf("默认上限接口应返回 20000，得到 %d %s", rec.Code, rec.Body.String())
	}
}
