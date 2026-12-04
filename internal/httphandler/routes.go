package httphandler

import (
	"time"

	"github.com/streasure/loginserver/internal/config"
	"github.com/streasure/loginserver/internal/pkg/dto"

	"github.com/streasure/util/ulimit"
)

// loginRateWindow 登录限速固定窗口时长（limits.loginRatePerIP 为窗口内允许次数）
const loginRateWindow = 10 * time.Second

// Handler HTTP 处理组：只持有 handler 本地状态（配置快照）。
// 业务与数据访问不经字段绑定：ACL/登录经 service.GetAclService()/
// service.GetLoginService()，会话查询经 rmodel.GetRepo()，均取用组合根
// 装配的实例；路由注册分散在各域 handler 文件（registerXxxRoutes），
// 本文件只做编排。
type Handler struct {
	cfg *config.Config
}

// RegisterRoutes 注册全部 HTTP 路由（main 在配置加载后、gin 组件启动前调用一次，
// 此前组合根已装配服务并登记 Repo 默认实例）。各域的 ugin.RegisterController
// 调用在对应 handler 文件内，此处仅逐域触发。
func RegisterRoutes(cfg *config.Config) {
	h := &Handler{
		cfg: cfg,
	}

	// 单 IP 登录限速守卫（先于 bind/ACL，最省）：超限 429 拒绝，防单源刷号建号；
	// 实现为 util/ulimit 通用件，每 IP 每窗口仅首拒告警
	loginLimiter := ulimit.New(ulimit.Config{
		Name:          "login",
		Max:           cfg.Limits.LoginRatePerIP,
		Window:        loginRateWindow,
		RejectCode:    dto.CodeLoginRateLimited,
		RejectMessage: "login rate limited",
	})

	h.registerLoginRoutes(loginLimiter)
	h.registerAclRoutes()
	h.registerSessionRoutes()
}
