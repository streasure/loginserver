package httphandler

import (
	"sync"
	"time"

	"github.com/streasure/loginserver/internal/config"
)

// loginRateWindow 单 IP 固定窗口时长（limits.loginRatePerIP 为窗口内允许次数）
const loginRateWindow = 10 * time.Second

// maxLoginRateEntries 限速表容量上限（有界内存）：满则先清过期窗口，仍满则整表
// 清零——只损失短暂计数、不拒绝新源 IP（防随机 IP 打爆 map 后把真实用户锁死）
const maxLoginRateEntries = 8192

// loginRateEntry 单 IP 计数状态
type loginRateEntry struct {
	windowStart time.Time
	count       int
	rejected    bool // 本窗口已拒绝过（仅首拒告警，防超限流量刷屏日志）
}

// loginRateLimiter 单 IP 固定窗口限速器（进程内、无外部依赖，时钟可注入便于测试）。
// max <= 0 表示关闭。
type loginRateLimiter struct {
	max     int
	window  time.Duration
	now     func() time.Time
	mu      sync.Mutex
	entries map[string]*loginRateEntry
}

func newLoginRateLimiter(max int, window time.Duration, now func() time.Time) *loginRateLimiter {
	return &loginRateLimiter{
		max:     max,
		window:  window,
		now:     now,
		entries: make(map[string]*loginRateEntry),
	}
}

// allow 判定 ip 是否放行本请求。返回 (放行, 该 IP 本窗口是否首次拒绝)——
// 调用方仅在首拒时告警，避免攻击流量刷屏日志。
func (l *loginRateLimiter) allow(ip string) (bool, bool) {
	if l.max <= 0 || ip == "" {
		return true, false
	}
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	// 有界保障：先清过期窗口，仍满则整表清零（见 maxLoginRateEntries 注释）
	if len(l.entries) >= maxLoginRateEntries {
		for k, e := range l.entries {
			if now.Sub(e.windowStart) >= l.window {
				delete(l.entries, k)
			}
		}
		if len(l.entries) >= maxLoginRateEntries {
			clear(l.entries)
		}
	}

	e := l.entries[ip]
	if e == nil || now.Sub(e.windowStart) >= l.window {
		l.entries[ip] = &loginRateEntry{windowStart: now, count: 1}
		return true, false
	}
	if e.count >= l.max {
		first := !e.rejected
		e.rejected = true
		return false, first
	}
	e.count++
	return true, false
}

var (
	loginRateMu  sync.Mutex
	loginRateLim *loginRateLimiter
)

// currentLoginRateLimiter 懒构造（配置在启动期加载完成，首个登录请求读一次）。
// max 取自 limits.loginRatePerIP（0 = 关闭）。
func currentLoginRateLimiter() *loginRateLimiter {
	loginRateMu.Lock()
	defer loginRateMu.Unlock()
	if loginRateLim == nil {
		loginRateLim = newLoginRateLimiter(
			config.GetConfig().Limits.LoginRatePerIP, loginRateWindow, time.Now)
	}
	return loginRateLim
}

// setLoginRateLimiterForTest 替换全局限速器（同包测试用，用后还原）
func setLoginRateLimiterForTest(l *loginRateLimiter) func() {
	loginRateMu.Lock()
	old := loginRateLim
	loginRateLim = l
	loginRateMu.Unlock()
	return func() {
		loginRateMu.Lock()
		loginRateLim = old
		loginRateMu.Unlock()
	}
}
