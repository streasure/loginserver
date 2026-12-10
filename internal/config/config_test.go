package config

import (
	"path/filepath"
	"testing"
	"time"
)

// TestLoadConfigDerivesServiceKeyAndDefaults 冒烟：样例 yaml 可解析（含新增
// reloadInterval 键，ErrorUnused 撞键即失败）、ServiceKey 派生非空（启动
// LoadConfig 与热更 config.Load 的共用口径）、reloadInterval 缺省 30s。
func TestLoadConfigDerivesServiceKeyAndDefaults(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join("..", "..", "config", "loginserver.yaml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ServiceKey == "" {
		t.Fatal("ServiceKey must be derived, got empty")
	}
	if cfg.ReloadInterval != 30*time.Second {
		t.Fatalf("ReloadInterval = %s, want 30s default", cfg.ReloadInterval)
	}
}

// TestLoadConfigStressDisablesReload 压测配置显式关闭热更（0=关闭，确定性）
func TestLoadConfigStressDisablesReload(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join("..", "..", "config", "loginserver_stress.yaml"))
	if err != nil {
		t.Fatalf("LoadConfig stress: %v", err)
	}
	if cfg.ReloadInterval != 0 {
		t.Fatalf("ReloadInterval = %s, want 0 (disabled)", cfg.ReloadInterval)
	}
}
