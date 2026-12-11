package httphandler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/streasure/loginserver/internal/errcode"
	"github.com/streasure/util/ulimit"
)

// TestLoginHandler_RateLimited 限速先于业务处理：首请求穿过限速（落在参数绑定
// 失败上），次请求超限回 429 + code 1008（不触碰 ACL/DB/Redis）。
// 限速核心逻辑（窗口计数/有界表/空 key fail-open）与默认值单测在 util/ulimit，
// 此处只守登录路由注册处包裹守卫后的 429+1008 契约。
func TestLoginHandler_RateLimited(t *testing.T) {
	gin.SetMode(gin.TestMode)
	limiter := ulimit.New(ulimit.Config{
		Name:          "login",
		Limit:         func() int { return 1 },
		Window:        loginRateWindow,
		RejectCode:    errcode.CodeLoginRateLimited,
		RejectMessage: "login rate limited",
	})

	engine := gin.New()
	engine.POST("/api/v1/login", limiter.Guard(login))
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
