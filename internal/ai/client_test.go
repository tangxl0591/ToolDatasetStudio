package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeBaseURL(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"https://api.deepseek.com/v1", "https://api.deepseek.com/v1", false},
		{"https://api.deepseek.com/v1/", "https://api.deepseek.com/v1", false},
		{" https://api.deepseek.com ", "https://api.deepseek.com", false},
		{"http://127.0.0.1:15721/v1", "http://127.0.0.1:15721/v1", false},
		{"http://127.0.0.1:15721/v1/chat/completions", "http://127.0.0.1:15721/v1", false},
		{"api.deepseek.com/v1", "", true},
		{"", "", true},
		{"ftp://example.com/v1", "", true},
	}
	for _, c := range cases {
		got, err := NormalizeBaseURL(c.in)
		if c.wantErr && err == nil {
			t.Errorf("NormalizeBaseURL(%q) 应报错，得到 %q", c.in, got)
		}
		if !c.wantErr && (err != nil || got != c.want) {
			t.Errorf("NormalizeBaseURL(%q) = %q, %v；期望 %q", c.in, got, err, c.want)
		}
	}
}

func TestMaskAPIKey(t *testing.T) {
	if got := MaskAPIKey(""); got != "" {
		t.Errorf("空 Key 掩码应为空，得到 %q", got)
	}
	if got := MaskAPIKey("sk-1234567890abcd"); got != "sk-****abcd" {
		t.Errorf("掩码 = %q，期望 sk-****abcd", got)
	}
	if got := MaskAPIKey("short"); got != "****" {
		t.Errorf("短 Key 掩码 = %q，期望 ****", got)
	}
	if strings.Contains(MaskAPIKey("sk-1234567890abcd"), "1234567890") {
		t.Error("掩码不应包含 Key 主体")
	}
}

func TestChatSuccessAndAuthHeader(t *testing.T) {
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "正常"}}},
		})
	}))
	defer srv.Close()

	client := NewClient(Settings{BaseURL: srv.URL + "/v1", Model: "deepseek-flash", APIKey: "sk-test1234"})
	reply, err := client.TestConnection(context.Background())
	if err != nil || reply != "正常" {
		t.Fatalf("TestConnection = %q, %v", reply, err)
	}
	if gotAuth != "Bearer sk-test1234" {
		t.Errorf("Authorization = %q", gotAuth)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q", gotPath)
	}

	// 无 Key 时不发送 Authorization（本地代理场景）。
	client = NewClient(Settings{BaseURL: srv.URL + "/v1", Model: "local-model"})
	if _, err := client.TestConnection(context.Background()); err != nil {
		t.Fatalf("无 Key 请求失败：%v", err)
	}
	if gotAuth != "" {
		t.Errorf("无 Key 时不应发送 Authorization，得到 %q", gotAuth)
	}
}

func TestChatErrorClassification(t *testing.T) {
	mk := func(status int, body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
	}
	cases := []struct {
		status int
		body   string
		kind   ErrorKind
		hint   string
	}{
		{401, `{"error":{"message":"invalid key"}}`, KindAuth, "API Key"},
		{404, `{"error":{"message":"model not found"}}`, KindNotFound, "/v1"},
		{429, `{"error":{"message":"rate limited"}}`, KindRateLimit, "429"},
		{500, `oops`, KindServer, "500"},
		{200, `{"unexpected":true}`, KindFormat, "choices"},
		{200, `{"choices":[{"message":{"content":"","reasoning_content":"思考"}}]}`, KindFormat, "思考内容"},
	}
	for _, c := range cases {
		srv := mk(c.status, c.body)
		client := NewClient(Settings{BaseURL: srv.URL + "/v1", Model: "m", APIKey: "sk-x"})
		_, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, 0, 16)
		srv.Close()
		var aiErr *Error
		if err == nil {
			t.Errorf("status %d 应报错", c.status)
			continue
		}
		if !errorAs(err, &aiErr) || aiErr.Kind != c.kind {
			t.Errorf("status %d 错误分类 = %v，期望 %s（%v）", c.status, aiErr, c.kind, err)
		}
		if !strings.Contains(err.Error(), c.hint) {
			t.Errorf("status %d 提示应含 %q，得到 %q", c.status, c.hint, err.Error())
		}
		if strings.Contains(err.Error(), "sk-x") {
			t.Errorf("错误信息不应包含 API Key：%q", err.Error())
		}
	}
}

func errorAs(err error, target **Error) bool {
	for err != nil {
		if e, ok := err.(*Error); ok {
			*target = e
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestChatConnectionRefused(t *testing.T) {
	client := NewClient(Settings{BaseURL: "http://127.0.0.1:1/v1", Model: "m", TimeoutSeconds: 5})
	_, err := client.TestConnection(context.Background())
	if err == nil || !strings.Contains(err.Error(), "连接被拒绝") {
		t.Fatalf("期望连接被拒绝提示，得到 %v", err)
	}
}

// cc-switch 只开 Responses 时：Chat 端点 404 应自动改走 /responses，
// 且同一客户端后续请求直接走 Responses，不再每批先撞一次 404。
func TestChatFallsBackToResponses(t *testing.T) {
	var paths []string
	var respBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/v1/responses" {
			_ = json.NewDecoder(r.Body).Decode(&respBody)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"output": []any{map[string]any{"type": "message", "content": []any{
					map[string]any{"type": "output_text", "text": "正常"},
				}}},
			})
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"not found"}}`))
	}))
	defer srv.Close()

	client := NewClient(Settings{BaseURL: srv.URL + "/v1", Model: "loom-model"})
	reply, err := client.TestConnection(context.Background())
	if err != nil || reply != "正常" {
		t.Fatalf("回退 Responses 后应成功，得到 %q, %v", reply, err)
	}
	if len(paths) != 2 || paths[0] != "/v1/chat/completions" || paths[1] != "/v1/responses" {
		t.Fatalf("请求路径顺序不对：%v", paths)
	}
	if respBody["model"] != "loom-model" || respBody["store"] != false {
		t.Errorf("Responses 请求体不对：%v", respBody)
	}
	if _, ok := respBody["input"]; !ok {
		t.Errorf("Responses 请求应带 input：%v", respBody)
	}
	// 第二次直接走 Responses。
	paths = nil
	if _, err := client.TestConnection(context.Background()); err != nil {
		t.Fatalf("第二次请求失败：%v", err)
	}
	if len(paths) != 1 || paths[0] != "/v1/responses" {
		t.Fatalf("第二次应直走 Responses，实际 %v", paths)
	}
}

func TestResponsesOutputTextAndBothFail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/responses" {
			_ = json.NewEncoder(w).Encode(map[string]any{"output_text": "你好"})
			return
		}
		w.WriteHeader(http.StatusMethodNotAllowed)
	}))
	client := NewClient(Settings{BaseURL: srv.URL + "/v1", Model: "m"})
	reply, err := client.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, 0, 16)
	srv.Close()
	if err != nil || reply != "你好" {
		t.Fatalf("output_text 解析 = %q, %v", reply, err)
	}

	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"model not found"}}`))
	}))
	defer srv.Close()
	client = NewClient(Settings{BaseURL: srv.URL + "/v1/responses", Model: "nope"})
	_, err = client.Chat(context.Background(), []Message{{Role: "user", Content: "hi"}}, 0, 16)
	if err == nil || !strings.Contains(err.Error(), "两种协议都请求失败") {
		t.Fatalf("两种协议都失败时应合并报错，得到 %v", err)
	}
}
