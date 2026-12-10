// Package rmodel Redis 数据访问层，封装所有 Redis key 构建和命令执行。
// 按业务域拆分 repo（AccountRepo / LoginTokenRepo / ServersRepo /
// SessionRepo）：每个 repo 纯逻辑无状态（状态在 Redis），包级 var 单例 +
// GetXXRepo() 供 service / httphandler 取用，无构造与登记；键前缀取全局
// 登记配置的 ServiceKey（请求期读取，构造期定死恒定），redis 客户端经
// GetRedisClient 取用，业务层不直接接触 Redis 客户端，包内无自有配置态。
package rmodel

import (
	"strings"

	"github.com/streasure/loginserver/internal/config"

	"github.com/redis/go-redis/v9"
	"github.com/streasure/util/uredis"
)

// redisName rmodel 使用的 redis 实例名（loginserver.yaml redis.instances 段键名）
const redisName = "rdb"

// getKey 拼接业务键：{ServiceKey}:{affix...}。ServiceKey 由 identity 派生、
// 构造期定死（热更整单拒绝），请求期读取恒定，无需缓存前缀。
func getKey(affixArr ...string) string {
	var sb strings.Builder

	sb.WriteString(config.Get().ServiceKey)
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
