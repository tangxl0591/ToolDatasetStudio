// Package model 定义数据库模型。包含 projects、tools、samples、
// generation_tasks、exports、settings 六张表。
package model

import "time"

// Project 是一个工具集项目，如 "Newland PDA Agent"。
type Project struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	Name        string    `gorm:"size:200;not null" json:"name"`
	Description string    `gorm:"size:2000" json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`

	Tools           []Tool           `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
	Samples         []Sample         `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
	GenerationTasks []GenerationTask `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
	Exports         []Export         `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
}

// Tool 是一个 Function Calling 工具定义。
// SchemaJSON 保存 parameters 的 JSON Schema（JSON 文本）。
type Tool struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	ProjectID   uint      `gorm:"not null;index;uniqueIndex:idx_tools_project_name" json:"project_id"`
	Name        string    `gorm:"size:64;not null;uniqueIndex:idx_tools_project_name" json:"name"`
	Category    string    `gorm:"size:100;index" json:"category"`
	Description string    `gorm:"size:2000" json:"description"`
	SchemaJSON  string    `gorm:"type:text;not null" json:"-"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`

	Project *Project `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
	Samples []Sample `gorm:"foreignKey:ToolID;constraint:OnDelete:CASCADE" json:"-"`
}

// GenerationTask 是一次样本生成任务（第二期为模板生成，第三期扩展 AI 生成）。
type GenerationTask struct {
	ID             uint   `gorm:"primaryKey" json:"id"`
	ProjectID      uint   `gorm:"not null;index" json:"project_id"`
	Status         string `gorm:"size:32;not null;index" json:"status"`
	ConfigJSON     string `gorm:"type:text;not null" json:"-"`
	RequestedCount int    `gorm:"not null" json:"requested_count"`
	SuccessCount   int    `gorm:"not null" json:"success_count"`
	FailedCount    int    `gorm:"not null" json:"failed_count"`
	SkippedCount   int    `gorm:"not null" json:"skipped_count"`
	ErrorSummary   string `gorm:"type:text" json:"error_summary"`
	// 最近一批 AI 调用的完成时间/耗时/成功数，供前端显示「AI 是否在回复」。
	LastBatchAt         *time.Time `json:"last_batch_at"`
	LastBatchDurationMs int64      `gorm:"not null;default:0" json:"last_batch_duration_ms"`
	LastBatchSuccess    int        `gorm:"not null;default:0" json:"last_batch_success"`
	StartedAt           *time.Time `json:"started_at"`
	FinishedAt          *time.Time `json:"finished_at"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`

	Project *Project `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
}

// Sample 是一条训练样本的内部中间格式。
// ToolID 对负样本（拒绝调用）为空；ArgumentsJSON 始终保存 JSON 对象，
// MessagesJSON 保存 developer/user/assistant 消息，负样本的 assistant 为文本回复。
type Sample struct {
	ID               uint      `gorm:"primaryKey" json:"id"`
	ProjectID        uint      `gorm:"not null;index" json:"project_id"`
	ToolID           *uint     `gorm:"index" json:"tool_id"`
	UserText         string    `gorm:"type:text;not null" json:"user_text"`
	ArgumentsJSON    string    `gorm:"type:text;not null" json:"-"`
	MessagesJSON     string    `gorm:"type:text;not null" json:"-"`
	Language         string    `gorm:"size:16;not null;index" json:"language"`
	SampleType       string    `gorm:"size:32;not null;index" json:"sample_type"`
	Source           string    `gorm:"size:32;not null;index" json:"source"`
	Status           string    `gorm:"size:32;not null;index" json:"status"`
	ValidationJSON   string    `gorm:"type:text;not null" json:"-"`
	NormalizedText   string    `gorm:"type:text;not null;index" json:"-"`
	NormalizedHash   string    `gorm:"size:64;not null;index" json:"normalized_hash"`
	IsConflict       bool      `gorm:"not null;index" json:"is_conflict"`
	IsNearDuplicate  bool      `gorm:"not null;index" json:"is_near_duplicate"`
	GenerationTaskID *uint     `gorm:"index" json:"generation_task_id"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`

	Project        *Project        `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
	Tool           *Tool           `gorm:"foreignKey:ToolID;constraint:OnDelete:CASCADE" json:"-"`
	GenerationTask *GenerationTask `gorm:"foreignKey:GenerationTaskID;constraint:OnDelete:SET NULL" json:"-"`
}

// Export 是一次数据集导出记录。导出包 zip 落在 exports/ 目录，
// OutputPath 只保存文件名（不含目录），下载时与导出目录拼接。
type Export struct {
	ID              uint      `gorm:"primaryKey" json:"id"`
	ProjectID       uint      `gorm:"not null;index" json:"project_id"`
	Version         string    `gorm:"size:64;not null" json:"version"`
	Format          string    `gorm:"size:32;not null;index" json:"format"`
	SplitConfigJSON string    `gorm:"type:text;not null" json:"-"`
	ManifestJSON    string    `gorm:"type:text;not null" json:"-"`
	OutputPath      string    `gorm:"size:512;not null" json:"output_path"`
	CreatedAt       time.Time `json:"created_at"`

	Project *Project `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
}

// Setting 是键值形式的本地设置（如 AI 服务配置，含 API Key）。
// 只保存在本机 SQLite 中，不进导出、不进 Git；API 读取时对密钥做掩码。
type Setting struct {
	Key       string    `gorm:"primaryKey;size:100" json:"key"`
	Value     string    `gorm:"type:text;not null" json:"-"`
	UpdatedAt time.Time `json:"updated_at"`
}
