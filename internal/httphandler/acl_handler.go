package httphandler

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/streasure/loginserver/internal/config"
	"github.com/streasure/loginserver/internal/errcode"
	"github.com/streasure/loginserver/internal/pkg/dto"
	"github.com/streasure/loginserver/internal/service"

	"github.com/gin-gonic/gin"
	tlog "github.com/streasure/util/tlog"
	"github.com/streasure/util/ugin"
	"github.com/streasure/util/uhttp"
)

// aclListDefaultLimit / aclListMaxLimit 名单列表接口默认/最大条数（直查 MySQL，防止无界查询）
const (
	aclListDefaultLimit = 1000
	aclListMaxLimit     = 1000
)

// registerAclRoutes 注册 ACL 名单管理与服务器列表路由（RegisterRoutes 逐域触发）。
// 管理路由统一在注册处包裹 adminGuard（来源 IP 白名单准入，fail-closed），
// 与登录限速 Guard 同范式；servers 读缓存无需准入。
func registerAclRoutes() {
	// ACL 管理（来源 IP 白名单准入）
	ugin.RegisterController("/api/v1/acl/whitelist", &ugin.HttpMapping{Method: http.MethodPost, Controller: adminGuard(addWhitelistIP)})
	ugin.RegisterController("/api/v1/acl/whitelist", &ugin.HttpMapping{Method: http.MethodDelete, Controller: adminGuard(delWhitelistIP)})
	ugin.RegisterController("/api/v1/acl/whitelist", &ugin.HttpMapping{Method: http.MethodGet, Controller: adminGuard(listWhitelistIPs)})
	ugin.RegisterController("/api/v1/acl/blacklist", &ugin.HttpMapping{Method: http.MethodPost, Controller: adminGuard(addBlacklistIP)})
	ugin.RegisterController("/api/v1/acl/blacklist", &ugin.HttpMapping{Method: http.MethodDelete, Controller: adminGuard(delBlacklistIP)})
	ugin.RegisterController("/api/v1/acl/blacklist", &ugin.HttpMapping{Method: http.MethodGet, Controller: adminGuard(listBlacklistIPs)})
	ugin.RegisterController("/api/v1/acl/banned-role", &ugin.HttpMapping{Method: http.MethodPost, Controller: adminGuard(addBannedRole)})
	ugin.RegisterController("/api/v1/acl/banned-role", &ugin.HttpMapping{Method: http.MethodDelete, Controller: adminGuard(delBannedRole)})
	ugin.RegisterController("/api/v1/acl/banned-role", &ugin.HttpMapping{Method: http.MethodGet, Controller: adminGuard(listBannedRoles)})
	ugin.RegisterController("/api/v1/servers", &ugin.HttpMapping{Method: http.MethodGet, Controller: listServers})
}

// checkAdminIP 校验管理接口来源 IP 白名单（acl.adminIPs，仅精确 IP），
// 未命中写 403 并返回 false。来源取 c.ClientIP()（受 acl.trustedProxies 约束，
// 空 = 只信 TCP 对端），X-Forwarded-For 伪造绕不过；白名单为空一律拒绝（fail-closed）。
func checkAdminIP(c *gin.Context) bool {
	ip, err := netip.ParseAddr(c.ClientIP())
	if err != nil || !config.Get().Acl.AdminIPAllowed(ip) {
		c.JSON(http.StatusForbidden, uhttp.Failure(dto.CodeUnauthorized, "source ip not allowed"))
		return false
	}
	return true
}

// adminGuard 返回包裹 next 的管理接口守卫：来源 IP 白名单准入（fail-closed，
// 未命中写 403 终止），在注册处包裹（与登录限速 Guard 同范式），先于业务
// bind/执行执行；业务 handler 无需感知准入。
func adminGuard(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !checkAdminIP(c) {
			return
		}
		next(c)
	}
}

// aclOpFailed 统一写增删失败响应。失败日志不带操作名：tlog 对 error 及以上
// 日志恒定附加调用栈（含 handler 函数帧），已足够定位具体路由；
// 响应 message 同理固定（调用方知道自己请求的接口，code 为权威）。
func aclOpFailed(c *gin.Context, err error) {
	tlog.Error(c.Request.Context(), "acl failed err:%v", err)
	if errors.Is(err, errcode.ErrInvalidIP) {
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeParamError, "invalid ip"))
		return
	}
	c.JSON(http.StatusOK, uhttp.Failure(dto.CodeAclFailed, "operation failed"))
}

// handleAdminMutate 管理接口写操作公共段：绑定请求体 → 执行 → 统一响应。
// 来源 IP 白名单准入由注册处 adminGuard 完成（先于本函数）。fn 返回
// ErrInvalidIP 按参数错误响应，其余按操作失败响应。
func handleAdminMutate[T any](c *gin.Context, fn func(ctx context.Context, req *T) error) {
	var req T
	if !bindJSON(c, &req) {
		return
	}
	if err := fn(c.Request.Context(), &req); err != nil {
		aclOpFailed(c, err)
		return
	}
	c.JSON(http.StatusOK, uhttp.Success(true))
}

// handleAdminList 管理接口列表公共段：解析 limit → 拉取 → 统一响应。
// 来源 IP 白名单准入由注册处 adminGuard 完成（先于本函数）。
func handleAdminList[T any](c *gin.Context, fn func(ctx context.Context, limit int) ([]T, error)) {
	rows, err := fn(c.Request.Context(), listLimit(c, aclListDefaultLimit, aclListMaxLimit))
	if err != nil {
		tlog.Error(c.Request.Context(), "acl list failed err:%v", err)
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeAclFailed, "operation failed"))
		return
	}
	c.JSON(http.StatusOK, uhttp.Success(rows))
}

// addWhitelistIP 新增白名单 IP（仅纯 IP）
func addWhitelistIP(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclIPReq) error {
		return service.GetAclService().AddWhiteIP(ctx, req.IP, req.Remark, req.Operator)
	})
}

// delWhitelistIP 删除白名单 IP
func delWhitelistIP(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclIPDelReq) error {
		return service.GetAclService().RemoveWhiteIP(ctx, req.IP, req.Operator)
	})
}

// addBlacklistIP 新增黑名单 IP（仅纯 IP）：落库后 best-effort 踢在线连接
func addBlacklistIP(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclIPReq) error {
		return service.GetAclService().AddBlackIP(ctx, req.IP, req.Remark, req.Operator)
	})
}

// delBlacklistIP 删除黑名单 IP
func delBlacklistIP(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclIPDelReq) error {
		return service.GetAclService().RemoveBlackIP(ctx, req.IP, req.Operator)
	})
}

// addBannedRole 封禁角色：落库后 best-effort 踢该账号在线连接
func addBannedRole(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclBannedRoleReq) error {
		return service.GetAclService().AddBannedRole(ctx, req.RoleId, req.Reason, req.Operator)
	})
}

// delBannedRole 解除角色封禁
func delBannedRole(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclBannedRoleDelReq) error {
		return service.GetAclService().RemoveBannedRole(ctx, req.RoleId, req.Operator)
	})
}

// listLimit 解析 ?limit=（缺省/非法/非正用 def，超上限钳到 max）。
// ACL 名单与会话扫描列表共用同一解析语义。
func listLimit(c *gin.Context, def, max int) int {
	v, err := strconv.Atoi(c.Query("limit"))
	if err != nil || v <= 0 {
		return def
	}
	if v > max {
		return max
	}
	return v
}

// listWhitelistIPs 白名单列表（直查 MySQL）
func listWhitelistIPs(c *gin.Context) {
	handleAdminList(c, service.GetAclService().ListWhiteIPs)
}

// listBlacklistIPs 黑名单列表
func listBlacklistIPs(c *gin.Context) {
	handleAdminList(c, service.GetAclService().ListBlackIPs)
}

// listBannedRoles 封禁角色列表
func listBannedRoles(c *gin.Context) {
	handleAdminList(c, service.GetAclService().ListBannedRoles)
}

// listServers 服务器列表（读缓存，无需管理准入）
func listServers(c *gin.Context) {
	list, err := service.GetAclService().ServerList(c.Request.Context())
	if err != nil {
		tlog.Error(c.Request.Context(), "list servers failed err:%v", err)
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeAclFailed, "list servers failed"))
		return
	}
	acks := make([]dto.ServerAck, 0, len(list))
	for _, s := range list {
		acks = append(acks, dto.ServerAck{
			ServerID:   s.ServerID,
			ServerName: s.ServerName,
			Zone:       s.Zone,
			IP:         s.IP,
			Port:       s.Port,
			Status:     s.Status,
			Sort:       s.Sort,
		})
	}
	c.JSON(http.StatusOK, uhttp.Success(acks))
}
