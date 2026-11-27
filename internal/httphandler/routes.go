package httphandler

import (
	"net/http"
	"time"

	"github.com/streasure/loginserver/internal/config"
	"github.com/streasure/loginserver/internal/rmodel"
	"github.com/streasure/loginserver/internal/service"

	"github.com/streasure/util/ugin"
)

// Handler HTTP 处理组：配置与服务依赖由组合根显式注入（替代原包级 init()
// 路由注册与 config.GetConfig/service.GetAclService 全局取用，测试直接构造
// Handler 注入桩配置）。
type Handler struct {
	cfg   *config.Config
	repo  *rmodel.Repo
	acl   *service.AclService
	login *service.LoginService
	rate  *loginRateLimiter
}

// RegisterRoutes 注册全部 HTTP 路由（main 在配置加载后、gin 组件启动前调用一次）。
func RegisterRoutes(cfg *config.Config, acl *service.AclService, login *service.LoginService) {
	h := &Handler{
		cfg:   cfg,
		repo:  rmodel.NewRepo(cfg.ServiceKey),
		acl:   acl,
		login: login,
		rate:  newLoginRateLimiter(cfg.Limits.LoginRatePerIP, loginRateWindow, time.Now),
	}

	// 登录 / 版本 / token 校验
	ugin.RegisterController("/api/v1/login", &ugin.HttpMapping{Method: http.MethodPost, Controller: h.Login})
	ugin.RegisterController("/api/v1/version", &ugin.HttpMapping{Method: http.MethodPost, Controller: GetVersion})
	ugin.RegisterController("/api/v1/validate/token", &ugin.HttpMapping{Method: http.MethodPost, Controller: h.ValidateLoginToken})

	// ACL 管理（来源 IP 白名单准入）
	ugin.RegisterController("/api/v1/acl/whitelist", &ugin.HttpMapping{Method: http.MethodPost, Controller: h.AddWhitelistIP})
	ugin.RegisterController("/api/v1/acl/whitelist", &ugin.HttpMapping{Method: http.MethodDelete, Controller: h.DelWhitelistIP})
	ugin.RegisterController("/api/v1/acl/whitelist", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.ListWhitelistIPs})
	ugin.RegisterController("/api/v1/acl/blacklist", &ugin.HttpMapping{Method: http.MethodPost, Controller: h.AddBlacklistIP})
	ugin.RegisterController("/api/v1/acl/blacklist", &ugin.HttpMapping{Method: http.MethodDelete, Controller: h.DelBlacklistIP})
	ugin.RegisterController("/api/v1/acl/blacklist", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.ListBlacklistIPs})
	ugin.RegisterController("/api/v1/acl/banned-role", &ugin.HttpMapping{Method: http.MethodPost, Controller: h.AddBannedRole})
	ugin.RegisterController("/api/v1/acl/banned-role", &ugin.HttpMapping{Method: http.MethodDelete, Controller: h.DelBannedRole})
	ugin.RegisterController("/api/v1/acl/banned-role", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.ListBannedRoles})
	ugin.RegisterController("/api/v1/servers", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.ListServers})

	// 会话查询（运维/admin）
	ugin.RegisterController("/api/v1/sessions", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.ListSessions})
	ugin.RegisterController("/api/v1/sessions/account", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.ListAccountSessions})
}
