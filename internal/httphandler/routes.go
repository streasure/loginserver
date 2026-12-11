package httphandler

import (
	"time"

	"github.com/streasure/loginserver/internal/config"
	"github.com/streasure/loginserver/internal/errcode"

	"github.com/streasure/util/ulimit"
)

// loginRateWindow 登录限速固定窗口时长（limits.loginRatePerIP 为窗口内允许次数）
const loginRateWindow = 10 * time.Second

// init 包初始化即注册全部 HTTP 路由：注册是纯 map 登记——不读配置、不打日志、
// 不依赖任何运行时状态（配置一律请求期经 config.Get() 取用），因此可随 import
// 完成，天然先于 ugin 组件 Init（其在 Init 阶段读取路由表）。组合根只需
// blank-import 本包，无需再关心注册时机与顺序。
//
// 业务与数据访问均取仓内现成实例：ACL/登录经 service.GetAclService()/
// GetLoginService()，会话查询经 rmodel.GetSessionRepo()，本包不持有任何服务
// 字段。各域的 ugin.RegisterController 调用在对应 handler 文件内
// （registerXxxRoutes），本文件只做编排。
func init() {
	// 单 IP 登录限速守卫（先于 bind/ACL，最省）：超限 429 拒绝，防单源刷号建号；
	// 实现为 util/ulimit 通用件，每 IP 每窗口仅首拒告警
	loginLimiter := newLoginLimiter()

	registerLoginRoutes(loginLimiter)
	registerAclRoutes()
	registerSessionRoutes()
}

// newLoginLimiter 构造登录限速器：阈值经 Limit 函数请求期读 config.Get
// （配置热更换全局指针即生效，无需 re-apply 回调）。0 = 关闭（压测配置）。
func newLoginLimiter() *ulimit.Limiter {
	return ulimit.New(ulimit.Config{
		Name:          "login",
		Limit:         func() int { return config.Get().Limits.LoginRatePerIP },
		Window:        loginRateWindow,
		RejectCode:    errcode.CodeLoginRateLimited,
		RejectMessage: "login rate limited",
	})
}
