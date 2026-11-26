package rmodel

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// 会话缓存（踢人路由索引，单向 Kick 模型）：
//
//	sess:conn:{sgateId}:{connId} hash  {account_id, ip, login_at}
//	sess:acct:{accountId}         set  成员 {sgateId}:{connId}
//	sess:ip:{ip}                  set  成员 {sgateId}:{connId}
//
// 由 loginserver 在 ValidateLoginToken 校验通过（sgate 携带会话上下文）时写入。
// 清理语义（无主动清理，但并非「都靠 TTL 自然过期」）：
//   - conn hash 每连接写一次、不续期，24h 后自然过期；
//   - acct/ip 集合每次登录 SAdd+Expire 同时执行——活跃账号/活跃 NAT IP 的
//     TTL 持续续期、成员（{sgateId}:{connId} 每连接唯一）只增不减，单调增长
//     至该账号/IP 停止登录 24h 后才整体过期（断连无 SREM：sgate 不反向通知，
//     设计取舍）。量级 = 生命周期累计登录数，踢人 SMEMBERS 随之变慢；
//   - 死条目/已关闭连接的无效 Kick 无副作用；超长在线由 BatchValidate 兜底；
//   - 正解（未实施）：acct/ip 改 ZSET(score=login_at)，踢人前
//     ZREMRANGEBYSCORE 裁掉过期成员，无需断连通知。
//
// 封禁时 SMEMBERS 解析 sgateId 去重后下发 Kick（纯 IP 精确索引，不支持网段）。
const sessionCacheTTL = 24 * time.Hour

func sessionConnKey(sgateID, connID string) string {
	return getKey("sess", "conn", sgateID, connID)
}

func sessionAcctKey(accountID string) string {
	return getKey("sess", "acct", accountID)
}

func sessionIPKey(ip string) string {
	return getKey("sess", "ip", ip)
}

// sessionMember 三键共用的集合成员：{sgateId}:{connId}
func sessionMember(sgateID, connID string) string {
	return sgateID + ":" + connID
}

// WriteSession 写入会话缓存（pipeline 原子提交，TTL 24h）。
// 失败不影响登录主流程（调用方 best-effort 记日志）。
func WriteSession(ctx context.Context, sgateID, connID, accountID, ip string) error {
	if sgateID == "" || connID == "" || accountID == "" {
		return nil
	}
	rdb, err := GetRedisClient()
	if err != nil {
		return err
	}

	member := sessionMember(sgateID, connID)
	connKey := sessionConnKey(sgateID, connID)
	acctKey := sessionAcctKey(accountID)
	ipKey := sessionIPKey(ip)

	pipe := rdb.TxPipeline()
	pipe.HSet(ctx, connKey,
		"account_id", accountID,
		"ip", ip,
		"login_at", strconv.FormatInt(time.Now().Unix(), 10),
	)
	pipe.Expire(ctx, connKey, sessionCacheTTL)
	if ip != "" {
		pipe.SAdd(ctx, ipKey, member)
		pipe.Expire(ctx, ipKey, sessionCacheTTL)
	}
	pipe.SAdd(ctx, acctKey, member)
	pipe.Expire(ctx, acctKey, sessionCacheTTL)
	_, err = pipe.Exec(ctx)
	return err
}

// sessionSgates 从集合成员解析去重后的 sgateId 列表（成员格式 {sgateId}:{connId}）。
func sessionSgates(ctx context.Context, key string) ([]string, error) {
	rdb, err := GetRedisClient()
	if err != nil {
		return nil, err
	}
	members, err := rdb.SMembers(ctx, key).Result()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(members))
	out := make([]string, 0, len(members))
	for _, m := range members {
		sgateID, _, ok := strings.Cut(m, ":")
		if !ok || sgateID == "" {
			continue
		}
		if _, dup := seen[sgateID]; dup {
			continue
		}
		seen[sgateID] = struct{}{}
		out = append(out, sgateID)
	}
	return out, nil
}

// SessionSgatesByIP 查询持有该 IP 会话的 sgate 实例（踢人路由）。
func SessionSgatesByIP(ctx context.Context, ip string) ([]string, error) {
	if ip == "" {
		return nil, nil
	}
	return sessionSgates(ctx, sessionIPKey(ip))
}

// SessionSgatesByAccount 查询持有该账号会话的 sgate 实例（批量踢账号预留）。
func SessionSgatesByAccount(ctx context.Context, accountID string) ([]string, error) {
	if accountID == "" {
		return nil, nil
	}
	return sessionSgates(ctx, sessionAcctKey(accountID))
}

// SessionSummary 会话摘要（admin 列表用，不含敏感字段）
type SessionSummary struct {
	SgateID   string `json:"sgateId"`
	ConnID    string `json:"connId"`
	AccountID string `json:"accountId"`
	IP        string `json:"ip"`
	LoginAt   string `json:"loginAt"`
}

// ListSessions SCAN 扫码列出会话（admin 运维用）。
// pattern：sess:conn:* 前缀；sgateFilter 非空时只返回该 sgate 的会话。
// limit 控制最大返回条数。仅读，不改任何键。
func ListSessions(ctx context.Context, limit int, sgateFilter string) ([]SessionSummary, error) {
	rdb, err := GetRedisClient()
	if err != nil {
		return nil, err
	}
	prefix := getKey("sess", "conn") + ":"
	pattern := prefix + "*"
	out := make([]SessionSummary, 0, 64)
	var cursor uint64
	for {
		keys, next, err := rdb.Scan(ctx, cursor, pattern, 100).Result()
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			rest := key[len(prefix):]
			sgateID, connID, ok := strings.Cut(rest, ":")
			if !ok {
				continue
			}
			if sgateFilter != "" && sgateID != sgateFilter {
				continue
			}
			vals, err := rdb.HMGet(ctx, key, "account_id", "ip", "login_at").Result()
			if err != nil {
				continue // 单键失败跳过（可能刚好过期）
			}
			accountID, _ := vals[0].(string)
			ip, _ := vals[1].(string)
			loginAt, _ := vals[2].(string)
			out = append(out, SessionSummary{
				SgateID:   sgateID,
				ConnID:    connID,
				AccountID: accountID,
				IP:        ip,
				LoginAt:   loginAt,
			})
			if limit > 0 && len(out) >= limit {
				return out, nil
			}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return out, nil
}

// lastLoginServerTTL 最近登录服务器记录保留时长（30天，支持登录 UI 推荐）
const lastLoginServerTTL = 30 * 24 * time.Hour

func lastLoginServerKey(accountID string) string {
	return getKey("last_login_server", accountID)
}

// SetLastLoginServer 记录账号最近登录的 serverID（ValidateLoginToken 成功时调用）。
// best-effort，失败仅记日志不影响登录。
func SetLastLoginServer(ctx context.Context, accountID, serverID string) error {
	if accountID == "" || serverID == "" {
		return nil
	}
	rdb, err := GetRedisClient()
	if err != nil {
		return err
	}
	key := lastLoginServerKey(accountID)
	return rdb.Set(ctx, key, serverID, lastLoginServerTTL).Err()
}

// GetLastLoginServer 查询账号最近登录的 serverID（登录 UI 用）。
// 键不存在返回 ""。
func GetLastLoginServer(ctx context.Context, accountID string) (string, error) {
	if accountID == "" {
		return "", nil
	}
	rdb, err := GetRedisClient()
	if err != nil {
		return "", err
	}
	key := lastLoginServerKey(accountID)
	val, err := rdb.Get(ctx, key).Result()
	if err != nil {
		// 兼容 redis.Nil（键不存在）
		if err.Error() == "redis: nil" {
			return "", nil
		}
		return "", err
	}
	return val, nil
}
