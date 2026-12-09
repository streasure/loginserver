// Package rmodel Redis 数据访问层，封装所有 Redis key 构建和命令执行。
// 业务层经 GetRepo 取用实例（键前缀取全局登记配置的 ServiceKey）调用方法
// 完成 Redis 操作，不直接接触 Redis 客户端，包内无自有配置态。NewRepo
// 构造即登记默认实例，跨包（service / HTTP handler）经 GetRepo 取用。
package rmodel

import (
	"strings"
	"sync/atomic"

	"github.com/streasure/loginserver/internal/config"

	"github.com/redis/go-redis/v9"
	"github.com/streasure/util/uredis"
)

// redisName rmodel 使用的 redis 实例名（loginserver.yaml redis.instances 段键名）
const redisName = "rdb"

// defaultRepo 组合根装配的 Repo 实例（NewRepo 构造时自动登记）。
// 同 serviceKey 构造的实例等价，后构造覆盖；逻辑层（service）与 HTTP handler
// 经 GetRepo 取用。
var defaultRepo atomic.Pointer[Repo]

// GetRepo 返回组合根装配的 Repo（未装配返回 nil）。
func GetRepo() *Repo { return defaultRepo.Load() }

// Repo Redis 数据访问层实例：全部业务键以全局登记配置的 ServiceKey 为前缀。
// 组合根经 NewRepo 构建一次，跨包（service / httphandler）经 GetRepo 取用；
// 测试经 config.Set 登记任意前缀隔离。
type Repo struct {
	prefix string
}

// NewRepo 构造 Repo（serviceKey 取全局登记配置的 ServiceKey，作为全部业务键前缀）。
// 构造即登记为默认实例（GetRepo 取用）。
func NewRepo() *Repo {
	r := &Repo{prefix: config.Get().ServiceKey}
	defaultRepo.Store(r)
	return r
}

func (r *Repo) getKey(affixArr ...string) string {
	var sb strings.Builder

	sb.WriteString(r.prefix)
	for _, affix := range affixArr {
		sb.WriteString(":")
		sb.WriteString(affix)
	}

	return sb.String()
}

// GetRedisClient 取 rmodel 专用 redis 客户端（uredis 组件按名注册，无配置依赖）
func GetRedisClient() (redis.Cmdable, error) {
	return uredis.Client(redisName)
}
