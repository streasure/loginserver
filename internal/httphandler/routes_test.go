package httphandler

import (
	"testing"

	"github.com/streasure/loginserver/internal/config"

	"github.com/streasure/util/ugin"
)

// TestRouteTableComplete 路由表完整性：路由随包 init 注册（见 routes.go），
// 本用例只读断言——分散到各 handler 文件的 registerXxxRoutes 若漏注册一域，
// 此处即报缺键。注册是进程级一次、重复键 ugin 会 panic，任何人不得再显式
// 调用注册函数。
func TestRouteTableComplete(t *testing.T) {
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
