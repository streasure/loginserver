package httphandler

import (
	"testing"

	"github.com/streasure/loginserver/internal/config"

	"github.com/streasure/util/ugin"
)

// TestRegisterRoutesRegistersAllRoutes 三域注册编排：分散到各 handler 文件的
// registerXxxRoutes 触发后，路由表仍完整（防某域漏注册）且无重复键。
// ugin.RegisterController 重复键 panic，本用例只可调用一次。
func TestRegisterRoutesRegistersAllRoutes(t *testing.T) {
	config.Set(&config.Config{})
	RegisterRoutes()

	want := []string{
		// login 域
		"POST /api/v1/login",
		"POST /api/v1/version",
		"POST /api/v1/validate/token",
		// acl 域
		"POST /api/v1/acl/whitelist",
		"DELETE /api/v1/acl/whitelist",
		"GET /api/v1/acl/whitelist",
		"POST /api/v1/acl/blacklist",
		"DELETE /api/v1/acl/blacklist",
		"GET /api/v1/acl/blacklist",
		"POST /api/v1/acl/banned-role",
		"DELETE /api/v1/acl/banned-role",
		"GET /api/v1/acl/banned-role",
		"GET /api/v1/servers",
		// session 域
		"GET /api/v1/sessions",
		"GET /api/v1/sessions/account",
	}
	mappings := ugin.GetAllMapping()
	for _, key := range want {
		if _, ok := mappings[key]; !ok {
			t.Errorf("route %q not registered", key)
		}
	}
	if len(mappings) != len(want) {
		t.Errorf("registered %d routes, want %d", len(mappings), len(want))
	}
}

// TestApplyConfigRetunesLoginLimiter 热更 re-apply：登记新配置后限速阈值即时
// 调整（注册时 max=0 关闭 → ApplyConfig 后按新阈值放行/拒绝，SetMax 语义
// 在 util/ulimit 单测）。依赖上例先完成注册（同文件顺序保证，RegisterRoutes
// 仅可调用一次）。
func TestApplyConfigRetunesLoginLimiter(t *testing.T) {
	config.Set(&config.Config{Limits: config.LimitInfo{LoginRatePerIP: 2}})
	ApplyConfig(config.Get())
	for i := 1; i <= 2; i++ {
		if ok, _ := loginRateLimiter.Allow("7.7.7.7"); !ok {
			t.Fatalf("request %d within new limit must pass", i)
		}
	}
	if ok, _ := loginRateLimiter.Allow("7.7.7.7"); ok {
		t.Fatal("request 3 over new limit must be rejected")
	}

	// 复位关闭态，不污染后到用例
	config.Set(&config.Config{})
	ApplyConfig(config.Get())
}
