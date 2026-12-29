package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"tooldatasetstudio/internal/model"
)

func getJSON(t *testing.T, r *gin.Engine, path string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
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

// AI 生成中任务应带最近一批动态与最近样本预览；
// latest 接口应能恢复出同一任务（模拟切页面后回来）。
func TestAIGenerationProgressAndLatestRecovery(t *testing.T) {
	r, db, projectID, toolIDs := setupTargetPerToolTest(t)

	// 无任务时 latest 返回 data=null。
	code, data := getJSON(t, r, fmt.Sprintf("/api/v1/projects/%d/generation-tasks/latest", projectID))
	if code != http.StatusOK || data != nil {
		t.Fatalf("无任务时 latest 应 200 且 data 为 null，得到 %d %v", code, data)
	}

	var callSeq atomic.Int64
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seq := callSeq.Add(1)
		body, _ := io.ReadAll(req.Body)
		time.Sleep(300 * time.Millisecond) // 慢 mock，模拟 AI 思考
		// 按请求 prompt 里的编号返回（批次编号是全局的，不从 1 开始）。
		var items []map[string]any
		seen := map[int]bool{}
		for _, m := range regexp.MustCompile(`id\\?":\s*(\d+)`).FindAllStringSubmatch(string(body), -1) {
			id, _ := strconv.Atoi(m[1])
			if seen[id] {
				continue
			}
			seen[id] = true
			items = append(items, map[string]any{
				"id":   id,
				"text": fmt.Sprintf("请把这个功能开关一下，第%d批编号%d的说法", seq, id),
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

	code, data = postJSON(t, r,
		fmt.Sprintf("/api/v1/projects/%d/ai-generation-tasks", projectID),
		fmt.Sprintf(`{"tool_ids":[%d,%d],"languages":["zh"],"sample_types":["standard"],"target_count":30}`,
			toolIDs[0], toolIDs[1]))
	if code != http.StatusCreated {
		t.Fatalf("AI 生成应 201，得到 %d %v", code, data)
	}
	taskID := uint(data["id"].(float64))

	// 模拟切页面：停轮询一段时间后用 latest 恢复，应是同一 running 任务。
	time.Sleep(100 * time.Millisecond)
	code, latest := getJSON(t, r, fmt.Sprintf("/api/v1/projects/%d/generation-tasks/latest", projectID))
	if code != http.StatusOK || latest == nil || uint(latest["id"].(float64)) != taskID {
		t.Fatalf("latest 应恢复出任务 %d，得到 %d %v", taskID, code, latest)
	}

	// 等任务完成，校验最近一批字段与最近样本预览。
	deadline := time.Now().Add(20 * time.Second)
	var final map[string]any
	for time.Now().Before(deadline) {
		_, final = getJSON(t, r, fmt.Sprintf("/api/v1/generation-tasks/%d", taskID))
		if final != nil && final["status"] != "running" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if final == nil || final["status"] == "running" {
		t.Fatalf("任务超时未完成: %v", final)
	}
	if final["last_batch_at"] == nil || final["last_batch_at"] == "" {
		t.Errorf("last_batch_at 应有值，得到 %v", final["last_batch_at"])
	}
	if ms, _ := final["last_batch_duration_ms"].(float64); ms < 250 {
		t.Errorf("last_batch_duration_ms 应接近 mock 延迟 300ms，得到 %v", final["last_batch_duration_ms"])
	}
	if n, _ := final["last_batch_success"].(float64); n <= 0 {
		t.Errorf("last_batch_success 应 > 0，得到 %v", final["last_batch_success"])
	}
	recent, _ := final["recent_samples"].([]any)
	if len(recent) == 0 || len(recent) > 5 {
		t.Fatalf("recent_samples 应为 1-5 条，得到 %d 条", len(recent))
	}
	first, _ := recent[0].(map[string]any)
	if !strings.Contains(fmt.Sprint(first["user_text"]), "开关") || first["tool_name"] == "" {
		t.Errorf("最近样本预览应含说法与 Tool 名，得到 %v", first)
	}

	// 完成后 latest 仍返回该任务及其终态（回来能看到结果）。
	_, latest = getJSON(t, r, fmt.Sprintf("/api/v1/projects/%d/generation-tasks/latest", projectID))
	if latest == nil || uint(latest["id"].(float64)) != taskID || latest["status"] == "running" {
		t.Errorf("完成后 latest 应返回终态任务，得到 %v", latest)
	}
}
