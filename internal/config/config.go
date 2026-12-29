// Package config 负责加载 config.yaml。
//
// 配置文件查找顺序：
//  1. 命令行 -config 显式指定的路径（必须存在）；
//  2. 可执行文件同目录下的 config.yaml；
//  3. 当前工作目录下的 config.yaml；
//  4. 都没有时使用内置默认值。
//
// data_dir / exports_dir 若为相对路径，相对于配置文件所在目录解析；
// 使用默认配置时相对于可执行文件所在目录解析。这样单二进制拷到任何
// 目录运行，数据都会落在程序旁边。
package config

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// DefaultGenerationMaxTarget 是单次生成总目标上限的默认值，
// config.yaml 的 generation.max_target 未写或写 0/负数时使用。
const DefaultGenerationMaxTarget = 20000

// Config 是应用配置。
type Config struct {
	Server struct {
		Host string `yaml:"host"`
		Port int    `yaml:"port"`
	} `yaml:"server"`
	Storage struct {
		DataDir    string `yaml:"data_dir"`
		ExportsDir string `yaml:"exports_dir"`
	} `yaml:"storage"`
	Generation struct {
		// MaxTarget 是单次生成（模板/AI 共用）总目标上限。
		MaxTarget int `yaml:"max_target"`
	} `yaml:"generation"`

	// BaseDir 是相对路径的解析基准目录（绝对路径）。
	BaseDir string `yaml:"-"`
	// Source 记录配置来源，便于日志排查。
	Source string `yaml:"-"`
}

// Default 返回内置默认配置。
func Default() *Config {
	c := &Config{}
	c.Server.Host = "127.0.0.1"
	c.Server.Port = 8080
	c.Storage.DataDir = "data"
	c.Storage.ExportsDir = "exports"
	c.Generation.MaxTarget = DefaultGenerationMaxTarget
	return c
}

// Load 按上述顺序查找并加载配置。explicitPath 为空表示自动查找。
func Load(explicitPath string) (*Config, error) {
	cfg := Default()

	exeDir, err := executableDir()
	if err != nil {
		return nil, err
	}

	var cfgPath string
	switch {
	case explicitPath != "":
		abs, err := filepath.Abs(explicitPath)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(abs); err != nil {
			return nil, fmt.Errorf("配置文件不存在: %s", abs)
		}
		cfgPath = abs
	default:
		for _, candidate := range []string{
			filepath.Join(exeDir, "config.yaml"),
			"config.yaml",
		} {
			if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
				abs, err := filepath.Abs(candidate)
				if err != nil {
					return nil, err
				}
				cfgPath = abs
				break
			}
		}
	}

	if cfgPath == "" {
		cfg.BaseDir = exeDir
		cfg.Source = "内置默认值（未找到 config.yaml）"
		return cfg, cfg.validate()
	}

	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件 %s 失败: %w", cfgPath, err)
	}
	cfg.BaseDir = filepath.Dir(cfgPath)
	cfg.Source = cfgPath
	return cfg, cfg.validate()
}

func (c *Config) validate() error {
	if c.Server.Host == "" {
		c.Server.Host = "127.0.0.1"
	}
	if c.Server.Port <= 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port 不合法: %d", c.Server.Port)
	}
	if c.Storage.DataDir == "" {
		c.Storage.DataDir = "data"
	}
	if c.Storage.ExportsDir == "" {
		c.Storage.ExportsDir = "exports"
	}
	// 未写或写 0/负数都回退默认值，不报错打断启动。
	if c.Generation.MaxTarget <= 0 {
		c.Generation.MaxTarget = DefaultGenerationMaxTarget
	}
	return nil
}

// Addr 返回监听地址，如 127.0.0.1:8080。
func (c *Config) Addr() string {
	return fmt.Sprintf("%s:%d", c.Server.Host, c.Server.Port)
}

// DataDirAbs 返回数据目录绝对路径。
func (c *Config) DataDirAbs() string { return c.resolve(c.Storage.DataDir) }

// ExportsDirAbs 返回导出目录绝对路径。
func (c *Config) ExportsDirAbs() string { return c.resolve(c.Storage.ExportsDir) }

// DBPath 返回 SQLite 数据库文件路径。
func (c *Config) DBPath() string {
	return filepath.Join(c.DataDirAbs(), "tool_dataset_studio.db")
}

func (c *Config) resolve(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(c.BaseDir, p)
}

func executableDir() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	// go run 时可执行文件在临时目录，此时退回当前工作目录，
	// 避免开发期数据写进 /tmp。正式构建的二进制不受影响。
	dir := filepath.Dir(exe)
	if isTempDir(dir) {
		if wd, err := os.Getwd(); err == nil {
			return wd, nil
		}
	}
	return dir, nil
}

func isTempDir(dir string) bool {
	tmp := os.TempDir()
	rel, err := filepath.Rel(tmp, dir)
	return err == nil && len(rel) > 0 && rel[0] != '.'
}
