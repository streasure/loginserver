// Package errcode 集中定义错误合约：业务响应码（wire，原 dto/errorcode.go）
// 与进程内哨兵错误（errors.Is 判等）同处一册，含已知哨兵→响应码的映射。
// dmodel/service/httphandler 一律 errcode. 取用，不散落各包。
package errcode

import (
	"errors"

	"github.com/streasure/util/netutil"
)

// 业务响应码（HTTP body 的 code 字段，业务码段 1001-1008）
const (
	CodeParamError        = 1001
	CodeBindAccountFailed = 1002
	CodeTokenGenFailed    = 1003
	CodeIpBlocked         = 1004 // 登录 IP 命中黑名单
	CodeRoleBanned        = 1005 // 角色被封禁
	CodeUnauthorized      = 1006 // 管理接口准入失败（来源 IP 不在白名单）
	CodeAclFailed         = 1007 // 黑白名单/封禁角色操作失败
	CodeLoginRateLimited  = 1008 // 登录接口单 IP 限速（HTTP 429）
)

// ErrInvalidIP 给定 IP 不是合法 IPv4/IPv6（netutil 出身，errors.Is 可互通）
var ErrInvalidIP = netutil.ErrInvalidIP

// ErrInvalidRoleID 被封角色 ID 为空
var ErrInvalidRoleID = errors.New("invalid role id")

// ErrIPBlacklisted 登录 IP 命中黑名单
var ErrIPBlacklisted = errors.New("ip blacklisted")

// ErrRoleBanned 角色已被封禁
var ErrRoleBanned = errors.New("role banned")

// CodeMsg 返回已知哨兵错误对应的响应码与文案，matched 标识是否命中登记映射
// （调用方可据此分级日志：命中=业务拒绝 Warn，未命中=意外失败 Error）。
// 未命中返回调用方给定的兜底（各调用点兜底文案不同：acl check failed /
// operation failed 等）。新增哨兵若需独立响应码，在此登记，调用方零改动。
func CodeMsg(err error, fallbackCode int, fallbackMsg string) (code int, msg string, matched bool) {
	switch {
	case errors.Is(err, ErrIPBlacklisted):
		return CodeIpBlocked, "ip blocked", true
	case errors.Is(err, ErrRoleBanned):
		return CodeRoleBanned, "role banned", true
	case errors.Is(err, ErrInvalidIP):
		return CodeParamError, "invalid ip", true
	}
	return fallbackCode, fallbackMsg, false
}
