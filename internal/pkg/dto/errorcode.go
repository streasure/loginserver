package dto

// 业务错误码
const (
	CodeParamError        = 1001
	CodeBindAccountFailed = 1002
	CodeTokenGenFailed    = 1003
	CodeIpBlocked         = 1004 // 登录 IP 命中黑名单
	CodeRoleBanned        = 1005 // 角色被封禁
	CodeUnauthorized      = 1006 // 管理接口准入失败（来源 IP 不在白名单）
	CodeAclFailed         = 1007 // 黑白名单/封禁检测或增删失败
	CodeLoginRateLimited  = 1008 // 登录接口单 IP 限速（HTTP 429）
)
