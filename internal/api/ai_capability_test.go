package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tooldatasetstudio/internal/ai"
)

func probeReply(text string) string {
	var items []map[string]any
	for i := 1; i <= 10; i++ {
		items = append(items, map[string]any{"id": i, "text": text})
	}
	data, _ := json.Marshal(items)
	return string(data)
}

// 按 system 里的整批语言要求返回对应语言说法。
func goodChat(ctx context.Context, system, user string) (string, error) {
	switch {
	case strings.Contains(system, "全部用英文"):
		return probeReply("Please turn on the wireless network for me"), nil
	case strings.Contains(system, "中英混合"):
		return probeReply("请帮我打开 Wi-Fi 功能"), nil
	default:
		return probeReply("请帮我打开无线网络功能"), nil
	}
}

func TestCapabilityProbeGoodModel(t *testing.T) {
	report := runCapabilityProbe(context.Background(),
		ai.Settings{Model: "mock"}, goodChat)
	if report.Verdict != "够用" || report.ParseSuccessRate != 1 || report.LanguageRate != 1 {
		t.Fatalf("好模型应够用且双率 100%%，得到 %+v", report)
	}
	if report.RecommendedConcurrency != 4 || report.RecommendedTimeoutSec != 30 {
		t.Fatalf("快模型建议应并发 3–5/超时 30，得到 %d/%d",
			report.RecommendedConcurrency, report.RecommendedTimeoutSec)
	}
	if len(report.Batches) != 3 || len(report.Examples) == 0 {
		t.Fatalf("应有 3 批与示例说法，得到 %d 批 %d 示例", len(report.Batches), len(report.Examples))
	}
	for _, b := range report.Batches {
		if !b.RequestOK || !b.ParseOK || b.Returned != 10 || b.LanguagePass != 10 {
			t.Fatalf("批次指标不对：%+v", b)
		}
	}
}

func TestCapabilityProbeSlowModel(t *testing.T) {
	slow := func(ctx context.Context, system, user string) (string, error) {
		time.Sleep(120 * time.Millisecond)
		return goodChat(ctx, system, user)
	}
	report := runCapabilityProbe(context.Background(), ai.Settings{Model: "mock"}, slow)
	if report.AvgBatchMs < 100 || report.MaxBatchMs < 100 {
		t.Fatalf("慢 mock 耗时应被记录，得到 avg=%d max=%d", report.AvgBatchMs, report.MaxBatchMs)
	}
	// 慢批的建议规则用耗时数值直接验（不必真睡几十秒）。
	verdict, conc, _, timeout, _ := capabilityVerdict(50000, 70000, 1, 1, true)
	if verdict != "勉强" || conc != 1 || timeout != 180 {
		t.Fatalf("平均 50s/最慢 70s 应勉强、并发 1、超时 180，得到 %s/%d/%d", verdict, conc, timeout)
	}
	verdict, conc, _, timeout, _ = capabilityVerdict(20000, 25000, 1, 1, true)
	if verdict != "够用" || conc != 2 || timeout != 60 {
		t.Fatalf("平均 20s/最慢 25s 应够用、并发 2、超时 60，得到 %s/%d/%d", verdict, conc, timeout)
	}
	verdict, _, _, _, _ = capabilityVerdict(130000, 130000, 1, 1, true)
	if verdict != "不建议" {
		t.Fatalf("单批超 120s 应不建议，得到 %s", verdict)
	}
}

func TestCapabilityProbeLanguageNoncompliant(t *testing.T) {
	englishOnly := func(ctx context.Context, system, user string) (string, error) {
		return probeReply("Please turn on the wireless network for me"), nil
	}
	report := runCapabilityProbe(context.Background(), ai.Settings{Model: "mock"}, englishOnly)
	// 只有英文批通过：10/30。
	if report.LanguageRate > 0.34 || report.Verdict != "不建议" {
		t.Fatalf("语言不遵从应低率且不建议，得到 rate=%v verdict=%s", report.LanguageRate, report.Verdict)
	}
	if report.Batches[0].LanguagePass != 0 || report.Batches[1].LanguagePass != 10 {
		t.Fatalf("分语言通过数不对：%+v", report.Batches)
	}
}

func TestCapabilityProbeBadJSON(t *testing.T) {
	bad := func(ctx context.Context, system, user string) (string, error) {
		return "好的，这是你要的说法列表，希望有帮助！", nil
	}
	report := runCapabilityProbe(context.Background(), ai.Settings{Model: "mock"}, bad)
	if report.ParseSuccessRate != 0 || report.Verdict != "不建议" {
		t.Fatalf("坏 JSON 应解析率 0 且不建议，得到 %+v", report)
	}
	for _, b := range report.Batches {
		if !b.RequestOK || b.ParseOK || b.Error == "" {
			t.Fatalf("坏 JSON 批次应 request_ok 且带错误：%+v", b)
		}
	}
}

// 接口冒烟：mock AI 服务 + 完整路由。
func TestCapabilityTestEndpoint(t *testing.T) {
	r, _, _, _ := setupTargetPerToolTest(t)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var payload struct {
			Messages []ai.Message `json:"messages"`
		}
		_ = json.NewDecoder(req.Body).Decode(&payload)
		content, _ := goodChat(req.Context(), payload.Messages[0].Content, "")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": content}}},
		})
	}))
	defer mock.Close()

	body := fmt.Sprintf(`{"base_url":%q,"model":"mock-model","timeout_seconds":60,"concurrency":3}`,
		mock.URL+"/v1")
	code, data := postJSON(t, r, "/api/v1/settings/ai/capability-test", body)
	if code != http.StatusOK || data["verdict"] != "够用" {
		t.Fatalf("能力测试接口应 200 且够用，得到 %d %v", code, data)
	}
	if batches, _ := data["batches"].([]any); len(batches) != 3 {
		t.Fatalf("应返回 3 批，得到 %v", data["batches"])
	}
	// 未配置时 400。
	code, _ = postJSON(t, r, "/api/v1/settings/ai/capability-test", `{}`)
	if code != http.StatusBadRequest {
		t.Fatalf("未配置应 400，得到 %d", code)
	}
}
