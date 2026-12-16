package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/streasure/loginserver/internal/config"
	"github.com/streasure/loginserver/internal/errcode"
	"github.com/streasure/loginserver/internal/rmodel"

	"github.com/streasure/util/timewindow"
	"github.com/streasure/util/tlog"
	"github.com/streasure/util/uuid"

	redis "github.com/redis/go-redis/v9"
	"golang.org/x/sync/singleflight"
)

// LoginService 登录业务逻辑（loginToken 签发/校验 + 账号绑定）。
// 配置请求期经 config.Get() 取用（热更新换指针即生效，不捕获字段）；
// 同包依赖（AclService 封禁检测）与存储层（rmodel）一律包级 var 直取，
// 不内嵌为字段——本结构只留自身状态（回源合并、校验缓存）。跨包
// （HTTP handler）经 GetLoginService 取用，不向调用方逐字段注入。
type LoginService struct {
	cacheMu sync.Mutex
	cache   atomic.Pointer[tokenCacheWindow]
}

type tokenCacheWindow struct {
	ttl   string
	cache *timewindow.Cache[string, string] // nil 表示禁用
	sf    singleflight.Group                // 换窗口后不加入旧窗口的 Redis 回源
}

// loginService 登录服务单例：包级 var 直取（无构造、无登记）。
var loginService = &LoginService{}

// GetLoginService 返回登录服务（HTTP handler 跨包取用，不经字段绑定）。
func GetLoginService() *LoginService { return loginService }

// tokenCache 在首次访问或 TTL 变化时重建缓存；稳态只读快照，不加锁。
func (s *LoginService) tokenCache() *tokenCacheWindow {
	current := s.cache.Load()
	ttl := config.Get().Limits.ValidateTokenCacheTtl
	if current != nil && current.ttl == ttl {
		return current
	}
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	// 等锁期间配置可能再换，按现役 TTL 重查，避免旧请求覆盖新窗口。
	ttl = config.Get().Limits.ValidateTokenCacheTtl
	if current := s.cache.Load(); current != nil && current.ttl == ttl {
		return current
	}
	next := &tokenCacheWindow{ttl: ttl}
	if ttl != "" {
		if d, err := time.ParseDuration(ttl); err == nil && d > 0 {
			next.cache = timewindow.New[string, string](d)
		} else {
			tlog.Warn(context.TODO(), "invalid ValidateTokenCacheTtl:%s, cache disabled", ttl)
		}
	}
	s.cache.Store(next)
	return next
}

// cachedToken 读进程内缓存；ok=false 表示未命中或缓存禁用，调用方应回源 Redis。
// 未命中不代表账号无 token，只是本窗口内还没查过。
func (w *tokenCacheWindow) cachedToken(accountId string) (string, bool) {
	c := w.cache
	if c == nil {
		return "", false
	}
	return c.Get(accountId)
}

// setCachedToken 写进程内缓存；缓存禁用时为空操作
func (w *tokenCacheWindow) setCachedToken(accountId, token string) {
	if c := w.cache; c != nil {
		c.Set(accountId, token)
	}
}

func (s *LoginService) GenerateLoginToken(ctx context.Context, accountId string) (string, error) {
	loginToken := uuid.NewUUID()

	expireSec := config.Get().Limits.LoginTokenExpireSeconds
	if err := rmodel.GetLoginTokenRepo().SetLoginToken(ctx, accountId, loginToken, expireSec); err != nil {
		return "", err
	}

	s.tokenCache().setCachedToken(accountId, loginToken)

	// token 是 bearer 凭证，不落日志
	tlog.Info(ctx, "account:%s generate login token success", accountId)

	return loginToken, nil
}

func (s *LoginService) ValidateLoginToken(ctx context.Context, accountId, loginToken string) (bool, error) {
	valid, err := s.tokenValid(ctx, accountId, loginToken)
	if err != nil || !valid {
		return false, err
	}
	// token 有效仍检测封禁：封禁后已登录会话重校验即失效（不踢在线，重连即拦）；
	// 检测故障 fail-closed，与登录路径一致
	banned, err := aclService.IsRoleBanned(ctx, accountId)
	if err != nil {
		return false, err
	}
	if banned {
		tlog.Warn(ctx, "validate blocked, account:%s banned", accountId)
		return false, nil
	}
	return true, nil
}

// ValidateLoginTokenWithIP 在 ValidateLoginToken 基础上按需追加客户端 IP 黑名单检测：
// clientIP 为空时行为与 ValidateLoginToken 完全一致（无上下文调用方不受影响）。
// IP 检测置于 token 校验之前：快照 O(1) 命中即拒、不碰 Redis（封禁 IP 的暴力尝试短路）；
// 快照故障 fail-closed，与角色封禁同口径。sgate LoginGate 过门与周期 BatchValidate
// 均走本方法——封禁 IP 时踢失败的会话由周期重校验收口，无需等玩家重连。
func (s *LoginService) ValidateLoginTokenWithIP(ctx context.Context, accountId, loginToken, clientIP string) (bool, error) {
	if clientIP != "" {
		if err := aclService.CheckLoginIP(ctx, clientIP); err != nil {
			if errors.Is(err, errcode.ErrIPBlacklisted) {
				tlog.Warn(ctx, "validate blocked, ip:%s blacklisted account:%s", clientIP, accountId)
				return false, nil
			}
			return false, err
		}
	}
	return s.ValidateLoginToken(ctx, accountId, loginToken)
}

// tokenValid 校验 loginToken 是否与存储值一致（进程内缓存优先，miss 回源 redis）
func (s *LoginService) tokenValid(ctx context.Context, accountId, loginToken string) (bool, error) {
	window := s.tokenCache()
	if stored, ok := window.cachedToken(accountId); ok {
		return stored == loginToken, nil
	}

	// 回源不绑定单个请求的生命周期：首个调用方 ctx 取消不应连带失败其他等待方，
	// 回源为单次 Redis GET，由客户端 dial/read/write 超时兜底（通常毫秒级返回）
	loaderCtx := context.WithoutCancel(ctx)
	v, err, _ := window.sf.Do(accountId, func() (any, error) {
		// 合并等待期间缓存可能已被上一轮回源填充，二次检查跳过重复 GET
		if stored, ok := window.cachedToken(accountId); ok {
			return stored, nil
		}
		storedToken, err := rmodel.GetLoginTokenRepo().GetLoginToken(loaderCtx, accountId)
		if err != nil {
			return nil, err
		}
		// 回源期间缓存可能已被并发轮换填充（GenerateLoginToken 先写 Redis 再 Set 本地）：
		// 缓存现值与回源值不同说明有更新的 token 已落地，不回填旧值，避免旧 token 复活
		if cur, ok := window.cachedToken(accountId); ok && cur != storedToken {
			return storedToken, nil
		}
		window.setCachedToken(accountId, storedToken)
		return storedToken, nil
	})
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return false, nil
		}
		return false, err
	}
	storedToken, _ := v.(string)
	return storedToken == loginToken, nil
}

// PrefetchLoginTokens 批量预取缺失的 loginToken 到进程内缓存（BatchValidate 等批量校验前置）。
// 已命中缓存的条目跳过；MGET 合并一次往返，失败仅告警（调用方逐条回源路径兜底）。
func (s *LoginService) PrefetchLoginTokens(ctx context.Context, accountIds []string) {
	// 缓存禁用时预取无处可存（后续校验仍逐条回源），跳过以免每批多一次无用 MGET
	window := s.tokenCache()
	if window.cache == nil {
		return
	}
	var missing []string
	for _, id := range accountIds {
		if _, ok := window.cachedToken(id); !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return
	}
	tokens, err := rmodel.GetLoginTokenRepo().GetLoginTokens(context.WithoutCancel(ctx), missing)
	if err != nil {
		tlog.Warn(ctx, "prefetch login tokens failed count:%d err:%v", len(missing), err)
		return
	}
	for id, tok := range tokens {
		// 与 tokenValid 回源同理：并发轮换已写入更新值时不回填旧值
		if cur, ok := window.cachedToken(id); ok && cur != tok {
			continue
		}
		window.setCachedToken(id, tok)
	}
}

func (s *LoginService) BindAccount(ctx context.Context, openId string, ptId int32) (string, error) {
	accountId, err := rmodel.GetAccountRepo().GetAccount(ctx, openId, ptId)
	if err != nil {
		return "", err
	}
	if len(accountId) > 0 {
		return accountId, nil
	}

	// SETNX 防并发首登双绑：两个并发 miss 各生成 UUID 后无条件 SET 会互相覆盖，
	// 导致先返回的客户端拿到的 accountId 与最终绑定不一致
	newID := uuid.NewUUID()
	created, err := rmodel.GetAccountRepo().SetAccountNX(ctx, openId, ptId, newID)
	if err != nil {
		return "", err
	}
	if created {
		tlog.Info(ctx, "bind openId:%s ptId:%d accountId:%s success", openId, ptId, newID)
		return newID, nil
	}
	// 竞争失败：读取赢家的绑定，保证同一 openId 始终收敛到同一个 accountId
	accountId, err = rmodel.GetAccountRepo().GetAccount(ctx, openId, ptId)
	if err != nil {
		return "", err
	}
	if len(accountId) == 0 {
		return "", errors.New("account bind race lost but key missing")
	}
	return accountId, nil
}
