// Package rmodel Redis 数据访问层，封装所有 Redis key 构建和命令执行。
// 业务层持有 *Repo 实例（键前缀由构造显式注入）调用方法完成 Redis 操作，
// 不直接接触 Redis 客户端；包内无配置全局态。
package rmodel

import (
	"strings"

	"github.com/redis/go-redis/v9"
	"github.com/streasure/util/uredis"
)

// redisName rmodel 使用的 redis 实例名（loginserver.yaml redis.instances 段键名）
const redisName = "rdb"

// Repo Redis 数据访问层实例：全部业务键以构造注入的 serviceKey（配置
// ServiceKey）为前缀。组合根经 NewRepo 下发，测试注入任意前缀隔离。
type Repo struct {
	prefix string
}

// NewRepo 构造 Repo（serviceKey 取配置 ServiceKey，作为全部业务键前缀）
func NewRepo(serviceKey string) *Repo {
	return &Repo{prefix: serviceKey}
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
