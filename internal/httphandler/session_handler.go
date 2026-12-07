package httphandler

import (
	"net/http"

	"github.com/streasure/loginserver/internal/pkg/dto"
	"github.com/streasure/loginserver/internal/rmodel"

	"github.com/gin-gonic/gin"
	"github.com/streasure/util/ugin"
	"github.com/streasure/util/uhttp"
)

// sessionListDefaultLimit / sessionListMaxLimit 扫码列表默认/上限（防无界 SCAN）
const (
	sessionListDefaultLimit = 200
	sessionListMaxLimit     = 500
)

// registerSessionRoutes 注册会话查询路由（RegisterRoutes 逐域触发）。
// 会话查询同属运维/admin 面，注册处包裹 adminGuard（来源 IP 白名单准入）。
func (h *Handler) registerSessionRoutes() {
	// 会话查询（运维/admin）
	ugin.RegisterController("/api/v1/sessions", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.adminGuard(h.ListSessions)})
	ugin.RegisterController("/api/v1/sessions/account", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.adminGuard(h.ListAccountSessions)})
}

// ListSessions 全局会话列表（SCAN 扫码模式，运维/admin 面板用）。
// 查询参数：limit（默认 200，最大 500）、sgateId（可选过滤）。
// 返回 sess:conn hash 的摘要列表（不含 token/loginKey 等敏感字段）。
// 来源 IP 白名单准入由注册处 adminGuard 完成。
func (h *Handler) ListSessions(c *gin.Context) {
	limit := listLimit(c, sessionListDefaultLimit, sessionListMaxLimit)
	sgateFilter := c.Query("sgateId")

	sessions, err := rmodel.GetRepo().ListSessions(c.Request.Context(), limit, sgateFilter)
	if err != nil {
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeAclFailed, "list sessions failed"))
		return
	}
	c.JSON(http.StatusOK, uhttp.Success(sessions))
}

// ListAccountSessions 查询指定账号的在线会话（踢人路由反查/运维）。
// 来源 IP 白名单准入由注册处 adminGuard 完成。
func (h *Handler) ListAccountSessions(c *gin.Context) {
	accountID := c.Query("accountId")
	if accountID == "" {
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeParamError, "accountId required"))
		return
	}
	sgates, err := rmodel.GetRepo().SessionSgatesByAccount(c.Request.Context(), accountID)
	if err != nil {
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeAclFailed, "lookup failed"))
		return
	}
	c.JSON(http.StatusOK, uhttp.Success(gin.H{"accountId": accountID, "sgates": sgates}))
}
