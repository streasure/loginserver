package httphandler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// fakeClock 可拨动时钟
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }

// TestLoginRateLimiterDisabled max=0 关闭时一律放行，且不建表
func TestLoginRateLimiterDisabled(t *testing.T) {
	l := newLoginRateLimiter(0, 10*time.Second, time.Now)
	for i := 0; i < 100; i++ {
		ok, first := l.allow("1.2.3.4")
		if ok != true || first {
			t.Fatalf("disabled limiter must always allow, got ok=%v first=%v", ok, first)
		}
	}
	if len(l.entries) != 0 {
		t.Fatalf("disabled limiter must not track entries, got %d", len(l.entries))
	}
}

// TestLoginRateLimiterWindowLimit 窗口内计数到上限拒绝、首拒标记、窗口滚动恢复、IP 互不影响
func TestLoginRateLimiterWindowLimit(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1700000000, 0)}
	l := newLoginRateLimiter(3, 10*time.Second, clk.now)

	for i := 1; i <= 3; i++ {
		ok, first := l.allow("9.9.9.9")
		if !ok {
			t.Fatalf("request %d within limit must pass", i)
		}
		if first {
			t.Fatalf("passing request %d must not be flagged as first reject", i)
		}
	}

	ok, first := l.allow("9.9.9.9")
	if ok {
		t.Fatal("4th request within window must be rejected")
	}
	if !first {
		t.Fatal("first rejection must be flagged (once-per-window log)")
	}
	ok, first = l.allow("9.9.9.9")
	if ok || first {
		t.Fatalf("subsequent rejection must be quiet, got ok=%v first=%v", ok, first)
	}

	// 另一 IP 不受影响
	if ok, _ := l.allow("8.8.8.8"); !ok {
		t.Fatal("other ip must not be affected")
	}

	// 窗口滚动后恢复
	clk.advance(10 * time.Second)
	if ok, _ := l.allow("9.9.9.9"); !ok {
		t.Fatal("ip must pass after window rolled")
	}
}

// TestLoginRateLimiterPrunesExpired 窗口全过期后新请求触发清理，表不随源 IP 数量增长
func TestLoginRateLimiterPrunesExpired(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1700000000, 0)}
	l := newLoginRateLimiter(3, 10*time.Second, clk.now)
	for i := 0; i < maxLoginRateEntries; i++ {
		if ok, _ := l.allow(sourceIP(i)); !ok {
			t.Fatalf("fill %d must pass", i)
		}
	}
	clk.advance(10 * time.Second) // 全部过期
	if ok, _ := l.allow("203.0.113.1"); !ok {
		t.Fatal("new ip must pass after prune")
	}
	l.mu.Lock()
	size := len(l.entries)
	l.mu.Unlock()
	if size > 2 {
		t.Fatalf("expired entries must be pruned, size=%d", size)
	}
}

// TestLoginRateLimiterBoundedWhenFull 容量满且全未过期：新 IP 整表清零后仍放行
// （有界内存优先，且不因 map 打满拒绝真实用户）
func TestLoginRateLimiterBoundedWhenFull(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1700000000, 0)}
	l := newLoginRateLimiter(3, 10*time.Second, clk.now)
	for i := 0; i < maxLoginRateEntries; i++ {
		if ok, _ := l.allow(sourceIP(i)); !ok {
			t.Fatalf("fill %d must pass", i)
		}
	}
	if ok, _ := l.allow("203.0.113.2"); !ok {
		t.Fatal("new ip must pass after full-reset")
	}
	l.mu.Lock()
	size := len(l.entries)
	l.mu.Unlock()
	if size > maxLoginRateEntries {
		t.Fatalf("entries must stay bounded, size=%d", size)
	}
}

// sourceIP 生成测试用伪源 IP 字符串
func sourceIP(i int) string {
	return fmt.Sprintf("10.%d.%d.%d", i>>16&255, i>>8&255, i&255)
}

// TestLoginRateLimiterEmptyIPFailOpen 空 IP 放行（fail-open）且不建表：
// 无法按 IP 计数的异常场景不应拒绝请求，也不污染有界限速表。
func TestLoginRateLimiterEmptyIPFailOpen(t *testing.T) {
	clk := &fakeClock{t: time.Unix(1700000000, 0)}
	l := newLoginRateLimiter(1, 10*time.Second, clk.now)
	for i := 0; i < 100; i++ {
		ok, first := l.allow("")
		if !ok || first {
			t.Fatalf("request %d: ok=%v first=%v, want always allow quietly", i, ok, first)
		}
	}
	l.mu.Lock()
	size := len(l.entries)
	l.mu.Unlock()
	if size != 0 {
		t.Fatalf("empty ip must not create entries, got %d", size)
	}
}

// TestLoginHandler_RateLimited 限速先于业务处理：首请求穿过限速（落在参数绑定
// 失败上），次请求超限回 429 + code 1008（不触碰 ACL/DB/Redis）。
func TestLoginHandler_RateLimited(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &Handler{rate: newLoginRateLimiter(1, loginRateWindow, time.Now)}

	engine := gin.New()
	engine.POST("/api/v1/login", h.Login)
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/login", strings.NewReader(body))
		engine.ServeHTTP(w, req)
		return w
	}

	w := post("{")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "param error") {
		t.Fatalf("first request code=%d body=%s, want 200 param error", w.Code, w.Body.String())
	}

	w = post(`{"openId":"x","ptid":1}`)
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("second request code=%d body=%s, want 429", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "1008") {
		t.Fatalf("body = %s, want code 1008", w.Body.String())
	}
}
