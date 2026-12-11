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

// TestLoginLimiterFollowsConfigSwap 阈值请求期读：登记新配置（模拟热更 Set）
// 后下一次判定即按新阈值放行/拒绝，无需 re-apply——动态 Limit 闭包接线的
// 集成保证（ulimit 动态语义单测在 util/ulimit）。
func TestLoginLimiterFollowsConfigSwap(t *testing.T) {
	l := newLoginLimiter()

	config.Set(&config.Config{Limits: config.LimitInfo{LoginRatePerIP: 2}})
	defer config.Set(&config.Config{})
	for i := 1; i <= 2; i++ {
		if ok, _ := l.Allow("7.7.7.7"); !ok {
			t.Fatalf("request %d within new limit must pass", i)
		}
	}
	if ok, _ := l.Allow("7.7.7.7"); ok {
		t.Fatal("request 3 over new limit must be rejected")
	}

	// 换回 0（关闭态）：立即一律放行
	config.Set(&config.Config{})
	if ok, _ := l.Allow("8.8.8.8"); !ok {
		t.Fatal("zero rate must disable limiting immediately")
	}
}
