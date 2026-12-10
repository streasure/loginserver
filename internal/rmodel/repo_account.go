package rmodel

import (
	"context"
	"errors"
	"strconv"

	"github.com/streasure/util/tlog"

	redis "github.com/redis/go-redis/v9"
)

// AccountRepo 账号绑定数据访问（openId+ptId → accountId）。
type AccountRepo struct{}

// accountRepo AccountRepo 单例：纯逻辑无状态，包级 var 直取（无构造/登记）。
var accountRepo = &AccountRepo{}

// GetAccountRepo 返回账号绑定 repo（service 请求期取用）。
func GetAccountRepo() *AccountRepo { return accountRepo }

// accountKey 拼接 account 绑定的 Redis key：
// {belong}/{serverType}:{zone}:account:{openId}:{ptId}
func (r *AccountRepo) accountKey(openId string, ptId int32) string {
	return getKey("account", openId, strconv.Itoa(int(ptId)))
}

// GetAccount 根据 openId+ptId 获取已绑定的 accountId，未绑定时返回 ("", nil)
func (r *AccountRepo) GetAccount(ctx context.Context, openId string, ptId int32) (string, error) {
	cli, err := GetRedisClient()
	if err != nil {
		return "", err
	}
	accountId, err := cli.Get(ctx, r.accountKey(openId, ptId)).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return "", nil
		}
		return "", err
	}
	return accountId, nil
}

// SetAccountNX 绑定 openId+ptId → accountId（SETNX，永不过期）。
// created=true 本次写入成功；false 表示已存在绑定（并发首登竞争失败，调用方应读取赢家绑定）。
func (r *AccountRepo) SetAccountNX(ctx context.Context, openId string, ptId int32, accountId string) (bool, error) {
	cli, err := GetRedisClient()
	if err != nil {
		return false, err
	}
	created, err := cli.SetNX(ctx, r.accountKey(openId, ptId), accountId, 0).Result()
	if err != nil {
		tlog.Error(ctx, "redis setnx account failed openId:%s ptId:%d account:%s err:%v", openId, ptId, accountId, err)
		return false, err
	}
	return created, nil
}
