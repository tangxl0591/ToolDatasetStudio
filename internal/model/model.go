// Package model 定义数据库模型。第一期只有 projects、tools 两张表，
// 后续期的 samples / generation_tasks / exports 在对应期再加入。
package model

import "time"

// Project 是一个工具集项目，如 "Newland PDA Agent"。
type Project struct {
	ID          uint      `gorm:"primaryKey" json:"id"`
	Name        string    `gorm:"size:200;not null" json:"name"`
	Description string    `gorm:"size:2000" json:"description"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`

	Tools []Tool `gorm:"foreignKey:ProjectID;constraint:OnDelete:CASCADE" json:"-"`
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
}
