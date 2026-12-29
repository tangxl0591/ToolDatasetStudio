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

	"tooldatasetstudio/internal/model"
)

// 生成中取消：任务终态 cancelled、已成功样本保留、后续批次不再执行、
// 重复取消幂等、取消不存在任务 404、孤儿 running 任务可直接标记停止。
func TestAIGenerationCancel(t *testing.T) {
	r, db, projectID, toolIDs := setupTargetPerToolTest(t)

	var callSeq atomic.Int64
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		seq := callSeq.Add(1)
		body, _ := io.ReadAll(req.Body)
		time.Sleep(400 * time.Millisecond) // 慢 mock，保证取消时还有批次在飞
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

	code, data := postJSON(t, r,
		fmt.Sprintf("/api/v1/projects/%d/ai-generation-tasks", projectID),
		fmt.Sprintf(`{"tool_ids":[%d,%d],"languages":["zh"],"sample_types":["standard"],"target_count":100}`,
			toolIDs[0], toolIDs[1]))
	if code != http.StatusCreated {
		t.Fatalf("AI 生成应 201，得到 %d %v", code, data)
	}
	taskID := uint(data["id"].(float64))
	cancelPath := fmt.Sprintf("/api/v1/projects/%d/generation-tasks/%d/cancel", projectID, taskID)

	// 等第一批成功入库后再取消，确保有已保留样本。
	deadline := time.Now().Add(20 * time.Second)
	for {
		_, cur := getJSON(t, r, fmt.Sprintf("/api/v1/generation-tasks/%d", taskID))
		if cur != nil && cur["success_count"].(float64) >= 10 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("等第一批成功超时: %v", cur)
		}
		time.Sleep(50 * time.Millisecond)
	}

	code, data = postJSON(t, r, cancelPath, `{}`)
	if code != http.StatusOK {
		t.Fatalf("取消应 200，得到 %d %v", code, data)
	}

	// 等终态，应为 cancelled 且计数与库中样本一致。
	var final map[string]any
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		_, final = getJSON(t, r, fmt.Sprintf("/api/v1/generation-tasks/%d", taskID))
		if final != nil && final["status"] != "running" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if final == nil || final["status"] != "cancelled" {
		t.Fatalf("取消后终态应为 cancelled，得到 %v", final)
	}
	success := int(final["success_count"].(float64))
	if success < 10 || success >= 100 {
		t.Errorf("已保留成功数应在 10~99，得到 %d", success)
	}
	var sampleCount int64
	db.Model(&model.Sample{}).Where("generation_task_id = ?", taskID).Count(&sampleCount)
	if int(sampleCount) != success {
		t.Errorf("库中样本数 %d 应与 success_count %d 一致", sampleCount, success)
	}
	if !strings.Contains(fmt.Sprint(final["error_summary"]), "已由用户停止") {
		t.Errorf("摘要应注明用户停止，得到 %v", final["error_summary"])
	}
	if final["finished_at"] == nil || final["finished_at"] == "" {
		t.Errorf("cancelled 任务应有 finished_at，得到 %v", final["finished_at"])
	}

	// 终态后不再有新批次请求。
	callsAtEnd := callSeq.Load()
	time.Sleep(900 * time.Millisecond)
	if got := callSeq.Load(); got != callsAtEnd {
		t.Errorf("取消后不应再发新批：终态时 %d 次，900ms 后 %d 次", callsAtEnd, got)
	}

	// 重复取消已结束任务：幂等返回当前终态。
	code, data = postJSON(t, r, cancelPath, `{}`)
	if code != http.StatusOK || data["status"] != "cancelled" {
		t.Errorf("重复取消应 200 且仍为 cancelled，得到 %d %v", code, data)
	}

	// 取消不存在的任务：404。
	code, _ = postJSON(t, r,
		fmt.Sprintf("/api/v1/projects/%d/generation-tasks/%d/cancel", projectID, 999999), `{}`)
	if code != http.StatusNotFound {
		t.Errorf("取消不存在任务应 404，得到 %d", code)
	}

	// 孤儿 running 任务（服务重启遗留，注册表无记录）：直接标记已停止。
	orphan := model.GenerationTask{
		ProjectID: projectID, Status: "running",
		ConfigJSON: `{"source":"ai"}`, RequestedCount: 50, SuccessCount: 7,
	}
	if err := db.Create(&orphan).Error; err != nil {
		t.Fatalf("建孤儿任务失败: %v", err)
	}
	code, data = postJSON(t, r,
		fmt.Sprintf("/api/v1/projects/%d/generation-tasks/%d/cancel", projectID, orphan.ID), `{}`)
	if code != http.StatusOK || data["status"] != "cancelled" {
		t.Errorf("孤儿任务取消应直接 cancelled，得到 %d %v", code, data)
	}
}
