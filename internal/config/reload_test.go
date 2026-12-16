package config

import "testing"

// 冷字段变更整单拒绝，以现役配置为基准；文件回改后可继续热更。
func TestSwapRejectsColdFields(t *testing.T) {
	base := &Config{
		Belong:   "default",
		Zone:     "default",
		ServerId: "login-1",
	}
	Set(base)

	cold := *base
	cold.Zone = "z2"
	cold.Limits.LoginRatePerIP = 99
	swap(&cold)
	if got := Get(); got != base {
		t.Fatalf("cold change must be rejected, Get() switched to %+v", got)
	}

	hot := *base
	hot.Limits.LoginRatePerIP = 99
	swap(&hot)
	if got := Get(); got != &hot {
		t.Fatalf("hot change must be applied, Get() = %+v", got)
	}

	back := *base
	back.Limits.LoginRatePerIP = 30
	swap(&back)
	if got := Get(); got != &back {
		t.Fatalf("revert to running identity must be accepted, Get() = %+v", got)
	}
	if got := back.ServiceKey(); got != base.ServiceKey() {
		t.Fatalf("service key should derive from current identity: got %q, want %q", got, base.ServiceKey())
	}
}
