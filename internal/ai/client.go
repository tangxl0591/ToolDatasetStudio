// Package ai 提供 OpenAI 兼容接口（Chat Completions 协议）客户端。
// 兼容 DeepSeek 官方接口与 cc-switch 等本地代理：Base URL 与模型名
// 完全可配置，API Key 可为空（本地代理常不需要），填了则以 Bearer 发送。
// API Key 只在本包内用于请求头，不写入日志。
package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Settings 是 AI 服务配置。APIKey 仅后端本地存储，不回传前端明文。
type Settings struct {
	Provider       string `json:"provider"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	APIKey         string `json:"api_key,omitempty"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Concurrency    int    `json:"concurrency"`
}

// DefaultSettings 返回未配置时的默认值。
func DefaultSettings() Settings {
	return Settings{TimeoutSeconds: 60, Concurrency: 3}
}

// Normalize 补齐默认值并把数值夹到合理范围。
func (s *Settings) Normalize() {
	s.Provider = strings.TrimSpace(s.Provider)
	s.BaseURL = strings.TrimSpace(s.BaseURL)
	s.Model = strings.TrimSpace(s.Model)
	s.APIKey = strings.TrimSpace(s.APIKey)
	if s.TimeoutSeconds <= 0 {
		s.TimeoutSeconds = 60
	}
	if s.TimeoutSeconds > 600 {
		s.TimeoutSeconds = 600
	}
	if s.Concurrency <= 0 {
		s.Concurrency = 3
	}
	if s.Concurrency > 16 {
		s.Concurrency = 16
	}
}

// Configured 判断是否已具备发起请求所需的最小配置。
func (s Settings) Configured() bool {
	return s.BaseURL != "" && s.Model != ""
}

// MaskAPIKey 生成掩码展示，如 sk-****abcd；空 Key 返回空串。
func MaskAPIKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return "****"
	}
	prefix := ""
	if strings.HasPrefix(key, "sk-") {
		prefix = "sk-"
	}
	return prefix + "****" + key[len(key)-4:]
}

// NormalizeBaseURL 容错处理用户填写的 Base URL：
// 去掉首尾空白与末尾斜杠；误填了完整的 /chat/completions 路径时剥掉；
// 校验 scheme 必须是 http/https 且带主机名。
func NormalizeBaseURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimRight(s, "/")
	if s == "" {
		return "", errors.New("Base URL 不能为空")
	}
	if strings.HasSuffix(s, "/chat/completions") {
		s = strings.TrimRight(strings.TrimSuffix(s, "/chat/completions"), "/")
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("Base URL 格式不对：%q，应形如 https://api.deepseek.com 或 http://127.0.0.1:15721/v1", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("Base URL 必须以 http:// 或 https:// 开头：%q", raw)
	}
	return s, nil
}

// Endpoint 返回 Chat Completions 请求地址。
func (s Settings) Endpoint() (string, error) {
	base, err := NormalizeBaseURL(s.BaseURL)
	if err != nil {
		return "", err
	}
	return base + "/chat/completions", nil
}

// ErrorKind 是 AI 请求失败的分类，用于给出可读的中文提示。
type ErrorKind string

const (
	KindNetwork    ErrorKind = "network"    // 连接拒绝/DNS 等
	KindTimeout    ErrorKind = "timeout"    // 超时
	KindAuth       ErrorKind = "auth"       // 401/403
	KindNotFound   ErrorKind = "not_found"  // 404 路径或模型不存在
	KindRateLimit  ErrorKind = "rate_limit" // 429
	KindServer     ErrorKind = "server"     // 5xx
	KindBadRequest ErrorKind = "bad_request"
	KindFormat     ErrorKind = "format" // 返回不是预期 JSON 结构
	KindConfig     ErrorKind = "config" // 本地配置问题
)

// Error 是带分类与中文提示的 AI 请求错误。
type Error struct {
	Kind    ErrorKind
	Message string
}

func (e *Error) Error() string { return e.Message }

// Message 是 Chat Completions 的一条消息。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Client 是 OpenAI 兼容接口客户端。
type Client struct {
	settings Settings
	http     *http.Client
}

// NewClient 按设置创建客户端。
func NewClient(s Settings) *Client {
	s.Normalize()
	return &Client{
		settings: s,
		http:     &http.Client{Timeout: time.Duration(s.TimeoutSeconds) * time.Second},
	}
}

type chatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Temperature float64   `json:"temperature"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
}

// Chat 发起一次 Chat Completions 请求，返回助手文本。
func (c *Client) Chat(ctx context.Context, messages []Message, temperature float64, maxTokens int) (string, error) {
	endpoint, err := c.settings.Endpoint()
	if err != nil {
		return "", &Error{Kind: KindConfig, Message: err.Error()}
	}
	if c.settings.Model == "" {
		return "", &Error{Kind: KindConfig, Message: "模型名不能为空，请在设置页填写（如 deepseek-flash，或 cc-switch 中配置的模型名）"}
	}
	body, _ := json.Marshal(chatRequest{
		Model: c.settings.Model, Messages: messages,
		Temperature: temperature, MaxTokens: maxTokens,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", &Error{Kind: KindConfig, Message: "构造请求失败：" + err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	if c.settings.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.settings.APIKey)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return "", classifyTransportError(err, endpoint)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", &Error{Kind: KindNetwork, Message: "读取 AI 服务返回失败：" + err.Error()}
	}

	var parsed chatResponse
	_ = json.Unmarshal(data, &parsed)
	if resp.StatusCode != http.StatusOK {
		return "", classifyHTTPError(resp.StatusCode, parsed, data, c.settings)
	}
	if len(parsed.Choices) == 0 {
		return "", &Error{Kind: KindFormat, Message: fmt.Sprintf(
			"AI 服务返回了 HTTP 200，但内容不是 Chat Completions 格式（缺少 choices）。若用的是 cc-switch，请确认它提供的是 OpenAI Chat Completions 接口而非仅 Responses API。返回片段：%s",
			snippet(data))}
	}
	content := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if content == "" {
		if strings.TrimSpace(parsed.Choices[0].Message.ReasoningContent) != "" {
			return "", &Error{Kind: KindFormat, Message: "模型只返回了思考内容（reasoning_content）没有正文，可能是思考占满了输出上限，请重试或换用非思考/对话模型"}
		}
		return "", &Error{Kind: KindFormat, Message: "AI 服务返回的正文为空，请重试或检查模型名是否正确"}
	}
	return content, nil
}

// TestConnection 发一个最小请求验证配置，成功返回模型回复摘要。
func (c *Client) TestConnection(ctx context.Context) (string, error) {
	return c.Chat(ctx, []Message{
		{Role: "user", Content: "请只回复两个字：正常"},
	}, 0, 512)
}

func classifyTransportError(err error, endpoint string) error {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() || errors.Is(err, context.DeadlineExceeded) {
		return &Error{Kind: KindTimeout, Message: fmt.Sprintf(
			"请求 AI 服务超时（%s）。可调大设置页的超时秒数，或检查网络/代理是否可用", endpoint)}
	}
	if strings.Contains(err.Error(), "connection refused") {
		return &Error{Kind: KindNetwork, Message: fmt.Sprintf(
			"连接被拒绝（%s）。若用 cc-switch 等本地代理，请确认它已启动且端口与 Base URL 一致", endpoint)}
	}
	if strings.Contains(err.Error(), "no such host") {
		return &Error{Kind: KindNetwork, Message: fmt.Sprintf(
			"域名解析失败（%s），请检查 Base URL 拼写与网络", endpoint)}
	}
	return &Error{Kind: KindNetwork, Message: fmt.Sprintf("连接 AI 服务失败（%s）：%v", endpoint, err)}
}

func classifyHTTPError(status int, parsed chatResponse, raw []byte, s Settings) error {
	upstream := ""
	if parsed.Error != nil && parsed.Error.Message != "" {
		upstream = "上游返回：" + truncate(parsed.Error.Message, 200)
	} else if len(raw) > 0 {
		upstream = "上游返回：" + snippet(raw)
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		hint := "API Key 不正确或已失效，请检查设置页的 API Key"
		if s.APIKey == "" {
			hint = "当前未填 API Key，但服务要求鉴权：官方接口（如 DeepSeek）必须填 Key；本地代理若开了鉴权也要填"
		}
		return &Error{Kind: KindAuth, Message: fmt.Sprintf("AI 服务返回 %d 鉴权失败。%s。%s", status, hint, upstream)}
	case status == http.StatusNotFound:
		return &Error{Kind: KindNotFound, Message: fmt.Sprintf(
			"AI 服务返回 404。常见原因：Base URL 路径不对（DeepSeek 官方填 https://api.deepseek.com，cc-switch 本地代理一般带 /v1），或模型名 %q 不存在/与代理配置不一致。%s",
			s.Model, upstream)}
	case status == http.StatusTooManyRequests:
		return &Error{Kind: KindRateLimit, Message: "AI 服务返回 429 请求过于频繁或额度不足，请降低并发、稍后重试，或检查账户余额。" + upstream}
	case status >= 500:
		return &Error{Kind: KindServer, Message: fmt.Sprintf("AI 服务返回 %d 服务端错误，可稍后重试。%s", status, upstream)}
	default:
		return &Error{Kind: KindBadRequest, Message: fmt.Sprintf(
			"AI 服务返回 %d。常见原因：模型名 %q 不被该服务支持，或请求参数不兼容。%s", status, s.Model, upstream)}
	}
}

func snippet(data []byte) string {
	return truncate(strings.TrimSpace(string(data)), 200)
}

func truncate(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}
