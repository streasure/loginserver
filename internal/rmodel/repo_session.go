package rmodel

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// 会话缓存（踢人路由索引，单向 Kick 模型）：
//
//	sess:conn:{sgateId}:{connId} hash  {account_id, ip, login_at}
//	sess:acct:{accountId}         zset  成员 {sgateId}:{connId}，score = login_at（unix 秒）
//	sess:ip:{ip}                  zset  同上
//
// 由 loginserver 在 ValidateLoginToken 校验通过（sgate 携带会话上下文）时写入。
// 清理语义（无主动清理，但并非「都靠 TTL 自然过期」）：
//   - conn hash 每连接写一次、不续期，24h 后自然过期；
//   - acct/ip 为 zset：每次登录 ZAdd（更新 score）+ ZRemRangeByScore 裁掉 score
//     早于 24h 的成员 + Expire 续期 24h——成员只覆盖「最近 24h 内登录过」的会话，
//     活跃账号/活跃 NAT IP 的集合不再单调增长；停止登录 24h 后整键过期；
//   - 超 24h 长在线会话会被裁出索引（与 conn hash 24h 过期同口径）：死条目与
//     无效 Kick 无副作用，漏踢由 BatchValidate 周期安全网兜底；
//   - 升级前的旧版 set 键：ZAdd 报 WRONGTYPE，删键重写一次（旧索引条目丢失至
//     该会话下次登录重建，同样由 BatchValidate 兜底）；
//   - 断连无 ZREM：sgate 不反向通知（设计取舍）。
//
// 封禁时 ZRANGE 解析 sgateId 去重后下发 Kick（纯 IP 精确索引，不支持网段）。
const sessionCacheTTL = 24 * time.Hour

func (r *Repo) sessionConnKey(sgateID, connID string) string {
	return r.getKey("sess", "conn", sgateID, connID)
}

func (r *Repo) sessionAcctKey(accountID string) string {
	return r.getKey("sess", "acct", accountID)
}

func (r *Repo) sessionIPKey(ip string) string {
	return r.getKey("sess", "ip", ip)
}

// sessionMember 三键共用的集合成员：{sgateId}:{connId}
func sessionMember(sgateID, connID string) string {
	return sgateID + ":" + connID
}

// WriteSession 写入会话缓存（pipeline 原子提交，TTL 24h）。
// acct/ip 为 zset：ZAdd 记 score=login_at + ZRemRangeByScore 裁掉 24h 窗口外
// 成员（活跃索引有界），Expire 续期；旧版 set 键 WRONGTYPE 时删键重写一次。
// 失败不影响登录主流程（调用方 best-effort 记日志）。
func (r *Repo) WriteSession(ctx context.Context, sgateID, connID, accountID, ip string) error {
	if sgateID == "" || connID == "" || accountID == "" {
		return nil
	}
	rdb, err := GetRedisClient()
	if err != nil {
		return err
	}

	member := sessionMember(sgateID, connID)
	connKey := r.sessionConnKey(sgateID, connID)
	acctKey := r.sessionAcctKey(accountID)
	ipKey := r.sessionIPKey(ip)

	now := time.Now()
	loginAt := strconv.FormatInt(now.Unix(), 10)
	score := float64(now.Unix())
	// 裁剪阈值：score 早于 24h 的成员（与 conn hash 过期同口径）
	cutoff := strconv.FormatInt(now.Add(-sessionCacheTTL).Unix(), 10)

	write := func() error {
		pipe := rdb.TxPipeline()
		pipe.HSet(ctx, connKey,
			"account_id", accountID,
			"ip", ip,
			"login_at", loginAt,
		)
		pipe.Expire(ctx, connKey, sessionCacheTTL)
		if ip != "" {
			pipe.ZAdd(ctx, ipKey, redis.Z{Score: score, Member: member})
			pipe.ZRemRangeByScore(ctx, ipKey, "-inf", cutoff)
			pipe.Expire(ctx, ipKey, sessionCacheTTL)
		}
		pipe.ZAdd(ctx, acctKey, redis.Z{Score: score, Member: member})
		pipe.ZRemRangeByScore(ctx, acctKey, "-inf", cutoff)
		pipe.Expire(ctx, acctKey, sessionCacheTTL)
		_, err := pipe.Exec(ctx)
		return err
	}

	err = write()
	if err != nil && isWrongTypeError(err) {
		// 旧版 set 索引迁移（升级前部署遗留）：删旧键重写一次，见头注释
		keys := []string{acctKey}
		if ip != "" {
			keys = append(keys, ipKey)
		}
		if _, derr := rdb.Del(ctx, keys...).Result(); derr != nil {
			return fmt.Errorf("migrate legacy session index: %w (write: %v)", derr, err)
		}
		err = write()
	}
	return err
}

// isWrongTypeError 识别 Redis WRONGTYPE（旧版 set 键与 zset 写入冲突）。
func isWrongTypeError(err error) bool {
	return err != nil && strings.Contains(err.Error(), "WRONGTYPE")
}

// sessionSgates 从 zset 成员解析去重后的 sgateId 列表（成员格式 {sgateId}:{connId}）。
func (r *Repo) sessionSgates(ctx context.Context, key string) ([]string, error) {
	rdb, err := GetRedisClient()
	if err != nil {
		return nil, err
	}
	members, err := rdb.ZRange(ctx, key, 0, -1).Result()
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
func (r *Repo) SessionSgatesByIP(ctx context.Context, ip string) ([]string, error) {
	if ip == "" {
		return nil, nil
	}
	return r.sessionSgates(ctx, r.sessionIPKey(ip))
}

// SessionSgatesByAccount 查询持有该账号会话的 sgate 实例（批量踢账号预留）。
func (r *Repo) SessionSgatesByAccount(ctx context.Context, accountID string) ([]string, error) {
	if accountID == "" {
		return nil, nil
	}
	return r.sessionSgates(ctx, r.sessionAcctKey(accountID))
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
func (r *Repo) ListSessions(ctx context.Context, limit int, sgateFilter string) ([]SessionSummary, error) {
	rdb, err := GetRedisClient()
	if err != nil {
		return nil, err
	}
	prefix := r.getKey("sess", "conn") + ":"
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

func (r *Repo) lastLoginServerKey(accountID string) string {
	return r.getKey("last_login_server", accountID)
}

// SetLastLoginServer 记录账号最近登录的 serverID（ValidateLoginToken 成功时调用）。
// best-effort，失败仅记日志不影响登录。
func (r *Repo) SetLastLoginServer(ctx context.Context, accountID, serverID string) error {
	if accountID == "" || serverID == "" {
		return nil
	}
	rdb, err := GetRedisClient()
	if err != nil {
		return err
	}
	key := r.lastLoginServerKey(accountID)
	return rdb.Set(ctx, key, serverID, lastLoginServerTTL).Err()
}

// GetLastLoginServer 查询账号最近登录的 serverID（登录 UI 用）。
// 键不存在返回 ""。
func (r *Repo) GetLastLoginServer(ctx context.Context, accountID string) (string, error) {
	if accountID == "" {
		return "", nil
	}
	rdb, err := GetRedisClient()
	if err != nil {
		return "", err
	}
	key := r.lastLoginServerKey(accountID)
	val, err := rdb.Get(ctx, key).Result()
	if err != nil {
		// 键不存在返回 redis.Nil（错误值比较，避免依赖错误文案字符串）
		if errors.Is(err, redis.Nil) {
			return "", nil
		}
		return "", err
	}
	return val, nil
}
