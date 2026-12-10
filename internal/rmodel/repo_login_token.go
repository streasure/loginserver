package rmodel

import (
	"context"
	"time"

	"github.com/streasure/util/tlog"
)

// LoginTokenRepo loginToken 数据访问。
type LoginTokenRepo struct{}

// loginTokenRepo LoginTokenRepo 单例：纯逻辑无状态，包级 var 直取（无构造/登记）。
var loginTokenRepo = &LoginTokenRepo{}

// GetLoginTokenRepo 返回 loginToken repo（service 请求期取用）。
func GetLoginTokenRepo() *LoginTokenRepo { return loginTokenRepo }

// loginTokenKey 拼接 loginToken 的 Redis key：
// {belong}/{serverType}:{zone}:loginToken:{accountId}
func (r *LoginTokenRepo) loginTokenKey(accountId string) string {
	return getKey("loginToken", accountId)
}

// SetLoginToken 写入 loginToken，带过期时间
func (r *LoginTokenRepo) SetLoginToken(ctx context.Context, accountId, token string, expireSeconds int64) error {
	cli, err := GetRedisClient()
	if err != nil {
		return err
	}
	if err = cli.Set(ctx, r.loginTokenKey(accountId), token, time.Second*time.Duration(expireSeconds)).Err(); err != nil {
		// token 是 bearer 凭证，不落日志
		tlog.Error(ctx, "redis set account:%s login token err:%v", accountId, err)
		return err
	}
	return nil
}

// GetLoginToken 读取 loginToken，key 不存在时返回空串和 redis.Nil
func (r *LoginTokenRepo) GetLoginToken(ctx context.Context, accountId string) (string, error) {
	cli, err := GetRedisClient()
	if err != nil {
		return "", err
	}
	token, err := cli.Get(ctx, r.loginTokenKey(accountId)).Result()
	if err != nil {
		tlog.Debug(ctx, "redis get account:%s login token err:%v", accountId, err)
		return "", err
	}
	return token, nil
}

// GetLoginTokens 批量读取 loginToken（MGET 合并往返）。
// 已过期/不存在的条目不出现在返回 map 中；单次调用建议不超过数百 key。
func (r *LoginTokenRepo) GetLoginTokens(ctx context.Context, accountIds []string) (map[string]string, error) {
	if len(accountIds) == 0 {
		return nil, nil
	}
	cli, err := GetRedisClient()
	if err != nil {
		return nil, err
	}
	keys := make([]string, len(accountIds))
	for i, id := range accountIds {
		keys[i] = r.loginTokenKey(id)
	}
	vals, err := cli.MGet(ctx, keys...).Result()
	if err != nil {
		tlog.Debug(ctx, "redis mget login tokens count:%d err:%v", len(accountIds), err)
		return nil, err
	}
	out := make(map[string]string, len(vals))
	for i, v := range vals {
		if s, ok := v.(string); ok && s != "" {
			out[accountIds[i]] = s
		}
	}
	return out, nil
}
