package config

import (
	"os"
	"path/filepath"
	"testing"
)

func loadFrom(t *testing.T, yaml string) *Config {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	return cfg
}

func TestGenerationMaxTarget(t *testing.T) {
	if got := Default().Generation.MaxTarget; got != 20000 {
		t.Errorf("默认上限应为 20000，得到 %d", got)
	}
	if got := loadFrom(t, "server:\n  port: 18080\n").Generation.MaxTarget; got != 20000 {
		t.Errorf("未写 generation 时应为默认 20000，得到 %d", got)
	}
	if got := loadFrom(t, "generation:\n  max_target: 100\n").Generation.MaxTarget; got != 100 {
		t.Errorf("配置 100 应生效，得到 %d", got)
	}
	if got := loadFrom(t, "generation:\n  max_target: 0\n").Generation.MaxTarget; got != 20000 {
		t.Errorf("写 0 应回退默认 20000，得到 %d", got)
	}
	if got := loadFrom(t, "generation:\n  max_target: -5\n").Generation.MaxTarget; got != 20000 {
		t.Errorf("写负数应回退默认 20000，得到 %d", got)
	}
}
