package httphandler

import (
	"errors"
	"net/http"

	"github.com/streasure/loginserver/internal"
	"github.com/streasure/loginserver/internal/pkg/dto"
	"github.com/streasure/loginserver/internal/service"

	"github.com/gin-gonic/gin"
	tlog "github.com/streasure/util/tlog"
	"github.com/streasure/util/ugin"
	"github.com/streasure/util/uhttp"
)

// registerLoginRoutes 注册登录 / 版本 / token 校验路由（RegisterRoutes 逐域触发）。
func (h *Handler) registerLoginRoutes() {
	ugin.RegisterController("/api/v1/login", &ugin.HttpMapping{Method: http.MethodPost, Controller: h.Login})
	ugin.RegisterController("/api/v1/version", &ugin.HttpMapping{Method: http.MethodPost, Controller: GetVersion})
	ugin.RegisterController("/api/v1/validate/token", &ugin.HttpMapping{Method: http.MethodPost, Controller: h.ValidateLoginToken})
}

// bindJSON 绑定并校验 JSON 请求体；失败时记录日志、写入参数错误响应并返回 false
func bindJSON[T any](c *gin.Context, req *T) bool {
	if err := c.ShouldBindJSON(req); err != nil {
		tlog.Warn(c.Request.Context(), "bind request json failed path:%s err:%v", c.FullPath(), err)
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeParamError, "param error"))
		return false
	}
	return true
}

func (h *Handler) Login(c *gin.Context) {
	ctx := c.Request.Context()
	clientIP := c.ClientIP()

	// 单 IP 限速（先于 bind/ACL，最省）：超限 429 拒绝，防单源刷号建号；
	// 每 IP 每窗口仅首拒告警（rate.max 构造后只读）
	lim := h.rate
	if allowed, firstReject := lim.allow(clientIP); !allowed {
		if firstReject {
			tlog.Warn(ctx, "login rate limited ip:%s max:%d window:%s", clientIP, lim.max, loginRateWindow)
		}
		c.JSON(http.StatusTooManyRequests, uhttp.Failure(dto.CodeLoginRateLimited, "login rate limited"))
		return
	}

	var loginReq dto.LoginReq
	if !bindJSON(c, &loginReq) {
		return
	}

	// 登录前 IP 黑白名单检测：白名单放行（跳过黑名单），命中黑名单直接拒绝
	if err := service.GetAclService().CheckLoginIP(ctx, clientIP); err != nil {
		if errors.Is(err, service.ErrIPBlacklisted) {
			tlog.Warn(ctx, "login blocked, ip:%s in blacklist openId:%s", clientIP, loginReq.OpenId)
			c.JSON(http.StatusOK, uhttp.Failure(dto.CodeIpBlocked, "ip blocked"))
			return
		}
		tlog.Error(ctx, "acl check ip:%s openId:%s failed err:%v", clientIP, loginReq.OpenId, err)
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeAclFailed, "acl check failed"))
		return
	}

	loginService := service.GetLoginService()

	accountId, err := loginService.BindAccount(ctx, loginReq.OpenId, loginReq.PtId)
	if err != nil || len(accountId) == 0 {
		tlog.Error(ctx, "bind account failed openId:%s ptId:%d err:%v", loginReq.OpenId, loginReq.PtId, err)
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeBindAccountFailed, "bind account failed"))
		return
	}

	// 封禁角色检测：命中则拒绝发 token
	if err := service.GetAclService().CheckRole(ctx, accountId); err != nil {
		if errors.Is(err, service.ErrRoleBanned) {
			tlog.Warn(ctx, "login blocked, account:%s banned", accountId)
			c.JSON(http.StatusOK, uhttp.Failure(dto.CodeRoleBanned, "role banned"))
			return
		}
		tlog.Error(ctx, "acl check account:%s failed err:%v", accountId, err)
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeAclFailed, "acl check failed"))
		return
	}

	loginToken, err := loginService.GenerateLoginToken(ctx, accountId)
	if err != nil {
		tlog.Error(ctx, "generate account:%s login token err:%v", accountId, err)
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeTokenGenFailed, "generate login token failed"))
		return
	}

	// token 是 bearer 凭证，不落日志
	tlog.Info(ctx, "login success account:%s", accountId)

	c.JSON(http.StatusOK, uhttp.Success(dto.LoginAck{
		AccountId:  accountId,
		LoginToken: loginToken,
	}))
}

func GetVersion(c *gin.Context) {
	c.JSON(http.StatusOK, uhttp.Success(dto.GetVersionAck{
		LoginServerVersion: internal.Version,
	}))
}

func (h *Handler) ValidateLoginToken(c *gin.Context) {
	ctx := c.Request.Context()

	var req dto.ValidateLoginTokenReq
	if !bindJSON(c, &req) {
		return
	}

	loginService := service.GetLoginService()

	valid, err := loginService.ValidateLoginToken(ctx, req.AccountId, req.LoginToken)
	if err != nil {
		// 不打印客户端提交的 token（bearer 凭证，失败路径更需防泄露）
		tlog.Error(ctx, "validate account:%s login token error:%v", req.AccountId, err)
		c.JSON(http.StatusInternalServerError, uhttp.Failure(dto.CodeTokenGenFailed, "validate login token failed"))
		return
	}

	tlog.Info(ctx, "validate account:%s login token ok", req.AccountId)

	c.JSON(http.StatusOK, uhttp.Success(dto.ValidateLoginTokenAck{
		Valid: valid,
	}))
}
