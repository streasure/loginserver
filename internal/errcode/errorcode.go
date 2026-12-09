// Package errcode 集中定义进程内哨兵错误：跨包（dmodel/service/httphandler）
// 以 errors.Is 判等的错误身份，统一在此登记、不散落各包。
// 与 internal/pkg/dto/errorcode.go 的 Code* 分工：那边是 wire 响应码（对外
// 合约），这边是 Go 层错误（进程内合约）。
package errcode

import (
	"errors"

	"github.com/streasure/util/netutil"
)

// ErrInvalidIP 给定 IP 不是合法 IPv4/IPv6（netutil 出身，errors.Is 可互通）
var ErrInvalidIP = netutil.ErrInvalidIP

// ErrInvalidRoleID 被封角色 ID 为空
var ErrInvalidRoleID = errors.New("invalid role id")

// ErrIPBlacklisted 登录 IP 命中黑名单
var ErrIPBlacklisted = errors.New("ip blacklisted")

// ErrRoleBanned 角色已被封禁
var ErrRoleBanned = errors.New("role banned")
