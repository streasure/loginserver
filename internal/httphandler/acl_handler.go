package httphandler

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"reflect"
	"runtime"
	"strconv"
	"strings"

	"github.com/streasure/loginserver/internal/dmodel"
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
func (h *Handler) registerAclRoutes() {
	// ACL 管理（来源 IP 白名单准入）
	ugin.RegisterController("/api/v1/acl/whitelist", &ugin.HttpMapping{Method: http.MethodPost, Controller: h.adminGuard(h.AddWhitelistIP)})
	ugin.RegisterController("/api/v1/acl/whitelist", &ugin.HttpMapping{Method: http.MethodDelete, Controller: h.adminGuard(h.DelWhitelistIP)})
	ugin.RegisterController("/api/v1/acl/whitelist", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.adminGuard(h.ListWhitelistIPs)})
	ugin.RegisterController("/api/v1/acl/blacklist", &ugin.HttpMapping{Method: http.MethodPost, Controller: h.adminGuard(h.AddBlacklistIP)})
	ugin.RegisterController("/api/v1/acl/blacklist", &ugin.HttpMapping{Method: http.MethodDelete, Controller: h.adminGuard(h.DelBlacklistIP)})
	ugin.RegisterController("/api/v1/acl/blacklist", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.adminGuard(h.ListBlacklistIPs)})
	ugin.RegisterController("/api/v1/acl/banned-role", &ugin.HttpMapping{Method: http.MethodPost, Controller: h.adminGuard(h.AddBannedRole)})
	ugin.RegisterController("/api/v1/acl/banned-role", &ugin.HttpMapping{Method: http.MethodDelete, Controller: h.adminGuard(h.DelBannedRole)})
	ugin.RegisterController("/api/v1/acl/banned-role", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.adminGuard(h.ListBannedRoles)})
	ugin.RegisterController("/api/v1/servers", &ugin.HttpMapping{Method: http.MethodGet, Controller: h.ListServers})
}

// checkAdminIP 校验管理接口来源 IP 白名单（acl.adminIPs，仅精确 IP），
// 未命中写 403 并返回 false。来源取 c.ClientIP()（受 acl.trustedProxies 约束，
// 空 = 只信 TCP 对端），X-Forwarded-For 伪造绕不过；白名单为空一律拒绝（fail-closed）。
func (h *Handler) checkAdminIP(c *gin.Context) bool {
	ip, err := netip.ParseAddr(c.ClientIP())
	if err != nil || !h.cfg.Acl.AdminIPAllowed(ip) {
		c.JSON(http.StatusForbidden, uhttp.Failure(dto.CodeUnauthorized, "source ip not allowed"))
		return false
	}
	return true
}

// adminGuard 返回包裹 next 的管理接口守卫：来源 IP 白名单准入（fail-closed，
// 未命中写 403 终止），在注册处包裹（与登录限速 Guard 同范式），先于业务
// bind/执行执行；业务 handler 无需感知准入。
func (h *Handler) adminGuard(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !h.checkAdminIP(c) {
			return
		}
		next(c)
	}
}

// aclOpFailed 统一写增删失败响应
func aclOpFailed(c *gin.Context, op string, err error) {
	tlog.Error(c.Request.Context(), "acl %s failed err:%v", op, err)
	if errors.Is(err, dmodel.ErrInvalidIP) {
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeParamError, "invalid ip"))
		return
	}
	c.JSON(http.StatusOK, uhttp.Failure(dto.CodeAclFailed, op+" failed"))
}

// fnOpName 取 fn 的函数名作为操作名（日志与失败响应用），使 handleAdminMutate/
// handleAdminList 调用方无需再传 op/name。命名约定：调用方方法内的闭包恒命名为
// "包.(*T).方法.funcN"，方法值恒命名为 "包.(*T).方法-fm"——剥除后缀后回退/截取
// 最后一段即操作名；取不到时兜底 "op"。
func fnOpName(fn any) string {
	const fallback = "op"
	if fn == nil {
		return fallback
	}
	p := runtime.FuncForPC(reflect.ValueOf(fn).Pointer())
	if p == nil {
		return fallback
	}
	name := p.Name()
	name = strings.TrimSuffix(name, "-fm")
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		base := name[i+1:]
		if isClosureSuffix(base) {
			// 闭包：回退到定义处函数名一段（...(*T).方法.funcN → 方法）
			name = name[:i]
			if j := strings.LastIndexByte(name, '.'); j >= 0 {
				name = name[j+1:]
			}
		} else {
			name = base
		}
	}
	if name == "" {
		return fallback
	}
	return name
}

// isClosureSuffix 判断段名是否为编译器闭包序号后缀（func + 纯数字，
// 避免误判 funcXxx 形态的普通包级函数名）
func isClosureSuffix(s string) bool {
	if len(s) <= 4 || !strings.HasPrefix(s, "func") {
		return false
	}
	for i := 4; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// handleAdminMutate 管理接口写操作公共段：绑定请求体 → 执行 → 统一响应。
// 来源 IP 白名单准入由注册处 adminGuard 完成（先于本函数）；操作名自动取
// fn 函数名（见 fnOpName），调用方无需再传 op。fn 返回 ErrInvalidIP 按
// 参数错误响应，其余按操作失败响应。
func handleAdminMutate[T any](c *gin.Context, fn func(ctx context.Context, req *T) error) {
	var req T
	if !bindJSON(c, &req) {
		return
	}
	if err := fn(c.Request.Context(), &req); err != nil {
		aclOpFailed(c, fnOpName(fn), err)
		return
	}
	c.JSON(http.StatusOK, uhttp.Success(true))
}

// handleAdminList 管理接口列表公共段：解析 limit → 拉取 → 统一响应。
// 来源 IP 白名单准入由注册处 adminGuard 完成（先于本函数）；列表名自动取
// fn 函数名（见 fnOpName），调用方无需再传 name。
func handleAdminList[T any](c *gin.Context, fn func(ctx context.Context, limit int) ([]T, error)) {
	name := fnOpName(fn)
	rows, err := fn(c.Request.Context(), listLimit(c, aclListDefaultLimit, aclListMaxLimit))
	if err != nil {
		tlog.Error(c.Request.Context(), "acl %s failed err:%v", name, err)
		c.JSON(http.StatusOK, uhttp.Failure(dto.CodeAclFailed, name+" failed"))
		return
	}
	c.JSON(http.StatusOK, uhttp.Success(rows))
}

// AddWhitelistIP 新增白名单 IP（仅纯 IP）
func (h *Handler) AddWhitelistIP(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclIPReq) error {
		return service.GetAclService().AddWhiteIP(ctx, req.IP, req.Remark, req.Operator)
	})
}

// DelWhitelistIP 删除白名单 IP
func (h *Handler) DelWhitelistIP(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclIPDelReq) error {
		return service.GetAclService().RemoveWhiteIP(ctx, req.IP, req.Operator)
	})
}

// AddBlacklistIP 新增黑名单 IP（仅纯 IP）：落库后 best-effort 踢在线连接
func (h *Handler) AddBlacklistIP(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclIPReq) error {
		return service.GetAclService().AddBlackIP(ctx, req.IP, req.Remark, req.Operator)
	})
}

// DelBlacklistIP 删除黑名单 IP
func (h *Handler) DelBlacklistIP(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclIPDelReq) error {
		return service.GetAclService().RemoveBlackIP(ctx, req.IP, req.Operator)
	})
}

// AddBannedRole 封禁角色：落库后 best-effort 踢该账号在线连接
func (h *Handler) AddBannedRole(c *gin.Context) {
	handleAdminMutate(c, func(ctx context.Context, req *dto.AclBannedRoleReq) error {
		return service.GetAclService().AddBannedRole(ctx, req.RoleId, req.Reason, req.Operator)
	})
}

// DelBannedRole 解除角色封禁
func (h *Handler) DelBannedRole(c *gin.Context) {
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

// ListWhitelistIPs 白名单列表（直查 MySQL）
func (h *Handler) ListWhitelistIPs(c *gin.Context) {
	handleAdminList(c, service.GetAclService().ListWhiteIPs)
}

// ListBlacklistIPs 黑名单列表
func (h *Handler) ListBlacklistIPs(c *gin.Context) {
	handleAdminList(c, service.GetAclService().ListBlackIPs)
}

// ListBannedRoles 封禁角色列表
func (h *Handler) ListBannedRoles(c *gin.Context) {
	handleAdminList(c, service.GetAclService().ListBannedRoles)
}

// ListServers 服务器列表（读缓存，无需管理准入）
func (h *Handler) ListServers(c *gin.Context) {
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
