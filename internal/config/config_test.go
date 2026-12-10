package config

import (
	"path/filepath"
	"testing"
)

// TestLoadConfigDerivesServiceKey 冒烟：样例 yaml 可解析（ErrorUnused 撞未知
// 键即失败）、ServiceKey 派生非空（启动 LoadConfig 与热更 config.Load 的
// 共用口径）。
func TestLoadConfigDerivesServiceKey(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join("..", "..", "config", "loginserver.yaml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.ServiceKey == "" {
		t.Fatal("ServiceKey must be derived, got empty")
	}
}

// TestLoadConfigStressSmoke 压测配置可解析（同上口径，防样例文件键名漂移）
func TestLoadConfigStressSmoke(t *testing.T) {
	cfg, err := LoadConfig(filepath.Join("..", "..", "config", "loginserver_stress.yaml"))
	if err != nil {
		t.Fatalf("LoadConfig stress: %v", err)
	}
	if cfg.ServiceKey == "" {
		t.Fatal("ServiceKey must be derived, got empty")
	}
}
