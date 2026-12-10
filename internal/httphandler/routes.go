package httphandler

import (
	"time"

	"github.com/streasure/loginserver/internal/config"
	"github.com/streasure/loginserver/internal/errcode"

	"github.com/streasure/util/ulimit"
)

// loginRateWindow 登录限速固定窗口时长（limits.loginRatePerIP 为窗口内允许次数）
const loginRateWindow = 10 * time.Second

// loginRateLimiter 登录限速器句柄（RegisterRoutes 装配登记，热更新回调
// ApplyConfig 经其 SetMax 调整阈值；未注册时为 nil，ApplyConfig 跳过）。
var loginRateLimiter *ulimit.Limiter

// ApplyConfig 热更新 re-apply（main 的 OnSwap 回调调用）：登录限速阈值按新
// 配置即时调整；其余 HTTP 层参数（adminIPs 等）请求期经 config.Get() 取用，
// 换全局指针即生效，无需逐项搬运。
func ApplyConfig(cfg *config.Config) {
	if loginRateLimiter != nil {
		loginRateLimiter.SetMax(cfg.Limits.LoginRatePerIP)
	}
}

// RegisterRoutes 注册全部 HTTP 路由（main 在配置加载后、gin 组件启动前调用
// 一次，配置经 config.Get() 取用）。业务与数据访问均取仓内现成实例：
// ACL/登录经 service.GetAclService()/GetLoginService()，会话查询经
// rmodel.GetSessionRepo()，本包不持有任何服务字段。各域的 ugin.RegisterController
// 调用在对应 handler 文件内（registerXxxRoutes），本文件只做编排。
func RegisterRoutes() {
	// 单 IP 登录限速守卫（先于 bind/ACL，最省）：超限 429 拒绝，防单源刷号建号；
	// 实现为 util/ulimit 通用件，每 IP 每窗口仅首拒告警
	loginLimiter := ulimit.New(ulimit.Config{
		Name:          "login",
		Max:           config.Get().Limits.LoginRatePerIP,
		Window:        loginRateWindow,
		RejectCode:    errcode.CodeLoginRateLimited,
		RejectMessage: "login rate limited",
	})
	loginRateLimiter = loginLimiter

	registerLoginRoutes(loginLimiter)
	registerAclRoutes()
	registerSessionRoutes()
}
