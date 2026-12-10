package main

import (
	"testing"

	"github.com/streasure/loginserver/internal/config"
)

// TestOnConfigSwapRejectsColdFields 整单拒绝语义（fail-closed，与 sgate
// handleConfigUpdate 同款）：restartRequired 字段（身份/端口等构造期冻结项）
// 变更不登记——config.Get() 保持现役指针；纯热参数变更才放行（Get 换指针）；
// 比对基准是现役配置，拒绝后回改文件（与现役一致）即自愈放行。
func TestOnConfigSwapRejectsColdFields(t *testing.T) {
	base := &config.Config{
		Belong:     "default",
		ServerType: "LoginServer",
		Zone:       "default",
		ServerId:   "login-1",
		ServiceKey: "default/LoginServer:default",
	}
	config.Set(base)

	// 身份变更（gin 组件名/etcd 注册/Redis 前缀构造期冻结）→ 整单拒绝
	cold := *base
	cold.Zone = "z2"
	cold.ServiceKey = "default/LoginServer:z2"
	onConfigSwap(nil, &cold)
	if got := config.Get(); got != base {
		t.Fatalf("cold change must be rejected, Get() switched to %+v", got)
	}

	// 纯热参数变更 → 放行，Get() 换到新配置（请求期读取点随之生效）
	hot := *base
	hot.Limits.LoginRatePerIP = 99
	onConfigSwap(nil, &hot)
	if got := config.Get(); got != &hot {
		t.Fatalf("hot change must be applied, Get() = %+v", got)
	}

	// 自愈：拒绝一轮后回改文件，冷字段与现役一致 → 放行
	back := *base
	back.Limits.LoginRatePerIP = 30
	onConfigSwap(nil, &back)
	if got := config.Get(); got != &back {
		t.Fatalf("revert to running identity must be accepted, Get() = %+v", got)
	}
}
