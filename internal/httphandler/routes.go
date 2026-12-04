package httphandler

import (
	"time"

	"github.com/streasure/loginserver/internal/config"
	"github.com/streasure/loginserver/internal/rmodel"
)

// Handler HTTP 处理组：只持有 handler 本地状态（配置快照 + 单 IP 限速器 +
// 会话查询 Repo）。业务逻辑不经字段绑定，由各 handler 直接经
// service.GetAclService()/service.GetLoginService() 取用组合根装配的实例；
// 路由注册分散在各域 handler 文件（registerLoginRoutes 等），本文件只做编排。
type Handler struct {
	cfg  *config.Config
	repo *rmodel.Repo
	rate *loginRateLimiter
}

// RegisterRoutes 注册全部 HTTP 路由（main 在配置加载后、gin 组件启动前调用一次）。
// 各域的 ugin.RegisterController 调用在对应 handler 文件内，此处仅逐域触发。
func RegisterRoutes(cfg *config.Config) {
	h := &Handler{
		cfg:  cfg,
		repo: rmodel.NewRepo(cfg.ServiceKey),
		rate: newLoginRateLimiter(cfg.Limits.LoginRatePerIP, loginRateWindow, time.Now),
	}

	h.registerLoginRoutes()
	h.registerAclRoutes()
	h.registerSessionRoutes()
}
