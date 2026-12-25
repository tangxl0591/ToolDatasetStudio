package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"tooldatasetstudio/internal/ai"
	"tooldatasetstudio/internal/model"
)

// AI 设置保存在 settings 表（键 "ai"），API Key 只存本机 SQLite，
// 读取接口只回掩码，绝不回传明文。

const aiSettingsKey = "ai"

func (s *Server) loadAISettings() (ai.Settings, error) {
	settings := ai.DefaultSettings()
	var row model.Setting
	err := s.db.First(&row, "key = ?", aiSettingsKey).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return settings, nil
	}
	if err != nil {
		return settings, err
	}
	if err := json.Unmarshal([]byte(row.Value), &settings); err != nil {
		return ai.DefaultSettings(), nil // 损坏的设置按未配置处理，保存即可覆盖
	}
	settings.Normalize()
	return settings, nil
}

func (s *Server) saveAISettings(settings ai.Settings) error {
	settings.Normalize()
	data, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	return s.db.Save(&model.Setting{Key: aiSettingsKey, Value: string(data)}).Error
}

type aiSettingsDTO struct {
	Provider       string `json:"provider"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	APIKeyMasked   string `json:"api_key_masked"`
	HasAPIKey      bool   `json:"has_api_key"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Concurrency    int    `json:"concurrency"`
	Configured     bool   `json:"configured"`
}

func toAISettingsDTO(settings ai.Settings) aiSettingsDTO {
	return aiSettingsDTO{
		Provider: settings.Provider, BaseURL: settings.BaseURL, Model: settings.Model,
		APIKeyMasked: ai.MaskAPIKey(settings.APIKey), HasAPIKey: settings.APIKey != "",
		TimeoutSeconds: settings.TimeoutSeconds, Concurrency: settings.Concurrency,
		Configured: settings.Configured(),
	}
}

func (s *Server) getAISettings(c *gin.Context) {
	settings, err := s.loadAISettings()
	if err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusOK, toAISettingsDTO(settings))
}

type aiSettingsInput struct {
	Provider       string `json:"provider"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	APIKey         string `json:"api_key"`       // 空表示不修改已保存的 Key
	ClearAPIKey    bool   `json:"clear_api_key"` // true 表示清除已保存的 Key
	TimeoutSeconds int    `json:"timeout_seconds"`
	Concurrency    int    `json:"concurrency"`
}

// mergeAISettingsInput 把输入合并到已保存设置：Key 留空保持不变。
func mergeAISettingsInput(saved ai.Settings, in aiSettingsInput) ai.Settings {
	out := ai.Settings{
		Provider: in.Provider, BaseURL: in.BaseURL, Model: in.Model,
		APIKey: saved.APIKey, TimeoutSeconds: in.TimeoutSeconds, Concurrency: in.Concurrency,
	}
	if in.ClearAPIKey {
		out.APIKey = ""
	} else if in.APIKey != "" {
		out.APIKey = in.APIKey
	}
	out.Normalize()
	return out
}

func (s *Server) updateAISettings(c *gin.Context) {
	var in aiSettingsInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	if in.BaseURL != "" {
		if _, err := ai.NormalizeBaseURL(in.BaseURL); err != nil {
			fail(c, http.StatusBadRequest, CodeBadRequest, err.Error(), nil)
			return
		}
	}
	saved, err := s.loadAISettings()
	if err != nil {
		failInternal(c, err)
		return
	}
	merged := mergeAISettingsInput(saved, in)
	if err := s.saveAISettings(merged); err != nil {
		failInternal(c, err)
		return
	}
	ok(c, http.StatusOK, toAISettingsDTO(merged))
}

// testAISettings 用表单当前值（Key 留空则用已保存的）发最小请求验证连接。
func (s *Server) testAISettings(c *gin.Context) {
	var in aiSettingsInput
	if err := c.ShouldBindJSON(&in); err != nil {
		fail(c, http.StatusBadRequest, CodeBadRequest, "请求体不是合法 JSON", nil)
		return
	}
	saved, err := s.loadAISettings()
	if err != nil {
		failInternal(c, err)
		return
	}
	// 表单未填的字段回退到已保存值，方便只改一项就测试。
	if in.BaseURL == "" {
		in.BaseURL = saved.BaseURL
	}
	if in.Model == "" {
		in.Model = saved.Model
	}
	if in.TimeoutSeconds == 0 {
		in.TimeoutSeconds = saved.TimeoutSeconds
	}
	if in.Concurrency == 0 {
		in.Concurrency = saved.Concurrency
	}
	settings := mergeAISettingsInput(saved, in)
	if settings.BaseURL == "" || settings.Model == "" {
		ok(c, http.StatusOK, map[string]any{
			"success": false,
			"message": "请先填写 Base URL 与模型名。DeepSeek 示例：Base URL 填 https://api.deepseek.com、模型填账户里实际提供的模型名（如 deepseek-flash，旧名 deepseek-chat 已停用）；cc-switch 本地代理示例：Base URL 填 http://127.0.0.1:15721/v1（端口以 cc-switch 显示为准）、模型填代理中配置的模型名，Key 可留空",
		})
		return
	}
	client := ai.NewClient(settings)
	ctx, cancel := context.WithTimeout(c.Request.Context(),
		time.Duration(settings.TimeoutSeconds)*time.Second)
	defer cancel()
	started := time.Now()
	reply, err := client.TestConnection(ctx)
	latencyMs := time.Since(started).Milliseconds()
	if err != nil {
		ok(c, http.StatusOK, map[string]any{
			"success": false, "message": err.Error(), "latency_ms": latencyMs,
		})
		return
	}
	ok(c, http.StatusOK, map[string]any{
		"success": true, "message": "连接成功，模型已回复", "reply": reply,
		"model": settings.Model, "latency_ms": latencyMs,
	})
}
