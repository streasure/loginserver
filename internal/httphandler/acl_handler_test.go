package httphandler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/streasure/loginserver/internal/config"
)

// TestCheckAdminIPFailClosed 管理接口来源 IP 白名单 fail-closed 回归：
// 白名单为空时任何来源一律拒绝；非空时仅白名单精确 IP 命中放行，
// 未命中来源（含携带伪造 X-Forwarded-For 的外部请求）拒绝并写 403。
func TestCheckAdminIPFailClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newCtx := func(remoteAddr, xff string) *gin.Context {
		w := httptest.NewRecorder()
		c, engine := gin.CreateTestContext(w)
		// 镜像生产接线：ugin 组件启动时对空 trustedProxies 调
		// SetTrustedProxies(nil)（只信 TCP 对端），裸 engine 默认信任所有
		// 代理会采信伪造 XFF，与生产行为不一致
		if err := engine.SetTrustedProxies(nil); err != nil {
			t.Fatalf("SetTrustedProxies(nil): %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/acl/blacklist", nil)
		req.RemoteAddr = remoteAddr
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		c.Request = req
		return c
	}

	// 空白名单：任何来源都拒绝
	config.Set(&config.Config{})
	if checkAdminIP(newCtx("127.0.0.1:5678", "")) {
		t.Error("empty allowlist must reject loopback")
	}

	// 精确 IP 命中放行，未命中拒绝
	config.Set(&config.Config{Acl: config.AclConfig{AdminIPs: []string{"127.0.0.1"}}})
	if !checkAdminIP(newCtx("127.0.0.1:5678", "")) {
		t.Error("allowlisted loopback must pass")
	}
	if checkAdminIP(newCtx("203.0.113.9:5678", "")) {
		t.Error("non-allowlisted source must be rejected")
	}

	// 伪造 X-Forwarded-For 绕不过白名单（trustedProxies 空 = 只信 TCP 对端，
	// ClientIP 取 203.0.113.9 而非 XFF 里的 127.0.0.1）
	if checkAdminIP(newCtx("203.0.113.9:5678", "127.0.0.1")) {
		t.Error("spoofed X-Forwarded-For must not bypass allowlist")
	}

	// 精确条目只认精确值：同网段非精确来源不放行（网段须显式写 CIDR 条目）
	config.Set(&config.Config{Acl: config.AclConfig{AdminIPs: []string{"10.0.0.1"}}})
	if !checkAdminIP(newCtx("10.0.0.1:5678", "")) {
		t.Error("exact allowlisted ip must pass")
	}
	if checkAdminIP(newCtx("10.0.0.2:5678", "")) {
		t.Error("same-subnet but non-exact source must be rejected")
	}

	// CIDR 网段条目：网段内来源放行、网段外拒绝
	config.Set(&config.Config{Acl: config.AclConfig{AdminIPs: []string{"10.0.0.0/8"}}})
	if !checkAdminIP(newCtx("10.20.30.40:5678", "")) {
		t.Error("source inside cidr range must pass")
	}
	if checkAdminIP(newCtx("11.0.0.1:5678", "")) {
		t.Error("source outside cidr range must be rejected")
	}
}

// TestAdminGuard 注册处守卫契约：未命中白名单写 403 且不执行 next（fail-closed），
// 命中放行并执行 next——管理路由的准入由此在注册处统一完成，业务 handler 不感知。
func TestAdminGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newCtx := func(remoteAddr string) (*gin.Context, *httptest.ResponseRecorder) {
		w := httptest.NewRecorder()
		c, engine := gin.CreateTestContext(w)
		if err := engine.SetTrustedProxies(nil); err != nil {
			t.Fatalf("SetTrustedProxies(nil): %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
		req.RemoteAddr = remoteAddr
		c.Request = req
		return c, w
	}

	config.Set(&config.Config{})
	nextCalled := false
	next := func(c *gin.Context) { nextCalled = true }

	// 空白名单：403，next 不执行
	c, w := newCtx("127.0.0.1:5678")
	adminGuard(next)(c)
	if w.Code != http.StatusForbidden || nextCalled {
		t.Errorf("empty allowlist: code=%d nextCalled=%v, want 403 without next", w.Code, nextCalled)
	}

	// 命中白名单：放行，next 执行
	config.Set(&config.Config{Acl: config.AclConfig{AdminIPs: []string{"127.0.0.1"}}})
	nextCalled = false
	c, _ = newCtx("127.0.0.1:5678")
	adminGuard(next)(c)
	if nextCalled != true {
		t.Error("allowlisted source must execute next")
	}

	// 未命中：403，next 不执行
	nextCalled = false
	c, w = newCtx("203.0.113.9:5678")
	adminGuard(next)(c)
	if w.Code != http.StatusForbidden || nextCalled {
		t.Errorf("non-allowlisted: code=%d nextCalled=%v, want 403 without next", w.Code, nextCalled)
	}
}
