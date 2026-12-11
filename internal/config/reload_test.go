package config

import "testing"

// TestSwapRejectsColdFields 整单拒绝语义（fail-closed，与 sgate
// handleConfigUpdate 同款）：restartRequired 字段（身份/端口等构造期冻结项）
// 变更不登记——config.Get() 保持现役指针；纯热参数变更才放行（Get 换指针）；
// 比对基准是现役配置，拒绝后回改（与现役一致）即自愈放行。
func TestSwapRejectsColdFields(t *testing.T) {
	base := &Config{
		Belong:     "default",
		ServerType: "LoginServer",
		Zone:       "default",
		ServerId:   "login-1",
		ServiceKey: "default/LoginServer:default",
	}
	Set(base)

	// 身份变更（gin 组件名/etcd 注册/Redis 前缀构造期冻结）→ 整单拒绝
	cold := *base
	cold.Zone = "z2"
	cold.ServiceKey = "default/LoginServer:z2"
	swap(&cold, nil)
	if got := Get(); got != base {
		t.Fatalf("cold change must be rejected, Get() switched to %+v", got)
	}

	// 纯热参数变更 → 放行，Get() 换到新配置（请求期读取点随之生效）
	hot := *base
	hot.Limits.LoginRatePerIP = 99
	swap(&hot, nil)
	if got := Get(); got != &hot {
		t.Fatalf("hot change must be applied, Get() = %+v", got)
	}

	// 自愈：拒绝一轮后回改，冷字段与现役一致 → 放行
	back := *base
	back.Limits.LoginRatePerIP = 30
	swap(&back, nil)
	if got := Get(); got != &back {
		t.Fatalf("revert to running identity must be accepted, Get() = %+v", got)
	}
}

// TestSwapInvokesOnSwapped 放行登记后回调 onSwapped（业务侧换后刷新，如
// 校验缓存窗口重建）；冷字段拒绝时不回调（未登记就不该有换后动作）。
func TestSwapInvokesOnSwapped(t *testing.T) {
	base := &Config{Belong: "default", ServerType: "LoginServer", Zone: "default", ServerId: "login-1"}
	Set(base)

	calls := 0
	onSwapped := func(*Config) { calls++ }

	cold := *base
	cold.Ports.HttpAddr = 10099
	swap(&cold, onSwapped)
	if calls != 0 {
		t.Fatalf("rejected swap must not invoke onSwapped, got %d calls", calls)
	}

	hot := *base
	hot.Limits.LoginRatePerIP = 50
	swap(&hot, onSwapped)
	if calls != 1 {
		t.Fatalf("applied swap must invoke onSwapped once, got %d", calls)
	}
}
