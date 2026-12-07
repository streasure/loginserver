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
	h := &Handler{cfg: &config.Config{}}
	if h.checkAdminIP(newCtx("127.0.0.1:5678", "")) {
		t.Error("empty allowlist must reject loopback")
	}

	// 精确 IP 命中放行，未命中拒绝
	h = &Handler{cfg: &config.Config{Acl: config.AclConfig{AdminIPs: []string{"127.0.0.1"}}}}
	if !h.checkAdminIP(newCtx("127.0.0.1:5678", "")) {
		t.Error("allowlisted loopback must pass")
	}
	if h.checkAdminIP(newCtx("203.0.113.9:5678", "")) {
		t.Error("non-allowlisted source must be rejected")
	}

	// 伪造 X-Forwarded-For 绕不过白名单（trustedProxies 空 = 只信 TCP 对端，
	// ClientIP 取 203.0.113.9 而非 XFF 里的 127.0.0.1）
	if h.checkAdminIP(newCtx("203.0.113.9:5678", "127.0.0.1")) {
		t.Error("spoofed X-Forwarded-For must not bypass allowlist")
	}

	// 仅精确 IP：同网段非精确来源不放行（CIDR 不再是合法条目）
	h = &Handler{cfg: &config.Config{Acl: config.AclConfig{AdminIPs: []string{"10.0.0.1"}}}}
	if !h.checkAdminIP(newCtx("10.0.0.1:5678", "")) {
		t.Error("exact allowlisted ip must pass")
	}
	if h.checkAdminIP(newCtx("10.0.0.2:5678", "")) {
		t.Error("same-subnet but non-exact source must be rejected")
	}

	// 网段串本身也不再是合法白名单条目（解析失败 = 不命中任何来源）
	h = &Handler{cfg: &config.Config{Acl: config.AclConfig{AdminIPs: []string{"10.0.0.0/8"}}}}
	if h.checkAdminIP(newCtx("10.20.30.40:5678", "")) {
		t.Error("cidr entry must not match any source")
	}
}

// TestFnOpName 操作名自动解析契约（handleAdminMutate/handleAdminList 据此免传
// op/name）：调用方方法内闭包取定义处方法名，方法值取方法名，nil 兜底 "op"。
func TestFnOpName(t *testing.T) { // 闭包形态：本测试函数内的字面量 → "TestFnOpName.func1" → TestFnOpName
	closure := func() {}
	if got := fnOpName(closure); got != "TestFnOpName" {
		t.Errorf("closure op name = %q, want %q", got, "TestFnOpName")
	}

	// 方法值形态：...(*Handler).ListServers-fm → ListServers
	h := &Handler{}
	if got := fnOpName(h.ListServers); got != "ListServers" {
		t.Errorf("method value op name = %q, want %q", got, "ListServers")
	}

	// 包级函数形态：末段即函数名
	if got := fnOpName(listLimit); got != "listLimit" {
		t.Errorf("func op name = %q, want %q", got, "listLimit")
	}

	// nil 兜底
	if got := fnOpName(nil); got != "op" {
		t.Errorf("nil op name = %q, want %q", got, "op")
	}
}

// TestIsClosureSuffix 闭包序号后缀判定：func+纯数字才剥离，funcXxx 普通函数名不误判
func TestIsClosureSuffix(t *testing.T) {
	for _, s := range []string{"func1", "func12"} {
		if !isClosureSuffix(s) {
			t.Errorf("%q must be treated as closure suffix", s)
		}
	}
	for _, s := range []string{"func", "functional", "func1x", "Func1", "fn"} {
		if isClosureSuffix(s) {
			t.Errorf("%q must NOT be treated as closure suffix", s)
		}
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

	h := &Handler{cfg: &config.Config{}}
	nextCalled := false
	next := func(c *gin.Context) { nextCalled = true }

	// 空白名单：403，next 不执行
	c, w := newCtx("127.0.0.1:5678")
	h.adminGuard(next)(c)
	if w.Code != http.StatusForbidden || nextCalled {
		t.Errorf("empty allowlist: code=%d nextCalled=%v, want 403 without next", w.Code, nextCalled)
	}

	// 命中白名单：放行，next 执行
	h = &Handler{cfg: &config.Config{Acl: config.AclConfig{AdminIPs: []string{"127.0.0.1"}}}}
	nextCalled = false
	c, _ = newCtx("127.0.0.1:5678")
	h.adminGuard(next)(c)
	if nextCalled != true {
		t.Error("allowlisted source must execute next")
	}

	// 未命中：403，next 不执行
	nextCalled = false
	c, w = newCtx("203.0.113.9:5678")
	h.adminGuard(next)(c)
	if w.Code != http.StatusForbidden || nextCalled {
		t.Errorf("non-allowlisted: code=%d nextCalled=%v, want 403 without next", w.Code, nextCalled)
	}
}
